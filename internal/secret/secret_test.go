package secret

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testKey(seed byte) string {
	return strings.Repeat(hex.EncodeToString([]byte{seed}), KeySize)
}

func TestEnvKeyRoundTripAndPurposeSeparation(t *testing.T) {
	t.Setenv("NIMBUS_ENCRYPTION_KEY", testKey(0xab))
	dirA := t.TempDir()
	dirB := t.TempDir()

	a, err := newCipher(dirA, "test/a", func() string { return "host-a" }, true)
	if err != nil {
		t.Fatal(err)
	}
	// Same env key on a different host/data dir must decrypt: env-key data is
	// deliberately not host-bound so a data volume can move between hosts.
	b, err := newCipher(dirB, "test/a", func() string { return "host-b" }, true)
	if err != nil {
		t.Fatal(err)
	}
	enc, err := a.Encrypt([]byte("hello"))
	if err != nil {
		t.Fatal(err)
	}
	if !IsEncrypted(enc) || !bytes.HasPrefix(enc, []byte(Magic)) {
		t.Fatalf("ciphertext lacks magic envelope: %q", enc)
	}
	plain, err := b.Decrypt(enc)
	if err != nil {
		t.Fatalf("cross-host env-key decrypt: %v", err)
	}
	if string(plain) != "hello" {
		t.Fatalf("plain = %q", plain)
	}

	// Different purpose must not decrypt the same ciphertext.
	other, err := newCipher(dirA, "test/b", func() string { return "host-a" }, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Decrypt(enc); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("wrong-purpose decrypt err = %v, want ErrDecrypt", err)
	}
	if _, err := os.Stat(filepath.Join(dirA, KeyFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("env key must not create %s: %v", KeyFileName, err)
	}

	// Text envelope round trip and plaintext compatibility.
	sealed, err := a.SealString("token-value")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(sealed, SealedPrefix) {
		t.Fatalf("sealed string = %q", sealed)
	}
	if got, err := b.OpenString(sealed); err != nil || got != "token-value" {
		t.Fatalf("OpenString = %q, %v", got, err)
	}
	if got, err := a.OpenString("legacy-plain"); err != nil || got != "legacy-plain" {
		t.Fatalf("plaintext OpenString = %q, %v", got, err)
	}
	if got, err := a.SealString(""); err != nil || got != "" {
		t.Fatalf("empty SealString = %q, %v", got, err)
	}
	if _, err := other.OpenString(sealed); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("wrong-purpose OpenString err = %v, want ErrDecrypt", err)
	}
}

func TestKeyFileIsHostBoundAndEnvFallbackMigrates(t *testing.T) {
	t.Setenv("NIMBUS_ENCRYPTION_KEY", "")
	dir := t.TempDir()

	a, err := newCipher(dir, "test/session", func() string { return "host-a" }, true)
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(dir, KeyFileName)
	st, err := os.Stat(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("key file mode = %o, want 600", st.Mode().Perm())
	}

	enc, err := a.Encrypt([]byte("secret-data"))
	if err != nil {
		t.Fatal(err)
	}
	sameHost, err := newCipher(dir, "test/session", func() string { return "host-a" }, false)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := sameHost.Decrypt(enc); err != nil || string(got) != "secret-data" {
		t.Fatalf("same-host decrypt = %q, %v", got, err)
	}
	otherHost, err := newCipher(dir, "test/session", func() string { return "host-b" }, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := otherHost.Decrypt(enc); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("other-host decrypt err = %v, want ErrDecrypt", err)
	}

	// Enabling NIMBUS_ENCRYPTION_KEY on an existing install keeps the legacy
	// host-bound key as a fallback so old data remains readable.
	t.Setenv("NIMBUS_ENCRYPTION_KEY", testKey(0xcd))
	envCipher, err := newCipher(dir, "test/session", func() string { return "host-a" }, false)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := envCipher.Decrypt(enc); err != nil || string(got) != "secret-data" {
		t.Fatalf("env fallback decrypt = %q, %v", got, err)
	}

	// A text value sealed with the fallback key verifies and re-seals with the
	// primary env key.
	raw, err := a.Encrypt([]byte("stored-token"))
	if err != nil {
		t.Fatal(err)
	}
	legacy := SealedPrefix + encodeB64(raw)
	re, err := envCipher.ReencryptString(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if re == legacy {
		t.Fatal("fallback-encrypted value was not re-encrypted")
	}
	if got, err := envCipher.OpenString(re); err != nil || got != "stored-token" {
		t.Fatalf("reencrypted OpenString = %q, %v", got, err)
	}
	// The primary-key value now decrypts without the legacy key file.
	if err := os.Remove(keyPath); err != nil {
		t.Fatal(err)
	}
	primaryOnly, err := newCipher(dir, "test/session", func() string { return "host-b" }, false)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := primaryOnly.OpenString(re); err != nil || got != "stored-token" {
		t.Fatalf("primary-only OpenString = %q, %v", got, err)
	}
	if _, err := primaryOnly.Decrypt(enc); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("removed legacy key still decrypted: %v", err)
	}
}

func TestReadWriteEncryptedFileMigrationAndPermissions(t *testing.T) {
	t.Setenv("NIMBUS_ENCRYPTION_KEY", testKey(0x11))
	dir := t.TempDir()
	c, err := newCipher(dir, "test/file", func() string { return "host" }, true)
	if err != nil {
		t.Fatal(err)
	}

	// Plaintext files are returned untouched so callers can parse/migrate.
	plainPath := filepath.Join(dir, "plain.json")
	if err := os.WriteFile(plainPath, []byte(`{"a":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	got, encrypted, err := ReadEncryptedFile(plainPath, c)
	if err != nil || encrypted || string(got) != `{"a":1}` {
		t.Fatalf("plain ReadEncryptedFile = %q encrypted=%v err=%v", got, encrypted, err)
	}
	after, _ := os.ReadFile(plainPath)
	if string(after) != `{"a":1}` {
		t.Fatal("ReadEncryptedFile modified a plaintext file")
	}

	// WriteEncryptedFile creates parent dirs, is atomic, and stores 0600.
	nested := filepath.Join(dir, "sub", "secret.json")
	if err := WriteEncryptedFile(nested, c, []byte(`{"secret":"x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(nested)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("encrypted file mode = %o, want 600", st.Mode().Perm())
	}
	raw, err := os.ReadFile(nested)
	if err != nil {
		t.Fatal(err)
	}
	if !IsEncrypted(raw) || strings.Contains(string(raw), `"secret"`) {
		t.Fatalf("on-disk file not encrypted: %q", raw)
	}
	got, encrypted, err = ReadEncryptedFile(nested, c)
	if err != nil || !encrypted || string(got) != `{"secret":"x"}` {
		t.Fatalf("encrypted ReadEncryptedFile = %q encrypted=%v err=%v", got, encrypted, err)
	}

	// Wrong key/purpose fails closed instead of returning ciphertext or an
	// empty value.
	wrong, err := newCipher(dir, "test/other", func() string { return "host" }, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, encrypted, err := ReadEncryptedFile(nested, wrong); !encrypted || !errors.Is(err, ErrDecrypt) {
		t.Fatalf("wrong-purpose ReadEncryptedFile encrypted=%v err=%v", encrypted, err)
	}
	// A missing file surfaces os.ErrNotExist for callers with first-run logic.
	if _, _, err := ReadEncryptedFile(filepath.Join(dir, "missing"), c); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing ReadEncryptedFile err = %v, want ErrNotExist", err)
	}
	// Plaintext with a nil cipher is still readable for migration inspection.
	if got, encrypted, err := ReadEncryptedFile(plainPath, nil); err != nil || encrypted || string(got) != `{"a":1}` {
		t.Fatalf("nil-cipher plaintext read = %q encrypted=%v err=%v", got, encrypted, err)
	}
}

func TestLoadCipherHasNoSideEffects(t *testing.T) {
	t.Setenv("NIMBUS_ENCRYPTION_KEY", "")
	dir := t.TempDir()
	if _, err := LoadCipher(dir, "test"); !errors.Is(err, ErrNoKey) {
		t.Fatalf("LoadCipher without key err = %v, want ErrNoKey", err)
	}
	if _, err := os.Stat(filepath.Join(dir, KeyFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("LoadCipher created key file: %v", err)
	}
	if _, err := NewCipher(dir, "test"); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadCipher(dir, "test")
	if err != nil {
		t.Fatal(err)
	}
	enc, err := loaded.Encrypt([]byte("ok"))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := loaded.Decrypt(enc); err != nil || string(got) != "ok" {
		t.Fatalf("LoadCipher roundtrip = %q, %v", got, err)
	}
}

func TestLookupIsKeyedFingerprint(t *testing.T) {
	t.Setenv("NIMBUS_ENCRYPTION_KEY", testKey(0x55))
	dir := t.TempDir()
	a, err := newCipher(dir, "test/share", func() string { return "host-a" }, true)
	if err != nil {
		t.Fatal(err)
	}
	b, err := newCipher(t.TempDir(), "test/share", func() string { return "host-b" }, true)
	if err != nil {
		t.Fatal(err)
	}
	other, err := newCipher(dir, "test/other", func() string { return "host-a" }, true)
	if err != nil {
		t.Fatal(err)
	}
	la := a.Lookup("token-123")
	if len(la) != 64 || la != b.Lookup("token-123") {
		t.Fatalf("Lookup not deterministic across dirs/hosts: %q vs %q", la, b.Lookup("token-123"))
	}
	if la == a.Lookup("token-124") || la == "token-123" {
		t.Fatal("Lookup did not depend on value")
	}
	if la == other.Lookup("token-123") {
		t.Fatal("Lookup did not depend on purpose")
	}
	if a.Lookup("") != "" {
		t.Fatal("Lookup(empty) must be empty")
	}
	var nilCipher *Cipher
	if nilCipher.Lookup("x") != "" {
		t.Fatal("nil cipher Lookup must be empty")
	}
	if got, err := nilCipher.OpenString("plain"); err != nil || got != "plain" {
		t.Fatalf("nil cipher OpenString(plain) = %q, %v", got, err)
	}
	if _, err := nilCipher.OpenString(SealedPrefix + "AAAA"); err == nil {
		t.Fatal("nil cipher OpenString(sealed) must fail")
	}
}

func encodeB64(b []byte) string {
	return base64.StdEncoding.EncodeToString(b)
}
