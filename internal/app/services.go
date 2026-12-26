package app

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/vrc/nimbus/internal/backup"
	"github.com/vrc/nimbus/internal/dbbackup"
	"github.com/vrc/nimbus/internal/domain"
	"golang.org/x/sync/errgroup"
)

type Services struct {
	Nodes     domain.NodeRepository
	Parts     domain.PartRepository
	Shares    domain.ShareRepository
	Data      domain.DataRepository
	Edits     domain.EditProjectRepository
	BotGrants domain.BotGrantRepository
	Passkeys  domain.PasskeyRepository
	TOTP      domain.TOTPRepository
	Social    domain.SocialConnectionRepository
	SocialApp domain.SocialOAuthConfigRepository
	Blobs     domain.BlobStore
	TG        domain.TelegramAuth
	Messenger domain.TelegramMessenger
	Setup     domain.TelegramSetup
	JWTSecret []byte
	JWTTTL    time.Duration
	ChunkSize int
	DataDir   string
	// Encryption wraps new file parts in AES-256-GCM before upload. Nil keeps
	// the legacy plaintext behavior (tests, or an explicitly disabled key).
	Encryption *PartEncryptor
	// UploadWorkers caps parallel chunks per web upload.
	UploadWorkers int
	Backup        *backup.Service
	DBBackup      *dbbackup.Service
	DBImport      domain.DatabaseImporter
	Maintenance   domain.MaintenanceRepository
	BackupSecret  string
	// TrashRetentionDays is the configured retention window for manual runs.
	TrashRetentionDays int
	// IPGuard tracks client IPs, alerts the owner over Telegram about new
	// IPs, and applies whitelist/blacklist decisions. Nil disables it.
	IPGuard *IPGuard

	retentionMu sync.Mutex
	s3Uploads   s3UploadLimiter

	fetchOnce sync.Once
	fetchJobs *fetchHub

	socialMu      sync.Mutex
	socialStates  map[string]socialOAuthState
	socialBaseURL string

	mediaOnce sync.Once
	mediaJobs *mediaHub

	editExportOnce sync.Once
	editExportJobs *editExportHub

	proxyOnce sync.Once
	proxyJobs *proxyHub

	passkeyMu      sync.Mutex
	passkeyPending map[string]pendingWebAuthn
	totpPending    map[string]pendingTOTPEnroll
	totpAttempts   map[string]*totpAttemptState
	// totpGlobalAttempts caps failures across all client IPs so a distributed
	// attacker rotating source addresses cannot brute-force the 6-digit code.
	totpGlobalAttempts *totpAttemptState

	// tokenMu guards revokedTokens: jti → expiry of revoked session tokens
	// (logout / rotation). In-memory by design — a server restart drops the
	// list, and tokens then live out their TTL again (bounded by the
	// session TTL and the Telegram-session check on every request).
	tokenMu       sync.Mutex
	revokedTokens map[string]time.Time
}

type tokenClaims struct {
	TelegramID int64  `json:"tid"`
	Username   string `json:"usr"`
	// Purpose distinguishes session tokens (empty) from access-gate unlock
	// tokens minted by the access key, passkey, or TOTP login ("unlock").
	// Unlock tokens satisfy only the X-Nimbus-Access gate; they are not API
	// sessions.
	Purpose string `json:"pur,omitempty"`
	// Factor binds an unlock token to the specific access key/passkey/TOTP
	// factor that minted it, so disabling/deleting/replacing that factor
	// invalidates it.
	Factor string `json:"fac,omitempty"`
	jwt.RegisteredClaims
}

const tokenPurposeUnlock = "unlock"

func (s *Services) SetupStatus(ctx context.Context) (configured bool, authorized bool, err error) {
	configured = s.Setup != nil && s.Setup.IsConfigured()
	if !configured {
		return false, false, nil
	}
	authorized, err = s.TG.IsAuthorized(ctx)
	return configured, authorized, err
}

func (s *Services) ConfigureTelegram(ctx context.Context, apiID int, apiHash string) error {
	if s.Setup == nil {
		return domain.ErrNotConfigured
	}
	return s.Setup.Configure(ctx, apiID, apiHash)
}

func (s *Services) SignIn(ctx context.Context, phone, code, phoneCodeHash, password string) (domain.UserProfile, string, error) {
	if code == "" {
		return domain.UserProfile{}, "", fmt.Errorf("%w: code required", domain.ErrValidation)
	}
	profile, err := s.TG.SignIn(ctx, phone, code, phoneCodeHash, password)
	if err != nil {
		return domain.UserProfile{}, "", err
	}
	token, err := s.issueToken(profile)
	if err != nil {
		return domain.UserProfile{}, "", err
	}
	if _, err := s.Nodes.EnsureRoot(ctx); err != nil {
		return domain.UserProfile{}, "", err
	}
	return profile, token, nil
}

// ResumeSession issues a JWT from an existing Telegram session — no OTP.
func (s *Services) ResumeSession(ctx context.Context) (domain.UserProfile, string, error) {
	ok, err := s.TG.IsAuthorized(ctx)
	if err != nil {
		return domain.UserProfile{}, "", err
	}
	if !ok {
		return domain.UserProfile{}, "", domain.ErrNotAuthenticated
	}
	profile, err := s.TG.CurrentUser(ctx)
	if err != nil {
		return domain.UserProfile{}, "", err
	}
	token, err := s.issueToken(profile)
	if err != nil {
		return domain.UserProfile{}, "", err
	}
	if _, err := s.Nodes.EnsureRoot(ctx); err != nil {
		return domain.UserProfile{}, "", err
	}
	return profile, token, nil
}

func (s *Services) SendCode(ctx context.Context, phone string) (string, error) {
	if phone == "" {
		return "", fmt.Errorf("%w: phone required", domain.ErrValidation)
	}
	// Never request another OTP if already logged into Telegram.
	if ok, err := s.TG.IsAuthorized(ctx); err == nil && ok {
		return "", fmt.Errorf("%w: already signed in — use resume instead of requesting a new code", domain.ErrConflict)
	}
	return s.TG.SendCode(ctx, phone)
}

func (s *Services) Me(ctx context.Context) (domain.UserProfile, error) {
	return s.TG.CurrentUser(ctx)
}

func (s *Services) Avatar(ctx context.Context, w io.Writer) error {
	return s.TG.DownloadAvatar(ctx, w)
}

func (s *Services) Logout(ctx context.Context) error {
	return s.TG.Logout(ctx)
}

func (s *Services) Authorized(ctx context.Context) (bool, error) {
	return s.TG.IsAuthorized(ctx)
}

func (s *Services) issueToken(p domain.UserProfile) (string, error) {
	claims := tokenClaims{
		TelegramID: p.TelegramID,
		Username:   p.Username,
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        uuid.NewString(),
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(s.JWTTTL)),
			IssuedAt:  jwt.NewNumericDate(time.Now()),
			Subject:   fmt.Sprintf("%d", p.TelegramID),
		},
	}
	t := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return t.SignedString(s.JWTSecret)
}

// IssueSessionToken mints a fresh session JWT for rotation after a
// security-sensitive change (passkey/TOTP enrollment). Pair with
// RevokeToken(old) so a pre-change cookie/token stops working at once.
func (s *Services) IssueSessionToken(p domain.UserProfile) (string, error) {
	return s.issueToken(p)
}

func (s *Services) ParseToken(token string) (tokenClaims, error) {
	parsed, err := jwt.ParseWithClaims(token, &tokenClaims{}, func(t *jwt.Token) (any, error) {
		if t.Method != jwt.SigningMethodHS256 {
			return nil, domain.ErrUnauthorized
		}
		if claims, ok := t.Claims.(*tokenClaims); ok && s.isRevoked(claims.ID) {
			return nil, domain.ErrUnauthorized
		}
		return s.JWTSecret, nil
	})
	if err != nil {
		return tokenClaims{}, domain.ErrUnauthorized
	}
	claims, ok := parsed.Claims.(*tokenClaims)
	if !ok || !parsed.Valid {
		return tokenClaims{}, domain.ErrUnauthorized
	}
	// Session endpoints only accept session tokens, never unlock tokens.
	if claims.Purpose != "" {
		return tokenClaims{}, domain.ErrUnauthorized
	}
	return *claims, nil
}

// RevokeToken invalidates a session token immediately (logout / rotation)
// by recording its jti until the token would have expired anyway. It is a
// no-op for unparsable, purpose-tagged (unlock), or already-expired tokens.
// The signature is verified first so nobody can revoke arbitrary jtis.
func (s *Services) RevokeToken(token string) {
	s.revokeToken(token, false)
}

// RevokeGateToken also revokes purpose-tagged unlock tokens, for logout of
// the gate cookie.
func (s *Services) RevokeGateToken(token string) {
	s.revokeToken(token, true)
}

func (s *Services) revokeToken(token string, allowUnlock bool) {
	if token == "" || len(s.JWTSecret) == 0 {
		return
	}
	parsed, err := jwt.ParseWithClaims(token, &tokenClaims{}, func(t *jwt.Token) (any, error) {
		if t.Method != jwt.SigningMethodHS256 {
			return nil, domain.ErrUnauthorized
		}
		return s.JWTSecret, nil
	})
	if err != nil || !parsed.Valid {
		return
	}
	claims, ok := parsed.Claims.(*tokenClaims)
	if !ok || claims.ID == "" || claims.ExpiresAt == nil {
		return
	}
	if claims.Purpose != "" && !allowUnlock {
		return
	}
	s.tokenMu.Lock()
	defer s.tokenMu.Unlock()
	if s.revokedTokens == nil {
		s.revokedTokens = map[string]time.Time{}
	}
	s.pruneRevokedLocked(time.Now())
	if claims.ExpiresAt.Time.After(time.Now()) {
		s.revokedTokens[claims.ID] = claims.ExpiresAt.Time
	}
}

func (s *Services) isRevoked(jti string) bool {
	if jti == "" {
		return false
	}
	s.tokenMu.Lock()
	defer s.tokenMu.Unlock()
	exp, ok := s.revokedTokens[jti]
	return ok && time.Now().Before(exp)
}

func (s *Services) pruneRevokedLocked(now time.Time) {
	for jti, exp := range s.revokedTokens {
		if !now.Before(exp) {
			delete(s.revokedTokens, jti)
		}
	}
}

// SessionTTL is the effective session-token lifetime: the configured
// JWTTTL, or the 1-week default when unset (config supplies 168h via
// JWT_TTL_HOURS; the fallback covers services built without config).
func (s *Services) SessionTTL() time.Duration {
	if s.JWTTTL > 0 {
		return s.JWTTTL
	}
	return 7 * 24 * time.Hour
}

// UnlockTTL is the access-gate unlock-token lifetime: the session TTL
// capped at 24h. Unlock tokens bypass the deployment gate (and can resume
// a session), so they stay short-lived even though sessions last a week;
// re-unlocking with passkey/TOTP is cheap.
func (s *Services) UnlockTTL() time.Duration {
	if ttl := s.SessionTTL(); ttl < 24*time.Hour {
		return ttl
	}
	return 24 * time.Hour
}

// MintUnlockToken issues a short-lived token that satisfies only the
// X-Nimbus-Access gate (delivered to the browser as an HttpOnly gate
// cookie after access-key, passkey, or TOTP verification). It is not an
// API session.
func (s *Services) MintUnlockToken(telegramID int64, factor ...string) (string, error) {
	ttl := s.UnlockTTL()
	factorID := ""
	if len(factor) > 0 {
		factorID = factor[0]
	}
	claims := tokenClaims{
		TelegramID: telegramID,
		Purpose:    tokenPurposeUnlock,
		Factor:     factorID,
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        uuid.NewString(),
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(ttl)),
			IssuedAt:  jwt.NewNumericDate(time.Now()),
			Subject:   fmt.Sprintf("%d", telegramID),
		},
	}
	t := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return t.SignedString(s.JWTSecret)
}

// accessGateFactor binds a gate-unlock token to the current access secret
// without embedding the secret itself. Rotating the access secret therefore
// invalidates previously issued access-key gate cookies.
func accessGateFactor(accessSecret string) string {
	sum := sha256.Sum256([]byte(accessSecret))
	return "access:" + hex.EncodeToString(sum[:])
}

// MintAccessUnlockToken mints a signed, revocable, short-lived gate token
// after the access key was verified. The browser gate cookie carries this
// token instead of the raw long-lived access secret.
func (s *Services) MintAccessUnlockToken(accessSecret string) (string, error) {
	if accessSecret == "" {
		return "", domain.ErrNotConfigured
	}
	return s.MintUnlockToken(0, accessGateFactor(accessSecret))
}

// parseUnlockClaims verifies an unlock token's signature, expiry, revocation
// state, and purpose. Factor validation is left to the caller.
func (s *Services) parseUnlockClaims(token string) (tokenClaims, bool) {
	if token == "" || len(s.JWTSecret) == 0 {
		return tokenClaims{}, false
	}
	parsed, err := jwt.ParseWithClaims(token, &tokenClaims{}, func(t *jwt.Token) (any, error) {
		if t.Method != jwt.SigningMethodHS256 {
			return nil, domain.ErrUnauthorized
		}
		if claims, ok := t.Claims.(*tokenClaims); ok && s.isRevoked(claims.ID) {
			return nil, domain.ErrUnauthorized
		}
		return s.JWTSecret, nil
	})
	if err != nil || !parsed.Valid {
		return tokenClaims{}, false
	}
	claims, ok := parsed.Claims.(*tokenClaims)
	if !ok || claims.Purpose != tokenPurposeUnlock {
		return tokenClaims{}, false
	}
	return *claims, true
}

// IsAccessUnlockToken reports whether token is a valid gate unlock token
// minted for accessSecret.
func (s *Services) IsAccessUnlockToken(token, accessSecret string) bool {
	if accessSecret == "" {
		return false
	}
	claims, ok := s.parseUnlockClaims(token)
	if !ok || !strings.HasPrefix(claims.Factor, "access:") {
		return false
	}
	want := accessGateFactor(accessSecret)
	return subtle.ConstantTimeCompare([]byte(claims.Factor), []byte(want)) == 1
}

// IsUnlockToken reports whether token is a valid unlock (gate-bypass) token
// backed by a passkey/TOTP factor that still exists unchanged.
func (s *Services) IsUnlockToken(token string, ctxOpt ...context.Context) bool {
	claims, ok := s.parseUnlockClaims(token)
	if !ok {
		return false
	}
	var ctx context.Context
	if len(ctxOpt) > 0 {
		ctx = ctxOpt[0]
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if claims.Factor == "" {
		// Backward-compatible no-factor token: only accepted when this
		// service has no factor repositories at all (unit-test setups).
		return s.TOTP == nil && s.Passkeys == nil
	}
	switch {
	case strings.HasPrefix(claims.Factor, "totp:"):
		if s.TOTP == nil {
			return false
		}
		cfg, err := s.TOTP.GetTOTP(ctx, claims.TelegramID)
		if err != nil {
			return false
		}
		return "totp:"+cfg.CreatedAt.UTC().Format(time.RFC3339Nano) == claims.Factor
	case strings.HasPrefix(claims.Factor, "pk:"):
		if s.Passkeys == nil {
			return false
		}
		credID := strings.TrimPrefix(claims.Factor, "pk:")
		if credID == "" {
			return false
		}
		rec, err := s.Passkeys.GetPasskey(ctx, credID)
		return err == nil && rec.TelegramID == claims.TelegramID
	default:
		return false
	}
}

func (s *Services) List(ctx context.Context, parentID string) ([]domain.Node, error) {
	if parentID == "" {
		parentID = "root"
	}
	if _, err := s.Nodes.Get(ctx, parentID); err != nil {
		return nil, err
	}
	return s.Nodes.ListChildren(ctx, parentID)
}

func (s *Services) ListAll(ctx context.Context, limit int) ([]domain.Node, error) {
	return s.Nodes.ListReady(ctx, limit)
}

func (s *Services) Search(ctx context.Context, query string, limit int) ([]domain.SearchHit, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, nil
	}
	return s.Nodes.Search(ctx, query, limit)
}

func (s *Services) Mkdir(ctx context.Context, parentID, name string) (domain.Node, error) {
	if err := domain.ValidateNodeName(name); err != nil {
		return domain.Node{}, err
	}
	if parentID == "" {
		parentID = "root"
	}
	if _, err := s.Nodes.Get(ctx, parentID); err != nil {
		return domain.Node{}, err
	}
	return s.mkdir(ctx, parentID, name)
}

// MkdirInFolder creates a folder under a parent the caller already resolved
// and validated as an existing folder, avoiding a redundant metadata lookup.
func (s *Services) MkdirInFolder(ctx context.Context, parentID, name string) (domain.Node, error) {
	if err := domain.ValidateNodeName(name); err != nil {
		return domain.Node{}, err
	}
	if parentID == "" {
		parentID = "root"
	}
	return s.mkdir(ctx, parentID, name)
}

func (s *Services) mkdir(ctx context.Context, parentID, name string) (domain.Node, error) {
	pid := parentID
	return s.Nodes.Create(ctx, domain.Node{
		ParentID: &pid,
		Name:     name,
		Type:     domain.NodeFolder,
		MimeType: "inode/directory",
		Status:   domain.StatusReady,
	})
}

func (s *Services) Upload(ctx context.Context, parentID, filename string, mimeType string, r io.Reader, size int64) (domain.Node, error) {
	return s.upload(ctx, parentID, filename, mimeType, r, true, size, false)
}

// StageObject streams without dedup; the S3 gateway publishes it with Nodes.Replace.
func (s *Services) StageObject(ctx context.Context, parentID, filename, mimeType string, r io.Reader) (domain.Node, error) {
	return s.upload(ctx, parentID, filename, mimeType, r, false, 0, false)
}

// StageObjectInFolder is StageObject for callers that already resolved and
// validated the parent folder (S3/WebDAV upload paths). It skips the redundant
// parent metadata lookup.
func (s *Services) StageObjectInFolder(ctx context.Context, parentID, filename, mimeType string, r io.Reader) (domain.Node, error) {
	return s.upload(ctx, parentID, filename, mimeType, r, false, 0, true)
}

func (s *Services) upload(ctx context.Context, parentID, filename string, mimeType string, r io.Reader, dedup bool, size int64, parentValidated bool) (domain.Node, error) {
	filename = domain.SanitizeDownloadName(filename)
	if err := domain.ValidateNodeName(filename); err != nil {
		return domain.Node{}, err
	}
	if parentID == "" {
		parentID = "root"
	}
	if !parentValidated {
		if _, err := s.Nodes.Get(ctx, parentID); err != nil {
			return domain.Node{}, err
		}
	}
	if dedup {
		var nameErr error
		filename, nameErr = s.uniqueChildName(ctx, parentID, filename)
		if nameErr != nil {
			return domain.Node{}, nameErr
		}
	}
	if mimeType == "" || (dedup && mimeType == "application/octet-stream") {
		if guessed := mime.TypeByExtension(filepath.Ext(filename)); guessed != "" {
			mimeType = guessed
		} else if mimeType == "" {
			mimeType = "application/octet-stream"
		}
	}

	// StageObject callers normally pass a random UUID, so try the insert first
	// and pay for the collision scan only if that name is already taken.
	// Normal Upload still resolves a unique user-facing name up front.
	createPending := func(node domain.Node) (domain.Node, error) {
		created, err := s.Nodes.Create(ctx, node)
		if err == nil || dedup || !errors.Is(err, domain.ErrConflict) {
			return created, err
		}
		name, nameErr := s.uniqueChildName(ctx, parentID, filename)
		if nameErr != nil {
			return domain.Node{}, nameErr
		}
		filename = name
		node.Name = name
		return s.Nodes.Create(ctx, node)
	}

	var reader io.Reader = r
	contentHash := ""
	if !dedup {
		stream := bufio.NewReader(r)
		if _, err := stream.Peek(1); err != nil {
			if err != io.EOF {
				return domain.Node{}, err
			}
			return createPending(domain.Node{
				ParentID: &parentID, Name: filename, Type: domain.NodeFile,
				MimeType: mimeType, Status: domain.StatusPending,
			})
		}
		reader = stream
	}
	if dedup {
		// Reuse seekable input; only network streams need a staging copy for dedup.
		tmpDir := filepath.Join(s.DataDir, "upload-tmp")
		if strings.TrimSpace(s.DataDir) == "" {
			tmpDir = filepath.Join(os.TempDir(), "nimbus-upload")
		}
		staged, hash, cleanup, err := prepareUpload(ctx, r, size, tmpDir)
		if err != nil {
			return domain.Node{}, err
		}
		defer cleanup()
		contentHash = hash
		if existing, err := s.Nodes.FindByContentHash(ctx, contentHash); err == nil {
			existing.Duplicate = true
			return existing, nil
		} else if !errors.Is(err, domain.ErrNotFound) {
			return domain.Node{}, err
		}
		reader = staged
	}

	channelID, err := s.Blobs.EnsureStorageChannel(ctx)
	if err != nil {
		return domain.Node{}, err
	}

	pid := parentID
	node, err := createPending(domain.Node{
		ParentID:  &pid,
		Name:      filename,
		Type:      domain.NodeFile,
		MimeType:  mimeType,
		Size:      0,
		Status:    domain.StatusPending,
		ChannelID: channelID,
	})
	if err != nil {
		return domain.Node{}, err
	}

	chunkSize := s.ChunkSize
	if chunkSize <= 0 {
		chunkSize = 8 << 20
	}
	workers := s.UploadWorkers
	if workers <= 0 {
		workers = 3
	}
	if !dedup {
		workers = 1
	}

	finalParts, finalTotal, streamedHash, err := s.uploadParts(ctx, channelID, node.ID, reader, chunkSize, workers, contentHash == "", !dedup)
	if err != nil {
		return domain.Node{}, err
	}
	if contentHash == "" {
		contentHash = streamedHash
	}

	if finalTotal == 0 {
		return domain.Node{}, errors.Join(fmt.Errorf("%w: empty file", domain.ErrValidation), s.rollbackUpload(ctx, node.ID, finalParts))
	}

	if err := s.Parts.ReplaceParts(ctx, node.ID, finalParts); err != nil {
		return domain.Node{}, errors.Join(err, s.rollbackUpload(ctx, node.ID, finalParts))
	}
	if err := s.Nodes.UpdateSize(ctx, node.ID, finalTotal); err != nil {
		return domain.Node{}, errors.Join(err, s.rollbackUpload(ctx, node.ID, finalParts))
	}
	if dedup {
		if err := s.Nodes.UpdateStatus(ctx, node.ID, domain.StatusReady); err != nil {
			return domain.Node{}, errors.Join(err, s.rollbackUpload(ctx, node.ID, finalParts))
		}
		node.Status = domain.StatusReady
	}
	_ = s.Nodes.SetContentHash(ctx, node.ID, contentHash)
	node.Size = finalTotal

	// Build image/video thumbs in background so grid cards stay fast.
	if node.Status == domain.StatusReady && (strings.HasPrefix(mimeType, "image/") || strings.HasPrefix(mimeType, "video/") ||
		isImageFilename(filename) || isVideoFilename(filename)) {
		go func(id string) {
			_ = s.EnsureThumb(context.Background(), id)
		}(node.ID)
	}
	return node, nil
}

// uploadParts streams r into the blob store as chunked parts, hashing as it
// reads when hash is true. It rolls back anything it uploaded on failure and
// returns parts sorted by part number. Streaming means the total size is
// unconstrained — only the reader length limits it.
func (s *Services) uploadParts(ctx context.Context, channelID int64, nodeID string, r io.Reader, chunkSize, workers int, hash, s3 bool) ([]domain.FilePart, int64, string, error) {
	if s.Encryption != nil && chunkSize > partOverhead {
		// Leave room for the encrypted envelope so each uploaded part stays
		// within the configured chunk size even when Services is built directly.
		chunkSize -= partOverhead
	}
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(workers)
	sem := make(chan struct{}, workers)
	hasher := sha256.New()

	var (
		mu     sync.Mutex
		parts  []domain.FilePart
		total  int64
		partNo int
	)

	for {
		select {
		case <-gctx.Done():
			return nil, 0, "", errors.Join(g.Wait(), gctx.Err(), s.rollbackUpload(ctx, nodeID, snapshotParts(&mu, &parts)))
		case sem <- struct{}{}:
		}
		release := func() {}
		if s3 {
			var err error
			release, err = s.s3Uploads.acquire(gctx)
			if err != nil {
				<-sem
				return nil, 0, "", errors.Join(err, g.Wait(), s.rollbackUpload(ctx, nodeID, snapshotParts(&mu, &parts)))
			}
		}
		// Read only what exists. Preallocating CHUNK_SIZE here is what made a
		// 500 KiB object reserve hundreds of MiB under the old 200 MiB default.
		var chunk []byte
		var recycle func()
		var readErr error
		if s3 {
			chunk, recycle, readErr = s.s3Uploads.readChunk(r, chunkSize)
		} else {
			chunk, readErr = io.ReadAll(io.LimitReader(r, int64(chunkSize)))
		}
		if len(chunk) > 0 {
			if hash {
				hasher.Write(chunk)
			}
			mu.Lock()
			pn := partNo
			partNo++
			total += int64(len(chunk))
			mu.Unlock()

			g.Go(func() error {
				defer func() { <-sem }()
				defer release()
				if recycle != nil {
					defer func() {
						if recycle != nil {
							recycle()
						}
					}()
				}
				// Encrypt inside the worker so concurrent chunks encrypt in
				// parallel instead of serializing the reader loop.
				payload := chunk
				if s.Encryption != nil {
					var encErr error
					payload, encErr = s.Encryption.Encrypt(chunk)
					if encErr != nil {
						return encErr
					}
					if recycle != nil {
						recycle()
						recycle = nil
					}
				}
				var msgID int
				var upErr error
				if s3 {
					msgID, upErr = s.uploadS3Part(gctx, channelID, pn, nodeID, payload)
				} else {
					msgID, upErr = s.Blobs.UploadPart(gctx, channelID, pn, nodeID, bytes.NewReader(payload), int64(len(payload)))
				}
				if upErr != nil {
					return upErr
				}
				mu.Lock()
				parts = append(parts, domain.FilePart{
					ID:        uuid.NewString(),
					FileID:    nodeID,
					PartNo:    pn,
					MessageID: msgID,
					Size:      int64(len(chunk)),
					ChannelID: channelID,
				})
				mu.Unlock()
				return nil
			})
		} else {
			release()
			<-sem
		}
		if readErr != nil {
			return nil, 0, "", errors.Join(readErr, g.Wait(), s.rollbackUpload(ctx, nodeID, snapshotParts(&mu, &parts)))
		}
		if len(chunk) == 0 || len(chunk) < chunkSize {
			break
		}
	}

	if err := g.Wait(); err != nil {
		return nil, 0, "", errors.Join(err, s.rollbackUpload(ctx, nodeID, snapshotParts(&mu, &parts)))
	}

	mu.Lock()
	finalParts := append([]domain.FilePart(nil), parts...)
	finalTotal := total
	mu.Unlock()
	sort.Slice(finalParts, func(i, j int) bool { return finalParts[i].PartNo < finalParts[j].PartNo })
	return finalParts, finalTotal, hex.EncodeToString(hasher.Sum(nil)), nil
}

func (s *Services) uniqueChildName(ctx context.Context, parentID, name string) (string, error) {
	if _, err := s.Nodes.FindChildByName(ctx, parentID, name); errors.Is(err, domain.ErrNotFound) {
		return name, nil
	} else if err != nil {
		return "", err
	}
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for i := 1; i < 1000; i++ {
		candidate := fmt.Sprintf("%s (%d)%s", stem, i, ext)
		if _, err := s.Nodes.FindChildByName(ctx, parentID, candidate); errors.Is(err, domain.ErrNotFound) {
			return candidate, nil
		} else if err != nil {
			return "", err
		}
	}
	return "", fmt.Errorf("%w: name already used", domain.ErrConflict)
}

func snapshotParts(mu *sync.Mutex, parts *[]domain.FilePart) []domain.FilePart {
	mu.Lock()
	defer mu.Unlock()
	out := make([]domain.FilePart, len(*parts))
	copy(out, *parts)
	return out
}

func (s *Services) rollbackUpload(ctx context.Context, fileID string, parts []domain.FilePart) error {
	return cleanupUpload(ctx, s.Blobs, s.Parts, s.Nodes, fileID, parts)
}

func (s *Services) GetNode(ctx context.Context, id string) (domain.Node, error) {
	return s.Nodes.Get(ctx, id)
}

func (s *Services) Download(ctx context.Context, fileID string, w io.Writer) (domain.Node, error) {
	return s.DownloadRange(ctx, fileID, w, 0, -1)
}

// DownloadRange writes bytes [start, endInclusive] to w. endInclusive < 0 means EOF.
func (s *Services) DownloadRange(ctx context.Context, fileID string, w io.Writer, start, endInclusive int64) (domain.Node, error) {
	node, err := s.Nodes.Get(ctx, fileID)
	if err != nil {
		return domain.Node{}, err
	}
	return s.DownloadNodeRange(ctx, node, w, start, endInclusive)
}

// DownloadNodeRange writes bytes [start, endInclusive] of a node the caller
// already resolved to w, avoiding a redundant metadata lookup. endInclusive < 0
// means EOF.
func (s *Services) DownloadNodeRange(ctx context.Context, node domain.Node, w io.Writer, start, endInclusive int64) (domain.Node, error) {
	if node.Type != domain.NodeFile || node.Status != domain.StatusReady {
		return domain.Node{}, domain.ErrNotFound
	}
	if node.Size == 0 && start == 0 && endInclusive < 0 {
		return node, nil
	}
	parts, err := s.Parts.ListByFile(ctx, node.ID)
	if err != nil {
		return domain.Node{}, err
	}
	if len(parts) == 0 {
		return domain.Node{}, domain.ErrNotFound
	}
	sizes := make([]int64, len(parts))
	var total int64
	for i, p := range parts {
		sizes[i] = p.Size
		total += p.Size
	}
	if endInclusive < 0 || endInclusive >= total {
		endInclusive = total - 1
	}
	if start < 0 || start > endInclusive || start >= total {
		return domain.Node{}, fmt.Errorf("%w: invalid range", domain.ErrValidation)
	}

	// Fast path: serve from local cache (browser seeks no longer re-hit Telegram).
	path := s.mediaCachePath(node.ID)
	if st, err := os.Stat(path); err == nil && st.Size() == total {
		if err := s.serveLocalRange(path, w, start, endInclusive); err != nil {
			return domain.Node{}, err
		}
		return node, nil
	}

	const waitCacheMax = 80 << 20 // ~80MB — wait once so short videos/photos play reliably
	if total > 0 && total <= waitCacheMax {
		cached, err := s.ensureMediaCache(ctx, node, parts)
		if err != nil {
			return domain.Node{}, err
		}
		if err := s.serveLocalRange(cached, w, start, endInclusive); err != nil {
			return domain.Node{}, err
		}
		return node, nil
	}

	// Large files: stream this range from Telegram now. A full-file read
	// already transfers every part, so only partial reads (e.g. browser video
	// seeking) warm the disk cache in the background; warming full files would
	// duplicate Telegram traffic and disk writes. Background warmers are
	// bounded so a burst of distinct large files cannot multiply that work.
	fullFile := start == 0 && endInclusive == total-1
	if !fullFile {
		s.warmMediaCache(node, parts)
	}

	ranges, err := domain.MapRangeToParts(sizes, start, endInclusive)
	if err != nil {
		return domain.Node{}, err
	}
	for _, pr := range ranges {
		part := parts[pr.PartNo]
		if err := s.writePartSlice(ctx, part, pr.Skip, pr.Take, w); err != nil {
			return domain.Node{}, err
		}
	}
	return node, nil
}

func (s *Services) writePartSlice(ctx context.Context, part domain.FilePart, skip, take int64, w io.Writer) error {
	if skip == 0 && take == part.Size {
		return s.downloadPart(ctx, part, w)
	}
	data, err := s.readPart(ctx, part)
	if err != nil {
		return err
	}
	if int64(len(data)) < skip+take {
		return fmt.Errorf("short telegram part: have %d want %d+%d", len(data), skip, take)
	}
	_, err = w.Write(data[skip : skip+take])
	return err
}

func (s *Services) Delete(ctx context.Context, id string) error {
	return s.MoveToTrash(ctx, id)
}

func (s *Services) Rename(ctx context.Context, id, name string) (domain.Node, error) {
	name = strings.TrimSpace(name)
	if err := domain.ValidateNodeName(name); err != nil {
		return domain.Node{}, err
	}
	if id == "root" {
		return domain.Node{}, fmt.Errorf("%w: cannot rename root", domain.ErrValidation)
	}
	node, err := s.Nodes.Get(ctx, id)
	if err != nil {
		return domain.Node{}, err
	}
	if node.Name == name {
		return node, nil
	}
	parentID := "root"
	if node.ParentID != nil && *node.ParentID != "" {
		parentID = *node.ParentID
	}
	existing, err := s.Nodes.FindChildByName(ctx, parentID, name)
	if err == nil && existing.ID != id {
		return domain.Node{}, fmt.Errorf("%w: name already used", domain.ErrConflict)
	}
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return domain.Node{}, err
	}
	if err := s.Nodes.Rename(ctx, id, name); err != nil {
		return domain.Node{}, err
	}
	return s.Nodes.Get(ctx, id)
}

func (s *Services) Move(ctx context.Context, id, parentID string) (domain.Node, error) {
	parentID = strings.TrimSpace(parentID)
	if parentID == "" {
		parentID = "root"
	}
	if id == "root" {
		return domain.Node{}, fmt.Errorf("%w: cannot move root", domain.ErrValidation)
	}
	if id == parentID {
		return domain.Node{}, fmt.Errorf("%w: cannot move into itself", domain.ErrValidation)
	}
	if _, err := s.Nodes.Get(ctx, id); err != nil {
		return domain.Node{}, err
	}
	if parentID != "root" {
		parent, err := s.Nodes.Get(ctx, parentID)
		if err != nil {
			return domain.Node{}, err
		}
		if parent.Type != domain.NodeFolder {
			return domain.Node{}, fmt.Errorf("%w: destination is not a folder", domain.ErrValidation)
		}
	}
	if err := s.Nodes.Move(ctx, id, parentID); err != nil {
		return domain.Node{}, err
	}
	return s.Nodes.Get(ctx, id)
}

func (s *Services) MoveMany(ctx context.Context, ids []string, parentID string) error {
	for _, id := range ids {
		if strings.TrimSpace(id) == "" {
			continue
		}
		if _, err := s.Move(ctx, id, parentID); err != nil {
			return err
		}
	}
	return nil
}

func isMediaFilename(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".mp4", ".webm", ".mov", ".mkv", ".m4v", ".avi", ".ogv",
		".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".heic",
		".mp3", ".wav", ".ogg", ".m4a", ".flac", ".aac":
		return true
	default:
		return false
	}
}
