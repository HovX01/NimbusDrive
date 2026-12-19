package httpserver

import (
	"net/http"
	"strings"
	"time"
)

// sessionCookieName carries the session JWT for browser (web UI) clients.
// It is HttpOnly so page JavaScript — and any XSS payload — cannot read or
// exfiltrate it; the browser attaches it to same-site API requests
// automatically. Programmatic clients keep using Authorization: Bearer.
const sessionCookieName = "nimbus_session"

// sessionCookieOptIn is the request header the web UI sends on sign-in /
// resume to ask for cookie-only delivery: the token is then set as the
// HttpOnly cookie and omitted from the JSON body, so no client-side script
// ever holds the raw credential. Clients that omit the header keep the
// historical {token, user} response body.
const sessionCookieOptIn = "X-Nimbus-Session"

func wantsCookieSession(r *http.Request) bool {
	return strings.EqualFold(strings.TrimSpace(r.Header.Get(sessionCookieOptIn)), "cookie")
}

// requestIsHTTPS mirrors publicBase: direct TLS, or an https
// X-Forwarded-Proto from a *trusted* proxy (forwardedHeadersTrusted).
func requestIsHTTPS(r *http.Request) bool {
	return r.TLS != nil || (forwardedHeadersTrusted(r) && strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https"))
}

func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request, token string) {
	ttl := s.svc.SessionTTL()
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/api",
		MaxAge:   int(ttl.Seconds()),
		Expires:  time.Now().Add(ttl),
		HttpOnly: true,
		Secure:   requestIsHTTPS(r),
		SameSite: http.SameSiteLaxMode,
	})
}

func clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/api",
		MaxAge:   -1, // serialized as Max-Age=0: delete now
		Expires:  time.Unix(0, 0).UTC(),
		HttpOnly: true,
		Secure:   requestIsHTTPS(r),
		SameSite: http.SameSiteLaxMode,
	})
}

func sessionCookieToken(r *http.Request) (string, bool) {
	c, err := r.Cookie(sessionCookieName)
	if err != nil || strings.TrimSpace(c.Value) == "" {
		return "", false
	}
	return c.Value, true
}

// gateCookieName carries the deployment access credential for browser
// clients: either the access secret (after the user enters it once at the
// access screen) or a passkey/TOTP unlock JWT. HttpOnly, like the session
// cookie, so scripts never hold the raw gate credential in localStorage.
// The access gate accepts it in place of the X-Nimbus-Access header.
const gateCookieName = "nimbus_gate"

func (s *Server) setGateCookie(w http.ResponseWriter, r *http.Request, value string, ttl time.Duration) {
	http.SetCookie(w, &http.Cookie{
		Name:     gateCookieName,
		Value:    value,
		Path:     "/api",
		MaxAge:   int(ttl.Seconds()),
		Expires:  time.Now().Add(ttl),
		HttpOnly: true,
		Secure:   requestIsHTTPS(r),
		SameSite: http.SameSiteLaxMode,
	})
}

func clearGateCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     gateCookieName,
		Value:    "",
		Path:     "/api",
		MaxAge:   -1,
		Expires:  time.Unix(0, 0).UTC(),
		HttpOnly: true,
		Secure:   requestIsHTTPS(r),
		SameSite: http.SameSiteLaxMode,
	})
}

func gateCookieValue(r *http.Request) string {
	c, err := r.Cookie(gateCookieName)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(c.Value)
}
