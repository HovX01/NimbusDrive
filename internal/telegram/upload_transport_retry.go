package telegram

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

const (
	uploadPartTransportAttempts = 5
	uploadPartRetryBaseDelay    = 100 * time.Millisecond
)

// uploadPartRetryMiddleware retries idempotent upload part RPCs after
// transient transport failures (broken pipe, connection reset). gotd's upload
// pool retries only errors classified as dead connections; a write failure on
// a pooled media connection otherwise aborts the whole chunk upload.
func uploadPartRetryMiddleware(next tg.Invoker) telegram.InvokeFunc {
	var mu sync.Mutex
	var lastLog time.Time

	return func(ctx context.Context, input bin.Encoder, output bin.Decoder) error {
		method := telegram.MethodName(input)
		isPart := method == "upload.saveBigFilePart" || method == "upload.saveFilePart"
		if !isPart {
			return next.Invoke(ctx, input, output)
		}

		for attempt := 1; ; attempt++ {
			err := next.Invoke(ctx, input, output)
			if err == nil {
				return nil
			}
			if attempt >= uploadPartTransportAttempts || ctx.Err() != nil || !retryableUploadTransportError(err) {
				return err
			}

			delay := uploadPartRetryBaseDelay * time.Duration(1<<(attempt-1))
			mu.Lock()
			now := time.Now()
			if now.Sub(lastLog) >= 5*time.Second {
				lastLog = now
				log.Printf("telegram RPC %s: transient transport error, retrying in %s (attempt %d/%d): %v", method, delay, attempt+1, uploadPartTransportAttempts, err)
			}
			mu.Unlock()

			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
	}
}

// retryableUploadTransportError reports whether an upload part RPC failed
// while writing/reading the connection, before a server response was decoded.
// FLOOD_WAIT/PREMIUM_WAIT are left for gotd's uploader to sleep and retry.
func retryableUploadTransportError(err error) bool {
	if err == nil {
		return false
	}
	if _, ok := tgerr.AsFloodWait(err); ok {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	for _, target := range []error{
		syscall.EPIPE,
		syscall.ECONNRESET,
		syscall.ECONNABORTED,
		syscall.ENETRESET,
		syscall.ETIMEDOUT,
		io.EOF,
		io.ErrUnexpectedEOF,
		net.ErrClosed,
		os.ErrDeadlineExceeded,
	} {
		if errors.Is(err, target) {
			return true
		}
	}
	msg := strings.ToLower(err.Error())
	for _, fragment := range []string{
		"broken pipe",
		"connection reset",
		"connection aborted",
		"use of closed network connection",
	} {
		if strings.Contains(msg, fragment) {
			return true
		}
	}
	return false
}
