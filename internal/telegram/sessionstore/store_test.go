package sessionstore

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEncryptedSessionStorageRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "telegram.session")
	key := bytes.Repeat([]byte{0x42}, 32)
	plain := []byte(`{"Version":1,"Data":{"DC":2,"Addr":"149.154.167.50:443"}}`)

	st, err := New(path, key)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.StoreSession(context.Background(), plain); err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(raw, []byte(sessionMagic)) {
		t.Fatalf("stored session is not encrypted: %q", raw[:min(len(raw), 32)])
	}
	if bytes.Contains(raw, []byte("Version")) || bytes.Contains(raw, []byte("149.154.167.50")) {
		t.Fatal("stored session still contains plaintext")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("session file mode = %o, want 600", perm)
	}

	// A fresh instance simulates a restart with the same env key.
	st2, err := New(path, key)
	if err != nil {
		t.Fatal(err)
	}
	got, err := st2.LoadSession(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("loaded session = %q, want %q", got, plain)
	}
}

func TestEncryptedSessionMigratesLegacyPlaintext(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "telegram.session")
	plain := []byte(`{"Version":1,"Data":{"DC":4}}`)
	if err := os.WriteFile(path, plain, 0o600); err != nil {
		t.Fatal(err)
	}
	key := bytes.Repeat([]byte{0x24}, 32)
	st, err := New(path, key)
	if err != nil {
		t.Fatal(err)
	}
	got, err := st.LoadSession(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("legacy session = %q, want %q", got, plain)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(raw, []byte(sessionMagic)) {
		t.Fatal("legacy plaintext session was not migrated to encrypted format")
	}
	if bytes.Contains(raw, []byte("Version")) {
		t.Fatal("migrated session still contains plaintext")
	}

	st2, err := New(path, key)
	if err != nil {
		t.Fatal(err)
	}
	got2, err := st2.LoadSession(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got2, plain) {
		t.Fatalf("migrated session = %q, want %q", got2, plain)
	}
}

func TestEncryptedSessionWrongKeyOrTamperQuarantines(t *testing.T) {
	for _, tc := range []struct {
		name    string
		loadKey []byte
		tamper  func([]byte) []byte
	}{
		{name: "wrong key", loadKey: bytes.Repeat([]byte{0x22}, 32)},
		{name: "tampered ciphertext", loadKey: bytes.Repeat([]byte{0x11}, 32), tamper: func(b []byte) []byte {
			b[len(b)-1] ^= 0xff
			return b
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "telegram.session")
			storeKey := bytes.Repeat([]byte{0x11}, 32)
			st, err := New(path, storeKey)
			if err != nil {
				t.Fatal(err)
			}
			if err := st.StoreSession(context.Background(), []byte(`{"Version":1}`)); err != nil {
				t.Fatal(err)
			}
			if tc.tamper != nil {
				raw, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, tc.tamper(raw), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			loader, err := New(path, tc.loadKey)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := loader.LoadSession(context.Background()); !errors.Is(err, ErrNotFound) {
				t.Fatalf("LoadSession error = %v, want ErrNotFound", err)
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatalf("unreadable session should be quarantined, stat err = %v", err)
			}
			matches, err := filepath.Glob(path + ".unreadable-*")
			if err != nil {
				t.Fatal(err)
			}
			if len(matches) != 1 {
				t.Fatalf("quarantine files = %v, want 1", matches)
			}
		})
	}
}

func TestEncryptedSessionKeyFileAndHostBinding(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "telegram.session")
	plain := []byte(`{"Version":1,"Data":{"DC":2}}`)

	st, err := newWithHost(path, nil, func() string { return "host-a" })
	if err != nil {
		t.Fatal(err)
	}
	if err := st.StoreSession(context.Background(), plain); err != nil {
		t.Fatal(err)
	}
	keyInfo, err := os.Stat(path + sessionKeyFileSuffix)
	if err != nil {
		t.Fatal(err)
	}
	if perm := keyInfo.Mode().Perm(); perm != 0o600 {
		t.Fatalf("key file mode = %o, want 600", perm)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("Version")) {
		t.Fatal("session file contains plaintext with auto key")
	}

	sameHost, err := newWithHost(path, nil, func() string { return "host-a" })
	if err != nil {
		t.Fatal(err)
	}
	got, err := sameHost.LoadSession(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("same-host session = %q, want %q", got, plain)
	}

	// Copying both files to another host must not make the session usable.
	otherDir := t.TempDir()
	otherPath := filepath.Join(otherDir, "telegram.session")
	for _, name := range []string{"telegram.session", "telegram.session.key"} {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(otherDir, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	otherHost, err := newWithHost(otherPath, nil, func() string { return "host-b" })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := otherHost.LoadSession(context.Background()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-host LoadSession error = %v, want ErrNotFound", err)
	}
	matches, err := filepath.Glob(otherPath + ".unreadable-*")
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 1 {
		t.Fatalf("cross-host quarantine files = %v, want 1", matches)
	}
}

func TestEncryptedSessionEnvKeyNotHostBound(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "telegram.session")
	key := bytes.Repeat([]byte{0x77}, 32)
	plain := []byte(`{"Version":1,"Data":{"DC":2}}`)

	st, err := newWithHost(path, key, func() string { return "host-a" })
	if err != nil {
		t.Fatal(err)
	}
	if err := st.StoreSession(context.Background(), plain); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + sessionKeyFileSuffix); !os.IsNotExist(err) {
		t.Fatalf("env key must not create a key file (stat err = %v)", err)
	}
	moved, err := newWithHost(path, key, func() string { return "host-b" })
	if err != nil {
		t.Fatal(err)
	}
	got, err := moved.LoadSession(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("env-key session = %q, want %q", got, plain)
	}
}

func TestEncryptedSessionPlaintextMigrationWithAutoKeyKeepsLogin(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "telegram.session")
	plain := []byte(`{"Version":1,"Data":{"DC":2,"UserID":42}}`)
	if err := os.WriteFile(path, plain, 0o600); err != nil {
		t.Fatal(err)
	}

	// First boot after deploy: plaintext exists, no env key. It must be
	// encrypted in place and still returned so the current login survives.
	first, err := newWithHost(path, nil, func() string { return "host-a" })
	if err != nil {
		t.Fatal(err)
	}
	got, err := first.LoadSession(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("first load = %q, want %q", got, plain)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(raw, []byte(sessionMagic)) {
		t.Fatal("plaintext session was not encrypted on deploy")
	}

	// Next restart on the same host reuses the same auto key file and stays
	// signed in without an OTP.
	second, err := newWithHost(path, nil, func() string { return "host-a" })
	if err != nil {
		t.Fatal(err)
	}
	got2, err := second.LoadSession(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got2, plain) {
		t.Fatalf("post-deploy restart load = %q, want %q", got2, plain)
	}
}

func TestEncryptedSessionRejectsInvalidKeyFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "telegram.session")
	if err := os.WriteFile(path+sessionKeyFileSuffix, []byte(strings.Repeat("not hex", 8)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := newWithHost(path, nil, func() string { return "host" }); err == nil {
		t.Fatal("invalid key file must be rejected")
	}
}
