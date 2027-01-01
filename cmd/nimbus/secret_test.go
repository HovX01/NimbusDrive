package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vrc/nimbus/internal/config"
	"github.com/vrc/nimbus/internal/secret"
)

func TestRunSecretCommandRevealsEncryptedBootstrapSecret(t *testing.T) {
	dir := t.TempDir()
	for _, key := range []string{
		"JWT_SECRET",
		"NIMBUS_ACCESS_SECRET",
		"NIMBUS_API_KEY",
		"NIMBUS_BACKUP_SECRET",
	} {
		t.Setenv(key, "")
	}
	t.Setenv("DATA_DIR", dir)
	t.Setenv("NIMBUS_ENCRYPTION_KEY", strings.Repeat("ab", 32))

	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "api.key"))
	if err != nil {
		t.Fatal(err)
	}
	if !secret.IsEncrypted(raw) || strings.Contains(string(raw), cfg.APIKey) {
		t.Fatalf("api.key was not encrypted at rest: %q", raw)
	}

	out := captureStdout(t, func() {
		if err := runSecretCommand([]string{"show", "api.key"}); err != nil {
			t.Errorf("runSecretCommand: %v", err)
		}
	})
	if strings.TrimSpace(out) != cfg.APIKey {
		t.Fatalf("secret show output = %q, want %q", strings.TrimSpace(out), cfg.APIKey)
	}

	// The legacy plaintext file remains readable without key material, and the
	// command must reject unknown names or malformed usage.
	plainDir := t.TempDir()
	t.Setenv("DATA_DIR", plainDir)
	t.Setenv("NIMBUS_ENCRYPTION_KEY", "")
	const legacy = "legacy-plain-access-secret"
	if err := os.WriteFile(filepath.Join(plainDir, "access.secret"), []byte(legacy+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	plainOut := captureStdout(t, func() {
		if err := runSecretCommand([]string{"show", "access.secret"}); err != nil {
			t.Errorf("runSecretCommand legacy: %v", err)
		}
	})
	if strings.TrimSpace(plainOut) != legacy {
		t.Fatalf("legacy secret show output = %q, want %q", strings.TrimSpace(plainOut), legacy)
	}
	if err := runSecretCommand([]string{"show", "unknown"}); err == nil {
		t.Fatal("unknown secret name was accepted")
	}
	if err := runSecretCommand([]string{"get", "api.key"}); err == nil {
		t.Fatal("malformed usage was accepted")
	}
}

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = old }()
	fn()
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	return string(out)
}
