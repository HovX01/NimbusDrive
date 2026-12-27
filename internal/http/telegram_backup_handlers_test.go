package httpserver

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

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
