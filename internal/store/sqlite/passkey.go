package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/vrc/nimbus/internal/domain"
)

func (s *Store) migratePasskeys() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS passkey_credentials (
  id TEXT PRIMARY KEY,
  telegram_id INTEGER NOT NULL,
  credential_id TEXT NOT NULL UNIQUE,
  name TEXT NOT NULL DEFAULT '',
  public_key BLOB NOT NULL,
  sign_count INTEGER NOT NULL DEFAULT 0,
  transports TEXT NOT NULL DEFAULT '',
  backup_eligible INTEGER NOT NULL DEFAULT 0,
  backup_state INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL,
  last_used_at TEXT
);
CREATE INDEX IF NOT EXISTS idx_passkey_user ON passkey_credentials(telegram_id);
CREATE TABLE IF NOT EXISTS totp_factors (
  telegram_id INTEGER PRIMARY KEY,
  secret_enc TEXT NOT NULL,
  created_at TEXT NOT NULL,
  last_step INTEGER NOT NULL DEFAULT -1
);
`)
	return err
}

const passkeyCols = `id, telegram_id, credential_id, name, public_key, sign_count, transports, backup_eligible, backup_state, created_at, last_used_at`

func scanPasskey(row scanner) (domain.PasskeyCredential, error) {
	var c domain.PasskeyCredential
	var transports string
	var eligible, state int
	var created, lastUsed sql.NullString
	if err := row.Scan(&c.ID, &c.TelegramID, &c.CredentialID, &c.Name, &c.PublicKey, &c.SignCount, &transports, &eligible, &state, &created, &lastUsed); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.PasskeyCredential{}, domain.ErrNotFound
		}
		return domain.PasskeyCredential{}, err
	}
	if strings.TrimSpace(transports) != "" {
		c.Transports = strings.Split(transports, ",")
	}
	c.BackupEligible = eligible != 0
	c.BackupState = state != 0
	if created.Valid {
		c.CreatedAt, _ = time.Parse(time.RFC3339Nano, created.String)
	}
	if lastUsed.Valid && lastUsed.String != "" {
		t, _ := time.Parse(time.RFC3339Nano, lastUsed.String)
		c.LastUsedAt = &t
	}
	return c, nil
}

func (s *Store) CreatePasskey(ctx context.Context, cred domain.PasskeyCredential) error {
	if cred.ID == "" {
		cred.ID = uuid.NewString()
	}
	if cred.CreatedAt.IsZero() {
		cred.CreatedAt = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx, `
INSERT INTO passkey_credentials (`+passkeyCols+`)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		cred.ID, cred.TelegramID, cred.CredentialID, cred.Name, cred.PublicKey, cred.SignCount,
		strings.Join(cred.Transports, ","), boolInt(cred.BackupEligible), boolInt(cred.BackupState),
		cred.CreatedAt.Format(time.RFC3339Nano), timePtrString(cred.LastUsedAt))
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return domain.ErrConflict
	}
	return err
}

func (s *Store) GetPasskey(ctx context.Context, credentialID string) (domain.PasskeyCredential, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+passkeyCols+` FROM passkey_credentials WHERE credential_id = ?`, credentialID)
	return scanPasskey(row)
}

func (s *Store) ListPasskeys(ctx context.Context, telegramID int64) ([]domain.PasskeyCredential, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+passkeyCols+` FROM passkey_credentials WHERE telegram_id = ? ORDER BY created_at DESC`, telegramID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.PasskeyCredential
	for rows.Next() {
		c, err := scanPasskey(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) UpdatePasskeyAfterLogin(ctx context.Context, credentialID string, signCount uint32, backupState bool, at time.Time) error {
	res, err := s.db.ExecContext(ctx, `
UPDATE passkey_credentials SET sign_count = ?, backup_state = ?, last_used_at = ? WHERE credential_id = ?`,
		signCount, boolInt(backupState), at.UTC().Format(time.RFC3339Nano), credentialID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (s *Store) RenamePasskey(ctx context.Context, telegramID int64, id, name string) error {
	res, err := s.db.ExecContext(ctx, `
UPDATE passkey_credentials SET name = ? WHERE id = ? AND telegram_id = ?`, name, id, telegramID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (s *Store) DeletePasskey(ctx context.Context, telegramID int64, id string) error {
	res, err := s.db.ExecContext(ctx, `
DELETE FROM passkey_credentials WHERE id = ? AND telegram_id = ?`, id, telegramID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (s *Store) CountPasskeys(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM passkey_credentials`).Scan(&n)
	return n, err
}

// --- TOTP ---

func scanTOTP(row scanner) (domain.TOTPConfig, error) {
	var c domain.TOTPConfig
	var created string
	if err := row.Scan(&c.TelegramID, &c.SecretEnc, &created, &c.LastStep); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.TOTPConfig{}, domain.ErrNotFound
		}
		return domain.TOTPConfig{}, err
	}
	c.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
	return c, nil
}

const totpCols = `telegram_id, secret_enc, created_at, last_step`

func (s *Store) GetTOTP(ctx context.Context, telegramID int64) (domain.TOTPConfig, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+totpCols+` FROM totp_factors WHERE telegram_id = ?`, telegramID)
	return scanTOTP(row)
}

func (s *Store) GetFirstTOTP(ctx context.Context) (domain.TOTPConfig, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+totpCols+` FROM totp_factors ORDER BY created_at LIMIT 1`)
	return scanTOTP(row)
}

func (s *Store) UpsertTOTP(ctx context.Context, cfg domain.TOTPConfig) error {
	if cfg.CreatedAt.IsZero() {
		cfg.CreatedAt = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx, `
INSERT INTO totp_factors (`+totpCols+`) VALUES (?, ?, ?, ?)
ON CONFLICT(telegram_id) DO UPDATE SET secret_enc = excluded.secret_enc, created_at = excluded.created_at, last_step = excluded.last_step`,
		cfg.TelegramID, cfg.SecretEnc, cfg.CreatedAt.Format(time.RFC3339Nano), cfg.LastStep)
	return err
}

func (s *Store) SetTOTPLastStep(ctx context.Context, telegramID int64, step int64) error {
	res, err := s.db.ExecContext(ctx, `UPDATE totp_factors SET last_step = ? WHERE telegram_id = ? AND last_step < ?`, step, telegramID, step)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return domain.ErrConflict
	}
	return nil
}

func (s *Store) DeleteTOTP(ctx context.Context, telegramID int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM totp_factors WHERE telegram_id = ?`, telegramID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (s *Store) HasTOTP(ctx context.Context) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM totp_factors`).Scan(&n)
	return n > 0, err
}

var (
	_ domain.PasskeyRepository = (*Store)(nil)
	_ domain.TOTPRepository    = (*Store)(nil)
)
