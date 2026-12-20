package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vrc/nimbus/internal/encryption"
)

func TestRunDecryptCommandUsesEnvKey(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DATA_DIR", dir)
	t.Setenv("NIMBUS_ENCRYPTION_KEY", strings.Repeat("ab", 32))

	enc, err := encryption.New(bytes.Repeat([]byte{0xab}, 32))
	if err != nil {
		t.Fatal(err)
	}
	plain := []byte("sqlite bytes")
	sealed, err := enc.Encrypt(plain)
	if err != nil {
		t.Fatal(err)
	}
	in := filepath.Join(dir, "backup.sqlite.enc")
	out := filepath.Join(dir, "backup.sqlite")
	if err := os.WriteFile(in, sealed, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runDecryptCommand([]string{in, out}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("decrypted = %q, want %q", got, plain)
	}
}

func TestRunDecryptCommandRejectsPlaintextInput(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DATA_DIR", dir)
	t.Setenv("NIMBUS_ENCRYPTION_KEY", strings.Repeat("ab", 32))
	in := filepath.Join(dir, "plain.sqlite")
	if err := os.WriteFile(in, []byte("sqlite bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runDecryptCommand([]string{in, filepath.Join(dir, "out.sqlite")}); err == nil {
		t.Fatal("expected plaintext input to be rejected")
	}
}
