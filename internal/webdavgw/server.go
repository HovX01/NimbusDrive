// Package webdavgw exposes NimbusDrive storage over WebDAV.
//
// The gateway is deliberately separate from the S3 gateway: it has its own
// listener and speaks WebDAV (PROPFIND, PUT, COPY, MOVE, LOCK, ...) instead of
// S3. Credentials are the same S3 keypairs from <dataDir>/s3gw.json, so a user
// can mount the drive with the access key and secret already shown in
// Settings > S3 Access.
//
// A credential sees the same namespace it sees through S3: the primary
// credential owns the drive root, while every additional credential is
// rooted at its ".s3-<id>" container. The container itself is hidden from the
// primary namespace, so one credential cannot discover another credential's
// files.
package webdavgw

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/vrc/nimbus/internal/app"
	"github.com/vrc/nimbus/internal/domain"
	"github.com/vrc/nimbus/internal/s3gw"
	xwebdav "golang.org/x/net/webdav"
)

var errAuth = errors.New("invalid webdav credentials")

// Server is the WebDAV front end over a NimbusDrive *app.Services.
type Server struct {
	svc         *app.Services
	dataDir     string
	fs          *driveFS
	authLimit   *authLimiter
	credentials *s3gw.CredentialLoader

	handlers sync.Map // credential namespace key -> *xwebdav.Handler
}

// New constructs the WebDAV gateway. It creates the temporary upload directory
// eagerly so a bad data directory fails at startup rather than on first PUT.
func New(svc *app.Services, dataDir string) (*Server, error) {
	if svc == nil {
		return nil, errors.New("webdav: nil services")
	}
	fs, err := newDriveFS(svc, dataDir)
	if err != nil {
		return nil, err
	}
	return &Server{
		svc:         svc,
		dataDir:     dataDir,
		fs:          fs,
		authLimit:   newAuthLimiter(),
		credentials: s3gw.NewCredentialLoader(dataDir, false, "us-east-1"),
	}, nil
}

// handlerFor returns the WebDAV handler for a credential. Each credential has
// its own LockSystem so identically named paths in different namespaces (for
// example "/" or "/notes.txt") cannot block or see each other's locks.
func (s *Server) handlerFor(cred s3gw.Credential) *xwebdav.Handler {
	key := cred.ID
	if key == "" {
		key = s3gw.PrimaryCredentialID
	}
	if h, ok := s.handlers.Load(key); ok {
		return h.(*xwebdav.Handler)
	}
	h := &xwebdav.Handler{FileSystem: s.fs, LockSystem: xwebdav.NewMemLS()}
	actual, _ := s.handlers.LoadOrStore(key, h)
	return actual.(*xwebdav.Handler)
}

// Handler returns the authenticated WebDAV HTTP handler.
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("webdav panic: %v", rec)
				http.Error(w, "internal server error", http.StatusInternalServerError)
			}
		}()

		ip := s.clientIP(r)
		if s.svc != nil && s.svc.IPGuard != nil && s.svc.IPGuard.Enabled() {
			trusted := s.svc.IPGuard.CurrentTrustedProxies()
			check, err := s.svc.IPGuard.Evaluate(r.Context(), ip, app.RequestURL(r, app.PeerIsTrusted(r.RemoteAddr, trusted)), r.UserAgent())
			if err != nil {
				log.Printf("webdav ip guard: evaluate %s failed: %v", ip, err)
			}
			if !check.Allowed {
				http.Error(w, fmt.Sprintf("ip %s is not allowed by the ip guard", ip), http.StatusForbidden)
				return
			}
		}
		if retryAfter, locked := s.authLimit.locked(ip); locked {
			secs := int(retryAfter.Seconds())
			if retryAfter%time.Second != 0 {
				secs++
			}
			if secs < 1 {
				secs = 1
			}
			w.Header().Set("Retry-After", strconv.Itoa(secs))
			http.Error(w, "too many failed authentication attempts; retry later", http.StatusTooManyRequests)
			return
		}

		cred, err := s.authenticate(r)
		if err != nil {
			if errors.Is(err, errAuth) {
				presented, _, _ := r.BasicAuth()
				log.Printf("webdav auth failed ip=%s method=%s path=%s presented_key=%s",
					ip, r.Method, truncateForLog(r.URL.Path, 256), truncateForLog(presented, 64))
				if s.authLimit.recordFailure(ip) {
					log.Printf("webdav auth lockout ip=%s", ip)
				}
				w.Header().Set("WWW-Authenticate", `Basic realm="Nimbus WebDAV", charset="UTF-8"`)
				http.Error(w, "authentication required", http.StatusUnauthorized)
				return
			}
			log.Printf("webdav auth error: %v", err)
			http.Error(w, "cannot load credentials", http.StatusInternalServerError)
			return
		}
		s.authLimit.reset(ip)

		if cred.ReadOnly && !readOnlyMethod(r.Method) {
			log.Printf("webdav read-only denied ip=%s method=%s path=%s presented_key=%s",
				ip, r.Method, truncateForLog(r.URL.Path, 256), truncateForLog(cred.AccessKey, 64))
			http.Error(w, "credential is read-only", http.StatusForbidden)
			return
		}

		ctx := context.WithValue(r.Context(), credentialContextKey{}, cred)
		ctx = withRequestCache(ctx)
		r = r.WithContext(ctx)

		// RFC 4918 says MOVE defaults to Overwrite: T. x/net/webdav treats a
		// missing header as F, so normalize it before the handler sees it.
		if r.Method == "MOVE" && r.Header.Get("Overwrite") == "" {
			r.Header.Set("Overwrite", "T")
		}

		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			s.serveFile(w, r, cred)
			return
		}

		dav := s.handlerFor(cred)

		switch r.Method {
		case http.MethodPut:
			hints := writeHints{
				pathKey(r.URL.Path): {
					size:        r.ContentLength,
					hasSize:     r.ContentLength >= 0,
					contentType: r.Header.Get("Content-Type"),
				},
			}
			state := &bodyState{}
			if r.Body != nil {
				r.Body = &trackedBody{ReadCloser: r.Body, state: state}
			}
			ctx = context.WithValue(ctx, writeHintsContextKey{}, hints)
			ctx = context.WithValue(ctx, bodyStateContextKey{}, state)
			r = r.WithContext(ctx)

			// The WebDAV library always answers 201 Created after PUT. Turn
			// that into 204 No Content when an existing file was replaced.
			if _, statErr := s.fs.Stat(ctx, r.URL.Path); statErr == nil {
				w = &putStatusWriter{ResponseWriter: w, overwrite: true}
			}
		case "COPY", "MOVE":
			// Neither COPY nor MOVE may target a path that overlaps its source.
			// A recursive COPY into a descendant would recurse until the
			// library's internal limit; an overwrite of an ancestor would
			// delete the source before it can be copied or moved.
			if srcParts, err := splitPath(r.URL.Path); err == nil {
				if u, err := url.Parse(r.Header.Get("Destination")); err == nil && (u.Host == "" || u.Host == r.Host) {
					if dstParts, err := splitPath(u.Path); err == nil && pathsOverlap(srcParts, dstParts) {
						http.Error(w, "source and destination overlap", http.StatusForbidden)
						return
					}
				}
			}
			if r.Method == "COPY" {
				if hints, ok := s.fs.copyHints(ctx, r.URL.Path, r.Header.Get("Destination"), r.Header.Get("Depth")); ok {
					ctx = context.WithValue(ctx, writeHintsContextKey{}, hints)
					r = r.WithContext(ctx)
				}
			}
		}

		dav.ServeHTTP(w, r)
	})
}

func pathsOverlap(a, b []string) bool {
	if isStrictPrefix(a, b) || isStrictPrefix(b, a) {
		return true
	}
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func isStrictPrefix(prefix, full []string) bool {
	if len(prefix) >= len(full) {
		return false
	}
	for i := range prefix {
		if prefix[i] != full[i] {
			return false
		}
	}
	return true
}

func (s *Server) authenticate(r *http.Request) (s3gw.Credential, error) {
	accessKey, secretKey, ok := r.BasicAuth()
	if !ok {
		return s3gw.Credential{}, errAuth
	}
	cred, ok, err := s.credentials.Authenticate(accessKey, secretKey)
	if err != nil {
		return s3gw.Credential{}, err
	}
	if !ok {
		return s3gw.Credential{}, errAuth
	}
	return cred, nil
}

// readOnlyMethod lists methods that do not mutate the drive or lock state.
// POST is served like GET by x/net/webdav, so it is read-only as well.
func readOnlyMethod(method string) bool {
	switch method {
	case http.MethodOptions, http.MethodGet, http.MethodHead, http.MethodPost, "PROPFIND":
		return true
	default:
		return false
	}
}

func (s *Server) clientIP(r *http.Request) string {
	var trusted []netip.Prefix
	if s.svc != nil && s.svc.IPGuard != nil {
		trusted = s.svc.IPGuard.CurrentTrustedProxies()
	}
	return app.ResolveClientIP(r, trusted)
}

// serveFile handles GET/HEAD itself so large downloads use the drive's
// range-aware downloader rather than the WebDAV library's generic file copy.
func (s *Server) serveFile(w http.ResponseWriter, r *http.Request, cred s3gw.Credential) {
	parts, err := splitPath(r.URL.Path)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusNotFound), http.StatusNotFound)
		return
	}
	node, err := s.fs.resolveParts(r.Context(), cred, parts)
	if err != nil {
		status := http.StatusNotFound
		if errors.Is(err, os.ErrPermission) {
			status = http.StatusForbidden
		}
		http.Error(w, http.StatusText(status), status)
		return
	}
	if node.Type == domain.NodeFolder {
		w.Header().Set("Allow", "OPTIONS, PROPFIND")
		http.Error(w, "GET is not supported on collections", http.StatusMethodNotAllowed)
		return
	}
	if node.Status != domain.StatusReady {
		http.Error(w, "file is not ready", http.StatusNotFound)
		return
	}

	f := s.fs.newReadFile(r.Context(), node, cred, canonicalPath(parts))
	defer f.Close()

	contentType := node.MimeType
	if contentType == "" {
		contentType = mime.TypeByExtension(filepath.Ext(node.Name))
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("ETag", `"`+node.ID+`"`)
	w.Header().Set("Accept-Ranges", "bytes")
	http.ServeContent(w, r, node.Name, node.UpdatedAt, f)
}

func truncateForLog(value string, max int) string {
	if len(value) <= max {
		return value
	}
	return value[:max] + "…"
}

type credentialContextKey struct{}

func credentialFromContext(ctx context.Context) (s3gw.Credential, bool) {
	cred, ok := ctx.Value(credentialContextKey{}).(s3gw.Credential)
	return cred, ok
}

type writeHintsContextKey struct{}

type bodyStateContextKey struct{}

type writeHint struct {
	size        int64
	hasSize     bool
	contentType string
}

type writeHints map[string]writeHint

func writeHintsFromContext(ctx context.Context) writeHints {
	hints, _ := ctx.Value(writeHintsContextKey{}).(writeHints)
	return hints
}

type bodyState struct {
	mu  sync.Mutex
	err error
}

func (b *bodyState) set(err error) {
	if err == nil {
		return
	}
	b.mu.Lock()
	if b.err == nil {
		b.err = err
	}
	b.mu.Unlock()
}

func (b *bodyState) get() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.err
}

type trackedBody struct {
	io.ReadCloser
	state *bodyState
}

func (b *trackedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		b.state.set(err)
	}
	return n, err
}

// putStatusWriter converts the library's unconditional 201 after PUT into 204
// when the target already existed.
type putStatusWriter struct {
	http.ResponseWriter
	overwrite bool
	wrote     bool
}

func (w *putStatusWriter) WriteHeader(status int) {
	if w.wrote {
		return
	}
	w.wrote = true
	if w.overwrite && status == http.StatusCreated {
		status = http.StatusNoContent
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *putStatusWriter) Write(p []byte) (int, error) {
	if !w.wrote {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(p)
}
