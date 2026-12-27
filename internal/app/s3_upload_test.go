package app

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/vrc/nimbus/internal/domain"
)

type s3RetryBlobs struct {
	domain.BlobStore
	upload func(context.Context, io.Reader) (int, error)
}

func (b s3RetryBlobs) UploadPart(ctx context.Context, _ int64, _ int, _ string, r io.Reader, _ int64) (int, error) {
	return b.upload(ctx, r)
}

func TestS3RetriesOnlyExplicitRateLimitsAndReplaysChunk(t *testing.T) {
	limited := &domain.RateLimitError{Err: errors.New("rate limited")}
	for _, tc := range []struct {
		name string
		err  error
		want int
	}{
		{"rate limit", limited, 2},
		{"uncertain network failure", errors.New("connection reset"), 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			attempts := 0
			start := time.Now()
			svc := &Services{Blobs: s3RetryBlobs{upload: func(_ context.Context, r io.Reader) (int, error) {
				attempts++
				body, err := io.ReadAll(r)
				if err != nil || string(body) != "backup chunk" {
					t.Errorf("attempt %d: body=%q err=%v", attempts, body, err)
				}
				if attempts == 1 {
					return 0, tc.err
				}
				return 42, nil
			}}}
			id, err := svc.uploadS3Part(context.Background(), 1, 0, "backup", []byte("backup chunk"))
			if attempts != tc.want {
				t.Fatalf("attempts=%d, want %d", attempts, tc.want)
			}
			if tc.want == 2 {
				if id != 42 || err != nil || time.Since(start) < time.Second {
					t.Fatalf("rate-limit retry: id=%d err=%v elapsed=%v", id, err, time.Since(start))
				}
			} else if !errors.Is(err, tc.err) {
				t.Fatalf("lost original failure: %v", err)
			}
		})
	}
}

func TestS3CooldownCancelsWithoutRetrying(t *testing.T) {
	attempts := 0
	svc := &Services{Blobs: s3RetryBlobs{upload: func(context.Context, io.Reader) (int, error) {
		attempts++
		return 0, &domain.RateLimitError{Err: errors.New("FLOOD_WAIT"), RetryAfter: time.Hour}
	}}}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	_, err := svc.uploadS3Part(ctx, 1, 0, "backup", []byte("data"))
	if !errors.Is(err, context.DeadlineExceeded) || attempts != 1 {
		t.Fatalf("attempts=%d err=%v", attempts, err)
	}
	other, stop := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer stop()
	if err := svc.s3Uploads.wait(other); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("other backup ignored shared cooldown: %v", err)
	}
}

func TestS3RateLimitRetriesAreBounded(t *testing.T) {
	attempts := 0
	limited := &domain.RateLimitError{Err: errors.New("rate limited")}
	svc := &Services{Blobs: s3RetryBlobs{upload: func(context.Context, io.Reader) (int, error) {
		attempts++
		return 0, limited
	}}}
	_, err := svc.uploadS3Part(context.Background(), 1, 0, "backup", []byte("data"))
	if attempts != 5 || !errors.Is(err, limited) {
		t.Fatalf("attempts=%d err=%v", attempts, err)
	}
}

func TestS3QueuedUploadCancelsAndReleasesSlots(t *testing.T) {
	var limiter s3UploadLimiter
	for range 2 {
		release, err := limiter.acquire(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		defer release()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if _, err := limiter.acquire(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("third upload bypassed shared limit: %v", err)
	}
}

func TestReadChunkSeekableUsesExactBufferForShortReads(t *testing.T) {
	var limiter s3UploadLimiter
	payload := []byte("short payload")
	r := bytes.NewReader(payload)
	chunk, recycle, err := limiter.readChunk(r, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if string(chunk) != string(payload) {
		t.Fatalf("chunk = %q, want %q", chunk, payload)
	}
	if cap(chunk) != len(payload) {
		t.Fatalf("short chunk capacity = %d, want %d (full chunk preallocated)", cap(chunk), len(payload))
	}
	if recycle != nil {
		t.Fatal("short non-pooled chunk should not return a recycle callback")
	}
	chunk, recycle, err = limiter.readChunk(r, 1<<20)
	if err != nil || chunk != nil || recycle != nil {
		t.Fatalf("end-of-reader chunk=%q recycle=%v err=%v", chunk, recycle != nil, err)
	}
}

func TestReadChunkSeekableRespectsOffsetAndPoolsFullChunks(t *testing.T) {
	var limiter s3UploadLimiter
	r := bytes.NewReader([]byte("0123456789"))
	if _, err := r.Seek(2, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	first, recycle, err := limiter.readChunk(r, 4)
	if err != nil || string(first) != "2345" || recycle == nil {
		t.Fatalf("first chunk=%q recycle=%v err=%v", first, recycle != nil, err)
	}
	recycle()
	second, recycle, err := limiter.readChunk(r, 4)
	if err != nil || string(second) != "6789" || recycle == nil {
		t.Fatalf("second chunk=%q recycle=%v err=%v", second, recycle != nil, err)
	}
	recycle()
	third, recycle, err := limiter.readChunk(r, 4)
	if err != nil || third != nil || recycle != nil {
		t.Fatalf("final chunk=%q recycle=%v err=%v", third, recycle != nil, err)
	}
}
