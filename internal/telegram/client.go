package telegram

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/gotd/log/logslog"
	"github.com/gotd/td/session"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/telegram/downloader"
	"github.com/gotd/td/telegram/uploader"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	"github.com/vrc/nimbus/internal/domain"
	"github.com/vrc/nimbus/internal/secret"
	"github.com/vrc/nimbus/internal/telegram/sessionstore"
)

// sessionStorageAdapter maps sessionstore.ErrNotFound onto gotd's
// session.ErrNotFound sentinel, which tells the client to start a fresh login
// instead of failing on an unreadable/copied session file.
type sessionStorageAdapter struct {
	store *sessionstore.Store
}

func (a sessionStorageAdapter) LoadSession(ctx context.Context) ([]byte, error) {
	data, err := a.store.LoadSession(ctx)
	if errors.Is(err, sessionstore.ErrNotFound) {
		return nil, session.ErrNotFound
	}
	return data, err
}

func (a sessionStorageAdapter) StoreSession(ctx context.Context, data []byte) error {
	return a.store.StoreSession(ctx, data)
}

const storageChannelTitle = "Nimbus Storage"
const storageChannelAbout = "nimbus-cloud-storage"

const (
	// gotd's pooled uploader sends one 512 KiB part per connection. gotd's
	// measurements reached ~51 MiB/s with 8 media-only connections and
	// ~55 MiB/s with 16, and media servers close connections of an account
	// under load, so 16 is safer than the earlier 32 now that Premium isn't
	// capped at ~0.34 MiB/s. Simultaneous uploads share these connections.
	// Upload payloads are typically AES-GCM ciphertext, so MTProto gzip is
	// disabled too (see startLocked): it only wastes CPU on every part.
	uploadPoolSize = 16
	uploadThreads  = uploadPoolSize
)

// Client owns a single long-lived MTProto connection (Telegram-Drive runner pattern).
type Client struct {
	apiID      int
	apiHash    string
	dataDir    string
	sessionKey []byte

	credsOnce      sync.Once
	credsCipher    *secret.Cipher
	credsCipherErr error
	credsErr       error

	mu       sync.Mutex
	parent   context.Context
	client   *telegram.Client
	cancel   context.CancelFunc
	ready    chan struct{}
	runErr   error
	api      *tg.Client
	upload   *uploader.Uploader
	self     *tg.User
	channel  *tg.Channel
	channels map[int64]*tg.Channel
	authFlow pendingAuth

	contactsMu   sync.Mutex
	contactUsers []tg.UserClass
	contactByID  map[int64]*tg.User
}

type pendingAuth struct {
	phone         string
	phoneCodeHash string
}

func New(apiID int, apiHash, dataDir string, sessionKey ...[]byte) *Client {
	var key []byte
	if len(sessionKey) > 0 && len(sessionKey[0]) > 0 {
		key = append([]byte(nil), sessionKey[0]...)
	}
	c := &Client{
		apiID:      apiID,
		apiHash:    strings.TrimSpace(apiHash),
		dataDir:    dataDir,
		sessionKey: key,
		ready:      make(chan struct{}),
		channels:   make(map[int64]*tg.Channel),
	}
	// Prefer saved UI credentials over empty env.
	if id, hash, ok, err := c.loadStoredCreds(); err != nil {
		c.credsErr = err
	} else if ok {
		if c.apiID == 0 {
			c.apiID = id
		}
		if c.apiHash == "" {
			c.apiHash = hash
		}
	}
	return c
}

func (c *Client) sessionPath() string {
	return filepath.Join(c.dataDir, "telegram.session")
}

// Start boots the gotd client in the background and waits until the RPC layer is ready.
// No-op until api_id / api_hash are configured (via env or UI setup).
func (c *Client) Start(parent context.Context) error {
	c.mu.Lock()
	if c.credsErr != nil {
		err := c.credsErr
		c.mu.Unlock()
		return err
	}
	if c.apiID == 0 || c.apiHash == "" {
		c.mu.Unlock()
		return nil
	}
	if c.client != nil {
		c.mu.Unlock()
		return nil
	}
	c.parent = parent
	c.mu.Unlock()
	return c.startLocked(parent)
}

// Configure saves Telegram API credentials (like Telegram-Drive first-run) and starts the client.
func (c *Client) Configure(ctx context.Context, apiID int, apiHash string) error {
	apiHash = strings.TrimSpace(apiHash)
	if apiID <= 0 || apiHash == "" {
		return fmt.Errorf("%w: api_id and api_hash are required", domain.ErrValidation)
	}
	if err := c.saveCreds(apiID, apiHash); err != nil {
		return err
	}

	c.Stop()

	c.mu.Lock()
	c.apiID = apiID
	c.apiHash = apiHash
	c.client = nil
	c.api = nil
	c.upload = nil
	c.self = nil
	c.channel = nil
	c.channels = make(map[int64]*tg.Channel)
	c.credsErr = nil
	c.ready = make(chan struct{})
	parent := c.parent
	if parent == nil {
		parent = ctx
	}
	c.mu.Unlock()

	return c.startLocked(parent)
}

func (c *Client) startLocked(parent context.Context) error {
	c.mu.Lock()
	if c.credsErr != nil {
		err := c.credsErr
		c.mu.Unlock()
		return err
	}
	if c.apiID == 0 || c.apiHash == "" {
		c.mu.Unlock()
		return domain.ErrNotConfigured
	}
	if c.client != nil {
		c.mu.Unlock()
		return nil
	}

	store, err := sessionstore.New(c.sessionPath(), c.sessionKey)
	if err != nil {
		c.mu.Unlock()
		return err
	}

	ctx, cancel := context.WithCancel(parent)
	c.cancel = cancel
	c.ready = make(chan struct{})

	client := telegram.NewClient(c.apiID, c.apiHash, telegram.Options{
		SessionStorage: sessionStorageAdapter{store: store},
		UploadPoolSize: uploadPoolSize,
		// Upload payloads are typically already AES-GCM ciphertext; gzip
		// cannot shrink them and only burns CPU while adding framing to every
		// 512 KiB RPC.
		CompressThreshold: -1,
		// Surface gotd warnings (slow writes, pool/media-only dial fallback,
		// connection restarts) which are dropped by default (Nop logger).
		Logger: logslog.New(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))),
		Middlewares: []telegram.Middleware{
			telegram.MiddlewareFunc(uploadTelemetryMiddleware),
			telegram.MiddlewareFunc(uploadPartRetryMiddleware),
		},
	})
	c.client = client
	c.upload = nil
	c.mu.Unlock()

	errCh := make(chan error, 1)
	go func() {
		err := client.Run(ctx, func(ctx context.Context) error {
			api := client.API()
			c.mu.Lock()
			c.api = api
			c.mu.Unlock()
			close(c.ready)

			status, err := client.Auth().Status(ctx)
			if err == nil && status.Authorized {
				if err := c.cacheSelf(ctx); err != nil {
					return err
				}
			}
			<-ctx.Done()
			return ctx.Err()
		})
		c.mu.Lock()
		c.runErr = err
		c.mu.Unlock()
		errCh <- err
	}()

	select {
	case <-c.ready:
		return nil
	case err := <-errCh:
		return err
	case <-parent.Done():
		return parent.Err()
	}
}

func (c *Client) requireStarted(ctx context.Context) error {
	if !c.IsConfigured() {
		return domain.ErrNotConfigured
	}
	c.mu.Lock()
	started := c.client != nil
	parent := c.parent
	c.mu.Unlock()
	if started {
		return nil
	}
	if parent == nil {
		parent = ctx
	}
	return c.startLocked(parent)
}

func (c *Client) Stop() {
	c.mu.Lock()
	cancel := c.cancel
	c.cancel = nil
	c.client = nil
	c.api = nil
	c.upload = nil
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (c *Client) waitAPI(ctx context.Context) (*tg.Client, error) {
	select {
	case <-c.ready:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.api == nil {
		if c.runErr != nil {
			return nil, c.runErr
		}
		return nil, fmt.Errorf("telegram api not ready")
	}
	return c.api, nil
}

// uploader returns gotd's pooled uploader, which sends file parts over
// separate connections to the upload DC instead of the single primary
// connection. This allows many parts in flight without triggering Telegram's
// transport flood limit on the primary session.
func (c *Client) uploader() (*uploader.Uploader, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.client == nil {
		return nil, fmt.Errorf("telegram api not ready")
	}
	if c.upload == nil {
		c.upload = c.client.Uploader().
			WithPartSize(uploader.MaximumPartSize).
			WithThreads(uploadThreads)
	}
	return c.upload, nil
}

func (c *Client) cacheSelf(ctx context.Context) error {
	api, err := c.waitAPI(ctx)
	if err != nil {
		return err
	}
	users, err := api.UsersGetUsers(ctx, []tg.InputUserClass{&tg.InputUserSelf{}})
	if err != nil {
		return err
	}
	if len(users) == 0 {
		return domain.ErrNotAuthenticated
	}
	u, ok := users[0].(*tg.User)
	if !ok {
		return fmt.Errorf("unexpected self type")
	}
	c.mu.Lock()
	c.self = u
	c.mu.Unlock()
	return nil
}

func (c *Client) IsAuthorized(ctx context.Context) (bool, error) {
	if !c.IsConfigured() {
		return false, nil
	}
	if err := c.requireStarted(ctx); err != nil {
		return false, err
	}
	c.mu.Lock()
	client := c.client
	c.mu.Unlock()
	if client == nil {
		return false, nil
	}
	status, err := client.Auth().Status(ctx)
	if err != nil {
		return false, err
	}
	if !status.Authorized || status.User == nil {
		return false, nil
	}
	// Reuse the fresh profile from the session check so plan changes don't
	// require a restart. Never switch accounts under an existing session.
	c.mu.Lock()
	defer c.mu.Unlock()
	if client != c.client || (c.self != nil && c.self.ID != status.User.ID) {
		return false, nil
	}
	c.self = status.User
	return true, nil
}

func (c *Client) SendCode(ctx context.Context, phone string) (string, error) {
	if err := c.requireStarted(ctx); err != nil {
		return "", err
	}
	c.mu.Lock()
	client := c.client
	c.mu.Unlock()
	if client == nil {
		return "", domain.ErrNotConfigured
	}
	sent, err := client.Auth().SendCode(ctx, phone, auth.SendCodeOptions{})
	if err != nil {
		return "", err
	}
	sc, ok := sent.(*tg.AuthSentCode)
	if !ok {
		return "", fmt.Errorf("unexpected sent code type %T", sent)
	}
	hash := sc.PhoneCodeHash
	c.mu.Lock()
	c.authFlow = pendingAuth{phone: phone, phoneCodeHash: hash}
	c.mu.Unlock()
	return hash, nil
}

func (c *Client) SignIn(ctx context.Context, phone, code, phoneCodeHash, password string) (domain.UserProfile, error) {
	if err := c.requireStarted(ctx); err != nil {
		return domain.UserProfile{}, err
	}
	c.mu.Lock()
	client := c.client
	if phone == "" {
		phone = c.authFlow.phone
	}
	if phoneCodeHash == "" {
		phoneCodeHash = c.authFlow.phoneCodeHash
	}
	c.mu.Unlock()
	if client == nil {
		return domain.UserProfile{}, domain.ErrNotConfigured
	}

	_, err := client.Auth().SignIn(ctx, phone, code, phoneCodeHash)
	if err != nil {
		if errors.Is(err, auth.ErrPasswordAuthNeeded) {
			if password == "" {
				return domain.UserProfile{}, domain.ErrTwoFARequired
			}
			if _, err := client.Auth().Password(ctx, password); err != nil {
				return domain.UserProfile{}, err
			}
		} else {
			return domain.UserProfile{}, err
		}
	}
	if err := c.cacheSelf(ctx); err != nil {
		return domain.UserProfile{}, err
	}
	return c.CurrentUser(ctx)
}

func (c *Client) CurrentUser(ctx context.Context) (domain.UserProfile, error) {
	c.mu.Lock()
	self := c.self
	c.mu.Unlock()
	if self == nil {
		if err := c.cacheSelf(ctx); err != nil {
			return domain.UserProfile{}, err
		}
		c.mu.Lock()
		self = c.self
		c.mu.Unlock()
	}
	if self == nil {
		return domain.UserProfile{}, domain.ErrNotAuthenticated
	}
	_, hasPhoto := self.GetPhoto()
	if hasPhoto {
		if _, ok := self.Photo.(*tg.UserProfilePhoto); !ok {
			hasPhoto = false
		}
	}
	return domain.UserProfile{
		TelegramID: self.ID,
		Username:   self.Username,
		FirstName:  self.FirstName,
		Phone:      self.Phone,
		HasAvatar:  hasPhoto,
		IsPremium:  self.Premium,
	}, nil
}

func (c *Client) DownloadAvatar(ctx context.Context, w io.Writer) error {
	if err := c.cacheSelf(ctx); err != nil {
		return err
	}
	c.mu.Lock()
	self := c.self
	c.mu.Unlock()
	if self == nil {
		return domain.ErrNotAuthenticated
	}
	photoClass, ok := self.GetPhoto()
	if !ok {
		return domain.ErrNotFound
	}
	up, ok := photoClass.(*tg.UserProfilePhoto)
	if !ok {
		return domain.ErrNotFound
	}
	api, err := c.waitAPI(ctx)
	if err != nil {
		return err
	}
	loc := &tg.InputPeerPhotoFileLocation{
		Peer:    &tg.InputPeerSelf{},
		PhotoID: up.PhotoID,
	}
	_, err = downloader.NewDownloader().Download(api, loc).Stream(ctx, w)
	return err
}

func (c *Client) Logout(ctx context.Context) error {
	// Soft logout: keep telegram.session so restart / next visit does not need a new OTP.
	// Full Telegram disconnect is AuthDisconnect.
	c.mu.Lock()
	c.self = nil
	c.channel = nil
	c.mu.Unlock()
	return nil
}

// AuthDisconnect signs out of Telegram and deletes the saved session (requires OTP next time).
func (c *Client) AuthDisconnect(ctx context.Context) error {
	api, err := c.waitAPI(ctx)
	if err != nil {
		return err
	}
	_, err = api.AuthLogOut(ctx)
	c.mu.Lock()
	c.self = nil
	c.channel = nil
	c.channels = make(map[int64]*tg.Channel)
	c.mu.Unlock()
	_ = os.Remove(c.sessionPath())
	return err
}

func (c *Client) EnsureStorageChannel(ctx context.Context) (int64, error) {
	if ok, err := c.IsAuthorized(ctx); err != nil {
		return 0, err
	} else if !ok {
		return 0, domain.ErrNotAuthenticated
	}
	api, err := c.waitAPI(ctx)
	if err != nil {
		return 0, err
	}

	c.mu.Lock()
	if c.channel != nil {
		id := c.channel.ID
		c.mu.Unlock()
		return id, nil
	}
	c.mu.Unlock()

	dialogs, err := api.MessagesGetDialogs(ctx, &tg.MessagesGetDialogsRequest{
		OffsetPeer: &tg.InputPeerEmpty{},
		Limit:      100,
	})
	if err != nil {
		return 0, err
	}
	if ch := findNimbusChannel(dialogs); ch != nil {
		c.mu.Lock()
		c.channel = ch
		if c.channels == nil {
			c.channels = make(map[int64]*tg.Channel)
		}
		c.channels[ch.ID] = ch
		c.mu.Unlock()
		return ch.ID, nil
	}

	u, err := api.ChannelsCreateChannel(ctx, &tg.ChannelsCreateChannelRequest{
		Title:     storageChannelTitle,
		About:     storageChannelAbout,
		Broadcast: true,
	})
	if err != nil {
		return 0, err
	}
	ch, err := channelFromUpdates(u)
	if err != nil {
		return 0, err
	}
	c.mu.Lock()
	c.channel = ch
	c.channels[ch.ID] = ch
	c.mu.Unlock()
	return ch.ID, nil
}

func (c *Client) UploadPart(ctx context.Context, channelID int64, partNo int, name string, r io.Reader, size int64) (int, error) {
	api, err := c.waitAPI(ctx)
	if err != nil {
		return 0, err
	}
	ch, err := c.inputChannel(ctx, channelID)
	if err != nil {
		return 0, err
	}
	up, err := c.uploader()
	if err != nil {
		return 0, err
	}
	filename := fmt.Sprintf("%s.part%04d", name, partNo)
	started := time.Now()
	file, err := up.Upload(ctx, uploader.NewUpload(filename, r, size))
	logUpload(filename, size, started, err)
	if err != nil {
		return 0, uploadRateLimit(err)
	}
	updates, err := sendMediaWithRetry(ctx, api, &tg.MessagesSendMediaRequest{
		Peer: &tg.InputPeerChannel{ChannelID: ch.ChannelID, AccessHash: ch.AccessHash},
		Media: &tg.InputMediaUploadedDocument{
			ForceFile: true,
			File:      file,
			MimeType:  "application/octet-stream",
			Attributes: []tg.DocumentAttributeClass{
				&tg.DocumentAttributeFilename{FileName: filename},
			},
		},
		Message:  fmt.Sprintf("nimbus-part:%d", partNo),
		RandomID: newRandomID(),
	}, filename)
	if err != nil {
		return 0, err
	}
	return messageIDFromUpdates(updates)
}

func (c *Client) UploadDocument(ctx context.Context, channelID int64, name, caption string, r io.Reader, size int64) (int, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return 0, fmt.Errorf("%w: document name is required", domain.ErrValidation)
	}
	api, err := c.waitAPI(ctx)
	if err != nil {
		return 0, err
	}
	ch, err := c.inputChannel(ctx, channelID)
	if err != nil {
		return 0, err
	}
	up, err := c.uploader()
	if err != nil {
		return 0, err
	}
	started := time.Now()
	file, err := up.Upload(ctx, uploader.NewUpload(name, r, size))
	logUpload(name, size, started, err)
	if err != nil {
		return 0, uploadRateLimit(err)
	}
	req := &tg.MessagesSendMediaRequest{
		Peer: &tg.InputPeerChannel{ChannelID: ch.ChannelID, AccessHash: ch.AccessHash},
		Media: &tg.InputMediaUploadedDocument{
			ForceFile: true,
			File:      file,
			MimeType:  "application/octet-stream",
			Attributes: []tg.DocumentAttributeClass{
				&tg.DocumentAttributeFilename{FileName: name},
			},
		},
		RandomID: newRandomID(),
	}
	if caption != "" {
		req.Message = caption
	}
	updates, err := sendMediaWithRetry(ctx, api, req, name)
	if err != nil {
		return 0, err
	}
	return messageIDFromUpdates(updates)
}

const maxSendMediaAttempts = 5

// sendMediaWithRetry retries messages.sendMedia on FLOOD_WAIT or transient
// transport failures using the already-uploaded file reference and the same
// random ID. Re-uploading the whole chunk after a send-media flood wait or
// dropped connection wastes the entire upload; keeping the same random ID
// makes the retry safe against duplicates.
func sendMediaWithRetry(ctx context.Context, api *tg.Client, req *tg.MessagesSendMediaRequest, name string) (tg.UpdatesClass, error) {
	for attempt := 1; ; attempt++ {
		sendStarted := time.Now()
		updates, err := api.MessagesSendMedia(ctx, req)
		logSendMedia(name, sendStarted, err)
		if err == nil {
			return updates, nil
		}
		delay, isFlood := tgerr.AsFloodWait(err)
		isTransport := !isFlood && retryableUploadTransportError(err)
		if !isFlood && !isTransport {
			return nil, err
		}
		if attempt >= maxSendMediaAttempts {
			// Do not wrap the flood-wait error: callers treat a rate-limit
			// result as permission to re-upload from byte zero, which would
			// discard the parts already saved on Telegram.
			if isFlood {
				return nil, fmt.Errorf("send media %s: flood wait after %d attempts: %v", name, attempt, err)
			}
			return nil, fmt.Errorf("send media %s: transport error after %d attempts: %v", name, attempt, err)
		}
		wait := delay + time.Second
		if isTransport {
			wait = uploadPartRetryBaseDelay * time.Duration(1<<(attempt-1))
			log.Printf("telegram sendMedia %s: transient transport error, retrying uploaded file in %s (attempt %d/%d): %v", name, wait, attempt+1, maxSendMediaAttempts, err)
		} else {
			log.Printf("telegram sendMedia %s: FLOOD_WAIT %s, retrying uploaded file in %s (attempt %d/%d)", name, delay, wait, attempt+1, maxSendMediaAttempts)
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

func logSendMedia(name string, started time.Time, err error) {
	elapsed := time.Since(started).Round(time.Millisecond)
	if err != nil {
		log.Printf("telegram sendMedia %s: failed after %s: %v", name, elapsed, err)
		return
	}
	log.Printf("telegram sendMedia %s: %s", name, elapsed)
}

func logUpload(name string, size int64, started time.Time, err error) {
	elapsed := time.Since(started)
	if err != nil {
		log.Printf("telegram upload %s: failed after %s: %v", name, elapsed.Round(time.Millisecond), err)
		return
	}
	rate := 0.0
	if elapsed > 0 {
		rate = float64(size) / elapsed.Seconds() / (1 << 20)
	}
	log.Printf("telegram upload %s: %.1f MiB in %s (%.2f MiB/s)", name, float64(size)/(1<<20), elapsed.Round(time.Millisecond), rate)
}

func newRandomID() int64 {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return int64(binary.LittleEndian.Uint64(b[:]) & 0x7fffffffffffffff)
}

func (c *Client) DownloadPart(ctx context.Context, channelID int64, messageID int, w io.Writer) error {
	api, err := c.waitAPI(ctx)
	if err != nil {
		return err
	}
	ch, err := c.inputChannel(ctx, channelID)
	if err != nil {
		return err
	}
	loc, err := channelDocumentLocation(ctx, api, ch, messageID)
	if err != nil {
		return err
	}
	c.mu.Lock()
	client := c.client
	c.mu.Unlock()
	if client == nil {
		return fmt.Errorf("telegram api not ready")
	}
	// Client.Download uses the file DC pools (media-only addresses where
	// available) and follows FILE_MIGRATE. Refresh the document location by
	// refetching the channel message if its file_reference expires.
	_, err = client.Download(loc).WithRefresh(func(ctx context.Context) (tg.InputFileLocationClass, error) {
		return channelDocumentLocation(ctx, api, ch, messageID)
	}).Stream(ctx, w)
	return err
}

func channelDocumentLocation(ctx context.Context, api *tg.Client, ch *tg.InputChannel, messageID int) (tg.InputFileLocationClass, error) {
	msgs, err := api.ChannelsGetMessages(ctx, &tg.ChannelsGetMessagesRequest{
		Channel: ch,
		ID:      []tg.InputMessageClass{&tg.InputMessageID{ID: messageID}},
	})
	if err != nil {
		return nil, err
	}
	doc, err := documentFromMessages(msgs)
	if err != nil {
		return nil, err
	}
	return doc.AsInputDocumentFileLocation(""), nil
}

func (c *Client) DeleteMessages(ctx context.Context, channelID int64, messageIDs []int) error {
	if len(messageIDs) == 0 {
		return nil
	}
	api, err := c.waitAPI(ctx)
	if err != nil {
		return err
	}
	ch, err := c.inputChannel(ctx, channelID)
	if err != nil {
		return err
	}
	ids := make([]int, len(messageIDs))
	copy(ids, messageIDs)
	_, err = api.ChannelsDeleteMessages(ctx, &tg.ChannelsDeleteMessagesRequest{
		Channel: ch,
		ID:      ids,
	})
	return err
}

func (c *Client) inputChannel(ctx context.Context, channelID int64) (*tg.InputChannel, error) {
	c.mu.Lock()
	if c.channel != nil && c.channel.ID == channelID {
		ch := c.channel
		c.mu.Unlock()
		return &tg.InputChannel{ChannelID: ch.ID, AccessHash: ch.AccessHash}, nil
	}
	if ch := c.channels[channelID]; ch != nil {
		c.mu.Unlock()
		return &tg.InputChannel{ChannelID: ch.ID, AccessHash: ch.AccessHash}, nil
	}
	c.mu.Unlock()

	api, err := c.waitAPI(ctx)
	if err != nil {
		return nil, err
	}
	dialogs, err := api.MessagesGetDialogs(ctx, &tg.MessagesGetDialogsRequest{
		OffsetPeer: &tg.InputPeerEmpty{},
		Limit:      100,
	})
	if err != nil {
		return nil, err
	}
	if ch := findChannelByID(dialogs, channelID); ch != nil {
		c.mu.Lock()
		if c.channels == nil {
			c.channels = make(map[int64]*tg.Channel)
		}
		c.channels[ch.ID] = ch
		c.mu.Unlock()
		return &tg.InputChannel{ChannelID: ch.ID, AccessHash: ch.AccessHash}, nil
	}
	return nil, fmt.Errorf("unknown channel %d", channelID)
}

func findNimbusChannel(dialogs tg.MessagesDialogsClass) *tg.Channel {
	for _, ch := range dialogChannels(dialogs) {
		if ch.Title == storageChannelTitle {
			return ch
		}
	}
	return nil
}

func findChannelByID(dialogs tg.MessagesDialogsClass, id int64) *tg.Channel {
	for _, ch := range dialogChannels(dialogs) {
		if ch.ID == id {
			return ch
		}
	}
	return nil
}

func dialogChannels(dialogs tg.MessagesDialogsClass) []*tg.Channel {
	var chats []tg.ChatClass
	switch d := dialogs.(type) {
	case *tg.MessagesDialogs:
		chats = d.Chats
	case *tg.MessagesDialogsSlice:
		chats = d.Chats
	default:
		return nil
	}
	out := make([]*tg.Channel, 0, len(chats))
	for _, chat := range chats {
		if ch, ok := chat.(*tg.Channel); ok {
			out = append(out, ch)
		}
	}
	return out
}

func channelFromUpdates(u tg.UpdatesClass) (*tg.Channel, error) {
	var chats []tg.ChatClass
	switch v := u.(type) {
	case *tg.Updates:
		chats = v.Chats
	case *tg.UpdatesCombined:
		chats = v.Chats
	default:
		return nil, fmt.Errorf("unexpected updates type %T", u)
	}
	for _, chat := range chats {
		if ch, ok := chat.(*tg.Channel); ok {
			return ch, nil
		}
	}
	return nil, fmt.Errorf("channel missing from create response")
}

func messageIDFromUpdates(u tg.UpdatesClass) (int, error) {
	var updates []tg.UpdateClass
	switch v := u.(type) {
	case *tg.Updates:
		updates = v.Updates
	case *tg.UpdatesCombined:
		updates = v.Updates
	case *tg.UpdateShortSentMessage:
		return v.ID, nil
	default:
		return 0, fmt.Errorf("message id not found in send response (%T)", u)
	}
	for _, up := range updates {
		switch m := up.(type) {
		case *tg.UpdateNewChannelMessage:
			if msg, ok := m.Message.(*tg.Message); ok {
				return msg.ID, nil
			}
		case *tg.UpdateNewMessage:
			if msg, ok := m.Message.(*tg.Message); ok {
				return msg.ID, nil
			}
		}
	}
	return 0, fmt.Errorf("message id not found in send response")
}

func documentFromMessages(msgs tg.MessagesMessagesClass) (*tg.Document, error) {
	var list []tg.MessageClass
	switch m := msgs.(type) {
	case *tg.MessagesChannelMessages:
		list = m.Messages
	case *tg.MessagesMessages:
		list = m.Messages
	case *tg.MessagesMessagesSlice:
		list = m.Messages
	default:
		return nil, fmt.Errorf("unexpected messages type %T", msgs)
	}
	if len(list) == 0 {
		return nil, domain.ErrNotFound
	}
	msg, ok := list[0].(*tg.Message)
	if !ok {
		return nil, domain.ErrNotFound
	}
	media, ok := msg.Media.(*tg.MessageMediaDocument)
	if !ok {
		return nil, fmt.Errorf("message has no document")
	}
	doc, ok := media.Document.(*tg.Document)
	if !ok {
		return nil, fmt.Errorf("empty document")
	}
	return doc, nil
}

var (
	_ domain.BlobStore         = (*Client)(nil)
	_ domain.TelegramAuth      = (*Client)(nil)
	_ domain.TelegramMessenger = (*Client)(nil)
)
