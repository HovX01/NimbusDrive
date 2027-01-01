package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/vrc/nimbus/internal/domain"
	"github.com/vrc/nimbus/internal/secret"

	modernsqlite "modernc.org/sqlite"
)

type Store struct {
	db           *sql.DB
	path         string
	socialCipher *secret.Cipher
	shareCipher  *secret.Cipher
	importMu     sync.Mutex
}

// Option configures Open without changing existing callers.
type Option func(*openOptions)

type openOptions struct {
	dataDir string
}

// WithDataDir tells Open where to find secrets.key (normally DATA_DIR). When
// omitted, Open uses the SQLite file's directory so tests and standalone
// callers work unchanged.
func WithDataDir(dataDir string) Option {
	return func(o *openOptions) {
		o.dataDir = strings.TrimSpace(dataDir)
	}
}

func Open(databaseURL string, opts ...Option) (*Store, error) {
	path := strings.TrimPrefix(databaseURL, "sqlite://")
	if path == databaseURL {
		path = databaseURL
	}
	var o openOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&o)
		}
	}
	dataDir := o.dataDir
	if dataDir == "" {
		dataDir = sqliteDataDir(path)
	}
	socialCipher, err := secret.NewCipher(dataDir, "sqlite/social")
	if err != nil {
		return nil, fmt.Errorf("sqlite social secret key: %w", err)
	}
	shareCipher, err := secret.NewCipher(dataDir, "sqlite/share-token")
	if err != nil {
		return nil, fmt.Errorf("sqlite share secret key: %w", err)
	}
	// WAL lets the snapshot connection read a consistent copy while the
	// primary connection continues serving reads and writes.
	db, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db, path: path, socialCipher: socialCipher, shareCipher: shareCipher}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func sqliteDataDir(path string) string {
	clean := strings.TrimSpace(path)
	if i := strings.IndexByte(clean, '?'); i >= 0 {
		clean = clean[:i]
	}
	clean = strings.TrimPrefix(clean, "file:")
	if clean == "" || clean == ":memory:" || strings.HasPrefix(clean, ":memory:") {
		return ""
	}
	return filepath.Dir(clean)
}

func (s *Store) Close() error { return s.db.Close() }

// SnapshotToFile writes a consistent online SQLite backup to path. It uses a
// separate source connection and SQLite's incremental backup API rather than
// VACUUM INTO on the application's sole connection, so a snapshot does not
// block API requests or retention work for the whole copy.
func (s *Store) SnapshotToFile(ctx context.Context, path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("snapshot destination already exists: %s", path)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	if s.path == "" || s.path == ":memory:" || strings.HasPrefix(s.path, "file::memory:") {
		_, err := s.db.ExecContext(ctx, "VACUUM INTO ?", path)
		return err
	}

	dsn := s.path
	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	dsn += sep + "_pragma=busy_timeout(5000)&_pragma=query_only(1)"
	srcDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		return err
	}
	defer srcDB.Close()
	srcDB.SetMaxOpenConns(1)
	conn, err := srcDB.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()

	err = conn.Raw(func(driverConn any) error {
		backuper, ok := driverConn.(interface {
			NewBackup(string) (*modernsqlite.Backup, error)
		})
		if !ok {
			return errors.New("sqlite driver does not support online backup")
		}
		backup, err := backuper.NewBackup(path)
		if err != nil {
			return fmt.Errorf("start online backup: %w", err)
		}
		finished := false
		defer func() {
			if !finished {
				_ = backup.Finish()
			}
		}()
		for {
			if err := ctx.Err(); err != nil {
				return err
			}
			more, err := backup.Step(4096)
			if err != nil {
				return fmt.Errorf("online backup: %w", err)
			}
			if !more {
				break
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		finished = true
		if err := backup.Finish(); err != nil {
			return fmt.Errorf("finish online backup: %w", err)
		}
		return nil
	})
	if err != nil {
		_ = os.Remove(path)
		_ = os.Remove(path + "-wal")
		_ = os.Remove(path + "-shm")
		_ = os.Remove(path + "-journal")
		return err
	}
	return nil
}
func (s *Store) migrate() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS nodes (
  id TEXT PRIMARY KEY,
  parent_id TEXT REFERENCES nodes(id),
  name TEXT NOT NULL,
  type TEXT NOT NULL CHECK(type IN ('file','folder')),
  mime_type TEXT NOT NULL DEFAULT '',
  size INTEGER NOT NULL DEFAULT 0,
  status TEXT NOT NULL CHECK(status IN ('ready','pending','deleted')),
  channel_id INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_nodes_parent ON nodes(parent_id) WHERE status != 'deleted';
CREATE UNIQUE INDEX IF NOT EXISTS idx_nodes_parent_name
  ON nodes(parent_id, name) WHERE status != 'deleted' AND parent_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS file_parts (
  id TEXT PRIMARY KEY,
  file_id TEXT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
  part_no INTEGER NOT NULL,
  message_id INTEGER NOT NULL,
  size INTEGER NOT NULL,
  channel_id INTEGER NOT NULL,
  UNIQUE(file_id, part_no)
);
CREATE INDEX IF NOT EXISTS idx_parts_file ON file_parts(file_id);

CREATE TABLE IF NOT EXISTS nodes_fts_state (
  id INTEGER PRIMARY KEY CHECK(id = 1),
  version INTEGER NOT NULL
);
DELETE FROM nodes_fts_state
WHERE NOT EXISTS(SELECT 1 FROM sqlite_schema WHERE name = 'nodes_fts');
CREATE VIRTUAL TABLE IF NOT EXISTS nodes_fts USING fts5(
  name,
  path,
  id UNINDEXED,
  tokenize = 'unicode61 remove_diacritics 2'
);
CREATE TABLE IF NOT EXISTS nodes_fts_rows (
  rowid INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE
);
CREATE TABLE IF NOT EXISTS nodes_fts_dirty (id TEXT PRIMARY KEY);
CREATE TABLE IF NOT EXISTS nodes_fts_backfill (id TEXT PRIMARY KEY);
CREATE TRIGGER IF NOT EXISTS nodes_fts_insert AFTER INSERT ON nodes
WHEN new.id != 'root' AND new.status = 'ready'
BEGIN
  INSERT OR IGNORE INTO nodes_fts_dirty(id) VALUES (new.id);
END;
DROP TRIGGER IF EXISTS nodes_fts_update;
CREATE TRIGGER IF NOT EXISTS nodes_fts_track_update AFTER UPDATE OF name, parent_id, status ON nodes
BEGIN
  INSERT OR IGNORE INTO nodes_fts_dirty(id)
    SELECT new.id WHERE old.status = 'ready' OR new.status = 'ready';
  INSERT OR IGNORE INTO nodes_fts_dirty(id)
    SELECT id FROM (
      WITH RECURSIVE subtree(id) AS (
        SELECT new.id WHERE new.type = 'folder'
          AND (new.name != old.name OR new.parent_id IS NOT old.parent_id)
        UNION
        SELECT n.id FROM nodes n JOIN subtree s ON n.parent_id = s.id WHERE n.status != 'deleted'
      )
      SELECT id FROM subtree WHERE id != new.id
    );
END;
CREATE TRIGGER IF NOT EXISTS nodes_fts_delete AFTER DELETE ON nodes
BEGIN
  INSERT OR IGNORE INTO nodes_fts_dirty(id) VALUES (old.id);
END;
`)
	if err != nil {
		return err
	}
	if err := s.migrateColumns(); err != nil {
		return err
	}
	if err := s.migrateShare(); err != nil {
		return err
	}
	if err := s.migrateData(); err != nil {
		return err
	}
	if err := s.migrateBots(); err != nil {
		return err
	}
	if err := s.migrateEditor(); err != nil {
		return err
	}
	if err := s.migrateSocial(); err != nil {
		return err
	}
	if err := s.migrateSocialSecrets(); err != nil {
		return err
	}
	if err := s.migrateMaintenance(); err != nil {
		return err
	}
	if err := s.migratePasskeys(); err != nil {
		return err
	}
	if err := s.migrateIPGuard(); err != nil {
		return err
	}
	return nil
}

func (s *Store) migrateColumns() error {
	_, _ = s.db.Exec(`ALTER TABLE nodes ADD COLUMN deleted_at TEXT`)
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS file_hashes (
  hash TEXT PRIMARY KEY,
  node_id TEXT NOT NULL UNIQUE REFERENCES nodes(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_file_hashes_node ON file_hashes(node_id);
`)
	return err
}

type nodeQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func pathForNode(ctx context.Context, db nodeQuerier, id string) (crumbs []domain.PathCrumb, pathText string, err error) {
	var chain []domain.PathCrumb
	cur := id
	for i := 0; i < 64; i++ {
		n, getErr := getNode(ctx, db, cur)
		if getErr != nil {
			return nil, "", getErr
		}
		name := n.Name
		if n.ID == "root" {
			name = "My Drive"
		}
		chain = append(chain, domain.PathCrumb{ID: n.ID, Name: name})
		if n.ParentID == nil || *n.ParentID == "" {
			break
		}
		cur = *n.ParentID
	}
	// reverse to root → leaf
	for i, j := 0, len(chain)-1; i < j; i, j = i+1, j-1 {
		chain[i], chain[j] = chain[j], chain[i]
	}
	parts := make([]string, len(chain))
	for i, c := range chain {
		parts[i] = c.Name
	}
	return chain, strings.Join(parts, " / "), nil
}

func (s *Store) upsertFTS(ctx context.Context, id string) error {
	if id == "" || id == "root" {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var ready bool
	if err := tx.QueryRowContext(ctx, searchIndexReady).Scan(&ready); err != nil || !ready {
		return err
	}
	n, err := getNode(ctx, tx, id)
	if err != nil {
		return err
	}
	if err := deleteFTS(ctx, tx, id); err != nil {
		return err
	}
	if n.Status == domain.StatusReady {
		if err := insertFTS(ctx, tx, n); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM nodes_fts_dirty WHERE id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) removeFTS(ctx context.Context, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var indexReady bool
	if err := tx.QueryRowContext(ctx, searchIndexReady).Scan(&indexReady); err != nil || !indexReady {
		return err
	}
	var ready bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM nodes WHERE id = ? AND status = 'ready')`, id).Scan(&ready); err != nil || ready {
		return err
	}
	if err := deleteFTS(ctx, tx, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM nodes_fts_dirty WHERE id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// BuildFTSQuery turns user text into a safe FTS5 MATCH expression (prefix on last term).
func BuildFTSQuery(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	fields := strings.Fields(raw)
	out := make([]string, 0, len(fields))
	for i, f := range fields {
		var b strings.Builder
		for _, r := range f {
			switch r {
			case '"', '*', '(', ')', ':', '^':
				continue
			default:
				b.WriteRune(r)
			}
		}
		term := b.String()
		if term == "" {
			continue
		}
		if i == len(fields)-1 {
			term += "*"
		}
		out = append(out, term)
	}
	return strings.Join(out, " AND ")
}

func (s *Store) Search(ctx context.Context, query string, limit int) ([]domain.SearchHit, error) {
	q := BuildFTSQuery(query)
	if q == "" {
		return nil, nil
	}
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var ready bool
	if err := tx.QueryRowContext(ctx, searchIndexReady).Scan(&ready); err != nil {
		return nil, err
	}
	if !ready {
		return nil, domain.ErrSearchPreparing
	}
	rows, err := tx.QueryContext(ctx, `
SELECT n.id, n.parent_id, n.name, n.type, n.mime_type, n.size, n.status, n.channel_id, n.deleted_at, n.created_at, n.updated_at,
       bm25(nodes_fts) AS rank
FROM nodes_fts
JOIN nodes n ON n.id = nodes_fts.id
WHERE nodes_fts MATCH ? AND n.status = 'ready'
ORDER BY rank
LIMIT ?`, q, limit)
	if err != nil {
		return nil, err
	}

	type row struct {
		node domain.Node
		rank float64
	}
	var pending []row
	for rows.Next() {
		var n domain.Node
		var parent sql.NullString
		var deleted sql.NullString
		var created, updated string
		var rank float64
		if err := rows.Scan(
			&n.ID, &parent, &n.Name, &n.Type, &n.MimeType, &n.Size, &n.Status, &n.ChannelID, &deleted, &created, &updated, &rank,
		); err != nil {
			rows.Close()
			return nil, err
		}
		if parent.Valid {
			n.ParentID = &parent.String
		}
		if deleted.Valid {
			t, _ := time.Parse(time.RFC3339Nano, deleted.String)
			n.DeletedAt = &t
		}
		n.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
		n.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updated)
		pending = append(pending, row{node: n, rank: rank})
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	hits := make([]domain.SearchHit, 0, len(pending))
	for _, p := range pending {
		path, _, err := pathForNode(ctx, tx, p.node.ID)
		if err != nil {
			return nil, err
		}
		hits = append(hits, domain.SearchHit{Node: p.node, Path: path, Rank: p.rank})
	}
	return hits, nil
}

func (s *Store) EnsureRoot(ctx context.Context) (domain.Node, error) {
	const rootID = "root"
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err := s.db.ExecContext(ctx, `
INSERT INTO nodes (id, parent_id, name, type, mime_type, size, status, channel_id, created_at, updated_at)
VALUES (?, NULL, 'Root', 'folder', 'inode/directory', 0, 'ready', 0, ?, ?)
ON CONFLICT(id) DO NOTHING
`, rootID, now, now)
	if err != nil {
		return domain.Node{}, err
	}
	return s.Get(ctx, rootID)
}

func (s *Store) Get(ctx context.Context, id string) (domain.Node, error) {
	return getNode(ctx, s.db, id)
}

func getNode(ctx context.Context, db nodeQuerier, id string) (domain.Node, error) {
	row := db.QueryRowContext(ctx, `
SELECT id, parent_id, name, type, mime_type, size, status, channel_id, deleted_at, created_at, updated_at
FROM nodes WHERE id = ? AND status != 'deleted'`, id)
	return scanNode(row)
}

func (s *Store) GetDeleted(ctx context.Context, id string) (domain.Node, error) {
	row := s.db.QueryRowContext(ctx, `
SELECT id, parent_id, name, type, mime_type, size, status, channel_id, deleted_at, created_at, updated_at
FROM nodes WHERE id = ? AND status = 'deleted'`, id)
	return scanNode(row)
}

func (s *Store) ListChildren(ctx context.Context, parentID string) ([]domain.Node, error) {
	// Repeat the partial index predicate so SQLite can use idx_nodes_parent.
	rows, err := s.db.QueryContext(ctx, `
SELECT id, parent_id, name, type, mime_type, size, status, channel_id, deleted_at, created_at, updated_at
FROM nodes WHERE parent_id = ? AND status = 'ready' AND status != 'deleted' ORDER BY type DESC, name COLLATE NOCASE`, parentID)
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

func (s *Store) ListReady(ctx context.Context, limit int) ([]domain.Node, error) {
	if limit <= 0 || limit > 1000 {
		limit = 1000
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT id, parent_id, name, type, mime_type, size, status, channel_id, deleted_at, created_at, updated_at
FROM nodes WHERE status = 'ready' AND id != 'root' ORDER BY type DESC, updated_at DESC, name COLLATE NOCASE LIMIT ?`, limit)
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

func (s *Store) Create(ctx context.Context, node domain.Node) (domain.Node, error) {
	if node.ID == "" {
		node.ID = uuid.NewString()
	}
	now := time.Now().UTC()
	node.CreatedAt = now
	node.UpdatedAt = now
	_, err := s.db.ExecContext(ctx, `
INSERT INTO nodes (id, parent_id, name, type, mime_type, size, status, channel_id, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		node.ID, node.ParentID, node.Name, node.Type, node.MimeType, node.Size, node.Status, node.ChannelID,
		now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano),
	)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return domain.Node{}, domain.ErrConflict
		}
		return domain.Node{}, err
	}
	if node.Status == domain.StatusReady {
		_ = s.upsertFTS(ctx, node.ID)
	}
	return node, nil
}

func (s *Store) UpdateStatus(ctx context.Context, id string, status domain.NodeStatus) error {
	res, err := s.db.ExecContext(ctx, `
UPDATE nodes SET status = ?, updated_at = ? WHERE id = ? AND status != 'deleted'`,
		status, time.Now().UTC().Format(time.RFC3339Nano), id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return domain.ErrNotFound
	}
	switch status {
	case domain.StatusReady, domain.StatusPending:
		_ = s.upsertFTS(ctx, id)
	case domain.StatusDeleted:
		_ = s.removeFTS(ctx, id)
	}
	return nil
}

func (s *Store) UpdateSize(ctx context.Context, id string, size int64) error {
	res, err := s.db.ExecContext(ctx, `
UPDATE nodes SET size = ?, updated_at = ? WHERE id = ? AND status != 'deleted'`,
		size, time.Now().UTC().Format(time.RFC3339Nano), id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return domain.ErrNotFound
	}
	return nil
}

// Replace publishes a staged file and trashes the old file in one transaction.
func (s *Store) Replace(ctx context.Context, id, name string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var parentID string
	if err := tx.QueryRowContext(ctx, `SELECT parent_id FROM nodes WHERE id = ? AND type = 'file' AND status = 'pending'`, id).Scan(&parentID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.ErrNotFound
		}
		return err
	}
	var previousID, previousType, previousStatus string
	err = tx.QueryRowContext(ctx, `SELECT id, type, status FROM nodes WHERE parent_id = ? AND name = ? AND id != ? AND status != 'deleted'`, parentID, name, id).Scan(&previousID, &previousType, &previousStatus)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if previousType == string(domain.NodeFolder) || previousStatus == string(domain.StatusPending) {
		return domain.ErrConflict
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if previousID != "" {
		if _, err := tx.ExecContext(ctx, `UPDATE nodes SET status = 'deleted', deleted_at = ?, updated_at = ? WHERE id = ?`, now, now, previousID); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE nodes SET name = ?, status = 'ready', updated_at = ? WHERE id = ?`, name, now, id); err != nil {
		return err
	}
	// Refresh the search index in the same transaction. Overwriting through
	// S3/WebDAV used to pay for two additional serialized SQLite write
	// transactions after this commit. Update triggers have already marked the
	// old and new rows dirty, so if the index is still building or a statement
	// fails, PrepareSearch can still repair the rows from those markers.
	var indexReady bool
	if err := tx.QueryRowContext(ctx, searchIndexReady).Scan(&indexReady); err == nil && indexReady {
		if previousID != "" {
			if err := deleteFTS(ctx, tx, previousID); err == nil {
				_, _ = tx.ExecContext(ctx, `DELETE FROM nodes_fts_dirty WHERE id = ?`, previousID)
			}
		}
		_ = refreshFTS(ctx, tx, []string{id})
	}
	return tx.Commit()
}

func (s *Store) Rename(ctx context.Context, id, name string) error {
	res, err := s.db.ExecContext(ctx, `
UPDATE nodes SET name = ?, updated_at = ? WHERE id = ? AND status != 'deleted'`,
		name, time.Now().UTC().Format(time.RFC3339Nano), id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return domain.ErrNotFound
	}
	node, err := s.Get(ctx, id)
	if err != nil {
		return nil
	}
	if node.Type == domain.NodeFolder {
		_ = s.reindexTree(ctx, id)
	} else {
		_ = s.upsertFTS(ctx, id)
	}
	return nil
}

func (s *Store) Move(ctx context.Context, id, parentID string) error {
	if id == "root" {
		return domain.ErrValidation
	}
	if parentID == "" {
		parentID = "root"
	}
	node, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	curParent := "root"
	if node.ParentID != nil && *node.ParentID != "" {
		curParent = *node.ParentID
	}
	if curParent == parentID {
		return nil
	}
	if id == parentID {
		return fmt.Errorf("%w: cannot move into itself", domain.ErrValidation)
	}
	parent, err := s.Get(ctx, parentID)
	if err != nil {
		return err
	}
	if parent.Type != domain.NodeFolder {
		return fmt.Errorf("%w: destination is not a folder", domain.ErrValidation)
	}
	if node.Type == domain.NodeFolder {
		subtree, err := s.folderSubtreeIDs(ctx, id)
		if err != nil {
			return err
		}
		if subtree[parentID] {
			return fmt.Errorf("%w: cannot move folder into itself or a subfolder", domain.ErrValidation)
		}
	}
	if existing, err := s.FindChildByName(ctx, parentID, node.Name); err == nil && existing.ID != id {
		return domain.ErrConflict
	} else if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return err
	}

	now := time.Now().UTC().Format(time.RFC3339Nano)
	res, err := s.db.ExecContext(ctx, `
UPDATE nodes SET parent_id = ?, updated_at = ? WHERE id = ? AND status != 'deleted'`,
		nullIfRoot(parentID), now, id)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return domain.ErrConflict
		}
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return domain.ErrNotFound
	}
	if node.Type == domain.NodeFolder {
		return s.reindexTree(ctx, id)
	}
	return s.upsertFTS(ctx, id)
}

func nullIfRoot(parentID string) any {
	if parentID == "root" {
		return "root"
	}
	return parentID
}

func (s *Store) folderSubtreeIDs(ctx context.Context, folderID string) (map[string]bool, error) {
	out := map[string]bool{folderID: true}
	queue := []string{folderID}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		children, err := s.ListChildren(ctx, cur)
		if err != nil {
			return nil, err
		}
		for _, c := range children {
			out[c.ID] = true
			if c.Type == domain.NodeFolder {
				queue = append(queue, c.ID)
			}
		}
	}
	return out, nil
}

func (s *Store) SoftDelete(ctx context.Context, id string) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	res, err := s.db.ExecContext(ctx, `
UPDATE nodes SET status = 'deleted', deleted_at = ?, updated_at = ? WHERE id = ? AND status != 'deleted'`,
		now, now, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return domain.ErrNotFound
	}
	_ = s.removeFTS(ctx, id)
	return nil
}

func (s *Store) ListTrashRoots(ctx context.Context, limit int) ([]domain.Node, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT n.id, n.parent_id, n.name, n.type, n.mime_type, n.size, n.status, n.channel_id, n.deleted_at, n.created_at, n.updated_at
FROM nodes n
WHERE n.status = 'deleted' AND n.id != 'root'
  AND (n.parent_id IS NULL OR NOT EXISTS (
    SELECT 1 FROM nodes p WHERE p.id = n.parent_id AND p.status = 'deleted'
  ))
ORDER BY COALESCE(n.deleted_at, n.updated_at) DESC
LIMIT ?`, limit)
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

func (s *Store) ListDeletedChildren(ctx context.Context, parentID string) ([]domain.Node, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT id, parent_id, name, type, mime_type, size, status, channel_id, deleted_at, created_at, updated_at
FROM nodes WHERE parent_id = ? AND status = 'deleted' ORDER BY type DESC, name COLLATE NOCASE`, parentID)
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

func (s *Store) HardDelete(ctx context.Context, id string) error {
	if id == "root" {
		return domain.ErrValidation
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM nodes WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return domain.ErrNotFound
	}
	_ = s.removeFTS(ctx, id)
	return nil
}

func (s *Store) FindChildByName(ctx context.Context, parentID, name string) (domain.Node, error) {
	row := s.db.QueryRowContext(ctx, `
SELECT id, parent_id, name, type, mime_type, size, status, channel_id, deleted_at, created_at, updated_at
FROM nodes WHERE parent_id = ? AND name = ? AND status != 'deleted'`, parentID, name)
	return scanNode(row)
}

func (s *Store) ReplaceParts(ctx context.Context, fileID string, parts []domain.FilePart) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `DELETE FROM file_parts WHERE file_id = ?`, fileID); err != nil {
		return err
	}
	for _, p := range parts {
		if p.ID == "" {
			p.ID = uuid.NewString()
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO file_parts (id, file_id, part_no, message_id, size, channel_id)
VALUES (?, ?, ?, ?, ?, ?)`, p.ID, fileID, p.PartNo, p.MessageID, p.Size, p.ChannelID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) ListByFile(ctx context.Context, fileID string) ([]domain.FilePart, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT id, file_id, part_no, message_id, size, channel_id
FROM file_parts WHERE file_id = ? ORDER BY part_no`, fileID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.FilePart
	for rows.Next() {
		var p domain.FilePart
		if err := rows.Scan(&p.ID, &p.FileID, &p.PartNo, &p.MessageID, &p.Size, &p.ChannelID); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) DeleteByFile(ctx context.Context, fileID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM file_parts WHERE file_id = ?`, fileID)
	return err
}

func (s *Store) FindByContentHash(ctx context.Context, hash string) (domain.Node, error) {
	if hash == "" {
		return domain.Node{}, domain.ErrNotFound
	}
	row := s.db.QueryRowContext(ctx, `
SELECT n.id, n.parent_id, n.name, n.type, n.mime_type, n.size, n.status, n.channel_id, n.deleted_at, n.created_at, n.updated_at
FROM file_hashes h
JOIN nodes n ON n.id = h.node_id
WHERE h.hash = ? AND n.status = 'ready'`, hash)
	return scanNode(row)
}

func (s *Store) SetContentHash(ctx context.Context, nodeID, hash string) error {
	if nodeID == "" || hash == "" {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `
INSERT INTO file_hashes (hash, node_id) VALUES (?, ?)
ON CONFLICT(hash) DO UPDATE SET node_id = excluded.node_id`, hash, nodeID)
	return err
}

type scanner interface {
	Scan(dest ...any) error
}

func scanNode(row scanner) (domain.Node, error) {
	var n domain.Node
	var parent sql.NullString
	var deleted sql.NullString
	var created, updated string
	err := row.Scan(&n.ID, &parent, &n.Name, &n.Type, &n.MimeType, &n.Size, &n.Status, &n.ChannelID, &deleted, &created, &updated)
	if err == sql.ErrNoRows {
		return domain.Node{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Node{}, err
	}
	if parent.Valid {
		n.ParentID = &parent.String
	}
	if deleted.Valid {
		t, _ := time.Parse(time.RFC3339Nano, deleted.String)
		n.DeletedAt = &t
	}
	n.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
	n.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updated)
	return n, nil
}

// StorageStats aggregates drive consumption for the dashboard. The daily
// series is derived from created_at, so no sampling table or write path is
// needed; it reflects upload activity, not historical totals.
func (s *Store) StorageStats(ctx context.Context, days int) (domain.StorageStats, error) {
	if days <= 0 || days > 365 {
		days = 30
	}
	var st domain.StorageStats
	err := s.db.QueryRowContext(ctx, `
SELECT
  COALESCE(SUM(CASE WHEN type = 'file' AND status != 'deleted' THEN size END), 0),
  COALESCE(SUM(CASE WHEN type = 'file' AND status != 'deleted' THEN 1 END), 0),
  COALESCE(SUM(CASE WHEN type = 'folder' AND status != 'deleted' THEN 1 END), 0),
  COALESCE(SUM(CASE WHEN status = 'deleted' AND type = 'file' THEN size END), 0),
  COALESCE(SUM(CASE WHEN status = 'deleted' AND type = 'file' THEN 1 END), 0)
FROM nodes WHERE id != 'root'`).Scan(
		&st.TotalBytes, &st.TotalFiles, &st.TotalFolders, &st.TrashBytes, &st.TrashFiles)
	if err != nil {
		return st, err
	}

	kinds, err := s.db.QueryContext(ctx, `
SELECT CASE
    WHEN mime_type LIKE 'video/%' THEN 'video'
    WHEN mime_type LIKE 'image/%' THEN 'image'
    WHEN mime_type LIKE 'audio/%' THEN 'audio'
    ELSE 'other' END,
  COUNT(*), COALESCE(SUM(size), 0)
FROM nodes WHERE type = 'file' AND status = 'ready' GROUP BY 1 ORDER BY 3 DESC`)
	if err != nil {
		return st, err
	}
	defer kinds.Close()
	for kinds.Next() {
		var k domain.StorageKindStats
		if err := kinds.Scan(&k.Kind, &k.Count, &k.Bytes); err != nil {
			return st, err
		}
		st.ByKind = append(st.ByKind, k)
	}
	if err := kinds.Err(); err != nil {
		return st, err
	}

	chans, err := s.db.QueryContext(ctx, `
SELECT channel_id, COUNT(*), COALESCE(SUM(size), 0)
FROM nodes WHERE type = 'file' AND status = 'ready' AND channel_id != 0
GROUP BY channel_id ORDER BY 3 DESC`)
	if err != nil {
		return st, err
	}
	defer chans.Close()
	for chans.Next() {
		var c domain.StorageBucketStats
		if err := chans.Scan(&c.ChannelID, &c.Count, &c.Bytes); err != nil {
			return st, err
		}
		st.ByChannel = append(st.ByChannel, c)
	}
	if err := chans.Err(); err != nil {
		return st, err
	}

	daily, err := s.db.QueryContext(ctx, `
SELECT date(created_at), COUNT(*), COALESCE(SUM(size), 0)
FROM nodes
WHERE type = 'file' AND status != 'deleted' AND created_at >= date('now', '-' || ? || ' days')
GROUP BY 1 ORDER BY 1`, days-1)
	if err != nil {
		return st, err
	}
	defer daily.Close()
	for daily.Next() {
		var d domain.DayPoint
		if err := daily.Scan(&d.Day, &d.Count, &d.Bytes); err != nil {
			return st, err
		}
		st.Daily = append(st.Daily, d)
	}
	if err := daily.Err(); err != nil {
		return st, err
	}
	if report, err := s.LastTrashRetentionReport(ctx); err == nil {
		st.TrashRetention = &report
	} else if !errors.Is(err, domain.ErrNotFound) {
		return st, err
	}
	return st, nil
}

// Ensure Store implements ports.
var (
	_ domain.NodeRepository        = (*Store)(nil)
	_ domain.PartRepository        = (*Store)(nil)
	_ domain.EditProjectRepository = (*Store)(nil)
	_ domain.MaintenanceRepository = (*Store)(nil)
)

func (s *Store) String() string { return fmt.Sprintf("sqlite.Store(%p)", s) }
