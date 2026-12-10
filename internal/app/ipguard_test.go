package app

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vrc/nimbus/internal/domain"
)

type fakeIPGuardRepo struct {
	mu      sync.Mutex
	entries map[string]domain.IPGuardEntry // by id
	byAddr  map[string]string              // address -> id
	seq     int
}

func newFakeIPGuardRepo() *fakeIPGuardRepo {
	return &fakeIPGuardRepo{entries: map[string]domain.IPGuardEntry{}, byAddr: map[string]string{}}
}

func (f *fakeIPGuardRepo) ListIPGuardEntries(context.Context) ([]domain.IPGuardEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []domain.IPGuardEntry{}
	for _, e := range f.entries {
		out = append(out, e)
	}
	return out, nil
}

func (f *fakeIPGuardRepo) GetIPGuardEntry(_ context.Context, id string) (domain.IPGuardEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	e, ok := f.entries[id]
	if !ok {
		return domain.IPGuardEntry{}, domain.ErrNotFound
	}
	return e, nil
}

func (f *fakeIPGuardRepo) GetIPGuardByAddress(_ context.Context, address string) (domain.IPGuardEntry, error) {
	normalized, err := domain.NormalizeIPNetwork(address)
	if err != nil {
		return domain.IPGuardEntry{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	id, ok := f.byAddr[normalized]
	if !ok {
		return domain.IPGuardEntry{}, domain.ErrNotFound
	}
	return f.entries[id], nil
}

func (f *fakeIPGuardRepo) RecordIPSeen(_ context.Context, entry domain.IPGuardEntry) (domain.IPGuardEntry, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if id, ok := f.byAddr[entry.Address]; ok {
		e := f.entries[id]
		e.RequestCount++
		e.LastSeenAt = entry.LastSeenAt
		e.LastPath = entry.LastPath
		e.LastUserAgent = entry.LastUserAgent
		f.entries[id] = e
		return e, false, nil
	}
	f.seq++
	e := entry
	e.ID = fmt.Sprintf("id-%d", f.seq)
	if e.Decision == "" {
		e.Decision = domain.IPGuardPending
	}
	if e.RequestCount <= 0 {
		e.RequestCount = 1
	}
	f.entries[e.ID] = e
	f.byAddr[e.Address] = e.ID
	return e, true, nil
}

func (f *fakeIPGuardRepo) UpsertIPGuardEntry(_ context.Context, entry domain.IPGuardEntry) (domain.IPGuardEntry, error) {
	normalized, err := domain.NormalizeIPNetwork(entry.Address)
	if err != nil {
		return domain.IPGuardEntry{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if id, ok := f.byAddr[normalized]; ok {
		e := f.entries[id]
		e.Decision = entry.Decision
		e.Label = entry.Label
		f.entries[id] = e
		return e, nil
	}
	f.seq++
	e := entry
	e.Address = normalized
	e.ID = fmt.Sprintf("id-%d", f.seq)
	f.entries[e.ID] = e
	f.byAddr[normalized] = e.ID
	return e, nil
}

func (f *fakeIPGuardRepo) UpdateIPGuardEntry(_ context.Context, id string, decision domain.IPGuardDecision, label string) (domain.IPGuardEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	e, ok := f.entries[id]
	if !ok {
		return domain.IPGuardEntry{}, domain.ErrNotFound
	}
	e.Decision = decision
	e.Label = label
	f.entries[id] = e
	return e, nil
}

func (f *fakeIPGuardRepo) DeleteIPGuardEntry(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	e, ok := f.entries[id]
	if !ok {
		return domain.ErrNotFound
	}
	delete(f.entries, id)
	delete(f.byAddr, e.Address)
	return nil
}

func (f *fakeIPGuardRepo) MarkIPGuardNotified(_ context.Context, id string, at time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	e, ok := f.entries[id]
	if !ok {
		return domain.ErrNotFound
	}
	e.NotifiedAt = &at
	f.entries[id] = e
	return nil
}

type alertRecorder struct {
	mu    sync.Mutex
	texts []string
	err   error
}

func (a *alertRecorder) notify(_ context.Context, text string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.texts = append(a.texts, text)
	return a.err
}

func testGuard(mode IPGuardMode, repo domain.IPGuardRepository, allow, block []string, notify func(context.Context, string) error) *IPGuard {
	g := NewIPGuard(repo, mode, allow, block, notify, "test", nil)
	g.async = false // deterministic alerts in tests
	return g
}

func TestIPGuardMonitorNewIPAlertsOnceAndAllows(t *testing.T) {
	ctx := context.Background()
	repo := newFakeIPGuardRepo()
	alerts := &alertRecorder{}
	g := testGuard(IPGuardMonitor, repo, nil, nil, alerts.notify)

	check, err := g.Evaluate(ctx, "203.0.113.7", "POST /api/v1/auth/send-code", "test-agent")
	if err != nil {
		t.Fatal(err)
	}
	if !check.Allowed || !check.Pending {
		t.Fatalf("monitor new ip should be allowed+pending, got %+v", check)
	}
	if len(alerts.texts) != 1 {
		t.Fatalf("expected 1 alert, got %d: %v", len(alerts.texts), alerts.texts)
	}
	if !strings.Contains(alerts.texts[0], "203.0.113.7") {
		t.Fatalf("alert should contain ip: %q", alerts.texts[0])
	}
	g.Invalidate()
	if _, err := g.Evaluate(ctx, "203.0.113.7", "GET /api/v1/files", "test-agent"); err != nil {
		t.Fatal(err)
	}
	if len(alerts.texts) != 1 {
		t.Fatalf("existing ip must not alert again, got %d alerts", len(alerts.texts))
	}
	entries, _ := repo.ListIPGuardEntries(ctx)
	if len(entries) != 1 || entries[0].RequestCount != 2 {
		t.Fatalf("expected 1 entry with 2 requests, got %+v", entries)
	}
}

func TestIPGuardEnforceBlocksPendingUntilAllowed(t *testing.T) {
	ctx := context.Background()
	repo := newFakeIPGuardRepo()
	g := testGuard(IPGuardEnforce, repo, nil, nil, (&alertRecorder{}).notify)

	check, _ := g.Evaluate(ctx, "198.51.100.9", "GET /api/v1/files", "agent")
	if check.Allowed || !check.Pending {
		t.Fatalf("enforce new ip should be blocked+pending, got %+v", check)
	}
	svc := &Services{IPGuard: g}
	entry, err := svc.ListIPGuardEntries(ctx)
	if err != nil || len(entry) != 1 {
		t.Fatalf("list entries: %v %v", entry, err)
	}
	if _, err := svc.SetIPGuardDecision(ctx, entry[0].ID, domain.IPGuardAllow, "", true); err != nil {
		t.Fatal(err)
	}
	check, _ = g.Evaluate(ctx, "198.51.100.9", "GET /api/v1/files", "agent")
	if !check.Allowed || check.Pending {
		t.Fatalf("allowed ip should pass, got %+v", check)
	}
	if _, err := svc.SetIPGuardDecision(ctx, entry[0].ID, domain.IPGuardBlock, "", true); err != nil {
		t.Fatal(err)
	}
	check, _ = g.Evaluate(ctx, "198.51.100.9", "GET /api/v1/files", "agent")
	if check.Allowed || !check.Blocked {
		t.Fatalf("blocked ip should be rejected even after allow, got %+v", check)
	}
}

func TestIPGuardStaticListsAndLoopback(t *testing.T) {
	ctx := context.Background()
	repo := newFakeIPGuardRepo()
	alerts := &alertRecorder{}
	g := testGuard(IPGuardMonitor, repo, []string{"203.0.113.0/24"}, []string{"198.51.100.23"}, alerts.notify)

	check, _ := g.Evaluate(ctx, "203.0.113.55", "GET /api/v1/files", "agent")
	if !check.Allowed || check.Pending {
		t.Fatalf("env allowlist should pass silently, got %+v", check)
	}
	check, _ = g.Evaluate(ctx, "198.51.100.23", "GET /api/v1/files", "agent")
	if check.Allowed || !check.Blocked {
		t.Fatalf("env blocklist should block in monitor mode, got %+v", check)
	}
	check, _ = g.Evaluate(ctx, "127.0.0.1", "GET /api/v1/files", "agent")
	if !check.Allowed {
		t.Fatalf("loopback must always pass, got %+v", check)
	}
	if len(alerts.texts) != 0 {
		t.Fatalf("no alerts expected for static/loopback, got %v", alerts.texts)
	}
	entries, _ := repo.ListIPGuardEntries(ctx)
	if len(entries) != 0 {
		t.Fatalf("static/loopback ips should not be recorded, got %+v", entries)
	}
}

func TestIPGuardCIDREntryCoversIP(t *testing.T) {
	ctx := context.Background()
	repo := newFakeIPGuardRepo()
	svc := &Services{IPGuard: testGuard(IPGuardEnforce, repo, nil, nil, (&alertRecorder{}).notify)}
	if _, err := svc.CreateIPGuardEntry(ctx, "192.168.7.0/24", domain.IPGuardAllow, "home lan"); err != nil {
		t.Fatal(err)
	}
	check, _ := svc.IPGuard.Evaluate(ctx, "192.168.7.42", "GET /api/v1/files", "agent")
	if !check.Allowed || check.Entry == nil || check.Entry.Address != "192.168.7.0/24" {
		t.Fatalf("cidr allow should cover host ip, got %+v", check)
	}
}

func TestIPGuardAlertBudgetAndRetrySuppression(t *testing.T) {
	ctx := context.Background()
	repo := newFakeIPGuardRepo()
	alerts := &alertRecorder{}
	g := testGuard(IPGuardMonitor, repo, nil, nil, alerts.notify)
	for i := 0; i < 40; i++ {
		ip := fmt.Sprintf("203.0.%d.1", i)
		if _, err := g.Evaluate(ctx, ip, "GET /api/v1/files", "scanner"); err != nil {
			t.Fatal(err)
		}
	}
	if len(alerts.texts) > ipGuardAlertLimit {
		t.Fatalf("alert budget exceeded: %d alerts", len(alerts.texts))
	}
	if len(alerts.texts) != ipGuardAlertLimit {
		t.Fatalf("expected budget of %d alerts, got %d", ipGuardAlertLimit, len(alerts.texts))
	}
}

func TestIPGuardManagementValidation(t *testing.T) {
	ctx := context.Background()
	svc := &Services{IPGuard: testGuard(IPGuardMonitor, newFakeIPGuardRepo(), nil, nil, nil)}
	if _, err := svc.CreateIPGuardEntry(ctx, "not-an-ip", domain.IPGuardAllow, ""); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("bad ip should be validation error, got %v", err)
	}
	if _, err := svc.CreateIPGuardEntry(ctx, "203.0.113.1", domain.IPGuardPending, ""); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("pending cannot be set manually, got %v", err)
	}
	if _, err := svc.AllowCurrentIP(ctx, "127.0.0.1", ""); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("loopback allow-current should be validation error, got %v", err)
	}
	if err := svc.SendIPGuardTestAlert(ctx); !errors.Is(err, domain.ErrNotConfigured) {
		t.Fatalf("test alert without notifier should be not-configured, got %v", err)
	}
	entry, err := svc.AllowCurrentIP(ctx, "203.0.113.77", "travel")
	if err != nil {
		t.Fatal(err)
	}
	if entry.Address != "203.0.113.77" || entry.Decision != domain.IPGuardAllow {
		t.Fatalf("allow-current entry = %+v", entry)
	}
}

func TestResolveClientIPTrustedProxyRules(t *testing.T) {
	tests := []struct {
		name       string
		remoteAddr string
		headers    map[string]string
		trusted    []string
		want       string
	}{
		{name: "direct peer ignores spoofed xff", remoteAddr: "203.0.113.7:1234", headers: map[string]string{"X-Forwarded-For": "192.0.2.1"}, want: "203.0.113.7"},
		{name: "private proxy uses xff", remoteAddr: "172.18.0.5:1234", headers: map[string]string{"X-Forwarded-For": "203.0.113.7"}, want: "203.0.113.7"},
		{name: "chain walks to first untrusted", remoteAddr: "127.0.0.1:1234", headers: map[string]string{"X-Forwarded-For": "198.51.100.1, 172.18.0.9, 10.0.0.2"}, want: "198.51.100.1"},
		{name: "all trusted chain uses leftmost", remoteAddr: "127.0.0.1:1234", headers: map[string]string{"X-Forwarded-For": "192.168.1.10, 10.0.0.2"}, want: "192.168.1.10"},
		{name: "x-real-ip fallback via trusted proxy", remoteAddr: "127.0.0.1:1234", headers: map[string]string{"X-Real-IP": "203.0.113.9"}, want: "203.0.113.9"},
		{name: "custom trusted list narrows defaults", remoteAddr: "172.18.0.5:1234", headers: map[string]string{"X-Forwarded-For": "203.0.113.7"}, trusted: []string{"127.0.0.1"}, want: "172.18.0.5"},
		{name: "ipv6 direct", remoteAddr: "[2001:db8::1]:443", want: "2001:db8::1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/api/v1/files", nil)
			r.RemoteAddr = tt.remoteAddr
			for k, v := range tt.headers {
				r.Header.Set(k, v)
			}
			trusted := ParseTrustedProxies(tt.trusted)
			if tt.trusted == nil {
				trusted = nil // ResolveClientIP applies defaults
			}
			if got := ResolveClientIP(r, trusted); got != tt.want {
				t.Fatalf("ResolveClientIP = %q, want %q", got, tt.want)
			}
		})
	}
}
