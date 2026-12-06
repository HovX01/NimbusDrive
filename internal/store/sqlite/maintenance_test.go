package sqlite

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/vrc/nimbus/internal/domain"
)

func TestTrashRetentionQueries(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "maintenance.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.EnsureRoot(ctx); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	old := now.AddDate(0, 0, -40)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := st.db.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO nodes (id,parent_id,name,type,mime_type,size,status,channel_id,deleted_at,created_at,updated_at)
VALUES ('old-root','root','Old','folder','inode/directory',0,'deleted',0,?,?,?)`,
		formatTime(old), formatTime(old), formatTime(old))
	exec(`INSERT INTO nodes (id,parent_id,name,type,mime_type,size,status,channel_id,deleted_at,created_at,updated_at)
VALUES ('old-child','old-root','child.bin','file','application/octet-stream',10,'deleted',7,?,?,?)`,
		formatTime(old), formatTime(old), formatTime(old))
	exec(`INSERT INTO nodes (id,parent_id,name,type,mime_type,size,status,channel_id,deleted_at,created_at,updated_at)
VALUES ('old-file','root','gone.bin','file','application/octet-stream',5,'deleted',7,?,?,?)`,
		formatTime(old), formatTime(old), formatTime(old))
	exec(`INSERT INTO nodes (id,parent_id,name,type,mime_type,size,status,channel_id,deleted_at,created_at,updated_at)
VALUES ('new-file','root','newer.bin','file','application/octet-stream',3,'deleted',7,?,?,?)`,
		formatTime(now), formatTime(now), formatTime(now))

	roots, err := st.ExpiredTrashRoots(ctx, now.AddDate(0, 0, -30), 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(roots) != 2 {
		t.Fatalf("expired roots = %+v", roots)
	}
	ids := map[string]bool{}
	for _, root := range roots {
		ids[root.ID] = true
	}
	if !ids["old-root"] || !ids["old-file"] || ids["old-child"] || ids["new-file"] {
		t.Fatalf("expired roots = %+v", roots)
	}

	stats, err := st.TrashSubtreeStats(ctx, "old-root")
	if err != nil {
		t.Fatal(err)
	}
	if stats.Files != 1 || stats.Folders != 1 || stats.Bytes != 10 {
		t.Fatalf("subtree stats = %+v", stats)
	}

	report := domain.TrashRetentionReport{
		RanAt:         now,
		Days:          30,
		Files:         2,
		Folders:       1,
		Bytes:         15,
		DBBytesBefore: 4096,
		DBBytesAfter:  2048,
		BlobsKept:     true,
		Note:          "test run",
	}
	if err := st.SaveTrashRetentionReport(ctx, report); err != nil {
		t.Fatal(err)
	}
	got, err := st.LastTrashRetentionReport(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got.Files != report.Files || got.Folders != report.Folders || !got.BlobsKept || got.Note != report.Note {
		t.Fatalf("report = %+v", got)
	}
	if size, err := st.DatabaseBytes(ctx); err != nil || size == 0 {
		t.Fatalf("database bytes = %d, %v", size, err)
	}
	statsPayload, err := st.StorageStats(ctx, 30)
	if err != nil {
		t.Fatal(err)
	}
	if statsPayload.TrashRetention == nil || statsPayload.TrashRetention.Note != report.Note {
		t.Fatalf("storage stats retention = %+v", statsPayload.TrashRetention)
	}
}

func TestCompactDropsDeletedSearchRows(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "compact.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.EnsureRoot(ctx); err != nil {
		t.Fatal(err)
	}
	now := formatTime(time.Now().UTC())
	if _, err := st.db.ExecContext(ctx, `
INSERT INTO nodes (id,parent_id,name,type,mime_type,size,status,channel_id,created_at,updated_at)
VALUES ('gone','root','gone.bin','file','application/octet-stream',0,'ready',7,?,?)`, now, now); err != nil {
		t.Fatal(err)
	}
	if err := st.PrepareSearch(ctx); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := st.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM nodes_fts WHERE id = 'gone'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("indexed rows = %d", count)
	}
	if err := st.HardDelete(ctx, "gone"); err != nil {
		t.Fatal(err)
	}
	if err := st.Compact(ctx); err != nil {
		t.Fatal(err)
	}
	if err := st.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM nodes_fts WHERE id = 'gone'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("deleted row stayed in the search index: %d", count)
	}
	var mode int
	if err := st.db.QueryRowContext(ctx, `PRAGMA auto_vacuum`).Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if mode != 2 {
		t.Fatalf("auto_vacuum = %d", mode)
	}
}
