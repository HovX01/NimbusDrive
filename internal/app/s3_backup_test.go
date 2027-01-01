package app

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vrc/nimbus/internal/secret"
)

func TestS3BackupSettingsEncryptedAtRestAndLegacyMigrated(t *testing.T) {
	t.Setenv("NIMBUS_ENCRYPTION_KEY", strings.Repeat("aa", 32))
	dataDir := t.TempDir()
	svc := &Services{DataDir: dataDir}

	input := S3BackupConfig{
		Endpoint:        "https://s3.example.com",
		Bucket:          "backups",
		Region:          "us-east-1",
		Prefix:          "nimbus",
		AccessKeyID:     "AKIAEXAMPLE",
		SecretAccessKey: "s3-backup-secret",
		SSL:             true,
		PathStyle:       true,
		Enabled:         true,
	}
	settings, err := svc.SaveS3BackupConfig(input)
	if err != nil {
		t.Fatal(err)
	}
	if !settings.SecretKeySet || settings.SecretAccessKey != "" {
		t.Fatalf("redacted settings leaked secret: %+v", settings)
	}
	path := filepath.Join(dataDir, "s3-backup.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !secret.IsEncrypted(raw) || bytes.Contains(raw, []byte("s3-backup-secret")) {
		t.Fatalf("s3-backup.json not encrypted: %q", raw)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("s3-backup.json mode = %o, want 600", st.Mode().Perm())
	}
	loaded, err := svc.loadS3BackupConfig()
	if err != nil {
		t.Fatal(err)
	}
	if loaded.SecretAccessKey != "s3-backup-secret" {
		t.Fatalf("loaded secret = %q", loaded.SecretAccessKey)
	}

	// Legacy plaintext configs are migrated on read.
	legacyDir := t.TempDir()
	legacySvc := &Services{DataDir: legacyDir}
	legacy := S3BackupConfig{
		Endpoint:        "https://old.example.com",
		Bucket:          "old",
		Region:          "us-east-1",
		AccessKeyID:     "OLD",
		SecretAccessKey: "legacy-s3-secret",
		SSL:             true,
	}
	legacyRaw, err := json.MarshalIndent(legacy, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	legacyPath := filepath.Join(legacyDir, "s3-backup.json")
	if err := os.WriteFile(legacyPath, append(legacyRaw, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err = legacySvc.loadS3BackupConfig()
	if err != nil {
		t.Fatal(err)
	}
	if loaded.SecretAccessKey != "legacy-s3-secret" {
		t.Fatalf("legacy secret = %q", loaded.SecretAccessKey)
	}
	raw, err = os.ReadFile(legacyPath)
	if err != nil {
		t.Fatal(err)
	}
	if !secret.IsEncrypted(raw) || bytes.Contains(raw, []byte("legacy-s3-secret")) {
		t.Fatalf("legacy s3-backup.json not migrated: %q", raw)
	}

	// A different key must fail clearly.
	t.Setenv("NIMBUS_ENCRYPTION_KEY", strings.Repeat("bb", 32))
	if _, err := legacySvc.loadS3BackupConfig(); err == nil {
		t.Fatal("loadS3BackupConfig with a different key succeeded")
	}
}
