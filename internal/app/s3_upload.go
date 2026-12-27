package app

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/vrc/nimbus/internal/domain"
)

// shortcut: limits are per Nimbus process; share a limiter if replicas use the same Telegram account.
type s3UploadLimiter struct {
	once    sync.Once
	slots   chan struct{}
	buffers sync.Pool
	mu      sync.Mutex
	next    time.Time
}

func (l *s3UploadLimiter) acquire(ctx context.Context) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	l.once.Do(func() { l.slots = make(chan struct{}, 2) })
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case l.slots <- struct{}{}:
		return func() { <-l.slots }, nil
	}
}

func (l *s3UploadLimiter) readChunk(r io.Reader, chunkSize int) ([]byte, func(), error) {
	if remaining, ok := remainingReaderBytes(r); ok {
		return l.readKnownChunk(r, chunkSize, remaining)
	}
	const smallChunk = 256 << 10
	chunk, err := io.ReadAll(io.LimitReader(r, int64(min(chunkSize, smallChunk))))
	if err != nil || len(chunk) < smallChunk || len(chunk) == chunkSize {
		return chunk, nil, err
	}
	buf := l.getChunkBuffer(chunkSize)
	n := copy(*buf, chunk)
	for n < chunkSize {
		var read int
		read, err = r.Read((*buf)[n:])
		n += read
		if err != nil {
			if err == io.EOF {
				err = nil
			}
			break
		}
	}
	return (*buf)[:n], func() { l.buffers.Put(buf) }, err
}

func (l *s3UploadLimiter) getChunkBuffer(chunkSize int) *[]byte {
	buf, _ := l.buffers.Get().(*[]byte)
	if buf == nil || cap(*buf) != chunkSize {
		b := make([]byte, chunkSize)
		buf = &b
	}
	return buf
}

// remainingReaderBytes returns the unread bytes of a seekable reader without
// changing its position. Upload staging files and multipart parts implement
// io.Seeker, which lets short parts use buffers proportional to their actual
// size instead of reserving a full chunk slot.
func remainingReaderBytes(r io.Reader) (int64, bool) {
	seeker, ok := r.(io.Seeker)
	if !ok {
		return 0, false
	}
	cur, err := seeker.Seek(0, io.SeekCurrent)
	if err != nil {
		return 0, false
	}
	end, err := seeker.Seek(0, io.SeekEnd)
	if err != nil {
		return 0, false
	}
	if _, err := seeker.Seek(cur, io.SeekStart); err != nil {
		return 0, false
	}
	if end < cur {
		return 0, false
	}
	return end - cur, true
}

func (l *s3UploadLimiter) readKnownChunk(r io.Reader, chunkSize int, remaining int64) ([]byte, func(), error) {
	if remaining <= 0 {
		return nil, nil, nil
	}
	want := chunkSize
	if remaining < int64(want) {
		want = int(remaining)
	}
	var (
		buf     []byte
		recycle func()
	)
	if want == chunkSize {
		p := l.getChunkBuffer(chunkSize)
		buf = *p
		recycle = func() { l.buffers.Put(p) }
	} else {
		buf = make([]byte, want)
	}
	n, err := io.ReadFull(r, buf)
	if err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			err = nil
		} else {
			if recycle != nil {
				recycle()
			}
			return nil, nil, err
		}
	}
	if n == 0 {
		if recycle != nil {
			recycle()
		}
		return nil, nil, err
	}
	return buf[:n], recycle, err
}

func (l *s3UploadLimiter) wait(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		l.mu.Lock()
		delay := time.Until(l.next)
		if delay <= 0 {
			l.next = time.Now().Add(time.Second)
			l.mu.Unlock()
			return nil
		}
		l.mu.Unlock()
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func (l *s3UploadLimiter) pause(delay time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if until := time.Now().Add(delay + time.Second); until.After(l.next) {
		l.next = until
	}
}

func (s *Services) uploadS3Part(ctx context.Context, channelID int64, partNo int, name string, chunk []byte) (int, error) {
	for attempt := 0; ; attempt++ {
		if err := s.s3Uploads.wait(ctx); err != nil {
			return 0, err
		}
		// Recreate the reader for every attempt: streaming encryption consumes
		// the reader as the upload progresses, so a rate-limit retry needs a
		// fresh stream (with a fresh nonce prefix) over the same plaintext.
		payload, size, err := s.partUploadReader(chunk)
		if err != nil {
			return 0, err
		}
		id, uploadErr := s.Blobs.UploadPart(ctx, channelID, partNo, name, payload, size)
		var limited *domain.RateLimitError
		if !errors.As(uploadErr, &limited) {
			return id, uploadErr
		}
		s.s3Uploads.pause(limited.RetryAfter)
		if attempt == 4 {
			return 0, uploadErr
		}
	}
}
