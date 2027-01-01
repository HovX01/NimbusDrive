package s3gw

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vrc/nimbus/internal/secret"
)

func TestS3GatewayConfigEncryptedAtRestAndLegacyMigrated(t *testing.T) {
	t.Setenv("NIMBUS_ENCRYPTION_KEY", strings.Repeat("66", 32))
	dataDir := t.TempDir()
	legacy := map[string]any{
		"enabled":    true,
		"access_key": testAccessKey,
		"secret_key": testSecretKey,
		"region":     "eu-west-1",
	}
	rawLegacy, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dataDir, "s3gw.json")
	if err := os.WriteFile(path, rawLegacy, 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(dataDir, false, "us-east-1")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SecretKey != testSecretKey {
		t.Fatalf("legacy secret not loaded: %q", cfg.SecretKey)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !secret.IsEncrypted(raw) || bytes.Contains(raw, []byte(testSecretKey)) {
		t.Fatalf("s3gw.json was not encrypted during migration: %q", raw)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("s3gw.json mode = %o, want 600", st.Mode().Perm())
	}

	// Credential writes persist encrypted too and remain readable by the
	// hot-path credential loader.
	if _, cred, err := CreateCredential(dataDir, "laptop", false); err != nil {
		t.Fatal(err)
	} else {
		raw, err = os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !secret.IsEncrypted(raw) || bytes.Contains(raw, []byte(cred.SecretKey)) {
			t.Fatalf("new credential leaked plaintext into s3gw.json")
		}
		loader := NewCredentialLoader(dataDir, false, "us-east-1")
		if _, ok, err := loader.Authenticate(cred.AccessKey, cred.SecretKey); err != nil || !ok {
			t.Fatalf("loader rejected encrypted new credential: ok=%v err=%v", ok, err)
		}
	}

	// A different key must fail closed rather than regenerating credentials.
	t.Setenv("NIMBUS_ENCRYPTION_KEY", strings.Repeat("77", 32))
	if _, err := Load(dataDir, false, "us-east-1"); err == nil {
		t.Fatal("Load with a different key succeeded on encrypted s3gw.json")
	}
}
