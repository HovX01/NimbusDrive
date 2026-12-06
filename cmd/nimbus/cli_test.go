package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vrc/nimbus/internal/dbbackup"
)

func TestRequestVacuum(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s", r.Method)
		}
		if r.URL.Path != "/api/v1/maintenance/compact/local" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if r.Header.Get("X-Nimbus-Backup") != "backup-secret" {
			t.Errorf("backup header = %q", r.Header.Get("X-Nimbus-Backup"))
		}
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, `{"status":"compacted","reclaimed":2048}`)
	}))
	defer srv.Close()

	body, err := requestVacuum(context.Background(), srv.URL, "backup-secret")
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != `{"status":"compacted","reclaimed":2048}` {
		t.Fatalf("body = %s", body)
	}
}

func TestRequestVacuumSurfacesFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "database is locked", http.StatusConflict)
	}))
	defer srv.Close()

	if _, err := requestVacuum(context.Background(), srv.URL, ""); err == nil {
		t.Fatal("expected an error")
	}
}

func TestNextBackupDelay(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	every := 24 * time.Hour

	t.Run("no index", func(t *testing.T) {
		svc := dbbackup.NewService(t.TempDir(), nil, nil, "test", 0)
		if delay := nextBackupDelay(svc, every, now); delay != 0 {
			t.Fatalf("delay = %s", delay)
		}
	})

	t.Run("due when newest is older", func(t *testing.T) {
		svc := backupServiceWithAge(t, now.Add(-25*time.Hour), now.Add(-48*time.Hour))
		if delay := nextBackupDelay(svc, every, now); delay != 0 {
			t.Fatalf("delay = %s", delay)
		}
	})

	t.Run("waits for newest", func(t *testing.T) {
		svc := backupServiceWithAge(t, now.Add(-48*time.Hour), now.Add(-23*time.Hour))
		if delay := nextBackupDelay(svc, every, now); delay != time.Hour {
			t.Fatalf("delay = %s, want 1h", delay)
		}
	})

	t.Run("future timestamp is due", func(t *testing.T) {
		svc := backupServiceWithAge(t, now.Add(time.Hour))
		if delay := nextBackupDelay(svc, every, now); delay != 0 {
			t.Fatalf("delay = %s", delay)
		}
	})
}

func backupServiceWithAge(t *testing.T, created ...time.Time) *dbbackup.Service {
	t.Helper()
	dir := t.TempDir()
	entries := make([]dbbackup.Entry, 0, len(created))
	for i, at := range created {
		entries = append(entries, dbbackup.Entry{Name: fmt.Sprintf("backup-%d", i), CreatedAt: at})
	}
	body, err := json.Marshal(map[string]any{"backups": entries})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "db-backup-index.json"), body, 0o600); err != nil {
		t.Fatal(err)
	}
	return dbbackup.NewService(dir, nil, nil, "test", 0)
}
