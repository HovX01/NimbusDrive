package httpserver

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/vrc/nimbus/internal/app"
	"github.com/vrc/nimbus/internal/dbbackup"
	"github.com/vrc/nimbus/internal/domain"
)

func TestIsLoopbackBackupRequest(t *testing.T) {
	tests := []struct {
		name       string
		remoteAddr string
		headers    map[string]string
		want       bool
	}{
		{name: "ipv4 loopback", remoteAddr: "127.0.0.1:1234", want: true},
		{name: "ipv6 loopback", remoteAddr: "[::1]:1234", want: true},
		{name: "private address", remoteAddr: "10.0.0.5:1234", want: false},
		{name: "public address", remoteAddr: "203.0.113.7:1234", want: false},
		{name: "loopback behind proxy", remoteAddr: "127.0.0.1:1234", headers: map[string]string{"X-Forwarded-For": "203.0.113.7"}, want: false},
		{name: "loopback with real ip", remoteAddr: "127.0.0.1:1234", headers: map[string]string{"X-Real-IP": "203.0.113.7"}, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest("POST", "/api/v1/backups/telegram/local", nil)
			r.RemoteAddr = tt.remoteAddr
			for k, v := range tt.headers {
				r.Header.Set(k, v)
			}
			if got := isLoopbackBackupRequest(r); got != tt.want {
				t.Fatalf("isLoopbackBackupRequest() = %v, want %v", got, tt.want)
			}
		})
	}
}

type backupTestDB struct{}

func (backupTestDB) SnapshotToFile(_ context.Context, path string) error {
	return os.WriteFile(path, []byte("sqlite snapshot"), 0o600)
}

type backupTestBlobs struct {
	domain.BlobStore
}

func (backupTestBlobs) EnsureStorageChannel(context.Context) (int64, error) { return 42, nil }

func (backupTestBlobs) UploadDocument(ctx context.Context, _ int64, _, _ string, r io.Reader, _ int64) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if _, err := io.Copy(io.Discard, r); err != nil {
		return 0, err
	}
	return 7, nil
}

type blockingTestBlobs struct {
	backupTestBlobs
	started chan struct{}
	release chan struct{}
}

func (b *blockingTestBlobs) UploadDocument(ctx context.Context, channelID int64, name, caption string, r io.Reader, size int64) (int, error) {
	close(b.started)
	select {
	case <-ctx.Done():
		return 0, ctx.Err()
	case <-b.release:
	}
	return b.backupTestBlobs.UploadDocument(ctx, channelID, name, caption, r, size)
}

func waitForBackupStatus(t *testing.T, svc *dbbackup.Service, check func(dbbackup.Status) bool) dbbackup.Status {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		st := svc.Status()
		if check(st) {
			return st
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("backup status condition not met: %+v", svc.Status())
	return dbbackup.Status{}
}

func TestTelegramBackupCompletesAfterRequestCancellation(t *testing.T) {
	svc := &app.Services{
		DBBackup: dbbackup.NewService(t.TempDir(), backupTestDB{}, backupTestBlobs{}, "test", 0),
	}
	s := &Server{svc: svc}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/backups/telegram", nil)
	ctx, cancel := context.WithCancel(req.Context())
	cancel()
	req = req.WithContext(ctx)
	rec := httptest.NewRecorder()

	s.startTelegramBackup(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
}

func TestTelegramBackupAsyncStartsAndCoalesces(t *testing.T) {
	blobs := &blockingTestBlobs{
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	svc := &app.Services{
		DBBackup: dbbackup.NewService(t.TempDir(), backupTestDB{}, blobs, "test", 0),
	}
	s := &Server{svc: svc}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/backups/telegram?async=1", nil)
	rec := httptest.NewRecorder()
	s.startTelegramBackup(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("async status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var startedResp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &startedResp); err != nil {
		t.Fatal(err)
	}
	if startedResp["status"] != "started" || startedResp["running"] != true {
		t.Fatalf("async response = %v", startedResp)
	}
	select {
	case <-blobs.started:
	case <-time.After(2 * time.Second):
		t.Fatal("background upload did not start")
	}

	again := httptest.NewRecorder()
	s.startTelegramBackup(again, httptest.NewRequest(http.MethodPost, "/api/v1/backups/telegram?async=1", nil))
	if again.Code != http.StatusAccepted {
		t.Fatalf("duplicate status = %d, body = %s", again.Code, again.Body.String())
	}
	var againResp map[string]any
	if err := json.Unmarshal(again.Body.Bytes(), &againResp); err != nil {
		t.Fatal(err)
	}
	if againResp["status"] != "already_running" || againResp["running"] != true {
		t.Fatalf("duplicate response = %v", againResp)
	}

	syncRec := httptest.NewRecorder()
	s.startTelegramBackup(syncRec, httptest.NewRequest(http.MethodPost, "/api/v1/backups/telegram", nil))
	if syncRec.Code != http.StatusConflict {
		t.Fatalf("sync status = %d, body = %s", syncRec.Code, syncRec.Body.String())
	}

	close(blobs.release)
	st := waitForBackupStatus(t, svc.DBBackup, func(st dbbackup.Status) bool {
		return !st.Running && st.LastEntry != nil
	})
	if st.LastError != "" {
		t.Fatalf("last error = %q", st.LastError)
	}

	listRec := httptest.NewRecorder()
	s.listTelegramBackups(listRec, httptest.NewRequest(http.MethodGet, "/api/v1/backups/telegram", nil))
	if listRec.Code != http.StatusOK {
		t.Fatalf("list status = %d, body = %s", listRec.Code, listRec.Body.String())
	}
	var listResp struct {
		Backups []dbbackup.Entry `json:"backups"`
		Status  dbbackup.Status  `json:"status"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Backups) != 1 || listResp.Status.LastEntry == nil || listResp.Status.Running {
		t.Fatalf("list response = %+v", listResp)
	}
}

func TestTelegramBackupAsyncSurvivesRequestCancellation(t *testing.T) {
	svc := &app.Services{
		DBBackup: dbbackup.NewService(t.TempDir(), backupTestDB{}, backupTestBlobs{}, "test", 0),
	}
	s := &Server{svc: svc}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/backups/telegram?async=1", nil)
	ctx, cancel := context.WithCancel(req.Context())
	cancel()
	req = req.WithContext(ctx)
	rec := httptest.NewRecorder()

	s.startTelegramBackup(rec, req)

	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	st := waitForBackupStatus(t, svc.DBBackup, func(st dbbackup.Status) bool {
		return !st.Running && st.LastEntry != nil
	})
	if st.LastError != "" {
		t.Fatalf("last error = %q", st.LastError)
	}
}
