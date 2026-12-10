package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/gotd/td/tg"
	"github.com/vrc/nimbus/internal/domain"
)

// SendMessageToSelf delivers a text message to the signed-in account's
// Saved Messages. This is the zero-config alert path for MTProto
// deployments: no bot token or chat id needs to exist.
func (c *Client) SendMessageToSelf(ctx context.Context, text string) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return fmt.Errorf("%w: message text is required", domain.ErrValidation)
	}
	if ok, err := c.IsAuthorized(ctx); err != nil {
		return err
	} else if !ok {
		return domain.ErrNotAuthenticated
	}
	api, err := c.waitAPI(ctx)
	if err != nil {
		return err
	}
	_, err = api.MessagesSendMessage(ctx, &tg.MessagesSendMessageRequest{
		Peer:     &tg.InputPeerSelf{},
		Message:  text,
		RandomID: newRandomID(),
	})
	return err
}

// SendMessageToStorageChannel delivers a text message into the Nimbus
// Storage channel — the same channel file parts are uploaded to — instead
// of Saved Messages. Falls back to the caller when unauthorized.
func (c *Client) SendMessageToStorageChannel(ctx context.Context, text string) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return fmt.Errorf("%w: message text is required", domain.ErrValidation)
	}
	channelID, err := c.EnsureStorageChannel(ctx)
	if err != nil {
		return err
	}
	ch, err := c.inputChannel(ctx, channelID)
	if err != nil {
		return err
	}
	api, err := c.waitAPI(ctx)
	if err != nil {
		return err
	}
	_, err = api.MessagesSendMessage(ctx, &tg.MessagesSendMessageRequest{
		Peer:     &tg.InputPeerChannel{ChannelID: ch.ChannelID, AccessHash: ch.AccessHash},
		Message:  text,
		RandomID: newRandomID(),
	})
	return err
}

// SendMessage delivers a text message through the Bot API to a chat
// (a user id, group, or channel the bot can post to).
func (b *BotAPIClient) SendMessage(ctx context.Context, chatID, text string) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return fmt.Errorf("%w: message text is required", domain.ErrValidation)
	}
	var chatField any = chatID
	if n, err := strconv.ParseInt(strings.TrimSpace(chatID), 10, 64); err == nil {
		chatField = n
	}
	body, err := json.Marshal(map[string]any{"chat_id": chatField, "text": text})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.botURL("sendMessage"), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	client := b.http
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("bot api sendMessage: %w", err)
	}
	defer resp.Body.Close()
	var result botResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return fmt.Errorf("bot api decode: %w", err)
	}
	if !result.OK {
		return fmt.Errorf("bot api sendMessage failed (%d): %s", result.ErrorCode, result.Description)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	return nil
}
