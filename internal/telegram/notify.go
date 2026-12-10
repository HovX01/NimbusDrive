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

// normalizePeerID accepts Bot-API style ids (negative: -100<channel> for
// supergroups/channels, -<chat> for basic groups) and returns the bare
// MTProto id.
func normalizePeerID(id int64) int64 {
	if id >= 0 {
		return id
	}
	magnitude := -id
	// Supergroup/channel ids are -100 followed by the bare channel id
	// (at least 9 digits): strip the "100" prefix.
	if digits := strconv.FormatInt(magnitude, 10); len(digits) >= 12 && strings.HasPrefix(digits, "100") {
		if rest, err := strconv.ParseInt(digits[3:], 10, 64); err == nil {
			return rest
		}
	}
	return magnitude
}

// SendMessageToPeerID delivers a text message via MTProto to any chat the
// signed-in account can see: a channel/megagroup (resolved from dialogs),
// a basic group, or a user contact. Bot-API style negative ids (-100…)
// are accepted and normalized.
func (c *Client) SendMessageToPeerID(ctx context.Context, peerID int64, text string) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return fmt.Errorf("%w: message text is required", domain.ErrValidation)
	}
	id := normalizePeerID(peerID)
	if id == 0 {
		return fmt.Errorf("%w: chat id is required", domain.ErrValidation)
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
	send := func(peer tg.InputPeerClass) error {
		_, err := api.MessagesSendMessage(ctx, &tg.MessagesSendMessageRequest{
			Peer:     peer,
			Message:  text,
			RandomID: newRandomID(),
		})
		return err
	}
	// Channel / megagroup.
	if ch, err := c.inputChannel(ctx, id); err == nil && ch != nil {
		return send(&tg.InputPeerChannel{ChannelID: ch.ChannelID, AccessHash: ch.AccessHash})
	}
	// Basic group from dialogs.
	if chatID, found := c.findBasicChat(ctx, api, id); found {
		return send(&tg.InputPeerChat{ChatID: chatID})
	}
	// User contact.
	user, err := c.resolvePeerUser(ctx, id)
	if err != nil {
		return err
	}
	return send(&tg.InputPeerUser{UserID: user.ID, AccessHash: user.AccessHash})
}

func (c *Client) findBasicChat(ctx context.Context, api *tg.Client, id int64) (int64, bool) {
	dialogs, err := api.MessagesGetDialogs(ctx, &tg.MessagesGetDialogsRequest{
		OffsetPeer: &tg.InputPeerEmpty{},
		Limit:      100,
	})
	if err != nil {
		return 0, false
	}
	var chats []tg.ChatClass
	switch d := dialogs.(type) {
	case *tg.MessagesDialogs:
		chats = d.Chats
	case *tg.MessagesDialogsSlice:
		chats = d.Chats
	default:
		return 0, false
	}
	for _, chat := range chats {
		if basic, ok := chat.(*tg.Chat); ok && basic.ID == id {
			return basic.ID, true
		}
	}
	return 0, false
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
