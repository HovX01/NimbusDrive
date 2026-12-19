package httpserver

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vrc/nimbus/internal/app"
	"github.com/vrc/nimbus/internal/domain"
	"github.com/vrc/nimbus/internal/store/sqlite"
)

type ipGuardTestServer struct {
	server  *Server
	handler http.Handler
	guard   *app.IPGuard
	svc     *app.Services
	alerts  *[]string
	mu      *sync.Mutex
}

// fakeTelegramAuth is a signed-in Telegram account for login handler tests:
// sign-in accepts code "12345" only.
type fakeTelegramAuth struct{ authorized bool }

func (f fakeTelegramAuth) SendCode(context.Context, string) (string, error) { return "hash", nil }
func (f fakeTelegramAuth) SignIn(_ context.Context, _, code, _, _ string) (domain.UserProfile, error) {
	if code != "12345" {
		return domain.UserProfile{}, domain.ErrUnauthorized
	}
	return domain.UserProfile{TelegramID: 42, Username: "vault"}, nil
}
func (f fakeTelegramAuth) CurrentUser(context.Context) (domain.UserProfile, error) {
	return domain.UserProfile{TelegramID: 42, Username: "vault"}, nil
}
func (f fakeTelegramAuth) DownloadAvatar(context.Context, io.Writer) error { return nil }
func (f fakeTelegramAuth) Logout(context.Context) error                    { return nil }
func (f fakeTelegramAuth) IsAuthorized(context.Context) (bool, error)      { return f.authorized, nil }

func newIPGuardTestServer(t *testing.T, mode app.IPGuardMode, allow, block []string) ipGuardTestServer {
	t.Helper()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "nimbus.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	alerts := []string{}
	notify := func(_ context.Context, text string) error {
		mu.Lock()
		defer mu.Unlock()
		alerts = append(alerts, text)
		return nil
	}
	guard := app.NewIPGuard(st, mode, allow, block, notify, "test", nil)
	// Drain async alert goroutines (which write MarkNotified) before closing
	// the store; TempDir cleanup runs after this (LIFO), so no goroutine can
	// race RemoveAll and recreate WAL files mid-delete.
	t.Cleanup(func() {
		guard.Wait()
		_ = st.Close()
	})
	svc := &app.Services{
		IPGuard:   guard,
		Nodes:     st,
		JWTSecret: []byte("test-jwt-secret-for-login-alerts"),
		JWTTTL:    time.Hour,
	}
	srv := New(svc, nil, "", "", true, "", "")
	return ipGuardTestServer{server: srv, handler: srv.Router(), guard: guard, svc: svc, alerts: &alerts, mu: &mu}
}

func (ts ipGuardTestServer) alertCount() int {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return len(*ts.alerts)
}

func (ts ipGuardTestServer) waitAlerts(t *testing.T, want int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if ts.alertCount() >= want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("expected at least %d alerts, got %d", want, ts.alertCount())
}

func doGuardRequest(handler http.Handler, method, path, remoteAddr string, headers map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, nil)
	r.RemoteAddr = remoteAddr
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, r)
	return rec
}

func TestIPGuardMonitorAlertsNewIPAndKeepsNormal(t *testing.T) {
	ts := newIPGuardTestServer(t, app.IPGuardMonitor, nil, nil)
	rec := doGuardRequest(ts.handler, "GET", "/api/v1/setup/status", "203.0.113.7:1234", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("monitor mode must keep new ip working: %d %s", rec.Code, rec.Body.String())
	}
	ts.waitAlerts(t, 1)
	ts.mu.Lock()
	text := (*ts.alerts)[0]
	ts.mu.Unlock()
	if !strings.Contains(text, "203.0.113.7") {
		t.Fatalf("alert missing ip: %q", text)
	}
	entries, err := ts.svc.ListIPGuardEntries(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Decision != domain.IPGuardPending {
		t.Fatalf("expected one pending entry, got %+v", entries)
	}
}

func TestIPGuardEnforceBlocksNewIPButNotHealth(t *testing.T) {
	ts := newIPGuardTestServer(t, app.IPGuardEnforce, nil, nil)
	rec := doGuardRequest(ts.handler, "GET", "/api/v1/setup/status", "203.0.113.8:1234", nil)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "ip_not_allowed") {
		t.Fatalf("enforce new ip = %d %s", rec.Code, rec.Body.String())
	}
	ts.waitAlerts(t, 1) // still reported so the owner can allow it
	rec = doGuardRequest(ts.handler, "GET", "/health", "203.0.113.8:1234", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("health must stay reachable, got %d", rec.Code)
	}
}

func TestIPGuardSpoofedForwardedForIsIgnored(t *testing.T) {
	// Env-allowlisted IP is 192.0.2.10. A direct internet peer claiming it via
	// X-Forwarded-For must NOT pass in enforce mode; the same claim arriving
	// via a trusted private proxy (Caddy-style) must pass.
	ts := newIPGuardTestServer(t, app.IPGuardEnforce, []string{"192.0.2.10"}, nil)

	rec := doGuardRequest(ts.handler, "GET", "/api/v1/setup/status", "203.0.113.99:1234", map[string]string{
		"X-Forwarded-For": "192.0.2.10",
	})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("spoofed xff from direct peer passed: %d %s", rec.Code, rec.Body.String())
	}
	rec = doGuardRequest(ts.handler, "GET", "/api/v1/setup/status", "172.18.0.5:1234", map[string]string{
		"X-Forwarded-For": "192.0.2.10",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("xff via trusted proxy should pass: %d %s", rec.Code, rec.Body.String())
	}
}

func TestIPGuardBlockedIPRejectedInMonitorMode(t *testing.T) {
	ts := newIPGuardTestServer(t, app.IPGuardMonitor, nil, nil)
	if _, err := ts.svc.CreateIPGuardEntry(context.Background(), "198.51.100.66", domain.IPGuardBlock, "scanner"); err != nil {
		t.Fatal(err)
	}
	rec := doGuardRequest(ts.handler, "GET", "/api/v1/setup/status", "198.51.100.66:1234", nil)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "ip_blocked") {
		t.Fatalf("blocked ip = %d %s", rec.Code, rec.Body.String())
	}
}

func TestIPGuardOutcomeRecordedFromMiddleware(t *testing.T) {
	// Successful call: entry shows success count + last status 200.
	ts := newIPGuardTestServer(t, app.IPGuardMonitor, nil, nil)
	rec := doGuardRequest(ts.handler, "GET", "/api/v1/setup/status", "203.0.113.7:1234", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	entries, err := ts.svc.ListIPGuardEntries(context.Background())
	if err != nil || len(entries) != 1 {
		t.Fatalf("entries = %+v err=%v", entries, err)
	}
	if entries[0].SuccessCount != 1 || entries[0].LastStatus != 200 {
		t.Fatalf("success outcome = %+v", entries[0])
	}
	// Guard-blocked call: failure counted with last status 403.
	ts2 := newIPGuardTestServer(t, app.IPGuardMonitor, nil, nil)
	if _, err := ts2.svc.CreateIPGuardEntry(context.Background(), "198.51.100.66", domain.IPGuardBlock, "scanner"); err != nil {
		t.Fatal(err)
	}
	rec = doGuardRequest(ts2.handler, "GET", "/api/v1/setup/status", "198.51.100.66:1234", nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("blocked status = %d", rec.Code)
	}
	entries, err = ts2.svc.ListIPGuardEntries(context.Background())
	if err != nil || len(entries) != 1 {
		t.Fatalf("entries = %+v err=%v", entries, err)
	}
	if entries[0].FailedCount != 1 || entries[0].LastStatus != 403 {
		t.Fatalf("blocked outcome = %+v", entries[0])
	}
}

func TestIPGuardAppliesScope(t *testing.T) {
	cases := []struct {
		method, path string
		want         bool
	}{
		{"GET", "/api/v1/files", true},
		{"POST", "/api/v1/auth/send-code", true},
		{"GET", "/api/v1/share/abc/download", false},
		{"GET", "/health", false},
		{"GET", "/", false},
		{"OPTIONS", "/api/v1/files", false},
	}
	for _, tc := range cases {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		if got := ipGuardApplies(r); got != tc.want {
			t.Errorf("%s %s: applies=%v want %v", tc.method, tc.path, got, tc.want)
		}
	}
}

func TestNewIPAlertIncludesHost(t *testing.T) {
	ts := newIPGuardTestServer(t, app.IPGuardMonitor, nil, nil)
	rec := doGuardRequest(ts.handler, "GET", "/api/v1/setup/status", "203.0.113.7:1234", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	ts.waitAlerts(t, 1)
	ts.mu.Lock()
	text := (*ts.alerts)[0]
	ts.mu.Unlock()
	if !strings.Contains(text, "http://example.com/api/v1/setup/status") { // Host from httptest
		t.Fatalf("alert missing host: %q", text)
	}
}

func TestTrustedProxySchemeAndHostInAlert(t *testing.T) {
	ts := newIPGuardTestServer(t, app.IPGuardMonitor, nil, nil)
	r := httptest.NewRequest("GET", "/api/v1/setup/status", nil)
	r.RemoteAddr = "172.18.0.5:1234" // trusted private proxy
	r.Header.Set("X-Forwarded-For", "203.0.113.7")
	r.Header.Set("X-Forwarded-Proto", "https")
	r.Host = "myhost.example.com"
	rec := httptest.NewRecorder()
	ts.handler.ServeHTTP(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	ts.waitAlerts(t, 1)
	ts.mu.Lock()
	text := (*ts.alerts)[0]
	ts.mu.Unlock()
	if !strings.Contains(text, "https://myhost.example.com/api/v1/setup/status") {
		t.Fatalf("alert missing trusted fwd host: %q", text)
	}
}

func TestLoginSuccessAlertsTelegramWithIP(t *testing.T) {
	ts := newIPGuardTestServer(t, app.IPGuardMonitor, nil, nil)
	ts.svc.TG = fakeTelegramAuth{authorized: true}

	session, err := ts.svc.IssueSessionToken(domain.UserProfile{TelegramID: 42, Username: "vault"})
	if err != nil {
		t.Fatal(err)
	}
	doLogin := func(method, path, remoteAddr, body string) *httptest.ResponseRecorder {
		var reader io.Reader
		if body != "" {
			reader = strings.NewReader(body)
		}
		r := httptest.NewRequest(method, path, reader)
		r.RemoteAddr = remoteAddr
		r.Header.Set("User-Agent", "login-test-agent")
		if strings.HasSuffix(path, "/auth/resume") {
			// Public mode still requires an existing gate/session
			// credential for resume.
			r.Header.Set("Authorization", "Bearer "+session)
		}
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		ts.handler.ServeHTTP(rec, r)
		ts.guard.Wait() // drain async new-IP + login alert goroutines
		return rec
	}
	loginAlerts := func() []string {
		ts.mu.Lock()
		defer ts.mu.Unlock()
		out := []string{}
		for _, text := range *ts.alerts {
			if strings.HasPrefix(text, "#LOGIN") {
				out = append(out, text)
			}
		}
		return out
	}

	// Session resume from a new IP: the existing once-per-IP #IPBLOCK
	// alert plus the new #LOGIN alert carrying the client IP.
	rec := doLogin("POST", "/api/v1/auth/resume", "203.0.113.7:1234", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("resume = %d %s", rec.Code, rec.Body.String())
	}
	if got := ts.alertCount(); got != 2 {
		t.Fatalf("alerts after first resume = %d, want 2 (new-ip + login)", got)
	}
	logins := loginAlerts()
	if len(logins) != 1 || !strings.Contains(logins[0], "IP: 203.0.113.7") ||
		!strings.Contains(logins[0], "Method: Session resume") || !strings.Contains(logins[0], "login-test-agent") {
		t.Fatalf("login alert content:\n%v", logins)
	}

	// Repeat resume from the same IP within minutes: deduped.
	if rec := doLogin("POST", "/api/v1/auth/resume", "203.0.113.7:1234", ""); rec.Code != http.StatusOK {
		t.Fatalf("second resume = %d %s", rec.Code, rec.Body.String())
	}
	if got := ts.alertCount(); got != 2 {
		t.Fatalf("alerts after repeat resume = %d, want still 2", got)
	}

	// Telegram sign-in from another new IP: new-ip + login alerts again.
	rec = doLogin("POST", "/api/v1/auth/sign-in", "198.51.100.9:1234",
		`{"phone":"+10000000000","code":"12345","phone_code_hash":"hash"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("sign-in = %d %s", rec.Code, rec.Body.String())
	}
	if got := ts.alertCount(); got != 4 {
		t.Fatalf("alerts after sign-in = %d, want 4", got)
	}
	if logins = loginAlerts(); len(logins) != 2 || !strings.Contains(logins[1], "Method: Telegram sign-in") ||
		!strings.Contains(logins[1], "IP: 198.51.100.9") {
		t.Fatalf("sign-in login alerts:\n%v", logins)
	}

	// Failed sign-in: new-IP alert only, never a #LOGIN alert.
	rec = doLogin("POST", "/api/v1/auth/sign-in", "203.0.113.8:1234",
		`{"phone":"+10000000000","code":"00000","phone_code_hash":"hash"}`)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad sign-in = %d %s", rec.Code, rec.Body.String())
	}
	if got := ts.alertCount(); got != 5 {
		t.Fatalf("alerts after failed sign-in = %d, want 5 (new-ip only)", got)
	}
	if logins = loginAlerts(); len(logins) != 2 {
		t.Fatalf("#LOGIN alerts after failed sign-in = %d, want 2:\n%v", len(logins), logins)
	}

	// Loopback logins are never reported.
	if rec := doLogin("POST", "/api/v1/auth/resume", "127.0.0.1:36234", ""); rec.Code != http.StatusOK {
		t.Fatalf("loopback resume = %d %s", rec.Code, rec.Body.String())
	}
	if got := ts.alertCount(); got != 5 {
		t.Fatalf("alerts after loopback login = %d, want still 5", got)
	}
}
