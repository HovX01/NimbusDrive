package app

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/vrc/nimbus/internal/domain"
)

const maxUploadChunkAttempts = 5

// uploadChunkReader reads upload chunks into bounded buffers. Each in-flight
// upload holds one chunk; concurrent S3/WebDAV requests therefore use memory
// proportional to the number of simultaneous requests.
type uploadChunkReader struct {
	buffers sync.Pool
}

func (l *uploadChunkReader) readChunk(r io.Reader, chunkSize int) ([]byte, func(), error) {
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

func (l *uploadChunkReader) getChunkBuffer(chunkSize int) *[]byte {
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

func (l *uploadChunkReader) readKnownChunk(r io.Reader, chunkSize int, remaining int64) ([]byte, func(), error) {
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

func waitUploadRetry(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (s *Services) uploadChunk(ctx context.Context, channelID int64, partNo int, name string, chunk []byte) (int, error) {
	for attempt := 1; ; attempt++ {
		if err := ctx.Err(); err != nil {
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
		if uploadErr == nil {
			return id, nil
		}
		var limited *domain.RateLimitError
		if !errors.As(uploadErr, &limited) {
			return id, uploadErr
		}
		if attempt == maxUploadChunkAttempts {
			return 0, uploadErr
		}
		delay := limited.RetryAfter
		if delay <= 0 {
			delay = time.Second
		}
		if err := waitUploadRetry(ctx, delay); err != nil {
			return 0, err
		}
	}
}
