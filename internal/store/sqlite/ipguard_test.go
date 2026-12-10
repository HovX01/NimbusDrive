package sqlite

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/vrc/nimbus/internal/domain"
)

func TestIPGuardStoreLifecycle(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "ipguard.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	now := time.Now().UTC().Truncate(time.Second)
	// First sighting creates a pending entry.
	entry, created, err := st.RecordIPSeen(ctx, domain.IPGuardEntry{
		Address: "203.0.113.7", FirstSeenAt: now, LastSeenAt: now, LastPath: "GET /api/v1/files",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !created || entry.Decision != domain.IPGuardPending || entry.RequestCount != 1 || entry.ID == "" {
		t.Fatalf("first sighting = %+v created=%v", entry, created)
	}
	// Second sighting bumps counters, keeps decision.
	again, created, err := st.RecordIPSeen(ctx, domain.IPGuardEntry{
		Address: "203.0.113.7", LastSeenAt: now.Add(time.Minute), LastPath: "POST /api/v1/auth/resume",
	})
	if err != nil {
		t.Fatal(err)
	}
	if created || again.RequestCount != 2 || again.LastPath != "POST /api/v1/auth/resume" {
		t.Fatalf("second sighting = %+v created=%v", again, created)
	}
	// Owner allows it; later sightings never reset the decision.
	if _, err := st.UpdateIPGuardEntry(ctx, entry.ID, domain.IPGuardAllow, "home"); err != nil {
		t.Fatal(err)
	}
	allowed, _, _ := st.RecordIPSeen(ctx, domain.IPGuardEntry{Address: "203.0.113.7", LastSeenAt: now.Add(2 * time.Minute)})
	if allowed.Decision != domain.IPGuardAllow {
		t.Fatalf("decision reset by sighting: %+v", allowed)
	}
	// Notified marking round-trips.
	if err := st.MarkIPGuardNotified(ctx, entry.ID, now); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetIPGuardByAddress(ctx, "203.0.113.7")
	if err != nil {
		t.Fatal(err)
	}
	if got.NotifiedAt == nil || got.Label != "home" {
		t.Fatalf("notified/label not persisted: %+v", got)
	}
	// Manual CIDR upsert + update-by-address.
	manual, err := st.UpsertIPGuardEntry(ctx, domain.IPGuardEntry{Address: "192.168.9.44/24", Decision: domain.IPGuardBlock, Label: "old router"})
	if err != nil {
		t.Fatal(err)
	}
	if manual.Address != "192.168.9.0/24" {
		t.Fatalf("cidr not masked: %+v", manual)
	}
	manual, err = st.UpsertIPGuardEntry(ctx, domain.IPGuardEntry{Address: "192.168.9.0/24", Decision: domain.IPGuardAllow})
	if err != nil {
		t.Fatal(err)
	}
	if manual.Decision != domain.IPGuardAllow {
		t.Fatalf("upsert did not update decision: %+v", manual)
	}
	// Delete + not-found behavior.
	if err := st.DeleteIPGuardEntry(ctx, manual.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetIPGuardEntry(ctx, manual.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("deleted entry should be not-found, got %v", err)
	}
	if _, err := st.GetIPGuardByAddress(ctx, "bogus"); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("bad address should be validation, got %v", err)
	}
	// List is capped and ordered pending-first (smoke).
	list, err := st.ListIPGuardEntries(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("expected 1 entry left, got %+v", list)
	}
	// Geo backfill round-trips and survives re-record.
	if err := st.UpdateIPGuardGeo(ctx, entry.ID, domain.IPGeoInfo{
		CountryCode: "US", CountryName: "United States", Region: "California",
		City: "Mountain View", ASN: "AS15169", ASNOrg: "Google LLC",
	}); err != nil {
		t.Fatal(err)
	}
	geoEntry, _, err := st.RecordIPSeen(ctx, domain.IPGuardEntry{Address: "203.0.113.7", LastSeenAt: now.Add(3 * time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	if geoEntry.City != "Mountain View" || geoEntry.ASN != "AS15169" || geoEntry.CountryCode != "US" {
		t.Fatalf("geo lost on re-record: %+v", geoEntry)
	}
	if err := st.UpdateIPGuardGeo(ctx, "missing", domain.IPGeoInfo{City: "X"}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("geo update on missing id err = %v", err)
	}
	// Manual upsert with geo, then upsert without geo preserves it.
	manualGeo, err := st.UpsertIPGuardEntry(ctx, domain.IPGuardEntry{
		Address: "198.51.100.20", Decision: domain.IPGuardAllow,
		City: "Phnom Penh", CountryCode: "KH", CountryName: "Cambodia", ASN: "AS45753",
	})
	if err != nil {
		t.Fatal(err)
	}
	if manualGeo.City != "Phnom Penh" {
		t.Fatalf("manual geo not stored: %+v", manualGeo)
	}
	manualGeo, err = st.UpsertIPGuardEntry(ctx, domain.IPGuardEntry{Address: "198.51.100.20", Decision: domain.IPGuardBlock})
	if err != nil {
		t.Fatal(err)
	}
	if manualGeo.City != "Phnom Penh" || manualGeo.ASN != "AS45753" {
		t.Fatalf("geo not preserved on upsert update: %+v", manualGeo)
	}
	// Outcome counters: success <400, failure >=400, last status tracked.
	if err := st.UpdateIPGuardOutcome(ctx, "203.0.113.7", 200); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateIPGuardOutcome(ctx, "203.0.113.7", 401); err != nil {
		t.Fatal(err)
	}
	outcomeEntry, err := st.GetIPGuardByAddress(ctx, "203.0.113.7")
	if err != nil {
		t.Fatal(err)
	}
	if outcomeEntry.SuccessCount != 1 || outcomeEntry.FailedCount != 1 || outcomeEntry.LastStatus != 401 {
		t.Fatalf("outcome = ok:%d failed:%d last:%d, want 1/1/401", outcomeEntry.SuccessCount, outcomeEntry.FailedCount, outcomeEntry.LastStatus)
	}
	if err := st.UpdateIPGuardOutcome(ctx, "192.0.2.123", 200); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("outcome on missing address err = %v, want ErrNotFound", err)
	}
}

func TestIPGuardSettingsStoreRoundTrip(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "ipguard-settings.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if _, err := st.GetIPGuardSettings(ctx); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("unset settings should be not-found, got %v", err)
	}
	saved, err := st.SaveIPGuardSettings(ctx, domain.IPGuardSettings{
		Mode: "enforce", AlertDest: "custom", AlertChatID: -1001234567890,
		AlertBotToken: "ciphertext-blob", AlertBotChatID: "-100999888777", AlertBotAPIURL: "https://api.telegram.org",
		TrustedProxies: []string{"10.0.0.0/8", "127.0.0.1"}, TrustedSet: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if saved.UpdatedAt.IsZero() {
		t.Fatal("saved settings missing updated_at")
	}
	got, err := st.GetIPGuardSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got.Mode != "enforce" || got.AlertDest != "custom" || got.AlertChatID != -1001234567890 || got.AlertBotToken != "ciphertext-blob" || got.AlertBotChatID != "-100999888777" || got.AlertBotAPIURL != "https://api.telegram.org" || !got.TrustedSet || len(got.TrustedProxies) != 2 || got.TrustedProxies[0] != "10.0.0.0/8" {
		t.Fatalf("settings round-trip = %+v", got)
	}
	// Explicit empty list (trust nobody) round-trips distinctly from unset.
	if _, err := st.SaveIPGuardSettings(ctx, domain.IPGuardSettings{Mode: "", TrustedProxies: []string{}, TrustedSet: true}); err != nil {
		t.Fatal(err)
	}
	got, err = st.GetIPGuardSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got.Mode != "" || !got.TrustedSet || len(got.TrustedProxies) != 0 {
		t.Fatalf("empty-list settings = %+v", got)
	}
}
