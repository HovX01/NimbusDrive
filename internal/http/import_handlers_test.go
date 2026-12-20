package httpserver

import (
	"bytes"
	"context"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vrc/nimbus/internal/app"
	"github.com/vrc/nimbus/internal/domain"
	"github.com/vrc/nimbus/internal/encryption"
)

type fakeDatabaseImporter struct {
	got      []byte
	snapshot string
	count    domain.ImportSummary
	err      error
	restore  bool
}

func (f *fakeDatabaseImporter) SnapshotToFile(_ context.Context, path string) error {
	f.snapshot = path
	return nil
}

func (f *fakeDatabaseImporter) MergeDatabase(_ context.Context, path string) (domain.ImportSummary, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return domain.ImportSummary{}, err
	}
	f.got = b
	return f.count, f.err
}

func (f *fakeDatabaseImporter) RestoreDeletedDatabase(_ context.Context, path string) (domain.ImportSummary, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return domain.ImportSummary{}, err
	}
	f.got = b
	f.restore = true
	return f.count, f.err
}

func TestImportDatabaseUpload(t *testing.T) {
	fake := &fakeDatabaseImporter{count: domain.ImportSummary{FilesImported: 2}}
	s := &Server{svc: &app.Services{DataDir: t.TempDir(), DBImport: fake}}

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", "old.sqlite")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(part, "sqlite bytes")
	_ = writer.Close()

	req := httptest.NewRequest(http.MethodPost, "/api/v1/backups/import", &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	rec := httptest.NewRecorder()
	s.importDatabase(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	if string(fake.got) != "sqlite bytes" {
		t.Fatalf("import bytes = %q", fake.got)
	}
	if fake.snapshot == "" || filepath.Ext(fake.snapshot) != ".sqlite" {
		t.Fatalf("snapshot path = %q", fake.snapshot)
	}
	if !bytes.Contains(rec.Body.Bytes(), []byte(`"files_imported":2`)) {
		t.Fatalf("response = %s", rec.Body.String())
	}
}

func TestImportDatabaseRestoreDeletedMode(t *testing.T) {
	fake := &fakeDatabaseImporter{count: domain.ImportSummary{FilesImported: 1}}
	s := &Server{svc: &app.Services{DataDir: t.TempDir(), DBImport: fake}}

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", "old.sqlite")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(part, "sqlite bytes")
	if err := writer.WriteField("mode", "restore_deleted"); err != nil {
		t.Fatal(err)
	}
	_ = writer.Close()

	req := httptest.NewRequest(http.MethodPost, "/api/v1/backups/import", &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	rec := httptest.NewRecorder()
	s.importDatabase(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	if !fake.restore {
		t.Fatal("restore mode was not used")
	}
	if string(fake.got) != "sqlite bytes" {
		t.Fatalf("import bytes = %q", fake.got)
	}
}

func uploadImportRequest(t *testing.T, s *Server, content []byte, name string) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/backups/import", &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	rec := httptest.NewRecorder()
	s.importDatabase(rec, req)
	return rec
}

func TestImportDatabaseDecryptsEncryptedBackup(t *testing.T) {
	enc, err := encryption.New(bytes.Repeat([]byte{0x33}, 32))
	if err != nil {
		t.Fatal(err)
	}
	plain := []byte("sqlite bytes")
	sealed, err := enc.Encrypt(plain)
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeDatabaseImporter{count: domain.ImportSummary{FilesImported: 2}}
	s := &Server{svc: &app.Services{DataDir: t.TempDir(), DBImport: fake, Encryption: enc}}

	rec := uploadImportRequest(t, s, sealed, "old.sqlite.enc")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	if !bytes.Equal(fake.got, plain) {
		t.Fatalf("import bytes = %q, want decrypted %q", fake.got, plain)
	}
}

func TestImportDatabaseEncryptedBackupRequiresKey(t *testing.T) {
	enc, err := encryption.New(bytes.Repeat([]byte{0x33}, 32))
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := enc.Encrypt([]byte("sqlite bytes"))
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeDatabaseImporter{}
	s := &Server{svc: &app.Services{DataDir: t.TempDir(), DBImport: fake}}

	rec := uploadImportRequest(t, s, sealed, "old.sqlite.enc")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d body = %s, want 400", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "NIMBUS_ENCRYPTION_KEY") {
		t.Fatalf("error does not mention key: %s", rec.Body.String())
	}
	if fake.got != nil {
		t.Fatal("encrypted backup was merged without decrypting")
	}
}

func TestImportDatabaseEncryptedBackupRejectsWrongKey(t *testing.T) {
	enc, err := encryption.New(bytes.Repeat([]byte{0x33}, 32))
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := enc.Encrypt([]byte("sqlite bytes"))
	if err != nil {
		t.Fatal(err)
	}
	wrong, err := encryption.New(bytes.Repeat([]byte{0x44}, 32))
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeDatabaseImporter{}
	s := &Server{svc: &app.Services{DataDir: t.TempDir(), DBImport: fake, Encryption: wrong}}

	rec := uploadImportRequest(t, s, sealed, "old.sqlite.enc")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d body = %s, want 400", rec.Code, rec.Body.String())
	}
	if fake.got != nil {
		t.Fatal("backup with wrong key was merged")
	}
}
