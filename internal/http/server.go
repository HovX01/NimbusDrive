package httpserver

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"
	"github.com/vrc/nimbus/internal/app"
	"github.com/vrc/nimbus/internal/domain"
)

type Server struct {
	svc              *app.Services
	corsOrigins      []string
	accessSecret     string
	apiKey           string
	requireAccessKey bool
	webDir           string
	s3Port           string
	// trustedProxyList is NIMBUS_TRUSTED_PROXIES parsed; empty means the
	// loopback+private defaults (see app.ResolveClientIP).
	trustedProxyList []netip.Prefix
}

func New(svc *app.Services, corsOrigins []string, accessSecret, apiKey string, public bool, webDir, s3Port string, trustedProxies ...[]string) *Server {
	var trustedRaw []string
	if len(trustedProxies) > 0 {
		trustedRaw = trustedProxies[0]
	}
	return &Server{
		svc:              svc,
		corsOrigins:      corsOrigins,
		accessSecret:     accessSecret,
		apiKey:           apiKey,
		requireAccessKey: !public,
		webDir:           strings.TrimSpace(webDir),
		s3Port:           strings.TrimSpace(s3Port),
		trustedProxyList: app.ParseTrustedProxies(trustedRaw),
	}
}

// securityHeadersMiddleware applies baseline response headers to every
// response. Handlers serving user-controlled files override the CSP with
// `sandbox` (setUserContentHeaders). A full SPA CSP (default-src etc.)
// needs per-asset nonces for the inline theme script and is deliberately
// out of scope here; frame-ancestors covers clickjacking.
func securityHeadersMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Content-Security-Policy", "frame-ancestors 'none'")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		next.ServeHTTP(w, r)
	})
}

type requestLogFormatter struct{ middleware.LogFormatter }

func (f requestLogFormatter) NewLogEntry(r *http.Request) middleware.LogEntry {
	entry := f.LogFormatter.NewLogEntry(r)
	if r.Method == http.MethodGet && r.URL.Path == "/health" {
		return healthLogEntry{entry}
	}
	return entry
}

type healthLogEntry struct{ middleware.LogEntry }

func (e healthLogEntry) Write(status, size int, header http.Header, elapsed time.Duration, extra any) {
	if status != http.StatusOK {
		e.LogEntry.Write(status, size, header, elapsed, extra)
	}
}

func (s *Server) Router() http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	// Only trusted proxies may supply X-Forwarded-For/X-Real-IP; chi's
	// RealIP trusted everyone, which would defeat the IP whitelist.
	r.Use(s.realIPMiddleware)
	r.Use(s.ipGuardMiddleware)
	r.Use(middleware.RequestLogger(requestLogFormatter{&middleware.DefaultLogFormatter{
		Logger:  log.New(os.Stdout, "", log.LstdFlags),
		NoColor: runtime.GOOS == "windows",
	}}))
	r.Use(middleware.Recoverer)
	r.Use(middleware.Timeout(2 * time.Hour))
	r.Use(cors.Handler(cors.Options{
		AllowedOrigins:   s.corsOrigins,
		AllowedMethods:   []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		AllowedHeaders:   []string{"Accept", "Authorization", "Content-Type", "Range", "X-Nimbus-Access", "X-Nimbus-Key", "X-Nimbus-Session"},
		ExposedHeaders:   []string{"Accept-Ranges", "Content-Range", "Content-Length"},
		AllowCredentials: true,
		MaxAge:           300,
	}))
	r.Use(securityHeadersMiddleware)

	// Per-IP throttles for unauthenticated login-adjacent endpoints.
	loginLimiter := newIPRateLimiter(10, time.Minute)
	probeLimiter := newIPRateLimiter(30, time.Minute)
	statusLimiter := newIPRateLimiter(120, time.Minute)

	r.Get("/health", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "service": "nimbus"})
	})
	if s.webDir == "" {
		r.Get("/", func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusOK, map[string]string{
				"service": "nimbus",
				"ui":      "http://localhost:5173",
				"health":  "/health",
				"api":     "/api/v1",
				"docs":    "/docs/",
			})
		})
	}

	r.Handle("/docs/*", http.StripPrefix("/docs/", http.FileServer(http.Dir("docs"))))

	r.Route("/api/v1", func(r chi.Router) {
		r.Get("/share/{token}", s.shareInfo)
		r.Get("/share/{token}/download", s.shareDownload)
		r.With(statusLimiter.middleware).Get("/setup/status", s.setupStatus)
		// Passkey login is passwordless (mints a full session). TOTP login
		// enforces the access-key first-factor check inside its handler.
		r.With(loginLimiter.middleware).Post("/auth/passkey/options", s.passkeyLoginOptions)
		r.With(loginLimiter.middleware).Post("/auth/passkey/verify", s.passkeyLoginVerify)
		r.With(loginLimiter.middleware).Post("/auth/totp/verify", s.totpLoginVerify)
		r.Get("/social/oauth/{provider}/callback", s.socialOAuthCallback)
		r.Post("/backups/telegram/local", s.localTelegramBackup)
		r.Post("/maintenance/compact/local", s.localCompact)

		r.Group(func(r chi.Router) {
			r.Use(s.accessRequired)
			r.Post("/setup/telegram", s.setupTelegram)
			r.With(loginLimiter.middleware).Post("/auth/send-code", s.sendCode)
			r.With(loginLimiter.middleware).Post("/auth/sign-in", s.signIn)
			r.Post("/auth/resume", s.resume)
			// Gate-only probe for the web UI: validates X-Nimbus-Access
			// without minting a token or firing a #LOGIN alert (the old
			// flow probed with /auth/resume, so every page load/refresh
			// looked like a fresh login).
			r.With(probeLimiter.middleware).Get("/auth/access-check", s.accessCheck)

			r.Group(func(r chi.Router) {
				r.Use(s.apiKeyOrSessionRequired)
				r.Get("/contacts", s.listContacts)
				r.Get("/social/connections", s.listSocialConnections)
				r.Get("/social/oauth/config", s.listSocialOAuthConfigs)
				r.Put("/social/oauth/config/{provider}", s.configureSocialOAuthProvider)
				r.Get("/social/oauth/{provider}/start", s.startSocialOAuth)
				r.Post("/social/connections/{provider}/cookies", s.addSocialCookieConnection)
				r.Patch("/social/connections/{provider}", s.patchSocialConnection)
				r.Post("/social/connections/{provider}/{id}/active", s.setActiveSocialConnection)
				r.Delete("/social/connections/{provider}/{id}", s.deleteSocialConnection)
				r.Get("/contacts/{id}/avatar", s.contactAvatar)
				r.Get("/bots", s.listBots)
				r.Patch("/bots/{id}", s.patchBot)
				r.Get("/files/media/{jobID}", s.mediaJobStatus)
				r.Get("/edit/projects", s.listEditProjects)
				r.Get("/edit/projects/{projectID}", s.getEditProject)
				r.Patch("/edit/projects/{projectID}", s.saveEditTimeline)
				r.Delete("/edit/projects/{projectID}", s.deleteEditProject)
				r.Post("/edit/projects/{projectID}/export", s.startEditExport)
				r.Post("/edit/projects/{projectID}/captions/import", s.importCaptions)
				r.Get("/edit/projects/{projectID}/captions/export", s.exportCaptions)
				r.Get("/edit/jobs/{jobID}", s.editExportStatus)
				r.Get("/files", s.listFiles)
				r.Get("/stats/storage", s.storageStats)
				r.Get("/data/collections", s.listDataCollections)
				r.Get("/data/{collection}", s.queryData)
				r.Post("/data/{collection}", s.insertData)
				r.Get("/data/{collection}/{id}", s.getDataRow)
				r.Patch("/data/{collection}/{id}", s.updateData)
				r.Delete("/data/{collection}/{id}", s.deleteData)
				r.Get("/search", s.search)
				r.Post("/folders", s.mkdir)
				r.Post("/files/upload", s.upload)
				r.Post("/files/import", s.importURL)
				r.Post("/files/fetch", s.fetchURL)
				r.Get("/files/fetch/{jobID}", s.fetchJobStatus)
				r.Get("/files/{id}/download", s.download)
				r.Get("/files/{id}/probe", s.probeFile)
				r.Get("/files/{id}/keyframes", s.getKeyframes)
				r.Get("/files/{id}/proxy", s.serveEditorProxy)
				r.Get("/files/{id}/proxy/status", s.proxyStatus)
				r.Post("/files/{id}/send-telegram", s.sendTelegram)
				r.Post("/files/{id}/media", s.startMedia)
				r.Post("/files/{id}/edit/projects", s.createEditProject)
				r.Get("/files/{id}/thumb", s.thumb)
				r.Patch("/files/{id}", s.rename)
				r.Post("/files/{id}/move", s.moveFile)
				r.Post("/files/move", s.moveFiles)
				r.Delete("/files/{id}", s.delete)
				r.Get("/trash", s.listTrash)
				r.Delete("/trash", s.emptyTrash)
				r.Delete("/trash/{id}", s.purgeTrash)
				r.Post("/files/{id}/share", s.createShare)
				r.Get("/files/{id}/shares", s.listShares)
				r.Delete("/shares/{shareID}", s.revokeShare)
			})

			r.Group(func(r chi.Router) {
				r.Use(s.sessionRequired)
				r.Get("/settings/backup", s.getBackupSettings)
				r.Put("/settings/backup", s.saveBackupSettings)
				r.Post("/settings/backup/test", s.testBackupSettings)
				r.Get("/settings/s3", s.getS3Settings)
				r.Put("/settings/s3", s.saveS3Settings)
				r.Post("/settings/s3/credentials", s.createS3Credential)
				r.Post("/settings/s3/credentials/{credentialID}/rotate", s.rotateS3Credential)
				r.Delete("/settings/s3/credentials/{credentialID}", s.deleteS3Credential)
				r.Get("/s3/buckets", s.listS3Buckets)
				r.Post("/s3/buckets", s.createS3Bucket)
				r.Get("/s3/buckets/{bucket}", s.listS3BucketObjects)
				r.Post("/backups", s.startBackup)
				r.Post("/backups/telegram", s.startTelegramBackup)
				r.Get("/backups/telegram", s.listTelegramBackups)
				r.Post("/backups/import", s.importDatabase)
				r.Post("/maintenance/trash-retention", s.runTrashRetention)
				r.Post("/maintenance/compact", s.compactDatabase)
				r.Get("/backups/{jobID}", s.backupStatus)
				r.Get("/auth/me", s.me)
				r.Get("/auth/avatar", s.avatar)
				r.Post("/auth/logout", s.logout)
				r.Get("/auth/security", s.securityStatus)
				r.Get("/settings/ip-guard", s.getIPGuardSettings)
				r.Put("/settings/ip-guard/settings", s.updateIPGuardSettings)
				r.Post("/settings/ip-guard", s.createIPGuardEntry)
				r.Post("/settings/ip-guard/allow-current", s.allowCurrentIPGuard)
				r.Post("/settings/ip-guard/test-alert", s.testIPGuardAlert)
				r.Patch("/settings/ip-guard/{id}", s.patchIPGuardEntry)
				r.Delete("/settings/ip-guard/{id}", s.deleteIPGuardEntry)
				r.Post("/auth/passkeys/options", s.passkeyRegisterOptions)
				r.Post("/auth/passkeys/verify", s.passkeyRegisterVerify)
				r.Patch("/auth/passkeys/{id}", s.renamePasskey)
				r.Delete("/auth/passkeys/{id}", s.deletePasskey)
				r.Post("/auth/totp/enroll/options", s.totpEnrollOptions)
				r.Post("/auth/totp/enroll/verify", s.totpEnrollVerify)
				r.Post("/auth/totp/disable", s.totpDisable)
				r.Get("/settings/storage", s.storageSettings)
			})
		})
	})

	if s.webDir != "" {
		r.NotFound(spaHandler(s.webDir))
	}

	return r
}

func spaHandler(webDir string) http.HandlerFunc {
	root := http.Dir(webDir)
	fileServer := http.FileServer(root)
	serveIndex := func(w http.ResponseWriter, r *http.Request) {
		f, err := os.Open(filepath.Join(webDir, "index.html"))
		if err != nil {
			if os.IsNotExist(err) || errors.Is(err, fs.ErrNotExist) {
				http.NotFound(w, r)
				return
			}
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		defer f.Close()
		setNoStoreHeaders(w)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		// Zero modtime deliberately skips Last-Modified / If-Modified-Since so
		// a stale mobile client always receives the current index.html.
		http.ServeContent(w, r, "index.html", time.Time{}, f)
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/docs/") {
			http.NotFound(w, r)
			return
		}
		path := strings.TrimPrefix(filepath.Clean(r.URL.Path), "/")
		if path == "." || path == "" || path == "index.html" {
			serveIndex(w, r)
			return
		}
		f, err := root.Open(path)
		if err != nil {
			if os.IsNotExist(err) || errors.Is(err, fs.ErrNotExist) {
				// Never answer a missing hashed asset with index.html: a stale
				// client would execute HTML as JS instead of dropping its cache.
				if strings.HasPrefix(path, "assets/") {
					http.NotFound(w, r)
					return
				}
				serveIndex(w, r)
				return
			}
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		_ = f.Close()
		switch {
		case strings.HasPrefix(path, "assets/"):
			// Vite filenames are content-hashed, so they can be cached forever.
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		case path == "manifest.webmanifest":
			// Go's built-in MIME table has no .webmanifest entry, so set the
			// spec type explicitly instead of relying on system mime.types.
			w.Header().Set("Content-Type", "application/manifest+json")
			w.Header().Set("Cache-Control", "no-cache, must-revalidate")
		default:
			// sw.js, offline.html, and unhashed public assets must revalidate
			// so mobile/PWA clients pick up deploys without a hard refresh.
			w.Header().Set("Cache-Control", "no-cache, must-revalidate")
		}
		fileServer.ServeHTTP(w, r)
	}
}

func setNoStoreHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate, max-age=0")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Expires", "0")
}

func (s *Server) setupStatus(w http.ResponseWriter, r *http.Request) {
	// Deliberately minimal for unauthenticated callers: whether a Telegram
	// session is authorized (and whether an API key exists) is not
	// disclosed pre-login. The UI discovers authorization by trying
	// /auth/me and then /auth/resume. passkey availability stays for the
	// login screen; totp_available remains in the status shape for clients.
	configured, _, err := s.svc.SetupStatus(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"configured":          configured,
		"access_key_required": s.requireAccessKey,
		"passkey_available":   s.svc.HasPasskeys(r.Context()),
		"totp_available":      s.svc.HasTOTP(r.Context()),
	})
}

func (s *Server) setupTelegram(w http.ResponseWriter, r *http.Request) {
	if configured, _, err := s.svc.SetupStatus(r.Context()); err != nil {
		writeErr(w, err)
		return
	} else if configured {
		writeErr(w, fmt.Errorf("%w: telegram is already configured", domain.ErrConflict))
		return
	}
	var body struct {
		APIID   int    `json:"api_id"`
		APIHash string `json:"api_hash"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, domain.ErrValidation)
		return
	}
	if err := s.svc.ConfigureTelegram(r.Context(), body.APIID, body.APIHash); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) sendCode(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Phone string `json:"phone"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, domain.ErrValidation)
		return
	}
	hash, err := s.svc.SendCode(r.Context(), body.Phone)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"phone_code_hash": hash})
}

// writeAuthSuccess delivers a freshly minted session token. Callers that
// opt in with X-Nimbus-Session: cookie (the web UI) get it only as the
// HttpOnly session cookie — no token in the body for scripts to capture,
// and no cookie planted by non-opted-in calls (e.g. a cross-site form POST
// to /auth/resume in public mode cannot fixate a session cookie). Clients
// that omit the header keep the historical {token, user} body delivery.
func (s *Server) writeAuthSuccess(w http.ResponseWriter, r *http.Request, profile domain.UserProfile, token string) {
	body := map[string]any{"user": profile}
	if wantsCookieSession(r) {
		s.setSessionCookie(w, r, token)
	} else {
		body["token"] = token
	}
	writeJSON(w, http.StatusOK, body)
}

func (s *Server) signIn(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Phone         string `json:"phone"`
		Code          string `json:"code"`
		PhoneCodeHash string `json:"phone_code_hash"`
		Password      string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, domain.ErrValidation)
		return
	}
	profile, token, err := s.svc.SignIn(r.Context(), body.Phone, body.Code, body.PhoneCodeHash, body.Password)
	if err != nil {
		writeErr(w, err)
		return
	}
	s.alertLoginSuccess(r, app.LoginMethodTelegramSignIn)
	s.writeAuthSuccess(w, r, profile, token)
}

func (s *Server) resume(w http.ResponseWriter, r *http.Request) {
	// In public mode the access gate is disabled, but resume must still
	// require a prior gate/session credential instead of minting a full
	// session from the server's stored Telegram session for anyone.
	if !s.requireAccessKey && !s.gateSatisfied(r) {
		writeErr(w, domain.ErrUnauthorized)
		return
	}
	// Gate-only callers (access key / gate cookie without a session) must
	// finish TOTP via /auth/totp/verify before getting a session when the
	// current account has an authenticator enabled.
	if !s.validSessionToken(r) {
		if profile, err := s.svc.Me(r.Context()); err == nil && s.svc.TOTPEnabledFor(r.Context(), profile.TelegramID) {
			writeErr(w, fmt.Errorf("%w: authenticator code required", domain.ErrUnauthorized))
			return
		}
	}
	profile, token, err := s.svc.ResumeSession(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	s.alertLoginSuccess(r, app.LoginMethodSessionResume)
	s.writeAuthSuccess(w, r, profile, token)
}

// accessCheck is reachable only inside the access-key gate, so a 200 proves
// the presented credential is valid. It mints no session token and alerts
// nothing — safe to call on every page load. When the access secret itself
// was presented in the header or an old raw-secret gate cookie, it is
// exchanged for a signed, short-lived gate token in the HttpOnly gate
// cookie, so the raw access secret is no longer stored client-side.
func (s *Server) accessCheck(w http.ResponseWriter, r *http.Request) {
	header := strings.TrimSpace(r.Header.Get("X-Nimbus-Access"))
	// An explicitly presented header must be valid on its own: never let an
	// unrelated cookie rescue a wrong typed access key.
	if header != "" && !secureEqual(s.accessSecret, header) && !s.svc.IsAccessUnlockToken(header, s.accessSecret) {
		writeErr(w, fmt.Errorf("%w: invalid access key (X-Nimbus-Access)", domain.ErrUnauthorized))
		return
	}
	presented := header
	fromCookie := false
	if presented == "" {
		presented = gateCookieValue(r)
		fromCookie = presented != ""
	}
	switch {
	case secureEqual(s.accessSecret, presented):
		token, err := s.svc.MintAccessUnlockToken(s.accessSecret)
		if err != nil {
			writeErr(w, err)
			return
		}
		s.setGateCookie(w, r, token, s.svc.UnlockTTL())
	case !fromCookie && s.svc.IsAccessUnlockToken(presented, s.accessSecret):
		// One-time migration of a legacy localStorage unlock token.
		s.setGateCookie(w, r, presented, s.svc.UnlockTTL())
	}
	totpRequired := false
	if !s.validSessionToken(r) {
		if profile, err := s.svc.Me(r.Context()); err == nil {
			totpRequired = s.svc.TOTPEnabledFor(r.Context(), profile.TelegramID)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "totp_required": totpRequired})
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	profile, err := s.svc.Me(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, struct {
		domain.UserProfile
		StorageBackend           string `json:"storage_backend"`
		EncryptionEnabled        bool   `json:"encryption_enabled"`
		LastUploadBytesPerSecond int64  `json:"last_upload_bytes_per_second,omitempty"`
	}{
		UserProfile:              profile,
		StorageBackend:           s.svc.StorageBackend,
		EncryptionEnabled:        s.svc.Encryption != nil,
		LastUploadBytesPerSecond: s.svc.LastUploadBytesPerSecond.Load(),
	})
}

func (s *Server) avatar(w http.ResponseWriter, r *http.Request) {
	var buf bytes.Buffer
	if err := s.svc.Avatar(r.Context(), &buf); err != nil {
		writeErr(w, err)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.Header().Set("Content-Length", strconv.Itoa(buf.Len()))
	_, _ = w.Write(buf.Bytes())
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	// Drop both cookies even if the Telegram logout below fails, so signing
	// out never leaves a live cookie behind, and revoke the presented
	// session/gate tokens so copied credentials die here too.
	clearSessionCookie(w, r)
	clearGateCookie(w, r)
	if tok, _ := bearerTokenFrom(r); tok != "" {
		s.svc.RevokeToken(tok)
	}
	if gate := gateCookieValue(r); gate != "" {
		s.svc.RevokeGateToken(gate)
	}
	if gate := strings.TrimSpace(r.Header.Get("X-Nimbus-Access")); gate != "" {
		s.svc.RevokeGateToken(gate)
	}
	if err := s.svc.Logout(r.Context()); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) storageStats(w http.ResponseWriter, r *http.Request) {
	stats, err := s.svc.StorageStats(r.Context(), intQuery(r, "days", 30))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, stats)
}

func (s *Server) storageSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"api_key":  s.apiKey,
		"api_base": publicBase(r),
	})
}

func intQuery(r *http.Request, key string, fallback int) int {
	value := strings.TrimSpace(r.URL.Query().Get(key))
	if value == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(value)
	if err != nil || parsed <= 0 {
		return fallback
	}
	return parsed
}

func (s *Server) listFiles(w http.ResponseWriter, r *http.Request) {
	parent := r.URL.Query().Get("parent_id")
	var (
		nodes []domain.Node
		err   error
	)
	if r.URL.Query().Get("recursive") == "true" {
		nodes, err = s.svc.ListAll(r.Context(), intQuery(r, "limit", 1000))
	} else {
		nodes, err = s.svc.List(r.Context(), parent)
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	if nodes == nil {
		nodes = []domain.Node{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": nodes})
}

func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("q")
	hits, err := s.svc.Search(r.Context(), q, 50)
	if err != nil {
		writeErr(w, err)
		return
	}
	if hits == nil {
		hits = []domain.SearchHit{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": hits})
}

func (s *Server) mkdir(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ParentID string `json:"parent_id"`
		Name     string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, domain.ErrValidation)
		return
	}
	node, err := s.svc.Mkdir(r.Context(), body.ParentID, body.Name)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, node)
}

func (s *Server) upload(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	requestID := middleware.GetReqID(r.Context())
	limit, release, err := app.ReserveUpload(os.TempDir(), r.ContentLength)
	if err != nil {
		writeErr(w, err)
		return
	}
	defer release()
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		log.Printf("nimbus receive failed: request=%q elapsed=%s", requestID, time.Since(started).Round(time.Microsecond))
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeErr(w, app.ErrUploadSpace)
		} else {
			writeErr(w, fmt.Errorf("%w: invalid multipart upload: %v", domain.ErrValidation, err))
		}
		return
	}
	defer r.MultipartForm.RemoveAll()
	file, header, err := r.FormFile("file")
	if err != nil {
		writeErr(w, fmt.Errorf("%w: file field required", domain.ErrValidation))
		return
	}
	defer file.Close()
	received := time.Now()
	receiveTime := received.Sub(started).Round(time.Microsecond)
	log.Printf("nimbus received: request=%q bytes=%d receive=%s", requestID, header.Size, receiveTime)
	parent := r.FormValue("parent_id")
	contentType := header.Header.Get("Content-Type")
	node, err := s.svc.Upload(r.Context(), parent, header.Filename, contentType, file, header.Size)
	if err != nil {
		log.Printf("nimbus storage failed: request=%q total=%s", requestID, time.Since(started).Round(time.Microsecond))
		writeErr(w, err)
		return
	}
	finished := time.Now()
	log.Printf("nimbus upload %s: request=%q receive=%s storage=%s total=%s duplicate=%t", node.ID, requestID,
		receiveTime, finished.Sub(received).Round(time.Microsecond), finished.Sub(started).Round(time.Microsecond), node.Duplicate)
	status := http.StatusCreated
	if node.Duplicate {
		status = http.StatusOK
	}
	s.writeFileResponse(w, r, status, node, wantsPublicURL(r))
}

func (s *Server) importURL(w http.ResponseWriter, r *http.Request) {
	var body struct {
		URL      string `json:"url"`
		ParentID string `json:"parent_id"`
		Name     string `json:"name"`
		Public   bool   `json:"public"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, domain.ErrValidation)
		return
	}
	if strings.TrimSpace(body.URL) == "" {
		writeErr(w, fmt.Errorf("%w: url required", domain.ErrValidation))
		return
	}
	node, err := s.svc.ImportURL(r.Context(), body.ParentID, body.URL, body.Name)
	if err != nil {
		writeErr(w, err)
		return
	}
	withURL := body.Public || wantsPublicURL(r)
	s.writeFileResponse(w, r, http.StatusCreated, node, withURL)
}

func (s *Server) fetchURL(w http.ResponseWriter, r *http.Request) {
	var body struct {
		URL       string `json:"url"`
		ParentID  string `json:"parent_id"`
		Mode      string `json:"mode"`
		MaxHeight int    `json:"max_height"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, domain.ErrValidation)
		return
	}
	jobID, err := s.svc.StartFetchURL(body.ParentID, body.URL, body.Mode, body.MaxHeight)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"job_id": jobID})
}

func (s *Server) fetchJobStatus(w http.ResponseWriter, r *http.Request) {
	jobID := chi.URLParam(r, "jobID")
	st, err := s.svc.GetFetchJob(jobID)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) rename(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var body struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, domain.ErrValidation)
		return
	}
	node, err := s.svc.Rename(r.Context(), id, body.Name)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, node)
}

func (s *Server) moveFile(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var body struct {
		ParentID string `json:"parent_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, domain.ErrValidation)
		return
	}
	node, err := s.svc.Move(r.Context(), id, body.ParentID)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, node)
}

func (s *Server) moveFiles(w http.ResponseWriter, r *http.Request) {
	var body struct {
		IDs      []string `json:"ids"`
		ParentID string   `json:"parent_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, domain.ErrValidation)
		return
	}
	if len(body.IDs) == 0 {
		writeErr(w, domain.ErrValidation)
		return
	}
	if err := s.svc.MoveMany(r.Context(), body.IDs, body.ParentID); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) download(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	meta, err := s.svc.GetNode(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	if meta.Type != domain.NodeFile || meta.Status != domain.StatusReady {
		writeErr(w, domain.ErrNotFound)
		return
	}

	ctype := downloadContentType(meta.MimeType, meta.Name)
	name := domain.SanitizeDownloadName(meta.Name)
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Content-Disposition", "inline; filename=\""+name+"\"")
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	setUserContentHeaders(w)

	start, end, ok, err := parseByteRange(r.Header.Get("Range"), meta.Size)
	if err != nil {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", meta.Size))
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return
	}
	if !ok {
		w.Header().Set("Content-Length", strconv.FormatInt(meta.Size, 10))
		if _, err := s.svc.Download(r.Context(), id, w); err != nil {
			return
		}
		return
	}

	w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, meta.Size))
	w.Header().Set("Content-Length", strconv.FormatInt(end-start+1, 10))
	w.WriteHeader(http.StatusPartialContent)
	if _, err := s.svc.DownloadRange(r.Context(), id, w, start, end); err != nil {
		return
	}
}

func (s *Server) thumb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	b, err := s.svc.ThumbBytes(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=86400")
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	_, _ = w.Write(b)
}

// parseByteRange handles a single "bytes=start-end" request.
// ok=false means no Range header (send full body).
func parseByteRange(header string, size int64) (start, end int64, ok bool, err error) {
	if header == "" || size <= 0 {
		return 0, 0, false, nil
	}
	if !strings.HasPrefix(header, "bytes=") {
		return 0, 0, false, domain.ErrValidation
	}
	spec := strings.TrimPrefix(header, "bytes=")
	if strings.Contains(spec, ",") {
		// Multi-range not supported.
		return 0, 0, false, domain.ErrValidation
	}
	parts := strings.SplitN(spec, "-", 2)
	if len(parts) != 2 {
		return 0, 0, false, domain.ErrValidation
	}

	if parts[0] == "" {
		// bytes=-suffix
		suffix, convErr := strconv.ParseInt(parts[1], 10, 64)
		if convErr != nil || suffix <= 0 {
			return 0, 0, false, domain.ErrValidation
		}
		if suffix > size {
			suffix = size
		}
		return size - suffix, size - 1, true, nil
	}

	start, convErr := strconv.ParseInt(parts[0], 10, 64)
	if convErr != nil || start < 0 {
		return 0, 0, false, domain.ErrValidation
	}
	if parts[1] == "" {
		end = size - 1
	} else {
		end, convErr = strconv.ParseInt(parts[1], 10, 64)
		if convErr != nil {
			return 0, 0, false, domain.ErrValidation
		}
	}
	if end >= size {
		end = size - 1
	}
	if start > end {
		return 0, 0, false, domain.ErrValidation
	}
	return start, end, true, nil
}

// setUserContentHeaders neutralizes script execution from user-controlled
// files served inline from the app origin (an imported/uploaded HTML or SVG
// opened directly must not run as the app, where it could call the API with
// the victim's session cookie or read the localStorage access key).
// `sandbox` without allow-scripts blocks script execution on top-level
// navigation and does not affect <video>/<audio>/<img> embedding; nosniff
// stops browsers re-interpreting the stored Content-Type.
func setUserContentHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Security-Policy", "sandbox")
	w.Header().Set("X-Content-Type-Options", "nosniff")
}

func downloadContentType(mimeType, name string) string {
	if mimeType != "" && mimeType != "application/octet-stream" {
		return mimeType
	}
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".mp4", ".m4v":
		return "video/mp4"
	case ".webm":
		return "video/webm"
	case ".mov":
		return "video/quicktime"
	case ".mp3":
		return "audio/mpeg"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".pdf":
		return "application/pdf"
	default:
		if mimeType != "" {
			return mimeType
		}
		return "application/octet-stream"
	}
}

func (s *Server) delete(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.Delete(r.Context(), chi.URLParam(r, "id")); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "trashed"})
}

func (s *Server) listContacts(w http.ResponseWriter, r *http.Request) {
	items, err := s.svc.ListContacts(r.Context(), r.URL.Query().Get("q"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) listBots(w http.ResponseWriter, r *http.Request) {
	items, err := s.svc.ListBots(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	if items == nil {
		items = []domain.TelegramBot{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) patchBot(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]string{"message": "invalid bot id"}})
		return
	}
	var body struct {
		Allowed *bool `json:"allowed"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Allowed == nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]string{"message": "expected {\"allowed\": true|false}"}})
		return
	}
	bot, err := s.svc.SetBotAllowed(r.Context(), id, *body.Allowed)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, bot)
}

func (s *Server) contactAvatar(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]string{"message": "invalid contact id"}})
		return
	}
	var buf bytes.Buffer
	if err := s.svc.ContactAvatar(r.Context(), id, &buf); err != nil {
		writeErr(w, err)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.Header().Set("Content-Length", strconv.Itoa(buf.Len()))
	_, _ = w.Write(buf.Bytes())
}

func (s *Server) sendTelegram(w http.ResponseWriter, r *http.Request) {
	var body struct {
		UserID int64 `json:"user_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]string{"message": "invalid json"}})
		return
	}
	if err := s.svc.SendToTelegram(r.Context(), chi.URLParam(r, "id"), body.UserID); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "sent"})
}

func (s *Server) startMedia(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Action string `json:"action"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]string{"message": "invalid json"}})
		return
	}
	jobID, err := s.svc.StartMediaJob(r.Context(), chi.URLParam(r, "id"), body.Action)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"job_id": jobID})
}

func (s *Server) mediaJobStatus(w http.ResponseWriter, r *http.Request) {
	st, err := s.svc.MediaJobStatus(chi.URLParam(r, "jobID"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) listTrash(w http.ResponseWriter, r *http.Request) {
	items, err := s.svc.ListTrash(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) purgeTrash(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.Purge(r.Context(), chi.URLParam(r, "id")); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "purged"})
}

func (s *Server) emptyTrash(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.EmptyTrash(r.Context()); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) createShare(w http.ResponseWriter, r *http.Request) {
	info, err := s.svc.CreateShare(r.Context(), chi.URLParam(r, "id"), publicBase(r))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, info)
}

func (s *Server) listShares(w http.ResponseWriter, r *http.Request) {
	items, err := s.svc.ListShares(r.Context(), chi.URLParam(r, "id"), publicBase(r))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) revokeShare(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.RevokeShare(r.Context(), chi.URLParam(r, "shareID")); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "revoked"})
}

func (s *Server) shareInfo(w http.ResponseWriter, r *http.Request) {
	node, link, err := s.svc.GetSharedFile(r.Context(), chi.URLParam(r, "token"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"name":      node.Name,
		"mime_type": node.MimeType,
		"size":      node.Size,
		"shared_at": link.CreatedAt,
	})
}

func (s *Server) shareDownload(w http.ResponseWriter, r *http.Request) {
	token := chi.URLParam(r, "token")
	node, link, err := s.svc.GetSharedFile(r.Context(), token)
	if err != nil {
		writeErr(w, err)
		return
	}
	ctype := downloadContentType(node.MimeType, node.Name)
	name := domain.SanitizeDownloadName(node.Name)
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Content-Length", strconv.FormatInt(node.Size, 10))
	setUserContentHeaders(w)
	if _, err := s.svc.Download(r.Context(), node.ID, w); err != nil {
		return
	}
	_ = s.svc.IncrementShareDownload(r.Context(), link.ID)
}

func publicBase(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil || (forwardedHeadersTrusted(r) && strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")) {
		scheme = "https"
	}
	host := r.Host
	if host == "" {
		host = "localhost:9090"
	}
	return scheme + "://" + host
}

func (s *Server) accessRequired(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.requireAccessKey {
			next.ServeHTTP(w, r)
			return
		}
		if s.gateSatisfied(r) {
			next.ServeHTTP(w, r)
			return
		}
		writeErr(w, fmt.Errorf("%w: missing or invalid access key (X-Nimbus-Access)", domain.ErrUnauthorized))
	})
}

// gateCredentialValid accepts the deployment access secret itself (API
// clients) or a signed gate unlock token minted from the access key. Raw
// secrets in old cookies remain accepted for migration; accessCheck exchanges
// them for signed tokens on the next page load. Passkey/TOTP logins mint real
// session tokens instead of gate-bypass tokens.
func (s *Server) gateCredentialValid(got string, r *http.Request) bool {
	if got == "" {
		return false
	}
	return secureEqual(s.accessSecret, got) ||
		s.svc.IsAccessUnlockToken(got, s.accessSecret)
}

// gateSatisfied reports whether the request passes the deployment gate via
// header (access secret / unlock token), the HttpOnly gate cookie, or a
// valid session token (header or session cookie — a session is strictly
// stronger than the gate secret, and this lets cookie-authenticated media
// requests pass without any credential in the URL).
func (s *Server) gateSatisfied(r *http.Request) bool {
	if got := strings.TrimSpace(r.Header.Get("X-Nimbus-Access")); s.gateCredentialValid(got, r) {
		return true
	}
	if got := gateCookieValue(r); s.gateCredentialValid(got, r) {
		return true
	}
	return s.validSessionToken(r)
}

// validSessionToken reports whether the request carries a valid session JWT
// (header or cookie) bound to the currently authorized Telegram account.
func (s *Server) validSessionToken(r *http.Request) bool {
	if tok, _ := bearerTokenFrom(r); tok != "" {
		if claims, err := s.svc.ParseToken(tok); err == nil && claims.TelegramID != 0 {
			// Bind gate access to the currently authorized Telegram account,
			// matching sessionRequired: a stale token from another account
			// must not pass the gate and mint a session for this one.
			profile, perr := s.svc.Me(r.Context())
			if perr == nil && profile.TelegramID == claims.TelegramID {
				if ok, aerr := s.svc.Authorized(r.Context()); aerr == nil && ok {
					return true
				}
			}
		}
	}
	return false
}

func (s *Server) writeFileResponse(w http.ResponseWriter, r *http.Request, status int, node domain.Node, withURL bool) {
	if !withURL {
		writeJSON(w, status, node)
		return
	}
	info, err := s.svc.CreateShare(r.Context(), node.ID, publicBase(r))
	if err != nil {
		writeJSON(w, status, node)
		return
	}
	writeJSON(w, status, app.StoredFile{Node: node, URL: info.URL})
}

func secureEqual(want, got string) bool {
	if want == "" || got == "" {
		return false
	}
	a := []byte(want)
	b := []byte(got)
	if len(a) != len(b) {
		// Compare against itself so timing still depends on length of want.
		_ = subtle.ConstantTimeCompare(a, a)
		return false
	}
	return subtle.ConstantTimeCompare(a, b) == 1
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	code := "internal_error"
	switch {
	case errors.Is(err, app.ErrUploadSpace):
		status, code = http.StatusInsufficientStorage, "insufficient_storage"
	case errors.Is(err, domain.ErrValidation):
		status, code = http.StatusBadRequest, "validation_error"
	case errors.Is(err, domain.ErrNotConfigured):
		status, code = http.StatusPreconditionRequired, "not_configured"
	case errors.Is(err, domain.ErrProviderConfig):
		status, code = http.StatusPreconditionRequired, "provider_not_configured"
	case errors.Is(err, domain.ErrSearchPreparing):
		status, code = http.StatusServiceUnavailable, "search_preparing"
	case errors.Is(err, domain.ErrUnauthorized), errors.Is(err, domain.ErrNotAuthenticated):
		status, code = http.StatusUnauthorized, "unauthorized"
	case errors.Is(err, domain.ErrForbidden):
		status, code = http.StatusForbidden, "forbidden"
	case errors.Is(err, domain.ErrNotFound):
		status, code = http.StatusNotFound, "not_found"
	case errors.Is(err, domain.ErrConflict):
		status, code = http.StatusConflict, "conflict"
	case errors.Is(err, domain.ErrTwoFARequired):
		status, code = http.StatusUnauthorized, "two_fa_required"
	}
	message := err.Error()
	if status == http.StatusInternalServerError {
		// Don't leak internal paths/provider details to clients; the
		// server log keeps the real error for the operator.
		log.Printf("internal error: %v", err)
		message = "internal error"
	}
	writeJSON(w, status, map[string]any{
		"error": map[string]string{"code": code, "message": message},
	})
}
