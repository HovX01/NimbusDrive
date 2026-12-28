package httpserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/vrc/nimbus/internal/app"
)

// sessionCookieOf extracts the nimbus_session cookie from a response.
func sessionCookieOf(t *testing.T, rec *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookieName {
			return c
		}
	}
	t.Fatalf("no %s cookie in response (Set-Cookie: %q)", sessionCookieName, rec.Header().Get("Set-Cookie"))
	return nil
}

func cookieLoginServer(t *testing.T) ipGuardTestServer {
	t.Helper()
	ts := newIPGuardTestServer(t, app.IPGuardMonitor, nil, nil)
	ts.svc.TG = fakeTelegramAuth{authorized: true}
	return ts
}

func signInRequest(body, extraHeader string) *http.Request {
	r := httptest.NewRequest("POST", "/api/v1/auth/sign-in", strings.NewReader(body))
	r.RemoteAddr = "127.0.0.1:1234"
	r.Header.Set("Content-Type", "application/json")
	if extraHeader != "" {
		r.Header.Set("X-Nimbus-Session", extraHeader)
	}
	return r
}

const signInBody = `{"phone":"+10000000000","code":"12345","phone_code_hash":"hash"}`

func TestSignInSetsHttpOnlySessionCookie(t *testing.T) {
	ts := cookieLoginServer(t)

	// Default (programmatic) delivery: token in body, NO cookie planted —
	// the cookie is only set on explicit opt-in, so a cross-site form POST
	// cannot fixate a session cookie.
	rec := httptest.NewRecorder()
	ts.handler.ServeHTTP(rec, signInRequest(signInBody, ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("sign-in = %d %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Token == "" {
		t.Fatalf("expected token in body, got %q (%v)", rec.Body.String(), err)
	}
	if got := rec.Header().Get("Set-Cookie"); got != "" {
		t.Fatalf("default sign-in planted a cookie: %q", got)
	}

	// Cookie-only delivery (web UI): no token in body, cookie still set.
	rec = httptest.NewRecorder()
	ts.handler.ServeHTTP(rec, signInRequest(signInBody, "cookie"))
	if rec.Code != http.StatusOK {
		t.Fatalf("cookie sign-in = %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), `"token"`) {
		t.Fatalf("cookie-only sign-in leaked token in body: %s", rec.Body.String())
	}
	cookieOnly := sessionCookieOf(t, rec)
	if cookieOnly.Value == "" {
		t.Fatal("cookie-only sign-in set an empty cookie")
	}
	if !cookieOnly.HttpOnly || cookieOnly.Path != "/api" || cookieOnly.SameSite != http.SameSiteLaxMode {
		t.Fatalf("cookie attrs = %+v, want HttpOnly Path=/api SameSite=Lax", cookieOnly)
	}
	if want := int(ts.svc.SessionTTL().Seconds()); cookieOnly.MaxAge != want {
		t.Fatalf("cookie MaxAge = %d, want %d (session TTL)", cookieOnly.MaxAge, want)
	}

	// The cookie alone (no Authorization header) authenticates /auth/me.
	ts.svc.StorageBackend = "bot_api"
	ts.svc.LastUploadBytesPerSecond.Store(12345)
	r := httptest.NewRequest("GET", "/api/v1/auth/me", nil)
	r.RemoteAddr = "127.0.0.1:1234"
	r.AddCookie(cookieOnly)
	rec = httptest.NewRecorder()
	ts.handler.ServeHTTP(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("me with cookie only = %d %s", rec.Code, rec.Body.String())
	}
	var me map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &me); err != nil || me["is_premium"] != false ||
		me["storage_backend"] != "bot_api" || me["encryption_enabled"] != false ||
		me["last_upload_bytes_per_second"] != float64(12345) || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("unexpected account status: %s (%v)", rec.Body.String(), err)
	}
}

func TestCookieAuthUnsafeRequestsNeedSameOrigin(t *testing.T) {
	ts := cookieLoginServer(t)

	rec := httptest.NewRecorder()
	ts.handler.ServeHTTP(rec, signInRequest(signInBody, "cookie"))
	if rec.Code != http.StatusOK {
		t.Fatalf("sign-in = %d %s", rec.Code, rec.Body.String())
	}
	cookie := sessionCookieOf(t, rec)

	logout := func(origin string, setOrigin bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/api/v1/auth/logout", nil)
		r.RemoteAddr = "127.0.0.1:1234"
		r.AddCookie(cookie)
		if setOrigin {
			r.Header.Set("Origin", origin)
		}
		rec := httptest.NewRecorder()
		ts.handler.ServeHTTP(rec, r)
		return rec
	}

	// Cross-site origin: rejected before reaching the handler.
	if rec := logout("https://evil.example", true); rec.Code != http.StatusUnauthorized {
		t.Fatalf("cross-origin cookie logout = %d, want 401 (%s)", rec.Code, rec.Body.String())
	}
	// No Origin at all (non-browser cookie replay): also rejected.
	if rec := logout("", false); rec.Code != http.StatusUnauthorized {
		t.Fatalf("origin-less cookie logout = %d, want 401", rec.Code)
	}
	// Same-origin (httptest default host example.com): allowed, and the
	// response clears the cookie.
	rec = logout("http://example.com", true)
	if rec.Code != http.StatusOK {
		t.Fatalf("same-origin cookie logout = %d %s", rec.Code, rec.Body.String())
	}
	cleared := sessionCookieOf(t, rec)
	if cleared.Value != "" || cleared.MaxAge >= 0 {
		t.Fatalf("logout cookie not cleared: %+v", cleared)
	}

	// Bearer-token clients are exempt from the Origin guard. (A fresh
	// token: the cookie logout above already revoked the first one.)
	rec = httptest.NewRecorder()
	ts.handler.ServeHTTP(rec, signInRequest(signInBody, ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("second sign-in = %d %s", rec.Code, rec.Body.String())
	}
	var fresh struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &fresh); err != nil || fresh.Token == "" {
		t.Fatalf("second sign-in body = %q (%v)", rec.Body.String(), err)
	}
	r := httptest.NewRequest("POST", "/api/v1/auth/logout", nil)
	r.RemoteAddr = "127.0.0.1:1234"
	r.Header.Set("Authorization", "Bearer "+fresh.Token)
	r.Header.Set("Origin", "https://evil.example")
	rec = httptest.NewRecorder()
	ts.handler.ServeHTTP(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("bearer logout with foreign Origin = %d, want 200", rec.Code)
	}
	// Logout revoked the bearer token: reusing it now fails.
	r = httptest.NewRequest("GET", "/api/v1/auth/me", nil)
	r.RemoteAddr = "127.0.0.1:1234"
	r.Header.Set("Authorization", "Bearer "+fresh.Token)
	rec = httptest.NewRecorder()
	ts.handler.ServeHTTP(rec, r)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked bearer token = %d, want 401", rec.Code)
	}
}

func TestAccessCheckProbeMintsNothing(t *testing.T) {
	ts := cookieLoginServer(t)
	ts.server.accessSecret = "test-access-secret"
	ts.server.requireAccessKey = true
	handler := ts.server.Router()
	ts.guard.Wait()

	probe := func(key string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/api/v1/auth/access-check", nil)
		r.RemoteAddr = "127.0.0.1:1234"
		if key != "" {
			r.Header.Set("X-Nimbus-Access", key)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)
		ts.guard.Wait()
		return rec
	}

	rec := probe("test-access-secret")
	if rec.Code != http.StatusOK {
		t.Fatalf("access-check valid key = %d %s", rec.Code, rec.Body.String())
	}
	// No session token is minted and none appears in the body; the only
	// cookie set is the HttpOnly gate cookie, carrying a signed gate token
	// rather than the raw access secret.
	if strings.Contains(rec.Body.String(), "token") {
		t.Fatalf("access-check leaked a token in body: %s", rec.Body.String())
	}
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != gateCookieName || !cookies[0].HttpOnly {
		t.Fatalf("access-check cookies = %+v, want one HttpOnly gate cookie", cookies)
	}
	if cookies[0].Value == "test-access-secret" {
		t.Fatal("gate cookie stored the raw access secret")
	}
	if strings.Contains(cookies[0].Value, "test-access-secret") {
		t.Fatalf("gate cookie leaks raw access secret: %q", cookies[0].Value)
	}
	if !ts.svc.IsAccessUnlockToken(cookies[0].Value, "test-access-secret") {
		t.Fatal("gate cookie is not a valid signed access unlock token")
	}
	if want := int(ts.svc.UnlockTTL().Seconds()); cookies[0].MaxAge != want {
		t.Fatalf("gate cookie MaxAge = %d, want %d (unlock TTL cap)", cookies[0].MaxAge, want)
	}
	// And that gate cookie alone now satisfies the probe without re-issuing
	// a cookie (no sliding lifetime on every page load).
	r := httptest.NewRequest("GET", "/api/v1/auth/access-check", nil)
	r.RemoteAddr = "127.0.0.1:1234"
	r.AddCookie(cookies[0])
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("access-check with gate cookie = %d %s", rec.Code, rec.Body.String())
	}
	if got := rec.Result().Cookies(); len(got) != 0 {
		t.Fatalf("access-check slid gate cookie on valid signed cookie: %+v", got)
	}
	// Older raw-secret gate cookies are migrated to a signed token.
	legacy := &http.Cookie{Name: gateCookieName, Value: "test-access-secret"}
	r = httptest.NewRequest("GET", "/api/v1/auth/access-check", nil)
	r.RemoteAddr = "127.0.0.1:1234"
	r.AddCookie(legacy)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("access-check with legacy cookie = %d %s", rec.Code, rec.Body.String())
	}
	migrated := rec.Result().Cookies()
	if len(migrated) != 1 || migrated[0].Name != gateCookieName || migrated[0].Value == "test-access-secret" || !ts.svc.IsAccessUnlockToken(migrated[0].Value, "test-access-secret") {
		t.Fatalf("legacy gate cookie was not migrated: %+v", migrated)
	}
	if rec := probe("wrong"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("access-check wrong key = %d, want 401", rec.Code)
	}
	// Loopback probes also produce no #LOGIN / new-IP alerts (and the probe
	// handler itself never alerts, unlike /auth/resume).
	if got := ts.alertCount(); got != 0 {
		t.Fatalf("access-check produced %d alerts, want 0", got)
	}
}

func TestAccessGateTokenRevokedOnLogout(t *testing.T) {
	ts := cookieLoginServer(t)
	ts.server.accessSecret = "test-access-secret"
	ts.server.requireAccessKey = true
	handler := ts.server.Router()
	ts.guard.Wait()

	// Sign in through the gate using the raw access secret to get a session
	// cookie, and obtain the signed gate cookie from access-check.
	r := httptest.NewRequest("POST", "/api/v1/auth/sign-in", strings.NewReader(signInBody))
	r.RemoteAddr = "127.0.0.1:1234"
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Nimbus-Access", "test-access-secret")
	r.Header.Set("X-Nimbus-Session", "cookie")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("gated sign-in = %d %s", rec.Code, rec.Body.String())
	}
	session := sessionCookieOf(t, rec)

	r = httptest.NewRequest("GET", "/api/v1/auth/access-check", nil)
	r.RemoteAddr = "127.0.0.1:1234"
	r.Header.Set("X-Nimbus-Access", "test-access-secret")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("access-check = %d %s", rec.Code, rec.Body.String())
	}
	gateCookies := rec.Result().Cookies()
	if len(gateCookies) != 1 || gateCookies[0].Name != gateCookieName {
		t.Fatalf("expected signed gate cookie, got %+v", gateCookies)
	}
	gate := gateCookies[0]

	r = httptest.NewRequest("POST", "/api/v1/auth/logout", nil)
	r.RemoteAddr = "127.0.0.1:1234"
	r.AddCookie(session)
	r.AddCookie(gate)
	r.Header.Set("Origin", "http://example.com")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("logout = %d %s", rec.Code, rec.Body.String())
	}

	// The copied gate token is revoked server-side, not merely cleared from
	// the browser cookie jar.
	r = httptest.NewRequest("GET", "/api/v1/auth/access-check", nil)
	r.RemoteAddr = "127.0.0.1:1234"
	r.AddCookie(gate)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, r)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked gate token = %d, want 401", rec.Code)
	}
}

func TestURLCredentialsRejectedAndSessionCookieSatisfiesGate(t *testing.T) {
	ts := cookieLoginServer(t)
	ts.server.accessSecret = "test-access-secret"
	ts.server.requireAccessKey = true
	handler := ts.server.Router()

	// Sign in through the gate (header secret), cookie-only delivery.
	signIn := signInRequest(signInBody, "cookie")
	signIn.Header.Set("X-Nimbus-Access", "test-access-secret")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, signIn)
	if rec.Code != http.StatusOK {
		t.Fatalf("gated sign-in = %d %s", rec.Code, rec.Body.String())
	}
	cookie := sessionCookieOf(t, rec)

	me := func(mut func(*http.Request)) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/api/v1/auth/me", nil)
		r.RemoteAddr = "127.0.0.1:1234"
		mut(r)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)
		return rec
	}

	// Session cookie alone satisfies both gate and session auth — this is
	// what lets media URLs carry no credential at all.
	if rec := me(func(r *http.Request) { r.AddCookie(cookie) }); rec.Code != http.StatusOK {
		t.Fatalf("me with session cookie under gate = %d %s", rec.Code, rec.Body.String())
	}
	// ?token= is no longer accepted as a session credential.
	if rec := me(func(r *http.Request) { r.URL.RawQuery = "token=" + cookie.Value }); rec.Code != http.StatusUnauthorized {
		t.Fatalf("me with ?token= = %d, want 401", rec.Code)
	}
	// ?access= is no longer accepted as the gate credential.
	if rec := me(func(r *http.Request) { r.URL.RawQuery = "access=test-access-secret" }); rec.Code != http.StatusUnauthorized {
		t.Fatalf("me with ?access= = %d, want 401", rec.Code)
	}
}

func TestIPRateLimiterWindow(t *testing.T) {
	lim := newIPRateLimiter(3, time.Minute)
	now := time.Now()
	lim.now = func() time.Time { return now }
	for i := 1; i <= 3; i++ {
		if !lim.allow("203.0.113.7") {
			t.Fatalf("request %d within limit rejected", i)
		}
	}
	if lim.allow("203.0.113.7") {
		t.Fatal("request over limit allowed")
	}
	if !lim.allow("203.0.113.8") {
		t.Fatal("different IP rejected")
	}
	lim.now = func() time.Time { return now.Add(2 * time.Minute) }
	if !lim.allow("203.0.113.7") {
		t.Fatal("request after window rejected")
	}
}
