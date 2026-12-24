package main

import (
	"context"
	"errors"
	"testing"

	"github.com/vrc/nimbus/internal/app"
	"github.com/vrc/nimbus/internal/config"
	"github.com/vrc/nimbus/internal/domain"
	"github.com/vrc/nimbus/internal/telegram"
)

func TestIPGuardNotifierDoesNotFallbackToStorageWhenConfiguredDestinationUnavailable(t *testing.T) {
	cases := []struct {
		name   string
		dest   string
		chatID int64
	}{
		{name: "bot not configured", dest: app.IPAlertDestBot},
		{name: "custom missing chat id", dest: app.IPAlertDestCustom},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			send, _ := ipGuardNotifier(config.Config{}, &telegram.Client{},
				func() (string, int64) { return tc.dest, tc.chatID },
				func() (string, string, string, bool) { return "", "", "", false },
			)
			err := send(context.Background(), "test alert")
			if !errors.Is(err, domain.ErrNotConfigured) {
				t.Fatalf("send error = %v, want ErrNotConfigured", err)
			}
		})
	}
}
