package telegram

import (
	"context"
	"errors"
	"fmt"
	"syscall"
	"testing"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

type flakyInvoker struct {
	failures int
	calls    int
	err      error
}

func (f *flakyInvoker) Invoke(_ context.Context, _ bin.Encoder, _ bin.Decoder) error {
	f.calls++
	if f.calls <= f.failures {
		return f.err
	}
	return nil
}

func TestUploadPartRetryRetriesBrokenPipe(t *testing.T) {
	brokenPipe := fmt.Errorf("invoke pool: rpcDoRequest: retryUntilAck: send: write: write intermediate: write tcp 172.18.0.8:59838->91.108.56.162:443: write: %w", syscall.EPIPE)
	inv := &flakyInvoker{failures: 2, err: brokenPipe}
	mw := uploadPartRetryMiddleware(inv)

	if err := mw.Invoke(context.Background(), &tg.UploadSaveBigFilePartRequest{}, &tg.BoolBox{}); err != nil {
		t.Fatalf("retry broken pipe: %v", err)
	}
	if inv.calls != 3 {
		t.Fatalf("calls = %d, want 3", inv.calls)
	}
}

func TestUploadPartRetryExhaustsAndReturnsError(t *testing.T) {
	brokenPipe := errors.New("write: broken pipe")
	inv := &flakyInvoker{failures: 100, err: brokenPipe}
	mw := uploadPartRetryMiddleware(inv)

	err := mw.Invoke(context.Background(), &tg.UploadSaveBigFilePartRequest{}, &tg.BoolBox{})
	if !errors.Is(err, brokenPipe) {
		t.Fatalf("exhausted error = %v", err)
	}
	if inv.calls != uploadPartTransportAttempts {
		t.Fatalf("calls = %d, want %d", inv.calls, uploadPartTransportAttempts)
	}
}

func TestUploadPartRetrySkipsOtherMethodsAndFloodWaits(t *testing.T) {
	brokenPipe := errors.New("write: broken pipe")
	inv := &flakyInvoker{failures: 1, err: brokenPipe}
	mw := uploadPartRetryMiddleware(inv)
	if err := mw.Invoke(context.Background(), &tg.MessagesSendMediaRequest{}, &tg.UpdatesBox{}); !errors.Is(err, brokenPipe) {
		t.Fatalf("non-part error = %v", err)
	}
	if inv.calls != 1 {
		t.Fatalf("non-part calls = %d, want 1", inv.calls)
	}

	flood := tgerr.New(420, "FLOOD_PREMIUM_WAIT_16")
	if retryableUploadTransportError(flood) {
		t.Fatal("flood wait must be left for gotd's uploader retry")
	}
	if retryableUploadTransportError(errors.New("some rpc error")) {
		t.Fatal("generic RPC error marked retryable")
	}
	if !retryableUploadTransportError(fmt.Errorf("wrap: %w", syscall.ECONNRESET)) {
		t.Fatal("connection reset not marked retryable")
	}
}
