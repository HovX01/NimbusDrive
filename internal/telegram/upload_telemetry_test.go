package telegram

import (
	"context"
	"errors"
	"testing"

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

	// Non-flood and context errors pass through untouched; success stays nil.
	plain := errors.New("connection reset")
	if got := mw(stubInvoker{err: plain}).Invoke(context.Background(), &tg.UploadSaveBigFilePartRequest{}, &tg.BoolBox{}); !errors.Is(got, plain) {
		t.Fatalf("plain error changed: %v", got)
	}
	if got := mw(stubInvoker{}).Invoke(context.Background(), &tg.UploadSaveBigFilePartRequest{}, &tg.BoolBox{}); got != nil {
		t.Fatalf("nil error changed: %v", got)
	}
}
