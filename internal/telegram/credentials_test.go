package telegram

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vrc/nimbus/internal/secret"
)

func TestStoredTelegramCredentialsEncryptedAndMigrated(t *testing.T) {
	t.Setenv("NIMBUS_ENCRYPTION_KEY", strings.Repeat("cc", 32))
	dataDir := t.TempDir()
	path := filepath.Join(dataDir, "telegram_api.json")
	legacy := []byte(`{"api_id":12345,"api_hash":"legacy-api-hash"}` + "\n")
	if err := os.WriteFile(path, legacy, 0o600); err != nil {
		t.Fatal(err)
	}

	c := New(0, "", dataDir)
	if c.credsErr != nil {
		t.Fatal(c.credsErr)
	}
	if c.apiID != 12345 || c.apiHash != "legacy-api-hash" {
		t.Fatalf("loaded creds = %d %q", c.apiID, c.apiHash)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !secret.IsEncrypted(raw) || bytes.Contains(raw, []byte("legacy-api-hash")) {
		t.Fatalf("telegram_api.json was not encrypted during migration: %q", raw)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("telegram_api.json mode = %o, want 600", st.Mode().Perm())
	}

	if err := c.saveCreds(67890, "new-api-hash"); err != nil {
		t.Fatal(err)
	}
	raw, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !secret.IsEncrypted(raw) || bytes.Contains(raw, []byte("new-api-hash")) {
		t.Fatalf("saved telegram_api.json not encrypted: %q", raw)
	}
	reloaded := New(0, "", dataDir)
	if reloaded.credsErr != nil || reloaded.apiID != 67890 || reloaded.apiHash != "new-api-hash" {
		t.Fatalf("reloaded creds = %d %q err=%v", reloaded.apiID, reloaded.apiHash, reloaded.credsErr)
	}

	// Tampering or a different key must surface an error instead of silently
	// dropping stored credentials or regenerating them.
	t.Setenv("NIMBUS_ENCRYPTION_KEY", strings.Repeat("dd", 32))
	broken := New(0, "", dataDir)
	if broken.credsErr == nil {
		t.Fatal("New with a different key did not report an error")
	}
	if err := broken.Start(context.Background()); err == nil {
		t.Fatal("Start swallowed the unreadable credentials error")
	}
}
