package app

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vrc/nimbus/internal/domain"
	"github.com/vrc/nimbus/internal/secret"
)

type fakeSocialRepo struct {
	conns map[string]domain.SocialConnectionSecret
}

func newFakeSocialRepo() *fakeSocialRepo {
	return &fakeSocialRepo{conns: map[string]domain.SocialConnectionSecret{}}
}

func (f *fakeSocialRepo) ListSocialConnections(context.Context) ([]domain.SocialConnection, error) {
	var out []domain.SocialConnection
	for _, c := range f.conns {
		out = append(out, c.SocialConnection)
	}
	return out, nil
}

func (f *fakeSocialRepo) GetActiveSocialConnection(_ context.Context, provider domain.SocialProvider) (domain.SocialConnectionSecret, error) {
	for _, c := range f.conns {
		if c.Provider == provider && c.Active {
			return c, nil
		}
	}
	return domain.SocialConnectionSecret{}, domain.ErrNotFound
}

func (f *fakeSocialRepo) UpsertSocialConnection(_ context.Context, c domain.SocialConnectionSecret) (domain.SocialConnection, error) {
	if c.ID == "" {
		return domain.SocialConnection{}, errors.New("missing id")
	}
	if c.Active {
		for id, existing := range f.conns {
			if existing.Provider == c.Provider && existing.Active {
				existing.Active = false
				f.conns[id] = existing
			}
		}
	}
	f.conns[c.ID] = c
	return c.SocialConnection, nil
}

func (f *fakeSocialRepo) SetSocialConnectionEnabled(_ context.Context, provider domain.SocialProvider, enabled bool) (domain.SocialConnection, error) {
	for id, c := range f.conns {
		if c.Provider == provider && c.Active {
			c.Enabled = enabled
			f.conns[id] = c
			return c.SocialConnection, nil
		}
	}
	return domain.SocialConnection{}, domain.ErrNotFound
}

func (f *fakeSocialRepo) SetActiveSocialConnection(_ context.Context, provider domain.SocialProvider, id string) (domain.SocialConnection, error) {
	found := false
	var out domain.SocialConnection
	for cid, c := range f.conns {
		if c.Provider != provider {
			continue
		}
		c.Active = cid == id
		f.conns[cid] = c
		if c.Active {
			found = true
			out = c.SocialConnection
		}
	}
	if !found {
		return domain.SocialConnection{}, domain.ErrNotFound
	}
	return out, nil
}

func (f *fakeSocialRepo) DeleteSocialConnection(_ context.Context, provider domain.SocialProvider, id string) error {
	c, ok := f.conns[id]
	if !ok || c.Provider != provider {
		return domain.ErrNotFound
	}
	delete(f.conns, id)
	return nil
}

func TestSocialCookieFileEncryptedAtRestAndMaterializedForFetch(t *testing.T) {
	t.Setenv("NIMBUS_ENCRYPTION_KEY", strings.Repeat("44", 32))
	dataDir := t.TempDir()
	repo := newFakeSocialRepo()
	svc := &Services{DataDir: dataDir, Social: repo}
	svc.ConfigureSocialOAuth(SocialOAuthConfig{})

	cookieContent := "# Netscape HTTP Cookie File\n.tiktok.com\tTRUE\t/\tTRUE\t0\tsessionid\tsecret-cookie-value\n"
	conn, err := svc.AddSocialCookieConnection(context.Background(), domain.SocialTikTok, "TikTok", strings.NewReader(cookieContent))
	if err != nil {
		t.Fatal(err)
	}
	path, ok := svc.socialCookiePathForID(domain.SocialTikTok, conn.ID)
	if !ok {
		t.Fatal("cookie path did not resolve")
	}
	stored, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !secret.IsEncrypted(stored) {
		t.Fatalf("stored cookie file is not encrypted: %q", stored)
	}
	if bytes.Contains(stored, []byte("secret-cookie-value")) {
		t.Fatal("stored cookie file leaks plaintext cookie")
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("cookie file mode = %o, want 600", st.Mode().Perm())
	}

	if got := svc.socialCookiesForService(context.Background(), string(domain.SocialTikTok)); got != path {
		t.Fatalf("socialCookiesForService = %q, want %q", got, path)
	}
	tmpPath, cleanup, err := svc.materializeSocialCookie(path)
	if err != nil {
		t.Fatal(err)
	}
	tmpData, err := os.ReadFile(tmpPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(tmpData) != cookieContent {
		t.Fatalf("materialized cookie = %q", tmpData)
	}
	tmpInfo, err := os.Stat(tmpPath)
	if err != nil {
		t.Fatal(err)
	}
	if tmpInfo.Mode().Perm() != 0o600 {
		t.Fatalf("temp cookie mode = %o, want 600", tmpInfo.Mode().Perm())
	}
	cleanup()
	if _, err := os.Stat(tmpPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("temp cookie was not removed: %v", err)
	}

	if err := svc.DeleteSocialConnection(context.Background(), domain.SocialTikTok, conn.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cookie file was not removed with connection: %v", err)
	}
}

func TestMigrateAndReadLegacyPlaintextSocialCookies(t *testing.T) {
	t.Setenv("NIMBUS_ENCRYPTION_KEY", strings.Repeat("55", 32))
	dataDir := t.TempDir()
	dir := filepath.Join(dataDir, "social-cookies")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	plainA := "# Netscape HTTP Cookie File\n.example.com\tTRUE\t/\tTRUE\t0\tsession\ta-value\n"
	plainB := "# Netscape HTTP Cookie File\n.example.com\tTRUE\t/\tTRUE\t0\tsession\tb-value\n"
	pathA := filepath.Join(dir, "tiktok-legacy-a.txt")
	pathB := filepath.Join(dir, "tiktok-legacy-b.txt")
	if err := os.WriteFile(pathA, []byte(plainA), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pathB, []byte(plainB), 0o600); err != nil {
		t.Fatal(err)
	}
	svc := &Services{DataDir: dataDir}
	if err := svc.MigrateSocialCookieFiles(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(pathA)
	if err != nil {
		t.Fatal(err)
	}
	if !secret.IsEncrypted(raw) || bytes.Contains(raw, []byte("a-value")) {
		t.Fatalf("legacy cookie A not encrypted: %q", raw)
	}

	// A plaintext cookie discovered later is migrated on first read.
	tmpPath, cleanup, err := svc.materializeSocialCookie(pathB)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(tmpPath); err != nil || string(got) != plainB {
		t.Fatalf("materialized legacy cookie = %q, %v", got, err)
	}
	cleanup()
	raw, err = os.ReadFile(pathB)
	if err != nil {
		t.Fatal(err)
	}
	if !secret.IsEncrypted(raw) {
		t.Fatalf("legacy cookie B was not migrated on read: %q", raw)
	}

	// Tampering with the encrypted file must fail closed.
	rawA, err := os.ReadFile(pathA)
	if err != nil {
		t.Fatal(err)
	}
	rawA[len(rawA)-1] ^= 0xff
	if err := os.WriteFile(pathA, rawA, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, cleanup, err := svc.materializeSocialCookie(pathA); err == nil {
		cleanup()
		t.Fatal("tampered cookie decrypted without error")
	}
}
