package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/vrc/nimbus/internal/domain"
)

type BotAPIClient struct {
	apiURL string
	token  string
	chatID string
	http   *http.Client
}

func NewBotAPI(apiURL, token, chatID string) *BotAPIClient {
	return &BotAPIClient{
		apiURL: strings.TrimRight(apiURL, "/"),
		token:  token,
		chatID: chatID,
		http:   &http.Client{Transport: newBotAPITransport()},
	}
}

// newBotAPITransport keeps enough idle connections for many simultaneous
// uploads; the default transport only retains two idle connections per host.
func newBotAPITransport() http.RoundTripper {
	t, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return &http.Transport{MaxIdleConns: 128, MaxIdleConnsPerHost: 64}
	}
	t = t.Clone()
	t.MaxIdleConns = 128
	t.MaxIdleConnsPerHost = 64
	return t
}

func (b *BotAPIClient) botURL(method string) string {
	return fmt.Sprintf("%s/bot%s/%s", b.apiURL, b.token, method)
}

func (b *BotAPIClient) fileURL(filePath string) string {
	return fmt.Sprintf("%s/file/bot%s/%s", b.apiURL, b.token, filePath)
}

type botResponse struct {
	OK          bool            `json:"ok"`
	Result      json.RawMessage `json:"result"`
	ErrorCode   int             `json:"error_code"`
	Description string          `json:"description"`
	Parameters  struct {
		RetryAfter int `json:"retry_after"`
	} `json:"parameters"`
}

type botChat struct {
	ID int64 `json:"id"`
}

type botMessage struct {
	MessageID int `json:"message_id"`
}

type botFile struct {
	FilePath string `json:"file_path"`
}

func (b *BotAPIClient) EnsureStorageChannel(ctx context.Context) (int64, error) {
	body := fmt.Sprintf(`{"chat_id":%s}`, b.chatID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.botURL("getChat"), strings.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := b.http.Do(req)
	if err != nil {
		return 0, fmt.Errorf("bot api getChat: %w", err)
	}
	defer resp.Body.Close()

	var result botResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return 0, fmt.Errorf("bot api decode: %w", err)
	}
	if !result.OK {
		return 0, fmt.Errorf("bot api getChat failed for chat_id %s", b.chatID)
	}

	var chat botChat
	if err := json.Unmarshal(result.Result, &chat); err != nil {
		return 0, fmt.Errorf("bot api parse chat: %w", err)
	}
	return chat.ID, nil
}

func (b *BotAPIClient) UploadPart(ctx context.Context, channelID int64, partNo int, name string, r io.Reader, size int64) (int, error) {
	filename := fmt.Sprintf("%s.part%04d", name, partNo)
	return b.sendDocument(ctx, filename, fmt.Sprintf("nimbus-part:%d", partNo), r, size)
}

func (b *BotAPIClient) UploadDocument(ctx context.Context, channelID int64, name, caption string, r io.Reader, size int64) (int, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return 0, fmt.Errorf("%w: document name is required", domain.ErrValidation)
	}
	return b.sendDocument(ctx, name, caption, r, size)
}

// sendDocument streams a multipart/form-data request directly from r instead
// of buffering the entire document in memory. The multipart envelope around
// the file is built once with a small in-memory placeholder so the exact
// Content-Length can be supplied to the Bot API server.
func (b *BotAPIClient) sendDocument(ctx context.Context, filename, caption string, r io.Reader, size int64) (int, error) {
	var envelope bytes.Buffer
	w := multipart.NewWriter(&envelope)
	if err := w.WriteField("chat_id", b.chatID); err != nil {
		return 0, err
	}
	if caption != "" {
		if err := w.WriteField("caption", caption); err != nil {
			return 0, err
		}
	}
	if _, err := w.CreateFormFile("document", filename); err != nil {
		return 0, err
	}
	if err := w.Close(); err != nil {
		return 0, err
	}
	closing := []byte("\r\n--" + w.Boundary() + "--\r\n")
	raw := envelope.Bytes()
	if !bytes.HasSuffix(raw, closing) {
		return 0, fmt.Errorf("bot api sendDocument: malformed multipart envelope")
	}
	prefix := append([]byte(nil), raw[:len(raw)-len(closing)]...)
	suffix := append([]byte(nil), closing...)

	bodyReader := r
	var contentLength int64 = -1
	if size >= 0 {
		bodyReader = io.LimitReader(r, size)
		contentLength = int64(len(prefix)) + size + int64(len(suffix))
	}
	body := io.MultiReader(bytes.NewReader(prefix), bodyReader, bytes.NewReader(suffix))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.botURL("sendDocument"), body)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	if contentLength >= 0 {
		req.ContentLength = contentLength
	}

	resp, err := b.http.Do(req)
	if err != nil {
		return 0, fmt.Errorf("bot api sendDocument: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return 0, fmt.Errorf("bot api read response: %w", err)
	}
	var result botResponse
	if err := json.Unmarshal(respBody, &result); err != nil {
		if resp.StatusCode >= 400 {
			msg := strings.TrimSpace(string(respBody))
			if len(msg) > 200 {
				msg = msg[:200]
			}
			if msg == "" {
				msg = http.StatusText(resp.StatusCode)
			}
			statusErr := fmt.Errorf("bot api sendDocument failed (%d): %s", resp.StatusCode, msg)
			if resp.StatusCode == http.StatusTooManyRequests {
				return 0, &domain.RateLimitError{Err: statusErr, RetryAfter: botRetryAfter(resp, 0)}
			}
			return 0, statusErr
		}
		return 0, fmt.Errorf("bot api decode: %w", err)
	}
	if !result.OK {
		code := result.ErrorCode
		if code == 0 {
			code = resp.StatusCode
		}
		desc := strings.TrimSpace(result.Description)
		if desc == "" {
			desc = http.StatusText(resp.StatusCode)
		}
		statusErr := fmt.Errorf("bot api sendDocument failed (%d): %s", code, desc)
		if code == http.StatusTooManyRequests || resp.StatusCode == http.StatusTooManyRequests {
			return 0, &domain.RateLimitError{Err: statusErr, RetryAfter: botRetryAfter(resp, result.Parameters.RetryAfter)}
		}
		return 0, statusErr
	}

	var msg botMessage
	if err := json.Unmarshal(result.Result, &msg); err != nil {
		return 0, fmt.Errorf("bot api parse message: %w", err)
	}
	return msg.MessageID, nil
}

func botRetryAfter(resp *http.Response, bodySeconds int) time.Duration {
	delay := time.Duration(bodySeconds) * time.Second
	if delay <= 0 {
		if secs, err := strconv.Atoi(strings.TrimSpace(resp.Header.Get("Retry-After"))); err == nil && secs > 0 {
			delay = time.Duration(secs) * time.Second
		}
	}
	return delay
}

func (b *BotAPIClient) DownloadPart(ctx context.Context, channelID int64, messageID int, w io.Writer) error {
	body := fmt.Sprintf(`{"chat_id":%s,"message_id":%d}`, b.chatID, messageID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.botURL("getFile"), strings.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := b.http.Do(req)
	if err != nil {
		return fmt.Errorf("bot api getFile: %w", err)
	}
	defer resp.Body.Close()

	var result botResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return fmt.Errorf("bot api decode: %w", err)
	}
	if !result.OK {
		return fmt.Errorf("bot api getFile failed for message %d", messageID)
	}

	var file botFile
	if err := json.Unmarshal(result.Result, &file); err != nil {
		return fmt.Errorf("bot api parse file: %w", err)
	}

	dlReq, err := http.NewRequestWithContext(ctx, http.MethodGet, b.fileURL(file.FilePath), nil)
	if err != nil {
		return err
	}

	dlResp, err := b.http.Do(dlReq)
	if err != nil {
		return fmt.Errorf("bot api download: %w", err)
	}
	defer dlResp.Body.Close()

	if dlResp.StatusCode != http.StatusOK {
		return fmt.Errorf("bot api download status: %d", dlResp.StatusCode)
	}

	_, err = io.Copy(w, dlResp.Body)
	return err
}

func (b *BotAPIClient) DeleteMessages(ctx context.Context, channelID int64, messageIDs []int) error {
	for _, id := range messageIDs {
		body := fmt.Sprintf(`{"chat_id":%s,"message_id":%d}`, b.chatID, id)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.botURL("deleteMessage"), strings.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")

		resp, err := b.http.Do(req)
		if err != nil {
			return fmt.Errorf("bot api deleteMessage %d: %w", id, err)
		}
		resp.Body.Close()
	}
	return nil
}

var _ domain.BlobStore = (*BotAPIClient)(nil)
