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

type floodOnceSendMediaInvoker struct {
	calls int
	req   *tg.MessagesSendMediaRequest
}

func (f *floodOnceSendMediaInvoker) Invoke(_ context.Context, input bin.Encoder, _ bin.Decoder) error {
	f.calls++
	req, ok := input.(*tg.MessagesSendMediaRequest)
	if !ok {
		return errors.New("unexpected request type")
	}
	if f.req == nil {
		f.req = req
	} else if req != f.req {
		return errors.New("retry replaced the request")
	}
	if f.calls == 1 {
		return tgerr.New(420, "FLOOD_WAIT_0")
	}
	return nil
}

func TestSendMediaWithRetryReusesUploadedRequest(t *testing.T) {
	inv := &floodOnceSendMediaInvoker{}
	api := tg.NewClient(inv)
	req := &tg.MessagesSendMediaRequest{RandomID: 12345}

	if _, err := sendMediaWithRetry(context.Background(), api, req, "part.bin"); err != nil {
		t.Fatalf("retry after flood wait: %v", err)
	}
	if inv.calls != 2 {
		t.Fatalf("sendMedia calls = %d, want 2", inv.calls)
	}
	if inv.req != req || inv.req.RandomID != 12345 {
		t.Fatalf("retry request changed: %+v", inv.req)
	}
}

func TestSendMediaWithRetryStopsOnContextCancel(t *testing.T) {
	inv := &floodOnceSendMediaInvoker{}
	api := tg.NewClient(inv)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := sendMediaWithRetry(ctx, api, &tg.MessagesSendMediaRequest{}, "part.bin"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled retry error = %v, want context.Canceled", err)
	}
	if inv.calls != 1 {
		t.Fatalf("sendMedia calls = %d, want 1", inv.calls)
	}
}

type brokenPipeOnceSendMediaInvoker struct {
	calls int
}

func (f *brokenPipeOnceSendMediaInvoker) Invoke(_ context.Context, _ bin.Encoder, _ bin.Decoder) error {
	f.calls++
	if f.calls == 1 {
		return fmt.Errorf("rpc write: %w", syscall.EPIPE)
	}
	return nil
}

func TestSendMediaWithRetryRetriesTransportError(t *testing.T) {
	inv := &brokenPipeOnceSendMediaInvoker{}
	api := tg.NewClient(inv)
	if _, err := sendMediaWithRetry(context.Background(), api, &tg.MessagesSendMediaRequest{}, "part.bin"); err != nil {
		t.Fatalf("retry broken pipe: %v", err)
	}
	if inv.calls != 2 {
		t.Fatalf("sendMedia calls = %d, want 2", inv.calls)
	}
}
