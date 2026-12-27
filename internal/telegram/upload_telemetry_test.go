package telegram

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	"github.com/vrc/nimbus/internal/domain"
)

type stubInvoker struct {
	err error
}

func (s stubInvoker) Invoke(context.Context, bin.Encoder, bin.Decoder) error { return s.err }

func TestUploadTelemetryMiddlewarePreservesErrorsAndRateLimitMapping(t *testing.T) {
	mw := uploadTelemetryMiddleware

	// FLOOD_WAIT returned by pool parts still maps to RateLimitError for callers
	// and is not swallowed by middleware.
	flood := tgerr.New(420, "FLOOD_WAIT_7")
	err := mw(stubInvoker{err: flood}).Invoke(context.Background(), &tg.UploadSaveBigFilePartRequest{}, &tg.BoolBox{})
	if !errors.Is(err, flood) {
		t.Fatalf("flood error changed: %v", err)
	}
	limited := uploadRateLimit(err)
	var rl *domain.RateLimitError
	if !errors.As(limited, &rl) || rl.RetryAfter.Seconds() != 7 {
		t.Fatalf("rate limit mapping = %#v", limited)
	}

	// FLOOD_PREMIUM_WAIT is Telegram's non-Premium upload speed cap, not a
	// transient flood; both are retried by gotd but should be logged distinctly.
	premium := tgerr.New(420, "FLOOD_PREMIUM_WAIT_16")
	if got := mw(stubInvoker{err: premium}).Invoke(context.Background(), &tg.UploadSaveBigFilePartRequest{}, &tg.BoolBox{}); !errors.Is(got, premium) {
		t.Fatalf("premium flood error changed: %v", got)
	}
	limited = uploadRateLimit(premium)
	if !errors.As(limited, &rl) || rl.RetryAfter.Seconds() != 16 {
		t.Fatalf("premium rate limit mapping = %#v", limited)
	}
	msg := floodWaitLogMessage("upload.saveBigFilePart", 16*time.Second, premium, 32)
	if !strings.Contains(msg, "FLOOD_PREMIUM_WAIT") || strings.Contains(msg, ": FLOOD_WAIT") || !strings.Contains(msg, "non-Premium") {
		t.Fatalf("premium flood log message = %q", msg)
	}
	regular := floodWaitLogMessage("upload.saveBigFilePart", 7*time.Second, flood, 4)
	if !strings.Contains(regular, ": FLOOD_WAIT") {
		t.Fatalf("regular flood log message = %q", regular)
	}

	// Non-flood and context errors pass through untouched; success stays nil.
	plain := errors.New("connection reset")
	if got := mw(stubInvoker{err: plain}).Invoke(context.Background(), &tg.UploadSaveBigFilePartRequest{}, &tg.BoolBox{}); !errors.Is(got, plain) {
		t.Fatalf("plain error changed: %v", got)
	}
	if got := mw(stubInvoker{}).Invoke(context.Background(), &tg.UploadSaveBigFilePartRequest{}, &tg.BoolBox{}); got != nil {
		t.Fatalf("nil error changed: %v", got)
	}
}
