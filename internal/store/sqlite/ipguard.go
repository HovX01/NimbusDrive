package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/vrc/nimbus/internal/domain"
)

func (s *Store) migrateIPGuard() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS ip_guard_entries (
  id TEXT PRIMARY KEY,
  address TEXT NOT NULL UNIQUE,
  decision TEXT NOT NULL CHECK(decision IN ('allow','block','pending')),
  label TEXT NOT NULL DEFAULT '',
  first_seen_at TEXT NOT NULL,
  last_seen_at TEXT NOT NULL,
  request_count INTEGER NOT NULL DEFAULT 0,
  last_path TEXT NOT NULL DEFAULT '',
  last_user_agent TEXT NOT NULL DEFAULT '',
  notified_at TEXT,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  country_code TEXT NOT NULL DEFAULT '',
  country_name TEXT NOT NULL DEFAULT '',
  region TEXT NOT NULL DEFAULT '',
  city TEXT NOT NULL DEFAULT '',
  asn TEXT NOT NULL DEFAULT '',
  asn_org TEXT NOT NULL DEFAULT '',
  success_count INTEGER NOT NULL DEFAULT 0,
  failed_count INTEGER NOT NULL DEFAULT 0,
  last_status INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_ip_guard_decision ON ip_guard_entries(decision);
CREATE INDEX IF NOT EXISTS idx_ip_guard_last_seen ON ip_guard_entries(last_seen_at DESC);
CREATE TABLE IF NOT EXISTS ip_guard_settings (
  id INTEGER PRIMARY KEY CHECK(id = 1),
  mode TEXT NOT NULL DEFAULT '',
  alert_dest TEXT NOT NULL DEFAULT '',
  alert_chat_id INTEGER NOT NULL DEFAULT 0,
  alert_bot_token TEXT NOT NULL DEFAULT '',
  alert_bot_chat_id TEXT NOT NULL DEFAULT '',
  alert_bot_api_url TEXT NOT NULL DEFAULT '',
  trusted_proxies TEXT NOT NULL DEFAULT '[]',
  trusted_set INTEGER NOT NULL DEFAULT 0,
  updated_at TEXT NOT NULL
);
`)
	if err != nil {
		return err
	}
	_, _ = s.db.Exec(`ALTER TABLE ip_guard_settings ADD COLUMN alert_dest TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE ip_guard_settings ADD COLUMN alert_chat_id INTEGER NOT NULL DEFAULT 0`)
	_, _ = s.db.Exec(`ALTER TABLE ip_guard_settings ADD COLUMN alert_bot_token TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE ip_guard_settings ADD COLUMN alert_bot_chat_id TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE ip_guard_settings ADD COLUMN alert_bot_api_url TEXT NOT NULL DEFAULT ''`)
	// Existing databases: add geo/outcome columns (duplicate errors are
	// expected and ignored, matching migrateColumns).
	for _, col := range []string{"country_code", "country_name", "region", "city", "asn", "asn_org"} {
		_, _ = s.db.Exec(`ALTER TABLE ip_guard_entries ADD COLUMN ` + col + ` TEXT NOT NULL DEFAULT ''`)
	}
	for _, col := range []string{"success_count", "failed_count", "last_status"} {
		_, _ = s.db.Exec(`ALTER TABLE ip_guard_entries ADD COLUMN ` + col + ` INTEGER NOT NULL DEFAULT 0`)
	}
	return nil
}

const ipGuardCols = `id, address, decision, label, first_seen_at, last_seen_at, request_count, last_path, last_user_agent, notified_at, created_at, updated_at, country_code, country_name, region, city, asn, asn_org, success_count, failed_count, last_status`

func scanIPGuard(row scanner) (domain.IPGuardEntry, error) {
	var e domain.IPGuardEntry
	var decision, firstSeen, lastSeen, notified, created, updated sql.NullString
	if err := row.Scan(&e.ID, &e.Address, &decision, &e.Label, &firstSeen, &lastSeen, &e.RequestCount, &e.LastPath, &e.LastUserAgent, &notified, &created, &updated, &e.CountryCode, &e.CountryName, &e.Region, &e.City, &e.ASN, &e.ASNOrg, &e.SuccessCount, &e.FailedCount, &e.LastStatus); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.IPGuardEntry{}, domain.ErrNotFound
		}
		return domain.IPGuardEntry{}, err
	}
	e.Decision = domain.IPGuardDecision(decision.String)
	e.FirstSeenAt, _ = time.Parse(time.RFC3339Nano, firstSeen.String)
	e.LastSeenAt, _ = time.Parse(time.RFC3339Nano, lastSeen.String)
	if notified.Valid && notified.String != "" {
		if t, err := time.Parse(time.RFC3339Nano, notified.String); err == nil {
			e.NotifiedAt = &t
		}
	}
	e.CreatedAt, _ = time.Parse(time.RFC3339Nano, created.String)
	e.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updated.String)
	return e, nil
}

func truncateGuardField(s string, max int) string {
	s = strings.TrimSpace(s)
	if len(s) > max {
		return s[:max]
	}
	return s
}

func (s *Store) ListIPGuardEntries(ctx context.Context) ([]domain.IPGuardEntry, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+ipGuardCols+` FROM ip_guard_entries ORDER BY (decision = 'pending') DESC, last_seen_at DESC LIMIT 500`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.IPGuardEntry{}
	for rows.Next() {
		e, err := scanIPGuard(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) GetIPGuardEntry(ctx context.Context, id string) (domain.IPGuardEntry, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+ipGuardCols+` FROM ip_guard_entries WHERE id = ?`, id)
	return scanIPGuard(row)
}

func (s *Store) GetIPGuardByAddress(ctx context.Context, address string) (domain.IPGuardEntry, error) {
	normalized, err := domain.NormalizeIPNetwork(address)
	if err != nil {
		return domain.IPGuardEntry{}, err
	}
	row := s.db.QueryRowContext(ctx, `SELECT `+ipGuardCols+` FROM ip_guard_entries WHERE address = ?`, normalized)
	return scanIPGuard(row)
}

// RecordIPSeen inserts a pending entry on first sight or bumps an existing
// entry's counters. An existing decision (allow/block) is never overwritten.
func (s *Store) RecordIPSeen(ctx context.Context, entry domain.IPGuardEntry) (domain.IPGuardEntry, bool, error) {
	address, err := domain.NormalizeIPNetwork(entry.Address)
	if err != nil {
		return domain.IPGuardEntry{}, false, err
	}
	now := entry.LastSeenAt
	if now.IsZero() {
		now = time.Now().UTC()
	}
	nowStr := now.UTC().Format(time.RFC3339Nano)
	existing, getErr := s.GetIPGuardByAddress(ctx, address)
	if getErr == nil {
		_, err := s.db.ExecContext(ctx, `
UPDATE ip_guard_entries
SET last_seen_at = ?, request_count = request_count + 1, last_path = ?, last_user_agent = ?, updated_at = ?
WHERE id = ?`,
			nowStr, truncateGuardField(entry.LastPath, 256), truncateGuardField(entry.LastUserAgent, 256), nowStr, existing.ID)
		if err != nil {
			return domain.IPGuardEntry{}, false, err
		}
		updated, err := s.GetIPGuardEntry(ctx, existing.ID)
		return updated, false, err
	}
	if !errors.Is(getErr, domain.ErrNotFound) {
		return domain.IPGuardEntry{}, false, getErr
	}
	e := entry
	e.Address = address
	if e.ID == "" {
		e.ID = uuid.NewString()
	}
	if e.Decision == "" {
		e.Decision = domain.IPGuardPending
	}
	if e.FirstSeenAt.IsZero() {
		e.FirstSeenAt = now
	}
	if e.RequestCount <= 0 {
		e.RequestCount = 1
	}
	e.CreatedAt = now
	e.UpdatedAt = now
	_, err = s.db.ExecContext(ctx, `
INSERT INTO ip_guard_entries (`+ipGuardCols+`)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		e.ID, e.Address, string(e.Decision), e.Label,
		e.FirstSeenAt.UTC().Format(time.RFC3339Nano), nowStr, e.RequestCount,
		truncateGuardField(e.LastPath, 256), truncateGuardField(e.LastUserAgent, 256),
		timePtrString(e.NotifiedAt),
		nowStr, nowStr,
		e.CountryCode, e.CountryName, e.Region, e.City, e.ASN, e.ASNOrg,
		e.SuccessCount, e.FailedCount, e.LastStatus)
	if err != nil {
		// Lost a race with another insert: report the winner as existing.
		if existing, getErr := s.GetIPGuardByAddress(ctx, address); getErr == nil {
			return existing, false, nil
		}
		return domain.IPGuardEntry{}, false, err
	}
	return e, true, nil
}

// UpsertIPGuardEntry creates a manual allow/block entry or updates the
// decision/label of the entry with the same address.
func (s *Store) UpsertIPGuardEntry(ctx context.Context, entry domain.IPGuardEntry) (domain.IPGuardEntry, error) {
	address, err := domain.NormalizeIPNetwork(entry.Address)
	if err != nil {
		return domain.IPGuardEntry{}, err
	}
	now := time.Now().UTC()
	nowStr := now.Format(time.RFC3339Nano)
	if existing, getErr := s.GetIPGuardByAddress(ctx, address); getErr == nil {
		geo := entry.Geo()
		if geo.CountryCode == "" && geo.ASN == "" {
			geo = existing.Geo() // preserve previously looked-up data
		}
		_, err := s.db.ExecContext(ctx, `
UPDATE ip_guard_entries SET decision = ?, label = ?, updated_at = ?,
  country_code = ?, country_name = ?, region = ?, city = ?, asn = ?, asn_org = ? WHERE id = ?`,
			string(entry.Decision), truncateGuardField(entry.Label, 128), nowStr,
			geo.CountryCode, geo.CountryName, geo.Region, geo.City, geo.ASN, geo.ASNOrg, existing.ID)
		if err != nil {
			return domain.IPGuardEntry{}, err
		}
		return s.GetIPGuardEntry(ctx, existing.ID)
	} else if !errors.Is(getErr, domain.ErrNotFound) {
		return domain.IPGuardEntry{}, getErr
	}
	e := entry
	e.Address = address
	if e.ID == "" {
		e.ID = uuid.NewString()
	}
	e.FirstSeenAt = now
	e.LastSeenAt = now
	e.RequestCount = 0
	e.CreatedAt = now
	e.UpdatedAt = now
	_, err = s.db.ExecContext(ctx, `
INSERT INTO ip_guard_entries (`+ipGuardCols+`)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		e.ID, e.Address, string(e.Decision), truncateGuardField(e.Label, 128),
		nowStr, nowStr, 0, "", "", nil, nowStr, nowStr,
		e.CountryCode, e.CountryName, e.Region, e.City, e.ASN, e.ASNOrg,
		e.SuccessCount, e.FailedCount, e.LastStatus)
	if err != nil {
		return domain.IPGuardEntry{}, err
	}
	return e, nil
}

func (s *Store) UpdateIPGuardEntry(ctx context.Context, id string, decision domain.IPGuardDecision, label string) (domain.IPGuardEntry, error) {
	res, err := s.db.ExecContext(ctx, `
UPDATE ip_guard_entries SET decision = ?, label = ?, updated_at = ? WHERE id = ?`,
		string(decision), truncateGuardField(label, 128), time.Now().UTC().Format(time.RFC3339Nano), id)
	if err != nil {
		return domain.IPGuardEntry{}, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return domain.IPGuardEntry{}, domain.ErrNotFound
	}
	return s.GetIPGuardEntry(ctx, id)
}

func (s *Store) DeleteIPGuardEntry(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM ip_guard_entries WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (s *Store) UpdateIPGuardGeo(ctx context.Context, id string, geo domain.IPGeoInfo) error {
	res, err := s.db.ExecContext(ctx, `
UPDATE ip_guard_entries SET country_code = ?, country_name = ?, region = ?, city = ?, asn = ?, asn_org = ?, updated_at = ? WHERE id = ?`,
		geo.CountryCode, geo.CountryName, geo.Region, geo.City, geo.ASN, geo.ASNOrg,
		time.Now().UTC().Format(time.RFC3339Nano), id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (s *Store) UpdateIPGuardOutcome(ctx context.Context, address string, status int) error {
	normalized, err := domain.NormalizeIPNetwork(address)
	if err != nil {
		return err
	}
	nowStr := time.Now().UTC().Format(time.RFC3339Nano)
	res, err := s.db.ExecContext(ctx, `
UPDATE ip_guard_entries SET
  success_count = success_count + CASE WHEN ? < 400 THEN 1 ELSE 0 END,
  failed_count = failed_count + CASE WHEN ? >= 400 THEN 1 ELSE 0 END,
  last_status = ?, last_seen_at = ?, updated_at = ?
WHERE address = ?`,
		status, status, status, nowStr, nowStr, normalized)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (s *Store) MarkIPGuardNotified(ctx context.Context, id string, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `
UPDATE ip_guard_entries SET notified_at = ?, updated_at = ? WHERE id = ?`,
		at.UTC().Format(time.RFC3339Nano), time.Now().UTC().Format(time.RFC3339Nano), id)
	return err
}

// GetIPGuardSettings returns the UI-saved settings row, or ErrNotFound
// when the owner has never saved settings from the UI.
func (s *Store) GetIPGuardSettings(ctx context.Context) (domain.IPGuardSettings, error) {
	var mode, alertDest, proxiesJSON, updated string
	var trustedSet int
	var alertChatID int64
	var botToken, botChatID, botAPIURL string
	err := s.db.QueryRowContext(ctx, `SELECT mode, alert_dest, alert_chat_id, alert_bot_token, alert_bot_chat_id, alert_bot_api_url, trusted_proxies, trusted_set, updated_at FROM ip_guard_settings WHERE id = 1`).
		Scan(&mode, &alertDest, &alertChatID, &botToken, &botChatID, &botAPIURL, &proxiesJSON, &trustedSet, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.IPGuardSettings{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.IPGuardSettings{}, err
	}
	out := domain.IPGuardSettings{Mode: mode, AlertDest: alertDest, AlertChatID: alertChatID, AlertBotToken: botToken, AlertBotChatID: botChatID, AlertBotAPIURL: botAPIURL, TrustedSet: trustedSet != 0, TrustedProxies: []string{}}
	if strings.TrimSpace(proxiesJSON) != "" {
		_ = json.Unmarshal([]byte(proxiesJSON), &out.TrustedProxies)
	}
	if out.TrustedProxies == nil {
		out.TrustedProxies = []string{}
	}
	out.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updated)
	return out, nil
}

func (s *Store) SaveIPGuardSettings(ctx context.Context, settings domain.IPGuardSettings) (domain.IPGuardSettings, error) {
	proxies := settings.TrustedProxies
	if proxies == nil {
		proxies = []string{}
	}
	body, err := json.Marshal(proxies)
	if err != nil {
		return domain.IPGuardSettings{}, err
	}
	now := time.Now().UTC()
	_, err = s.db.ExecContext(ctx, `
INSERT INTO ip_guard_settings (id, mode, alert_dest, alert_chat_id, alert_bot_token, alert_bot_chat_id, alert_bot_api_url, trusted_proxies, trusted_set, updated_at)
VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET mode = excluded.mode, alert_dest = excluded.alert_dest,
  alert_chat_id = excluded.alert_chat_id, alert_bot_token = excluded.alert_bot_token,
  alert_bot_chat_id = excluded.alert_bot_chat_id, alert_bot_api_url = excluded.alert_bot_api_url,
  trusted_proxies = excluded.trusted_proxies, trusted_set = excluded.trusted_set, updated_at = excluded.updated_at`,
		settings.Mode, settings.AlertDest, settings.AlertChatID, settings.AlertBotToken, settings.AlertBotChatID, settings.AlertBotAPIURL, string(body), boolInt(settings.TrustedSet), now.Format(time.RFC3339Nano))
	if err != nil {
		return domain.IPGuardSettings{}, err
	}
	settings.TrustedProxies = proxies
	settings.UpdatedAt = now
	return settings, nil
}

var _ domain.IPGuardRepository = (*Store)(nil)
