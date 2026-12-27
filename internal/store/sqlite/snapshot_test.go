package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/vrc/nimbus/internal/domain"
)

func TestSnapshotToFileIncludesLiveWALData(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := Open(filepath.Join(dir, "live.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.EnsureRoot(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Create(ctx, domain.Node{
		ID: "snap-file", ParentID: strPtr("root"), Name: "snapshot.txt",
		Type: domain.NodeFile, MimeType: "text/plain", Size: 12, Status: domain.StatusReady,
	}); err != nil {
		t.Fatal(err)
	}

	snapshotPath := filepath.Join(dir, "snapshot.sqlite")
	if err := st.SnapshotToFile(ctx, snapshotPath); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Stat(snapshotPath + suffix); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("snapshot left sidecar %s: %v", suffix, err)
		}
	}

	snap, err := sql.Open("sqlite", snapshotPath+"?_pragma=query_only(1)")
	if err != nil {
		t.Fatal(err)
	}
	var name string
	if err := snap.QueryRowContext(ctx, `SELECT name FROM nodes WHERE id = 'snap-file'`).Scan(&name); err != nil {
		t.Fatal(err)
	}
	if name != "snapshot.txt" {
		t.Fatalf("snapshot name = %q", name)
	}
	var integrity string
	if err := snap.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&integrity); err != nil {
		t.Fatal(err)
	}
	if integrity != "ok" {
		t.Fatalf("snapshot integrity_check = %q", integrity)
	}
	if err := snap.Close(); err != nil {
		t.Fatal(err)
	}

	// The snapshot is a standalone database that the import path accepts.
	restored, err := Open(filepath.Join(t.TempDir(), "restored.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	summary, err := restored.MergeDatabase(ctx, snapshotPath)
	if err != nil {
		t.Fatalf("import snapshot: %v", err)
	}
	if summary.FilesImported != 1 {
		t.Fatalf("import summary = %+v", summary)
	}

	// The live database remains writable after taking a snapshot.
	if _, err := st.Create(ctx, domain.Node{
		ID: "after-file", ParentID: strPtr("root"), Name: "after.txt",
		Type: domain.NodeFile, MimeType: "text/plain", Size: 5, Status: domain.StatusReady,
	}); err != nil {
		t.Fatal(err)
	}
}

func TestSnapshotToFileRejectsExistingDestinationAndCanceledContext(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := Open(filepath.Join(dir, "live.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	existing := filepath.Join(dir, "existing.sqlite")
	if err := os.WriteFile(existing, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := st.SnapshotToFile(ctx, existing); err == nil {
		t.Fatal("expected existing destination to be rejected")
	}
	if got, err := os.ReadFile(existing); err != nil || string(got) != "keep" {
		t.Fatalf("existing destination modified: %q, %v", got, err)
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	target := filepath.Join(dir, "canceled.sqlite")
	if err := st.SnapshotToFile(canceled, target); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled snapshot error = %v, want context.Canceled", err)
	}
}

func strPtr(s string) *string { return &s }
