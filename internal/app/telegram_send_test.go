package app

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/vrc/nimbus/internal/domain"
)

type sendNodes struct {
	domain.NodeRepository
	size int64
}

func (n sendNodes) Get(context.Context, string) (domain.Node, error) {
	return domain.Node{ID: "file", Type: domain.NodeFile, Status: domain.StatusReady, Size: n.size}, nil
}

type sendAccount struct {
	domain.TelegramAuth
	domain.TelegramMessenger
	premium bool
}

func (a sendAccount) CurrentUser(context.Context) (domain.UserProfile, error) {
	return domain.UserProfile{IsPremium: a.premium}, nil
}

func (sendAccount) IsBot(context.Context, int64) (bool, error) { return false, nil }

func (sendAccount) SendFileToUser(context.Context, int64, string, string, io.Reader, int64) error {
	// Reject without reading so the producer must be unblocked.
	return io.ErrClosedPipe
}

func TestSendToTelegramDocumentLimits(t *testing.T) {
	for _, tc := range []struct {
		name    string
		premium bool
		size    int64
		want    error
	}{
		{"standard limit", false, 2000 << 20, io.ErrClosedPipe},
		{"requires premium", false, (2000 << 20) + 1, domain.ErrValidation},
		{"premium 4 GB", true, 4_000_000_000, io.ErrClosedPipe},
		{"premium limit", true, 4000 << 20, io.ErrClosedPipe},
		{"over premium", true, (4000 << 20) + 1, domain.ErrValidation},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := sendAccount{premium: tc.premium}
			svc := Services{
				Nodes: sendNodes{size: tc.size}, TG: account, Messenger: account,
				Parts: fixedParts{parts: []domain.FilePart{{Size: tc.size}}},
				Blobs: &countingBlobs{data: []byte("data")}, DataDir: t.TempDir(),
			}
			done := make(chan error, 1)
			go func() { done <- svc.SendToTelegram(context.Background(), "file", 123) }()
			select {
			case err := <-done:
				if !errors.Is(err, tc.want) {
					t.Fatalf("got %v, want %v", err, tc.want)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("sender returned but the download is blocked")
			}
		})
	}
}
