package backup

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vrc/nimbus/internal/secret"
)

func TestS3BackupConfigEncryptedAtRestAndLegacyMigrated(t *testing.T) {
	t.Setenv("NIMBUS_ENCRYPTION_KEY", strings.Repeat("88", 32))

	// Saving encrypts the secret key and session token.
	dir := t.TempDir()
	cfg := S3Config{
		Enabled:      true,
		Endpoint:     "https://s3.example.com",
		Region:       "us-east-1",
		Bucket:       "backups",
		Prefix:       "nimbus",
		AccessKeyID:  "AKIAEXAMPLE",
		SecretKey:    "super-secret-key",
		SessionToken: "super-session-token",
		UseSSL:       true,
	}
	if err := SaveConfig(dir, cfg); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "backup_s3.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !secret.IsEncrypted(raw) {
		t.Fatalf("backup_s3.json is not encrypted: %q", raw)
	}
	if bytes.Contains(raw, []byte("super-secret-key")) || bytes.Contains(raw, []byte("super-session-token")) {
		t.Fatal("backup_s3.json leaks plaintext credentials")
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("backup_s3.json mode = %o, want 600", st.Mode().Perm())
	}
	loaded, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.SecretKey != cfg.SecretKey || loaded.SessionToken != cfg.SessionToken {
		t.Fatalf("loaded config lost credentials: %+v", loaded)
	}

	// Legacy plaintext files are migrated on load.
	legacyDir := t.TempDir()
	legacy := S3Config{
		Enabled:     true,
		Endpoint:    "https://s3.example.com",
		Region:      "us-east-1",
		Bucket:      "old",
		AccessKeyID: "OLDKEY",
		SecretKey:   "legacy-secret",
		UseSSL:      true,
	}
	legacyRaw, err := json.MarshalIndent(legacy, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	legacyPath := filepath.Join(legacyDir, "backup_s3.json")
	if err := os.WriteFile(legacyPath, append(legacyRaw, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err = LoadConfig(legacyDir)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.SecretKey != "legacy-secret" {
		t.Fatalf("legacy secret = %q", loaded.SecretKey)
	}
	raw, err = os.ReadFile(legacyPath)
	if err != nil {
		t.Fatal(err)
	}
	if !secret.IsEncrypted(raw) || bytes.Contains(raw, []byte("legacy-secret")) {
		t.Fatalf("legacy backup config not migrated: %q", raw)
	}

	// A different key fails closed.
	t.Setenv("NIMBUS_ENCRYPTION_KEY", strings.Repeat("99", 32))
	if _, err := LoadConfig(legacyDir); err == nil {
		t.Fatal("LoadConfig with a different key succeeded")
	}
}

func TestLoadConfigMissingFileDoesNotCreateSecretKey(t *testing.T) {
	t.Setenv("NIMBUS_ENCRYPTION_KEY", "")
	dir := t.TempDir()
	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.UseSSL || cfg.Region != "us-east-1" {
		t.Fatalf("default config = %+v", cfg)
	}
	if _, err := os.Stat(filepath.Join(dir, secret.KeyFileName)); !os.IsNotExist(err) {
		t.Fatalf("LoadConfig created %s for a missing config: %v", secret.KeyFileName, err)
	}
}
