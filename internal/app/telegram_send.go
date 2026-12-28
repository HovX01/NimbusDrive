package app

import (
	"context"
	"fmt"
	"io"

	"github.com/vrc/nimbus/internal/domain"
)

// Telegram allows 4,000 or 8,000 parts of 512 KiB per document.
const (
	telegramStandardLimit = 2000 << 20
	telegramPremiumLimit  = 4000 << 20
)

func (s *Services) ListContacts(ctx context.Context, query string) ([]domain.TelegramContact, error) {
	if s.Messenger == nil {
		return nil, domain.ErrNotConfigured
	}
	return s.Messenger.ListContacts(ctx, query)
}

func (s *Services) ContactAvatar(ctx context.Context, userID int64, w io.Writer) error {
	if s.Messenger == nil {
		return domain.ErrNotConfigured
	}
	if userID <= 0 {
		return fmt.Errorf("%w: user id required", domain.ErrValidation)
	}
	return s.Messenger.DownloadContactAvatar(ctx, userID, w)
}

func (s *Services) SendToTelegram(ctx context.Context, fileID string, userID int64) error {
	if s.Messenger == nil {
		return domain.ErrNotConfigured
	}
	if userID <= 0 {
		return fmt.Errorf("%w: user_id required", domain.ErrValidation)
	}
	if err := s.requireBotAllowed(ctx, userID); err != nil {
		return err
	}

	node, err := s.Nodes.Get(ctx, fileID)
	if err != nil {
		return err
	}
	if node.Type != domain.NodeFile || node.Status != domain.StatusReady {
		return fmt.Errorf("%w: only ready files can be sent", domain.ErrValidation)
	}
	if node.Size > telegramPremiumLimit {
		return fmt.Errorf("%w: file exceeds Telegram's 4,000 MiB document limit", domain.ErrValidation)
	}
	if node.Size > telegramStandardLimit {
		if s.TG == nil {
			return domain.ErrNotConfigured
		}
		profile, err := s.Me(ctx)
		if err != nil {
			return err
		}
		if !profile.IsPremium {
			return fmt.Errorf("%w: sending a file over 2,000 MiB requires Telegram Premium", domain.ErrValidation)
		}
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	pr, pw := io.Pipe()
	errCh := make(chan error, 1)
	go func() {
		_, err := s.DownloadNodeRange(ctx, node, pw, 0, -1)
		_ = pw.CloseWithError(err)
		errCh <- err
	}()

	sendErr := s.Messenger.SendFileToUser(ctx, userID, node.Name, node.MimeType, pr, node.Size)
	// Telegram can reject a file before consuming any of the stream.
	_ = pr.CloseWithError(sendErr)
	if sendErr != nil {
		cancel()
	}
	dlErr := <-errCh
	if sendErr != nil {
		return sendErr
	}
	return dlErr
}
