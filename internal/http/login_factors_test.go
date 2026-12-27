package httpserver

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base32"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/vrc/nimbus/internal/domain"
)

type memTOTPRepo struct {
	mu  sync.Mutex
	cfg domain.TOTPConfig
}

func (r *memTOTPRepo) GetTOTP(_ context.Context, id int64) (domain.TOTPConfig, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cfg.SecretEnc == "" || r.cfg.TelegramID != id {
		return domain.TOTPConfig{}, domain.ErrNotFound
	}
	return r.cfg, nil
}

func (r *memTOTPRepo) GetFirstTOTP(context.Context) (domain.TOTPConfig, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cfg.SecretEnc == "" {
		return domain.TOTPConfig{}, domain.ErrNotFound
	}
	return r.cfg, nil
}

func (r *memTOTPRepo) UpsertTOTP(_ context.Context, cfg domain.TOTPConfig) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cfg = cfg
	return nil
}

func (r *memTOTPRepo) SetTOTPLastStep(_ context.Context, id int64, step int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cfg.TelegramID != id || step <= r.cfg.LastStep {
		return domain.ErrConflict
	}
	r.cfg.LastStep = step
	return nil
}

func (r *memTOTPRepo) DeleteTOTP(context.Context, int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cfg = domain.TOTPConfig{}
	return nil
}

func (r *memTOTPRepo) HasTOTP(context.Context) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cfg.SecretEnc != "", nil
}

func (r *memTOTPRepo) resetLastStep(step int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cfg.LastStep = step
}

func testHOTP(secret []byte, counter uint64) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], counter)
	mac := hmac.New(sha1.New, secret)
	_, _ = mac.Write(msg[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	value := (uint32(sum[offset])&0x7f)<<24 |
		(uint32(sum[offset+1])&0xff)<<16 |
		(uint32(sum[offset+2])&0xff)<<8 |
		(uint32(sum[offset+3]) & 0xff)
	return fmt.Sprintf("%06d", value%1000000)
}

type factorTestEnv struct {
	ts      ipGuardTestServer
	repo    *memTOTPRepo
	handler http.Handler
	secret  []byte
	nowStep uint64
	seq     int
}

func newFactorTestEnv(t *testing.T) *factorTestEnv {
	t.Helper()
	ts := cookieLoginServer(t)
	repo := &memTOTPRepo{}
	ts.svc.TOTP = repo
	ts.server.accessSecret = "test-access-secret"
	ts.server.requireAccessKey = true
	handler := ts.server.Router()
	ts.guard.Wait()

	ctx := context.Background()
	profile := domain.UserProfile{TelegramID: 42, Username: "vault"}
	challengeID, secretB32, _, err := ts.svc.BeginTOTPEnrollment(ctx, profile)
	if err != nil {
		t.Fatal(err)
	}
	secret, err := base32.StdEncoding.DecodeString(secretB32)
	if err != nil {
		t.Fatal(err)
	}
	nowStep := uint64(time.Now().Unix() / 30)
	if err := ts.svc.ConfirmTOTPEnrollment(ctx, profile, challengeID, testHOTP(secret, nowStep)); err != nil {
		t.Fatal(err)
	}
	env := &factorTestEnv{ts: ts, repo: repo, handler: handler, secret: secret, nowStep: nowStep}
	t.Cleanup(ts.guard.Wait)
	return env
}

// nextIP returns a fresh client IP so the 10/min login rate limiter never
// interferes across subtests (and TOTP per-IP lockout state stays isolated).
func (e *factorTestEnv) nextIP() string {
	e.seq++
	return fmt.Sprintf("203.0.113.%d:1234", e.seq)
}

func (e *factorTestEnv) do(method, path string, body string, headers map[string]string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.RemoteAddr = e.nextIP()
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	for _, c := range cookies {
		r.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, r)
	return rec
}

func (e *factorTestEnv) accessGateCookie(t *testing.T) *http.Cookie {
	t.Helper()
	rec := e.do("GET", "/api/v1/auth/access-check", "", map[string]string{"X-Nimbus-Access": "test-access-secret"})
	if rec.Code != http.StatusOK {
		t.Fatalf("access-check = %d %s", rec.Code, rec.Body.String())
	}
	for _, c := range rec.Result().Cookies() {
		if c.Name == gateCookieName {
			return c
		}
	}
	t.Fatal("access-check did not set gate cookie")
	return nil
}

func TestTOTPRequiresAccessKeyAndMintsSession(t *testing.T) {
	env := newFactorTestEnv(t)
	code := testHOTP(env.secret, env.nowStep+1)
	body := `{"code":"` + code + `"}`
	const path = "/api/v1/auth/totp/verify"

	// No access key, wrong access key, session token in place of access key,
	// and passkey/TOTP-style unlock tokens are all rejected before TOTP runs.
	sessionTok, err := env.ts.svc.IssueSessionToken(domain.UserProfile{TelegramID: 42})
	if err != nil {
		t.Fatal(err)
	}
	factorTok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"pur": "unlock",
		"fac": "pk:some-credential",
		"tid": 42,
		"sub": "42",
		"exp": time.Now().Add(time.Hour).Unix(),
	}).SignedString(env.ts.svc.JWTSecret)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name    string
		headers map[string]string
		cookies []*http.Cookie
	}{
		{"no credential", nil, nil},
		{"wrong access header", map[string]string{"X-Nimbus-Access": "wrong-secret", "Origin": "http://example.com"}, nil},
		{"session cookie is not access key", map[string]string{"Origin": "http://example.com"}, []*http.Cookie{{Name: sessionCookieName, Value: sessionTok}}},
		{"passkey unlock token rejected", map[string]string{"X-Nimbus-Access": factorTok}, nil},
		{"wrong header not rescued by access cookie", map[string]string{"X-Nimbus-Access": "wrong-secret", "Origin": "http://example.com"}, []*http.Cookie{env.accessGateCookie(t)}},
	} {
		rec := env.do("POST", path, body, tc.headers, tc.cookies...)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s: status = %d, want 401 (%s)", tc.name, rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), `"token"`) {
			t.Fatalf("%s: minted a token on failure: %s", tc.name, rec.Body.String())
		}
		for _, c := range rec.Result().Cookies() {
			if c.Name == sessionCookieName && c.Value != "" {
				t.Fatalf("%s: set a session cookie on failure", tc.name)
			}
		}
	}

	// Cookie-authenticated TOTP requires same-origin (CSRF guard).
	gateCookie := env.accessGateCookie(t)
	rec := env.do("POST", path, body, map[string]string{"X-Nimbus-Session": "cookie"}, gateCookie)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("origin-less cookie TOTP = %d, want 401 (%s)", rec.Code, rec.Body.String())
	}

	// Access key verified, but wrong TOTP code is rejected and consumes nothing.
	rec = env.do("POST", path, `{"code":"000000"}`, map[string]string{"X-Nimbus-Access": "test-access-secret"})
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "invalid authenticator code") {
		t.Fatalf("wrong TOTP after access key = %d %s", rec.Code, rec.Body.String())
	}

	// Access key (header) + valid TOTP -> full session token in body (API client).
	rec = env.do("POST", path, body, map[string]string{"X-Nimbus-Access": "test-access-secret"})
	if rec.Code != http.StatusOK {
		t.Fatalf("access key + TOTP = %d %s", rec.Code, rec.Body.String())
	}
	var tokBody struct {
		Token string             `json:"token"`
		User  domain.UserProfile `json:"user"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &tokBody); err != nil || tokBody.Token == "" || tokBody.User.TelegramID != 42 {
		t.Fatalf("expected session token and user in body, got %s (%v)", rec.Body.String(), err)
	}
	// Session token passes both gate and session endpoints on its own.
	me := env.do("GET", "/api/v1/auth/me", "", map[string]string{"Authorization": "Bearer " + tokBody.Token})
	if me.Code != http.StatusOK {
		t.Fatalf("/auth/me with new session = %d %s", me.Code, me.Body.String())
	}

	// Cookie flow (web UI): access gate cookie + same-origin -> HttpOnly session
	// cookie, no token in body. Reuse code after resetting replay tracker.
	env.repo.resetLastStep(int64(env.nowStep))
	gateCookie = env.accessGateCookie(t)
	rec = env.do("POST", path, body, map[string]string{"X-Nimbus-Session": "cookie", "Origin": "http://example.com"}, gateCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("cookie TOTP login = %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), `"token"`) {
		t.Fatalf("cookie TOTP login leaked token in body: %s", rec.Body.String())
	}
	sessionCookie := sessionCookieOf(t, rec)
	if !sessionCookie.HttpOnly || sessionCookie.Value == "" {
		t.Fatalf("session cookie attrs wrong: %+v", sessionCookie)
	}
}

func TestResumeCannotBypassTOTP(t *testing.T) {
	env := newFactorTestEnv(t)

	// Access key header alone must not mint a session while TOTP is enabled.
	rec := env.do("POST", "/api/v1/auth/resume", "", map[string]string{"X-Nimbus-Access": "test-access-secret"})
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "authenticator code required") {
		t.Fatalf("gate-only resume with TOTP enabled = %d %s, want 401 authenticator code required", rec.Code, rec.Body.String())
	}

	// Valid gate cookie alone must not mint a session either.
	gateCookie := env.accessGateCookie(t)
	rec = env.do("POST", "/api/v1/auth/resume", "", nil, gateCookie)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("gate-cookie resume with TOTP enabled = %d %s", rec.Code, rec.Body.String())
	}

	// access-check reports totp_required for gate-only callers and false once
	// a valid session cookie is presented.
	var probe struct {
		TOTPRequired bool `json:"totp_required"`
	}
	if err := json.Unmarshal(env.do("GET", "/api/v1/auth/access-check", "", nil, gateCookie).Body.Bytes(), &probe); err != nil || !probe.TOTPRequired {
		t.Fatalf("access-check totp_required = %+v (%v), want true", probe, err)
	}
	sessionTok, err := env.ts.svc.IssueSessionToken(domain.UserProfile{TelegramID: 42})
	if err != nil {
		t.Fatal(err)
	}
	sessionCookie := &http.Cookie{Name: sessionCookieName, Value: sessionTok}
	if err := json.Unmarshal(env.do("GET", "/api/v1/auth/access-check", "", nil, sessionCookie).Body.Bytes(), &probe); err != nil || probe.TOTPRequired {
		t.Fatalf("access-check totp_required with session = %+v (%v), want false", probe, err)
	}

	// An existing valid session may revalidate via resume.
	rec = env.do("POST", "/api/v1/auth/resume", "", nil, sessionCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("session resume = %d %s", rec.Code, rec.Body.String())
	}

	// With TOTP disabled, access key alone can resume the Telegram session again.
	if err := env.repo.DeleteTOTP(context.Background(), 42); err != nil {
		t.Fatal(err)
	}
	rec = env.do("POST", "/api/v1/auth/resume", "", map[string]string{"X-Nimbus-Access": "test-access-secret"})
	if rec.Code != http.StatusOK {
		t.Fatalf("resume without TOTP = %d %s", rec.Code, rec.Body.String())
	}
}

func TestPasskeyLoginEndpointsOutsideGateAndForgedTokensRejected(t *testing.T) {
	ts := cookieLoginServer(t)
	ts.server.accessSecret = "test-access-secret"
	ts.server.requireAccessKey = true
	ts.svc.Passkeys = memPasskeyRepo{}
	handler := ts.server.Router()
	ts.guard.Wait()
	defer ts.guard.Wait()

	// Passkey options are reachable without the access key (passwordless start).
	r := httptest.NewRequest("POST", "/api/v1/auth/passkey/options", strings.NewReader("{}"))
	r.RemoteAddr = "203.0.113.200:1234"
	r.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("passkey options without access key = %d %s", rec.Code, rec.Body.String())
	}

	// Forged/invalid passkey assertion never sets a session or gate cookie.
	verify := httptest.NewRequest("POST", "/api/v1/auth/passkey/verify", strings.NewReader(`{"challenge_id":"bad","credential":{}}`))
	verify.RemoteAddr = "203.0.113.201:1234"
	verify.Header.Set("Content-Type", "application/json")
	verify.Header.Set("X-Nimbus-Session", "cookie")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, verify)
	if rec.Code == http.StatusOK {
		t.Fatalf("invalid passkey verify succeeded: %s", rec.Body.String())
	}
	for _, c := range rec.Result().Cookies() {
		if (c.Name == sessionCookieName || c.Name == gateCookieName) && c.Value != "" {
			t.Fatalf("failed passkey verify set cookie %s", c.Name)
		}
	}
}

type memPasskeyRepo struct{}

func (memPasskeyRepo) CreatePasskey(context.Context, domain.PasskeyCredential) error { return nil }
func (memPasskeyRepo) GetPasskey(context.Context, string) (domain.PasskeyCredential, error) {
	return domain.PasskeyCredential{}, domain.ErrNotFound
}
func (memPasskeyRepo) ListPasskeys(context.Context, int64) ([]domain.PasskeyCredential, error) {
	return nil, nil
}
func (memPasskeyRepo) UpdatePasskeyAfterLogin(context.Context, string, uint32, bool, time.Time) error {
	return nil
}
func (memPasskeyRepo) RenamePasskey(context.Context, int64, string, string) error { return nil }
func (memPasskeyRepo) DeletePasskey(context.Context, int64, string) error         { return nil }
func (memPasskeyRepo) CountPasskeys(context.Context) (int, error)                 { return 1, nil }
