package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/vrc/nimbus/internal/domain"
)

func (s *Store) CreateShare(ctx context.Context, link domain.ShareLink) (domain.ShareLink, error) {
	if link.ID == "" {
		link.ID = uuid.NewString()
	}
	now := time.Now().UTC()
	link.CreatedAt = now
	var expires any
	if link.ExpiresAt != nil {
		expires = link.ExpiresAt.UTC().Format(time.RFC3339Nano)
	}
	storedToken, err := sealStoredSecret(s.shareCipher, link.Token)
	if err != nil {
		return domain.ShareLink{}, fmt.Errorf("encrypt share token: %w", err)
	}
	_, err = s.db.ExecContext(ctx, `
INSERT INTO share_links (id, token, token_lookup, node_id, created_at, expires_at, revoked_at, download_count)
VALUES (?, ?, ?, ?, ?, ?, NULL, 0)`,
		link.ID, storedToken, s.shareCipher.Lookup(link.Token), link.NodeID, now.Format(time.RFC3339Nano), expires,
	)
	if err != nil {
		return domain.ShareLink{}, err
	}
	return link, nil
}

func (s *Store) GetByToken(ctx context.Context, token string) (domain.ShareLink, error) {
	lookup := s.shareCipher.Lookup(token)
	if lookup != "" {
		row := s.db.QueryRowContext(ctx, `
SELECT id, token, node_id, created_at, expires_at, revoked_at, download_count
FROM share_links WHERE token_lookup = ?`, lookup)
		link, err := s.scanShare(row)
		if err == nil || !errors.Is(err, domain.ErrNotFound) {
			return link, err
		}
	}
	// Legacy fallback for stores opened without a configured cipher.
	row := s.db.QueryRowContext(ctx, `
SELECT id, token, node_id, created_at, expires_at, revoked_at, download_count
FROM share_links WHERE token = ?`, token)
	return s.scanShare(row)
}

func (s *Store) ListByNode(ctx context.Context, nodeID string) ([]domain.ShareLink, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT id, token, node_id, created_at, expires_at, revoked_at, download_count
FROM share_links WHERE node_id = ? AND revoked_at IS NULL
ORDER BY created_at DESC`, nodeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.ShareLink
	for rows.Next() {
		sh, err := s.scanShare(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sh)
	}
	return out, rows.Err()
}

func (s *Store) DeleteByNode(ctx context.Context, nodeID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM share_links WHERE node_id = ?`, nodeID)
	return err
}

func (s *Store) Revoke(ctx context.Context, id string) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	res, err := s.db.ExecContext(ctx, `
UPDATE share_links SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL`, now, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (s *Store) IncrementDownload(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `
UPDATE share_links SET download_count = download_count + 1 WHERE id = ?`, id)
	return err
}

func (s *Store) scanShare(row scanner) (domain.ShareLink, error) {
	var sh domain.ShareLink
	var created string
	var expires, revoked sql.NullString
	err := row.Scan(&sh.ID, &sh.Token, &sh.NodeID, &created, &expires, &revoked, &sh.DownloadCount)
	if err == sql.ErrNoRows {
		return domain.ShareLink{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.ShareLink{}, err
	}
	if sh.Token, err = openStoredSecret(s.shareCipher, sh.Token); err != nil {
		return domain.ShareLink{}, fmt.Errorf("decrypt share token: %w", err)
	}
	sh.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
	if expires.Valid {
		t, _ := time.Parse(time.RFC3339Nano, expires.String)
		sh.ExpiresAt = &t
	}
	if revoked.Valid {
		t, _ := time.Parse(time.RFC3339Nano, revoked.String)
		sh.RevokedAt = &t
	}
	return sh, nil
}

var _ domain.ShareRepository = (*Store)(nil)

func (s *Store) migrateShare() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS share_links (
  id TEXT PRIMARY KEY,
  token TEXT NOT NULL UNIQUE,
  node_id TEXT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
  created_at TEXT NOT NULL,
  expires_at TEXT,
  revoked_at TEXT,
  download_count INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_share_links_node ON share_links(node_id);
CREATE INDEX IF NOT EXISTS idx_share_links_token ON share_links(token);
`)
	if err != nil {
		return err
	}
	if err := s.migrateShareCascade(); err != nil {
		return err
	}
	return s.migrateShareSecrets()
}

func (s *Store) migrateShareSecrets() error {
	hasLookup, err := tableHasColumn(s.db, "share_links", "token_lookup")
	if err != nil {
		return err
	}
	if !hasLookup {
		if _, err := s.db.Exec(`ALTER TABLE share_links ADD COLUMN token_lookup TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	if _, err := s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_share_links_token_lookup ON share_links(token_lookup)`); err != nil {
		return err
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.Query(`SELECT id, token, token_lookup FROM share_links`)
	if err != nil {
		return err
	}
	type shareUpdate struct {
		id, token, lookup string
	}
	var updates []shareUpdate
	for rows.Next() {
		var id, token, lookup string
		if err := rows.Scan(&id, &token, &lookup); err != nil {
			rows.Close()
			return err
		}
		plain, err := openStoredSecret(s.shareCipher, token)
		if err != nil {
			rows.Close()
			return fmt.Errorf("decrypt share token: %w", err)
		}
		updated, changed, err := migrateStoredSecret(s.shareCipher, token)
		if err != nil {
			rows.Close()
			return fmt.Errorf("migrate share token: %w", err)
		}
		expectedLookup := s.shareCipher.Lookup(plain)
		if lookup != expectedLookup {
			lookup = expectedLookup
			changed = true
		}
		if changed {
			updates = append(updates, shareUpdate{id: id, token: updated, lookup: lookup})
		}
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, u := range updates {
		if _, err := tx.Exec(`UPDATE share_links SET token = ?, token_lookup = ? WHERE id = ?`, u.token, u.lookup, u.id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func tableHasColumn(db *sql.DB, table, column string) (bool, error) {
	rows, err := db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, typ string
		var notNull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notNull, &dflt, &pk); err != nil {
			return false, err
		}
		if strings.EqualFold(name, column) {
			return true, nil
		}
	}
	return false, rows.Err()
}

// migrateShareCascade rebuilds share_links with ON DELETE CASCADE for DBs created before that FK rule.
func (s *Store) migrateShareCascade() error {
	var ddl string
	if err := s.db.QueryRow(`SELECT sql FROM sqlite_master WHERE type='table' AND name='share_links'`).Scan(&ddl); err != nil {
		if err == sql.ErrNoRows {
			return nil
		}
		return err
	}
	if strings.Contains(ddl, "ON DELETE CASCADE") {
		return nil
	}
	_, err := s.db.Exec(`
PRAGMA foreign_keys=OFF;
BEGIN;
CREATE TABLE share_links_new (
  id TEXT PRIMARY KEY,
  token TEXT NOT NULL UNIQUE,
  node_id TEXT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
  created_at TEXT NOT NULL,
  expires_at TEXT,
  revoked_at TEXT,
  download_count INTEGER NOT NULL DEFAULT 0
);
INSERT INTO share_links_new SELECT * FROM share_links;
DROP TABLE share_links;
ALTER TABLE share_links_new RENAME TO share_links;
CREATE INDEX IF NOT EXISTS idx_share_links_node ON share_links(node_id);
CREATE INDEX IF NOT EXISTS idx_share_links_token ON share_links(token);
COMMIT;
PRAGMA foreign_keys=ON;
`)
	return err
}

func shareActive(sh domain.ShareLink) bool {
	if sh.RevokedAt != nil {
		return false
	}
	if sh.ExpiresAt != nil && time.Now().After(*sh.ExpiresAt) {
		return false
	}
	return strings.TrimSpace(sh.Token) != ""
}
