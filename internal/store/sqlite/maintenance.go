package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"time"

	"github.com/google/uuid"
	"github.com/vrc/nimbus/internal/domain"
)

const retentionKind = "trash_retention"

func (s *Store) migrateMaintenance() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS maintenance_runs (
  id TEXT PRIMARY KEY,
  kind TEXT NOT NULL,
  ran_at TEXT NOT NULL,
  days INTEGER NOT NULL DEFAULT 0,
  files INTEGER NOT NULL DEFAULT 0,
  folders INTEGER NOT NULL DEFAULT 0,
  bytes INTEGER NOT NULL DEFAULT 0,
  db_bytes_before INTEGER NOT NULL DEFAULT 0,
  db_bytes_after INTEGER NOT NULL DEFAULT 0,
  backup_channel_id INTEGER NOT NULL DEFAULT 0,
  backup_message_id INTEGER NOT NULL DEFAULT 0,
  blobs_kept INTEGER NOT NULL DEFAULT 0,
  note TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_maintenance_runs_kind
  ON maintenance_runs(kind, ran_at DESC);
`)
	return err
}

// DatabaseBytes reports the SQLite file footprint, including a WAL if one exists.
func (s *Store) DatabaseBytes(ctx context.Context) (int64, error) {
	if s.path == "" || s.path == ":memory:" {
		return 0, nil
	}
	var total int64
	for _, path := range []string{s.path, s.path + "-wal"} {
		st, err := os.Stat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return 0, err
		}
		total += st.Size()
	}
	return total, nil
}

// ExpiredTrashRoots returns top-level trashed items older than before.
func (s *Store) ExpiredTrashRoots(ctx context.Context, before time.Time, limit int) ([]domain.Node, error) {
	if limit <= 0 || limit > 5000 {
		limit = 200
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT n.id, n.parent_id, n.name, n.type, n.mime_type, n.size, n.status, n.channel_id, n.deleted_at, n.created_at, n.updated_at
FROM nodes n
WHERE n.status = 'deleted' AND n.id != 'root'
  AND COALESCE(n.deleted_at, n.updated_at) <= ?
  AND (n.parent_id IS NULL OR NOT EXISTS (
    SELECT 1 FROM nodes p WHERE p.id = n.parent_id AND p.status = 'deleted'
  ))
ORDER BY COALESCE(n.deleted_at, n.updated_at) ASC
LIMIT ?`, formatTime(before), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Node
	for rows.Next() {
		n, err := scanNode(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// TrashSubtreeStats counts only deleted descendants of a trashed node.
func (s *Store) TrashSubtreeStats(ctx context.Context, id string) (domain.TrashStats, error) {
	var st domain.TrashStats
	err := s.db.QueryRowContext(ctx, `
WITH RECURSIVE subtree(id) AS (
  SELECT id FROM nodes WHERE id = ? AND status = 'deleted'
  UNION ALL
  SELECT n.id FROM nodes n JOIN subtree s ON n.parent_id = s.id WHERE n.status = 'deleted'
)
SELECT
  COALESCE(SUM(CASE WHEN n.type = 'file' THEN 1 ELSE 0 END), 0),
  COALESCE(SUM(CASE WHEN n.type = 'folder' THEN 1 ELSE 0 END), 0),
  COALESCE(SUM(CASE WHEN n.type = 'file' THEN n.size ELSE 0 END), 0)
FROM nodes n JOIN subtree s ON s.id = n.id`, id).Scan(&st.Files, &st.Folders, &st.Bytes)
	return st, err
}

func (s *Store) SaveTrashRetentionReport(ctx context.Context, r domain.TrashRetentionReport) error {
	if r.ID == "" {
		r.ID = uuid.NewString()
	}
	if r.RanAt.IsZero() {
		r.RanAt = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx, `
INSERT INTO maintenance_runs (
  id, kind, ran_at, days, files, folders, bytes,
  db_bytes_before, db_bytes_after, backup_channel_id, backup_message_id,
  blobs_kept, note
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, retentionKind, formatTime(r.RanAt), r.Days, r.Files, r.Folders, r.Bytes,
		r.DBBytesBefore, r.DBBytesAfter, r.BackupChannelID, r.BackupMessageID,
		boolInt(r.BlobsKept), r.Note)
	return err
}

func (s *Store) LastTrashRetentionReport(ctx context.Context) (domain.TrashRetentionReport, error) {
	var r domain.TrashRetentionReport
	var ranAt string
	var blobsKept int
	err := s.db.QueryRowContext(ctx, `
SELECT id, ran_at, days, files, folders, bytes,
       db_bytes_before, db_bytes_after, backup_channel_id, backup_message_id,
       blobs_kept, note
FROM maintenance_runs
WHERE kind = ?
ORDER BY ran_at DESC
LIMIT 1`, retentionKind).Scan(
		&r.ID, &ranAt, &r.Days, &r.Files, &r.Folders, &r.Bytes,
		&r.DBBytesBefore, &r.DBBytesAfter, &r.BackupChannelID, &r.BackupMessageID,
		&blobsKept, &r.Note)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.TrashRetentionReport{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.TrashRetentionReport{}, err
	}
	r.RanAt, _ = time.Parse(time.RFC3339Nano, ranAt)
	r.BlobsKept = blobsKept != 0
	return r, nil
}

// Compact merges the FTS index and returns free pages to the filesystem.
// The first run converts the database to auto_vacuum=INCREMENTAL, which
// requires a full VACUUM; later runs only use incremental_vacuum.
func (s *Store) Compact(ctx context.Context) error {
	// Apply pending FTS deletes before compacting; otherwise the removed
	// trash rows keep occupying index pages until the next restart.
	if err := s.PrepareSearch(ctx); err != nil {
		return err
	}
	var mode int
	if err := s.db.QueryRowContext(ctx, `PRAGMA auto_vacuum`).Scan(&mode); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO nodes_fts(nodes_fts) VALUES('optimize')`); err != nil {
		return err
	}
	if mode != 2 {
		if _, err := s.db.ExecContext(ctx, `PRAGMA auto_vacuum=INCREMENTAL`); err != nil {
			return err
		}
		if _, err := s.db.ExecContext(ctx, `VACUUM`); err != nil {
			return err
		}
	} else if _, err := s.db.ExecContext(ctx, `PRAGMA incremental_vacuum`); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `PRAGMA optimize`)
	return err
}
