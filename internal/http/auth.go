package httpserver

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/vrc/nimbus/internal/domain"
)

type ctxKey int

const ctxKeyAPIAuth ctxKey = 1

func (s *Server) apiKeyOrSessionRequired(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.apiKey != "" {
			if got := extractAPIKey(r); secureEqual(s.apiKey, got) {
				ok, err := s.svc.Authorized(r.Context())
				if err != nil || !ok {
					writeErr(w, fmt.Errorf("%w: telegram session required on server", domain.ErrNotAuthenticated))
					return
				}
				next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKeyAPIAuth, true)))
				return
			}
		}
		s.sessionRequired(next).ServeHTTP(w, r)
	})
}

func (s *Server) sessionRequired(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, viaCookie := bearerTokenFrom(r)
		if token == "" {
			writeErr(w, domain.ErrUnauthorized)
			return
		}
		// Cookie-authenticated unsafe requests must prove same-origin intent
		// (CSRF guard): browsers always send Origin on POST/PUT/PATCH/DELETE
		// fetch/XHR/beacon calls, and SameSite=Lax already keeps cross-site
		// cookies off such requests. Header-token clients are exempt
		// (a cross-site form cannot set Authorization either way).
		if viaCookie && isUnsafeMethod(r.Method) && !s.sameOriginRequest(r) {
			writeErr(w, domain.ErrUnauthorized)
			return
		}
		claims, err := s.svc.ParseToken(token)
		if err != nil {
			writeErr(w, domain.ErrUnauthorized)
			return
		}
		// Bind the token to the currently authorized Telegram account: a
		// validly-signed token for a *different* account must not ride
		// this server's Telegram session.
		profile, err := s.svc.Me(r.Context())
		if err != nil || claims.TelegramID == 0 || profile.TelegramID != claims.TelegramID {
			writeErr(w, domain.ErrUnauthorized)
			return
		}
		ok, err := s.svc.Authorized(r.Context())
		if err != nil || !ok {
			writeErr(w, domain.ErrUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// bearerTokenFrom resolves the session JWT: Authorization header
// (programmatic clients) first, then the HttpOnly session cookie (web UI,
// including <video>/<audio> media requests, which send same-site cookies).
// Credentials are deliberately never accepted from the URL (?token= /
// ?access=) — URLs leak into logs, history, and Referer headers.
// viaCookie reports whether the cookie supplied the token, which the CSRF
// guard in sessionRequired needs.
func bearerTokenFrom(r *http.Request) (token string, viaCookie bool) {
	h := r.Header.Get("Authorization")
	if strings.HasPrefix(h, "Bearer ") {
		if token = strings.TrimSpace(strings.TrimPrefix(h, "Bearer ")); token != "" {
			return token, false
		}
	}
	token, viaCookie = sessionCookieToken(r)
	return token, viaCookie
}

func isUnsafeMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	default:
		return true
	}
}

// sameOriginRequest reports whether the request's Origin matches this host
// (or the forwarded host) or a configured CORS origin (dev-server origins).
// A missing/unparsable Origin fails closed for cookie-authenticated writes.
func (s *Server) sameOriginRequest(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" || origin == "null" {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	if u.Host == r.Host {
		return true
	}
	if fh := strings.TrimSpace(r.Header.Get("X-Forwarded-Host")); forwardedHeadersTrusted(r) && fh != "" && u.Host == fh {
		return true
	}
	normalized := strings.TrimRight(origin, "/")
	for _, allowed := range s.corsOrigins {
		if strings.TrimRight(strings.TrimSpace(allowed), "/") == normalized {
			return true
		}
	}
	return false
}

func extractAPIKey(r *http.Request) string {
	if k := strings.TrimSpace(r.Header.Get("X-Nimbus-Key")); k != "" {
		return k
	}
	h := r.Header.Get("Authorization")
	if strings.HasPrefix(h, "Bearer ") {
		return strings.TrimSpace(strings.TrimPrefix(h, "Bearer "))
	}
	return ""
}

func apiKeyAuth(ctx context.Context) bool {
	v, _ := ctx.Value(ctxKeyAPIAuth).(bool)
	return v
}

func wantsPublicURL(r *http.Request) bool {
	if apiKeyAuth(r.Context()) {
		return true
	}
	if q := r.URL.Query().Get("public"); q == "true" || q == "1" {
		return true
	}
	if r.FormValue("public") == "true" || r.FormValue("public") == "1" {
		return true
	}
	return false
}
