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
	mu          sync.Mutex
	entries     map[string]domain.IPGuardEntry // by id
	byAddr      map[string]string              // address -> id
	seq         int
	settings    domain.IPGuardSettings
	hasSettings bool
}

func (f *fakeIPGuardRepo) GetIPGuardSettings(context.Context) (domain.IPGuardSettings, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.hasSettings {
		return domain.IPGuardSettings{}, domain.ErrNotFound
	}
	return f.settings, nil
}

func (f *fakeIPGuardRepo) SaveIPGuardSettings(_ context.Context, s domain.IPGuardSettings) (domain.IPGuardSettings, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.settings = s
	f.hasSettings = true
	return s, nil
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

func (f *fakeIPGuardRepo) UpdateIPGuardGeo(_ context.Context, id string, geo domain.IPGeoInfo) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	e, ok := f.entries[id]
	if !ok {
		return domain.ErrNotFound
	}
	e.CountryCode = geo.CountryCode
	e.CountryName = geo.CountryName
	e.Region = geo.Region
	e.City = geo.City
	e.ASN = geo.ASN
	e.ASNOrg = geo.ASNOrg
	f.entries[id] = e
	// Keep the by-address view consistent (same struct value).
	return nil
}

func (f *fakeIPGuardRepo) UpdateIPGuardOutcome(_ context.Context, address string, status int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	id, ok := f.byAddr[address]
	if !ok {
		return domain.ErrNotFound
	}
	e := f.entries[id]
	if status < 400 {
		e.SuccessCount++
	} else {
		e.FailedCount++
	}
	e.LastStatus = status
	f.entries[id] = e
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

func TestIPGuardConcurrentSettingsAndEvaluate(t *testing.T) {
	ctx := context.Background()
	repo := newFakeIPGuardRepo()
	g := testGuard(IPGuardMonitor, repo, nil, nil, nil)

	var wg sync.WaitGroup
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				_ = g.Enabled()
				_ = g.CurrentTrustedProxies()
				ip := fmt.Sprintf("203.0.113.%d", (w+i)%5)
				if _, err := g.Evaluate(ctx, ip, "GET /api/v1/files", "test"); err != nil {
					t.Errorf("evaluate %s: %v", ip, err)
					return
				}
				g.RecordOutcome(ctx, ip, 200)
			}
		}(w)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			g.ApplyPersistedSettings(domain.IPGuardSettings{Mode: string(IPGuardEnforce)})
			_ = g.CurrentMode()
			_ = g.Enabled()
			g.ApplyPersistedSettings(domain.IPGuardSettings{Mode: string(IPGuardMonitor)})
		}
	}()
	wg.Wait()

	if g.CurrentMode() != IPGuardMonitor {
		t.Fatalf("final mode = %q, want monitor", g.CurrentMode())
	}
}

func TestIPGuardUISettingsOverrideEnvAndReset(t *testing.T) {
	ctx := context.Background()
	repo := newFakeIPGuardRepo()
	guard := NewIPGuard(repo, IPGuardMonitor, nil, nil, nil, "test", []string{"127.0.0.1"})
	guard.async = false
	svc := &Services{IPGuard: guard}

	mode := "enforce"
	proxies := []string{"10.0.0.0/8", "10.0.0.0/8", "192.168.9.9/24"}
	if _, err := svc.UpdateIPGuardSettings(ctx, IPGuardSettingsUpdate{Mode: &mode, TrustedProxies: &proxies}); err != nil {
		t.Fatal(err)
	}
	status, err := svc.IPGuardStatus(ctx, "203.0.113.1")
	if err != nil {
		t.Fatal(err)
	}
	if status.Mode != IPGuardEnforce || status.ModeSource != "ui" {
		t.Fatalf("status mode = %q source=%q", status.Mode, status.ModeSource)
	}
	if status.TrustedProxiesSource != "ui" || len(status.TrustedProxies) != 2 {
		t.Fatalf("status trusted = %v source=%q (want deduped UI list)", status.TrustedProxies, status.TrustedProxiesSource)
	}
	// Effective immediately: new pending IP is blocked in enforce mode.
	check, _ := guard.Evaluate(ctx, "203.0.113.55", "GET /api/v1/files", "agent")
	if check.Allowed || !check.Pending {
		t.Fatalf("enforce via ui should block pending, got %+v", check)
	}
	// Trusted proxies from UI: 10.x proxy honored, 172.x (default) no longer.
	r1 := httptest.NewRequest("GET", "/api/v1/files", nil)
	r1.RemoteAddr = "10.1.2.3:9000"
	r1.Header.Set("X-Forwarded-For", "203.0.113.1")
	if got := ResolveClientIP(r1, guard.CurrentTrustedProxies()); got != "203.0.113.1" {
		t.Fatalf("ui-trusted proxy xff = %q", got)
	}
	r2 := httptest.NewRequest("GET", "/api/v1/files", nil)
	r2.RemoteAddr = "172.18.0.5:9000"
	r2.Header.Set("X-Forwarded-For", "203.0.113.1")
	if got := ResolveClientIP(r2, guard.CurrentTrustedProxies()); got != "172.18.0.5" {
		t.Fatalf("removed proxy should no longer be trusted, got %q", got)
	}

	// Validation failures leave settings untouched.
	badMode := "yolo"
	if _, err := svc.UpdateIPGuardSettings(ctx, IPGuardSettingsUpdate{Mode: &badMode}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("bad mode err = %v", err)
	}
	badProxies := []string{"999.1.1.1"}
	if _, err := svc.UpdateIPGuardSettings(ctx, IPGuardSettingsUpdate{TrustedProxies: &badProxies}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("bad proxy err = %v", err)
	}
	if guard.CurrentMode() != IPGuardEnforce {
		t.Fatal("failed update must not change mode")
	}

	// Explicit empty trusted list = trust nobody (non-nil).
	empty := []string{}
	if _, err := svc.UpdateIPGuardSettings(ctx, IPGuardSettingsUpdate{TrustedProxies: &empty}); err != nil {
		t.Fatal(err)
	}
	if got := guard.CurrentTrustedProxies(); got == nil || len(got) != 0 {
		t.Fatalf("explicit empty trusted list = %v (want non-nil empty)", got)
	}
	r3 := httptest.NewRequest("GET", "/api/v1/files", nil)
	r3.RemoteAddr = "127.0.0.1:9000"
	r3.Header.Set("X-Forwarded-For", "203.0.113.1")
	if got := ResolveClientIP(r3, guard.CurrentTrustedProxies()); got != "127.0.0.1" {
		t.Fatalf("trust-nobody should ignore xff, got %q", got)
	}

	// Reset returns to env defaults (monitor + 127.0.0.1).
	if _, err := svc.UpdateIPGuardSettings(ctx, IPGuardSettingsUpdate{Reset: true}); err != nil {
		t.Fatal(err)
	}
	status, _ = svc.IPGuardStatus(ctx, "203.0.113.1")
	if status.Mode != IPGuardMonitor || status.ModeSource != "environment" {
		t.Fatalf("after reset mode = %q source=%q", status.Mode, status.ModeSource)
	}
	if len(status.EnvTrustedProxies) != 1 || status.TrustedProxiesSource != "environment" {
		t.Fatalf("after reset trusted = %v source=%q env=%v", status.TrustedProxies, status.TrustedProxiesSource, status.EnvTrustedProxies)
	}
}

func TestIPGuardGeoLookupStoredBackfilledAndAlerted(t *testing.T) {
	ctx := context.Background()
	repo := newFakeIPGuardRepo()
	alerts := &alertRecorder{}
	calls := 0
	g := testGuard(IPGuardMonitor, repo, nil, nil, alerts.notify)
	g.GeoLookup = func(_ context.Context, ip string) (domain.IPGeoInfo, bool) {
		calls++
		if ip == "203.0.113.7" {
			return domain.IPGeoInfo{CountryCode: "US", CountryName: "United States", Region: "California", City: "Mountain View", ASN: "AS15169", ASNOrg: "Google LLC"}, true
		}
		return domain.IPGeoInfo{}, false
	}
	check, err := g.Evaluate(ctx, "203.0.113.7", "GET /api/v1/files", "agent")
	if err != nil {
		t.Fatal(err)
	}
	if check.Entry == nil || check.Entry.City != "Mountain View" || check.Entry.ASN != "AS15169" {
		t.Fatalf("geo not stored on new entry: %+v", check.Entry)
	}
	if len(alerts.texts) != 1 || !strings.Contains(alerts.texts[0], "Mountain View") || !strings.Contains(alerts.texts[0], "AS15169 Google LLC") {
		t.Fatalf("alert should include location+asn: %v", alerts.texts)
	}
	// Private IPs are never looked up.
	if _, err := g.Evaluate(ctx, "192.168.1.9", "GET /api/v1/files", "agent"); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("geo lookup calls = %d, want 1 (private skipped)", calls)
	}
	// Backfill: entry created before geo existed gets filled on next sighting.
	repo2 := newFakeIPGuardRepo()
	g2 := testGuard(IPGuardMonitor, repo2, nil, nil, alerts.notify)
	if _, _, err := repo2.RecordIPSeen(ctx, domain.IPGuardEntry{Address: "203.0.113.7", Decision: domain.IPGuardPending, LastSeenAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	g2.GeoLookup = g.GeoLookup
	check, err = g2.Evaluate(ctx, "203.0.113.7", "GET /api/v1/files", "agent")
	if err != nil {
		t.Fatal(err)
	}
	if check.Entry == nil || check.Entry.CountryCode != "US" {
		t.Fatalf("geo backfill failed: %+v", check.Entry)
	}
	stored, _ := repo2.GetIPGuardByAddress(ctx, "203.0.113.7")
	if stored.ASNOrg != "Google LLC" {
		t.Fatalf("backfilled geo not persisted: %+v", stored)
	}
	// Status exposes current-IP geo.
	svc := &Services{IPGuard: g}
	status, err := svc.IPGuardStatus(ctx, "203.0.113.7")
	if err != nil {
		t.Fatal(err)
	}
	if !status.GeoReady || status.CurrentGeo == nil || status.CurrentGeo.City != "Mountain View" {
		t.Fatalf("status geo = %+v ready=%v", status.CurrentGeo, status.GeoReady)
	}
}

func TestIPGuardOutcomeThrottleAndBackfillAll(t *testing.T) {
	ctx := context.Background()
	repo := newFakeIPGuardRepo()
	g := testGuard(IPGuardMonitor, repo, nil, nil, (&alertRecorder{}).notify)
	// Seed two entries without geo (pre-database sightings).
	for _, ip := range []string{"203.0.113.7", "198.51.100.9"} {
		if _, _, err := repo.RecordIPSeen(ctx, domain.IPGuardEntry{Address: ip, Decision: domain.IPGuardPending, LastSeenAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	g.GeoLookup = func(_ context.Context, ip string) (domain.IPGeoInfo, bool) {
		return domain.IPGeoInfo{CountryCode: "US", CountryName: "United States", City: "Mountain View", ASN: "AS15169", ASNOrg: "Google LLC"}, true
	}
	svc := &Services{IPGuard: g}
	updated, err := svc.BackfillIPGuardGeo(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if updated != 2 {
		t.Fatalf("backfilled %d entries, want 2", updated)
	}
	// Idempotent: second pass finds nothing missing.
	if again, _ := svc.BackfillIPGuardGeo(ctx); again != 0 {
		t.Fatalf("second backfill updated %d, want 0", again)
	}
	// Outcome: first 200 records, identical repeat within throttle is sampled,
	// a status change always records.
	g.RecordOutcome(ctx, "203.0.113.7", 200)
	g.RecordOutcome(ctx, "203.0.113.7", 200)
	g.RecordOutcome(ctx, "203.0.113.7", 401)
	g.RecordOutcome(ctx, "203.0.113.7", 403)
	// Unknown/CIDR-covered addresses are silent no-ops (no panic, no error path).
	g.RecordOutcome(ctx, "192.0.2.123", 200)
	entry, err := repo.GetIPGuardByAddress(ctx, "203.0.113.7")
	if err != nil {
		t.Fatal(err)
	}
	if entry.SuccessCount != 1 || entry.FailedCount != 2 || entry.LastStatus != 403 {
		t.Fatalf("outcome = ok:%d failed:%d last:%d, want 1/2/403", entry.SuccessCount, entry.FailedCount, entry.LastStatus)
	}
	if entry.City != "Mountain View" {
		t.Fatalf("geo lost after outcome updates: %+v", entry)
	}
}

func TestIPGuardFailureBurstAlertAndSuccessfulOnlyList(t *testing.T) {
	ctx := context.Background()
	repo := newFakeIPGuardRepo()
	alerts := &alertRecorder{}
	g := testGuard(IPGuardMonitor, repo, nil, nil, alerts.notify)
	svc := &Services{IPGuard: g}
	// Failed-only sighting + a legacy entry with no recorded outcome.
	if _, _, err := repo.RecordIPSeen(ctx, domain.IPGuardEntry{Address: "198.51.100.77", Decision: domain.IPGuardPending, LastSeenAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := repo.RecordIPSeen(ctx, domain.IPGuardEntry{Address: "203.0.113.200", Decision: domain.IPGuardPending, LastSeenAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10; i++ {
		g.RecordOutcome(ctx, "198.51.100.77", 401)
	}
	if len(alerts.texts) != 1 {
		t.Fatalf("failure burst alerts = %d, want 1: %v", len(alerts.texts), alerts.texts)
	}
	if !strings.Contains(alerts.texts[0], "198.51.100.77") || !strings.Contains(alerts.texts[0], "401") {
		t.Fatalf("failure alert content: %q", alerts.texts[0])
	}
	// More failures within the hour: no repeat alert.
	for i := 0; i < 5; i++ {
		g.RecordOutcome(ctx, "198.51.100.77", 401)
	}
	if len(alerts.texts) != 1 {
		t.Fatalf("repeat failure alerts = %d, want still 1", len(alerts.texts))
	}
	// List is successful-only: failed-only entry hidden, legacy entry shown.
	status, err := svc.IPGuardStatus(ctx, "203.0.113.1")
	if err != nil {
		t.Fatal(err)
	}
	if len(status.Entries) != 1 || status.Entries[0].Address != "203.0.113.200" {
		t.Fatalf("visible entries = %+v, want only legacy 203.0.113.200", status.Entries)
	}
	// One success makes the failed-only IP appear in the list.
	g.RecordOutcome(ctx, "198.51.100.77", 200)
	status, err = svc.IPGuardStatus(ctx, "203.0.113.1")
	if err != nil {
		t.Fatal(err)
	}
	if len(status.Entries) != 2 {
		t.Fatalf("visible entries after success = %+v, want 2", status.Entries)
	}
}

func TestIPGuardAlertDestUIOverrideAndReset(t *testing.T) {
	ctx := context.Background()
	repo := newFakeIPGuardRepo()
	guard := NewIPGuard(repo, IPGuardMonitor, nil, nil, nil, "test", nil, IPAlertDestStorage)
	svc := &Services{IPGuard: guard}
	if got := guard.CurrentAlertDest(); got != IPAlertDestStorage {
		t.Fatalf("env dest = %q, want storage", got)
	}
	custom := IPAlertDestCustom
	chatID := int64(-1001234567890)
	if _, err := svc.UpdateIPGuardSettings(ctx, IPGuardSettingsUpdate{AlertDest: &custom, AlertChatID: &chatID}); err != nil {
		t.Fatal(err)
	}
	status, err := svc.IPGuardStatus(ctx, "203.0.113.1")
	if err != nil {
		t.Fatal(err)
	}
	if status.AlertDest != IPAlertDestCustom || status.AlertDestSource != "ui" || status.AlertChatID != chatID {
		t.Fatalf("status dest = %q source=%q chat=%d", status.AlertDest, status.AlertDestSource, status.AlertChatID)
	}
	if status.AlertChannel != "telegram custom group" {
		t.Fatalf("alert channel label = %q", status.AlertChannel)
	}
	// Invalid dest rejected.
	bad := "carrier-pigeon"
	if _, err := svc.UpdateIPGuardSettings(ctx, IPGuardSettingsUpdate{AlertDest: &bad}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("bad dest err = %v", err)
	}
	// Reset clears back to env default (storage).
	if _, err := svc.UpdateIPGuardSettings(ctx, IPGuardSettingsUpdate{Reset: true}); err != nil {
		t.Fatal(err)
	}
	status, _ = svc.IPGuardStatus(ctx, "203.0.113.1")
	if status.AlertDest != IPAlertDestStorage || status.AlertDestSource != "environment" || status.AlertChatID != 0 {
		t.Fatalf("after reset dest = %q source=%q chat=%d", status.AlertDest, status.AlertDestSource, status.AlertChatID)
	}
	if status.AlertChannel != "telegram storage channel" {
		t.Fatalf("channel label after reset = %q", status.AlertChannel)
	}
}

func TestIPGuardAlertChannelLabelNeverClaimsStorageFallbackForUnconfiguredBotOrCustom(t *testing.T) {
	repo := newFakeIPGuardRepo()
	guard := NewIPGuard(repo, IPGuardMonitor, nil, nil, nil, "test", nil, IPAlertDestBot)
	if got := guard.CurrentAlertChannelLabel(); got != "telegram bot (not configured)" {
		t.Fatalf("unconfigured bot label = %q", got)
	}
	svc := &Services{IPGuard: guard}
	custom := IPAlertDestCustom
	if _, err := svc.UpdateIPGuardSettings(context.Background(), IPGuardSettingsUpdate{AlertDest: &custom}); err != nil {
		t.Fatal(err)
	}
	if got := guard.CurrentAlertChannelLabel(); got != "telegram custom group (not configured)" {
		t.Fatalf("unconfigured custom label = %q", got)
	}
	status, err := svc.IPGuardStatus(context.Background(), "203.0.113.1")
	if err != nil {
		t.Fatal(err)
	}
	if status.AlertChannel != "telegram custom group (not configured)" {
		t.Fatalf("status alert channel = %q", status.AlertChannel)
	}
}

func TestLoginSuccessAlertContentThrottleAndExpiry(t *testing.T) {
	repo := newFakeIPGuardRepo()
	alerts := &alertRecorder{}
	g := testGuard(IPGuardMonitor, repo, nil, nil, alerts.notify)
	now := time.Date(2026, 12, 10, 3, 0, 0, 0, time.UTC)
	g.now = func() time.Time { return now }
	g.GeoLookup = func(_ context.Context, ip string) (domain.IPGeoInfo, bool) {
		if ip == "203.0.113.7" {
			return domain.IPGeoInfo{CountryCode: "US", CountryName: "United States", Region: "California", City: "Mountain View", ASN: "AS15169", ASNOrg: "Google LLC"}, true
		}
		return domain.IPGeoInfo{}, false
	}

	g.NotifyLoginSuccess(LoginMethodPasskey, "203.0.113.7", "test-agent")
	if len(alerts.texts) != 1 {
		t.Fatalf("alerts = %d, want 1: %v", len(alerts.texts), alerts.texts)
	}
	text := alerts.texts[0]
	for _, want := range []string{"#LOGIN", "Nimbus login success", "Method: Passkey", "IP: 203.0.113.7",
		"Time: 2026-12-10 10:00:00 ICT (UTC+7)", "Mountain View", "AS15169 Google LLC", "test-agent"} {
		if !strings.Contains(text, want) {
			t.Fatalf("login alert missing %q:\n%s", want, text)
		}
	}

	// Same IP, different method within the throttle window: deduped (one
	// sign-in often mints a passkey unlock and then a session token).
	g.NotifyLoginSuccess(LoginMethodSessionResume, "203.0.113.7", "test-agent")
	if len(alerts.texts) != 1 {
		t.Fatalf("alerts after throttled repeat = %d, want 1", len(alerts.texts))
	}
	// A different IP is a different login: reported.
	g.NotifyLoginSuccess(LoginMethodTOTP, "198.51.100.9", "test-agent")
	if len(alerts.texts) != 2 {
		t.Fatalf("alerts after new ip = %d, want 2", len(alerts.texts))
	}
	// After the throttle window the same IP reports again.
	now = now.Add(ipGuardLoginAlertThrottle + time.Minute)
	g.NotifyLoginSuccess(LoginMethodSessionResume, "203.0.113.7", "test-agent")
	if len(alerts.texts) != 3 {
		t.Fatalf("alerts after throttle expiry = %d, want 3", len(alerts.texts))
	}
}

func TestLoginSuccessAlertSkippedForLoopbackOffInvalidAndNoNotifier(t *testing.T) {
	alerts := &alertRecorder{}
	g := testGuard(IPGuardMonitor, newFakeIPGuardRepo(), nil, nil, alerts.notify)
	for _, ip := range []string{"127.0.0.1", "::1", "not-an-ip", "", "203.0.113.7/32"} {
		g.NotifyLoginSuccess(LoginMethodPasskey, ip, "agent")
	}
	if len(alerts.texts) != 0 {
		t.Fatalf("loopback/invalid login alerts sent: %v", alerts.texts)
	}
	// Mode off is the kill switch for login alerts too.
	off := testGuard(IPGuardOff, newFakeIPGuardRepo(), nil, nil, alerts.notify)
	off.NotifyLoginSuccess(LoginMethodPasskey, "203.0.113.7", "agent")
	if len(alerts.texts) != 0 {
		t.Fatalf("login alert sent while guard off: %v", alerts.texts)
	}
	// Nil guard, nil services guard, and a guard without a notifier are
	// silent no-ops (no panic).
	var nilGuard *IPGuard
	nilGuard.NotifyLoginSuccess(LoginMethodPasskey, "203.0.113.7", "agent")
	(&Services{}).AlertLoginSuccess(LoginMethodPasskey, "203.0.113.7", "agent")
	testGuard(IPGuardMonitor, newFakeIPGuardRepo(), nil, nil, nil).
		NotifyLoginSuccess(LoginMethodPasskey, "203.0.113.7", "agent")
}

func TestLoginSuccessAlertSharesHourlyBudget(t *testing.T) {
	alerts := &alertRecorder{}
	g := testGuard(IPGuardMonitor, newFakeIPGuardRepo(), nil, nil, alerts.notify)
	for i := 0; i < ipGuardAlertLimit+1; i++ {
		g.NotifyLoginSuccess(LoginMethodSessionResume, fmt.Sprintf("203.0.%d.1", i), "agent")
	}
	if len(alerts.texts) != ipGuardAlertLimit {
		t.Fatalf("login alerts = %d, want shared budget %d", len(alerts.texts), ipGuardAlertLimit)
	}
}

func TestRequestURL(t *testing.T) {
	cases := []struct {
		name, method, target, host, xfp string
		trust                           bool
		want                            string
	}{
		{"plain", "GET", "/api/v1/files", "example.com", "", false, "GET http://example.com/api/v1/files"},
		{"drops query", "POST", "/abc?token=secret", "abc.com", "", false, "POST http://abc.com/abc"},
		{"forwarded ignored", "GET", "/x", "abc.com", "https", false, "GET http://abc.com/x"},
		{"forwarded trusted", "GET", "/x", "abc.com", "https", true, "GET https://abc.com/x"},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.target, nil)
		req.Host = tc.host
		if tc.xfp != "" {
			req.Header.Set("X-Forwarded-Proto", tc.xfp)
		}
		if got := RequestURL(req, tc.trust); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
	req := httptest.NewRequest("GET", "https://example.com/api", nil)
	if got := RequestURL(req, false); got != "GET https://example.com/api" {
		t.Errorf("tls: got %q", got)
	}
}
func TestFormatLoginSuccessAlert(t *testing.T) {
	at := time.Date(2026, 12, 10, 3, 0, 0, 0, time.UTC)
	text := FormatLoginSuccessAlert(LoginMethodTelegramSignIn, "203.0.113.7", domain.IPGeoInfo{}, "", at)
	if !strings.HasPrefix(text, "#LOGIN ") {
		t.Fatalf("login alert must start with #LOGIN: %q", text[:40])
	}
	for _, want := range []string{"Method: Telegram sign-in", "IP: 203.0.113.7", "2026-12-10 10:00:00 ICT (UTC+7)"} {
		if !strings.Contains(text, want) {
			t.Fatalf("alert missing %q:\n%s", want, text)
		}
	}
	for _, absent := range []string{"Location:", "ASN:", "User-Agent:"} {
		if strings.Contains(text, absent) {
			t.Fatalf("alert with empty geo/ua must omit %q:\n%s", absent, text)
		}
	}
	long := FormatLoginSuccessAlert(LoginMethodPasskey, "203.0.113.7", domain.IPGeoInfo{}, strings.Repeat("a", 300), at)
	if strings.Contains(long, strings.Repeat("a", 257)) || !strings.Contains(long, strings.Repeat("a", 256)+"…") {
		t.Fatalf("user agent not truncated to 256 runes:\n%s", long)
	}
}

func TestIPGuardAlertTagAndPhnomPenhTime(t *testing.T) {
	entry := domain.IPGuardEntry{
		Address: "203.0.113.7", Decision: domain.IPGuardPending,
		FirstSeenAt: time.Date(2026, 12, 10, 3, 0, 0, 0, time.UTC),
	}
	text := FormatIPGuardAlert(entry, IPGuardMonitor)
	if !strings.HasPrefix(text, "#IPBLOCK ") {
		t.Fatalf("alert must start with #IPBLOCK: %q", text[:40])
	}
	if !strings.Contains(text, "2026-12-10 10:00:00 ICT (UTC+7)") {
		t.Fatalf("alert time must be Phnom Penh (UTC+7):\n%s", text)
	}
	failText := FormatIPGuardFailureAlert("203.0.113.7", 12, 401, domain.IPGeoInfo{})
	if !strings.HasPrefix(failText, "#IPBLOCK ") {
		t.Fatalf("failure alert must start with #IPBLOCK: %q", failText[:40])
	}
}

func TestIPGuardBotConfigStoredEncryptedInDB(t *testing.T) {
	ctx := context.Background()
	repo := newFakeIPGuardRepo()
	guard := NewIPGuard(repo, IPGuardMonitor, nil, nil, nil, "test", nil, IPAlertDestStorage)
	guard.SetEnvBotConfig("env-token", "-100111222333", "https://api.telegram.org")
	svc := &Services{IPGuard: guard, JWTSecret: []byte("test-jwt-secret-for-bot-token")}

	// Env seed is effective until UI saves.
	if token, chat, _, ok := guard.CurrentBotConfig(); !ok || token != "env-token" || chat != "-100111222333" {
		t.Fatalf("env bot config = %q/%q ok=%v", token, chat, ok)
	}
	token := "123456:ABC-secret-bot-token"
	chat := "-100999888777"
	apiURL := "https://api.telegram.org"
	dest := IPAlertDestBot
	if _, err := svc.UpdateIPGuardSettings(ctx, IPGuardSettingsUpdate{
		AlertDest: &dest, AlertBotToken: &token, AlertBotChatID: &chat, AlertBotAPIURL: &apiURL,
	}); err != nil {
		t.Fatal(err)
	}
	// Stored value is ciphertext, never the plaintext token.
	stored, err := repo.GetIPGuardSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stored.AlertBotToken == "" || stored.AlertBotToken == token || strings.Contains(stored.AlertBotToken, "ABC-secret") {
		t.Fatalf("bot token not encrypted at rest: %q", stored.AlertBotToken)
	}
	// Effective config is the UI plaintext.
	if gotToken, gotChat, gotURL, ok := guard.CurrentBotConfig(); !ok || gotToken != token || gotChat != chat || gotURL != apiURL {
		t.Fatalf("effective bot config = %q/%q/%q ok=%v", gotToken, gotChat, gotURL, ok)
	}
	status, err := svc.IPGuardStatus(ctx, "203.0.113.1")
	if err != nil {
		t.Fatal(err)
	}
	if !status.AlertBotConfigured || status.AlertBotChatID != chat || status.AlertDest != IPAlertDestBot {
		t.Fatalf("status bot = configured:%v chat:%q dest:%q", status.AlertBotConfigured, status.AlertBotChatID, status.AlertDest)
	}
	// Empty token update keeps the saved token.
	empty := ""
	if _, err := svc.UpdateIPGuardSettings(ctx, IPGuardSettingsUpdate{AlertBotToken: &empty}); err != nil {
		t.Fatal(err)
	}
	if gotToken, _, _, ok := guard.CurrentBotConfig(); !ok || gotToken != token {
		t.Fatalf("token changed on empty update: %q ok=%v", gotToken, ok)
	}
	// Reset returns to env bot config.
	if _, err := svc.UpdateIPGuardSettings(ctx, IPGuardSettingsUpdate{Reset: true}); err != nil {
		t.Fatal(err)
	}
	if gotToken, gotChat, _, ok := guard.CurrentBotConfig(); !ok || gotToken != "env-token" || gotChat != "-100111222333" {
		t.Fatalf("after reset bot config = %q/%q ok=%v", gotToken, gotChat, ok)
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
		{name: "coolify-style private proxy 172.19 honored by defaults", remoteAddr: "172.19.0.2:8080", headers: map[string]string{"X-Forwarded-For": "203.0.113.7"}, want: "203.0.113.7"},
		{name: "coolify-style private proxy 10.x honored by defaults", remoteAddr: "10.0.2.5:8080", headers: map[string]string{"X-Forwarded-For": "198.51.100.9"}, want: "198.51.100.9"},
		{name: "ipv6 ULA docker proxy honored by defaults", remoteAddr: "[fd00:dead::2]:8080", headers: map[string]string{"X-Forwarded-For": "203.0.113.7"}, want: "203.0.113.7"},
		{name: "cloudflare edge hop skipped to real client", remoteAddr: "172.19.0.2:8080", headers: map[string]string{"X-Forwarded-For": "203.0.113.7, 172.70.189.19"}, want: "203.0.113.7"},
		{name: "cloudflare tunnel cf-connecting-ip fallback", remoteAddr: "172.20.0.3:8080", headers: map[string]string{"CF-Connecting-IP": "198.51.100.4"}, want: "198.51.100.4"},
		{name: "cf chain ending at edge uses cf-connecting-ip", remoteAddr: "172.19.0.2:8080", headers: map[string]string{"X-Forwarded-For": "172.69.165.5", "CF-Connecting-IP": "198.51.100.4"}, want: "198.51.100.4"},
		{name: "direct peer cannot spoof cf-connecting-ip", remoteAddr: "203.0.113.7:1234", headers: map[string]string{"CF-Connecting-IP": "192.0.2.55"}, want: "203.0.113.7"},
		{name: "attacker behind proxy cannot spoof cf-connecting-ip", remoteAddr: "172.19.0.2:8080", headers: map[string]string{"X-Forwarded-For": "192.0.2.55, 198.51.100.77", "CF-Connecting-IP": "192.0.2.55"}, want: "198.51.100.77"},
		{name: "only 172/12 configured: cloudflare hop behind proxy still skipped", remoteAddr: "172.19.0.2:8080", headers: map[string]string{"X-Forwarded-For": "203.0.113.7, 172.70.189.19"}, trusted: []string{"172.16.0.0/12"}, want: "203.0.113.7"},
		{name: "only 172/12 configured: cf-connecting-ip fallback still applies", remoteAddr: "172.19.0.2:8080", headers: map[string]string{"X-Forwarded-For": "172.69.165.5", "CF-Connecting-IP": "198.51.100.4"}, trusted: []string{"172.16.0.0/12"}, want: "198.51.100.4"},
		{name: "only 172/12 configured: appended attacker hop beats spoofed cf header", remoteAddr: "172.19.0.2:8080", headers: map[string]string{"X-Forwarded-For": "192.0.2.55, 198.51.100.77", "CF-Connecting-IP": "192.0.2.55"}, trusted: []string{"172.16.0.0/12"}, want: "198.51.100.77"},
		{name: "only 172/12 configured: direct cloudflare peer is not a trusted peer", remoteAddr: "172.70.189.19:443", headers: map[string]string{"X-Forwarded-For": "203.0.113.7", "CF-Connecting-IP": "203.0.113.7"}, trusted: []string{"172.16.0.0/12"}, want: "172.70.189.19"},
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
