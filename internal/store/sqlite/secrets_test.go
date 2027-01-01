package sqlite

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vrc/nimbus/internal/domain"
	"github.com/vrc/nimbus/internal/secret"
)

func TestSQLiteSensitiveColumnsEncryptedAtRestAndMigrated(t *testing.T) {
	ctx := context.Background()
	t.Setenv("NIMBUS_ENCRYPTION_KEY", strings.Repeat("ab", 32))
	dataDir := t.TempDir()
	dbPath := filepath.Join(t.TempDir(), "nimbus.db")

	st, err := Open(dbPath, WithDataDir(dataDir))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.EnsureRoot(ctx); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := st.db.ExecContext(ctx, `
INSERT INTO social_connections (
  id, provider, account_id, account_key, auth_type, display_name, username, scopes,
  access_token, refresh_token, cookie_path, enabled, active, expires_at, updated_at
) VALUES ('social-legacy','tiktok','acct','legacy-key','oauth','Legacy','legacy','scope',
  'legacy-access','legacy-refresh','/legacy/cookies.txt',1,1,NULL,?)`, now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.ExecContext(ctx, `
INSERT INTO social_oauth_configs (provider, client_id, client_secret, public_base_url, updated_at)
VALUES ('tiktok','client-id','legacy-client-secret','',?)`, now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.ExecContext(ctx, `
INSERT INTO share_links (id, token, node_id, created_at, expires_at, revoked_at, download_count)
VALUES ('share-legacy','legacy-share-token','root',?,NULL,NULL,0)`, now); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(dbPath, WithDataDir(dataDir))
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()

	var accessToken, refreshToken, cookiePath string
	if err := reopened.db.QueryRowContext(ctx, `
SELECT access_token, refresh_token, cookie_path FROM social_connections WHERE id = 'social-legacy'`).
		Scan(&accessToken, &refreshToken, &cookiePath); err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]string{
		"access_token":  accessToken,
		"refresh_token": refreshToken,
		"cookie_path":   cookiePath,
	} {
		if !secret.IsSealedString(value) {
			t.Fatalf("%s was not encrypted at rest: %q", name, value)
		}
	}
	for _, plain := range []string{"legacy-access", "legacy-refresh", "/legacy/cookies.txt"} {
		if strings.Contains(accessToken+refreshToken+cookiePath, plain) {
			t.Fatalf("encrypted social row still contains plaintext %q", plain)
		}
	}

	var clientSecret string
	if err := reopened.db.QueryRowContext(ctx, `
SELECT client_secret FROM social_oauth_configs WHERE provider = 'tiktok'`).Scan(&clientSecret); err != nil {
		t.Fatal(err)
	}
	if !secret.IsSealedString(clientSecret) || strings.Contains(clientSecret, "legacy-client-secret") {
		t.Fatalf("client_secret was not encrypted at rest: %q", clientSecret)
	}

	var shareToken, shareLookup string
	if err := reopened.db.QueryRowContext(ctx, `
SELECT token, token_lookup FROM share_links WHERE id = 'share-legacy'`).Scan(&shareToken, &shareLookup); err != nil {
		t.Fatal(err)
	}
	if !secret.IsSealedString(shareToken) || strings.Contains(shareToken, "legacy-share-token") {
		t.Fatalf("share token was not encrypted at rest: %q", shareToken)
	}
	if shareLookup == "" || shareLookup == "legacy-share-token" || len(shareLookup) != 64 {
		t.Fatalf("share token lookup = %q", shareLookup)
	}

	conn, err := reopened.GetActiveSocialConnection(ctx, domain.SocialTikTok)
	if err != nil {
		t.Fatal(err)
	}
	if conn.AccessToken != "legacy-access" || conn.RefreshToken != "legacy-refresh" || conn.CookiePath != "/legacy/cookies.txt" {
		t.Fatalf("decrypted social connection = %+v", conn)
	}
	oauth, err := reopened.GetSocialOAuthConfig(ctx, domain.SocialTikTok)
	if err != nil {
		t.Fatal(err)
	}
	if oauth.ClientSecret != "legacy-client-secret" {
		t.Fatalf("decrypted client secret = %q", oauth.ClientSecret)
	}
	link, err := reopened.GetByToken(ctx, "legacy-share-token")
	if err != nil {
		t.Fatal(err)
	}
	if link.Token != "legacy-share-token" || link.ID != "share-legacy" {
		t.Fatalf("decrypted share = %+v", link)
	}
	if _, err := reopened.GetByToken(ctx, "not-a-token"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("unknown token err = %v, want not found", err)
	}

	// New writes through the repository are encrypted too.
	if _, err := reopened.UpsertSocialConnection(ctx, domain.SocialConnectionSecret{
		SocialConnection: domain.SocialConnection{
			ID: "social-new", Provider: domain.SocialTikTok, AccountKey: "new-key",
			DisplayName: "New", Enabled: true, Active: true,
		},
		AccessToken: "new-access", RefreshToken: "new-refresh", CookiePath: "/new/cookies.txt",
	}); err != nil {
		t.Fatal(err)
	}
	if err := reopened.db.QueryRowContext(ctx, `
SELECT access_token, refresh_token, cookie_path FROM social_connections WHERE id = 'social-new'`).
		Scan(&accessToken, &refreshToken, &cookiePath); err != nil {
		t.Fatal(err)
	}
	if !secret.IsSealedString(accessToken) || !secret.IsSealedString(refreshToken) || !secret.IsSealedString(cookiePath) {
		t.Fatalf("new social secrets not sealed: %q %q %q", accessToken, refreshToken, cookiePath)
	}
	if _, err := reopened.UpsertSocialOAuthConfig(ctx, domain.SocialOAuthAppConfig{
		Provider: domain.SocialInstagram, ClientID: "ig-id", ClientSecret: "ig-secret",
	}); err != nil {
		t.Fatal(err)
	}
	if err := reopened.db.QueryRowContext(ctx, `
SELECT client_secret FROM social_oauth_configs WHERE provider = 'instagram'`).Scan(&clientSecret); err != nil {
		t.Fatal(err)
	}
	if !secret.IsSealedString(clientSecret) {
		t.Fatalf("new oauth client secret not sealed: %q", clientSecret)
	}
	if _, err := reopened.CreateShare(ctx, domain.ShareLink{ID: "share-new", Token: "new-share-token", NodeID: "root"}); err != nil {
		t.Fatal(err)
	}
	if err := reopened.db.QueryRowContext(ctx, `
SELECT token FROM share_links WHERE id = 'share-new'`).Scan(&shareToken); err != nil {
		t.Fatal(err)
	}
	if !secret.IsSealedString(shareToken) {
		t.Fatalf("new share token not sealed: %q", shareToken)
	}
	if got, err := reopened.GetByToken(ctx, "new-share-token"); err != nil || got.ID != "share-new" {
		t.Fatalf("new share lookup = %+v, %v", got, err)
	}
	_ = reopened.Close()

	// Reopening with a different key must fail clearly instead of clearing or
	// regenerating the encrypted values.
	t.Setenv("NIMBUS_ENCRYPTION_KEY", strings.Repeat("cd", 32))
	if _, err := Open(dbPath, WithDataDir(dataDir)); err == nil {
		t.Fatal("Open with a different key succeeded on encrypted secrets")
	}
}

func TestMergeDatabaseRewrapsLegacySecretsAndRejectsWrongKey(t *testing.T) {
	ctx := context.Background()
	keyA := strings.Repeat("ef", 32)
	t.Setenv("NIMBUS_ENCRYPTION_KEY", keyA)
	now := time.Now().UTC().Format(time.RFC3339Nano)

	targetDir := t.TempDir()
	target, err := Open(filepath.Join(targetDir, "target.db"), WithDataDir(targetDir))
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	if _, err := target.EnsureRoot(ctx); err != nil {
		t.Fatal(err)
	}

	// Legacy snapshot with plaintext social and share secrets.
	srcDir := t.TempDir()
	srcPath := filepath.Join(srcDir, "legacy.db")
	source, err := Open(srcPath, WithDataDir(srcDir))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := source.EnsureRoot(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := source.db.ExecContext(ctx, `
INSERT INTO nodes (id, parent_id, name, type, mime_type, size, status, channel_id, created_at, updated_at)
VALUES ('src-shared', 'root', 'shared.txt', 'file', 'text/plain', 1, 'ready', 7, ?, ?)`, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := source.db.ExecContext(ctx, `
INSERT INTO share_links (id, token, node_id, created_at, expires_at, revoked_at, download_count)
VALUES ('legacy-share', 'legacy-plain-token', 'src-shared', ?, NULL, NULL, 0)`, now); err != nil {
		t.Fatal(err)
	}
	if _, err := source.db.ExecContext(ctx, `
INSERT INTO social_connections (
  id, provider, account_id, account_key, auth_type, display_name, username, scopes,
  access_token, refresh_token, cookie_path, enabled, active, expires_at, updated_at
) VALUES ('legacy-social', 'tiktok', 'acct', 'legacy-key', 'oauth', 'Legacy', 'legacy', '',
  'legacy-access', 'legacy-refresh', '/legacy/cookies.txt', 1, 1, NULL, ?)`, now); err != nil {
		t.Fatal(err)
	}
	if _, err := source.db.ExecContext(ctx, `
INSERT INTO social_oauth_configs (provider, client_id, client_secret, public_base_url, updated_at)
VALUES ('tiktok', 'legacy-client', 'legacy-client-secret', '', ?)`, now); err != nil {
		t.Fatal(err)
	}
	if err := source.Close(); err != nil {
		t.Fatal(err)
	}

	summary, err := target.MergeDatabase(ctx, srcPath)
	if err != nil {
		t.Fatal(err)
	}
	if summary.SharesImported != 1 || summary.SocialConnectionsAdded != 1 {
		t.Fatalf("import summary = %+v", summary)
	}

	var rawShare, rawAccess, rawRefresh, rawCookie, rawClientSecret string
	if err := target.db.QueryRowContext(ctx, `SELECT token, token_lookup FROM share_links WHERE id = 'legacy-share'`).Scan(&rawShare, new(string)); err != nil {
		t.Fatal(err)
	}
	if !secret.IsSealedString(rawShare) || strings.Contains(rawShare, "legacy-plain-token") {
		t.Fatalf("imported share token not encrypted at rest: %q", rawShare)
	}
	if link, err := target.GetByToken(ctx, "legacy-plain-token"); err != nil || link.ID != "legacy-share" {
		t.Fatalf("imported share lookup = %+v, %v", link, err)
	}
	if err := target.db.QueryRowContext(ctx, `
SELECT access_token, refresh_token, cookie_path FROM social_connections WHERE id = 'legacy-social'`).
		Scan(&rawAccess, &rawRefresh, &rawCookie); err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]string{
		"access_token":  rawAccess,
		"refresh_token": rawRefresh,
		"cookie_path":   rawCookie,
	} {
		if !secret.IsSealedString(value) {
			t.Fatalf("imported social %s not encrypted at rest: %q", name, value)
		}
	}
	if conn, err := target.GetActiveSocialConnection(ctx, domain.SocialTikTok); err != nil ||
		conn.AccessToken != "legacy-access" || conn.RefreshToken != "legacy-refresh" || conn.CookiePath != "/legacy/cookies.txt" {
		t.Fatalf("imported social connection = %+v, %v", conn, err)
	}
	if err := target.db.QueryRowContext(ctx, `
SELECT client_secret FROM social_oauth_configs WHERE provider = 'tiktok'`).Scan(&rawClientSecret); err != nil {
		t.Fatal(err)
	}
	if !secret.IsSealedString(rawClientSecret) {
		t.Fatalf("imported oauth client secret not encrypted at rest: %q", rawClientSecret)
	}
	if oauth, err := target.GetSocialOAuthConfig(ctx, domain.SocialTikTok); err != nil || oauth.ClientSecret != "legacy-client-secret" {
		t.Fatalf("imported oauth config = %+v, %v", oauth, err)
	}

	// A source snapshot encrypted with a different key must fail clearly
	// instead of storing unreadable secrets or silently dropping rows.
	t.Setenv("NIMBUS_ENCRYPTION_KEY", strings.Repeat("12", 32))
	src2Dir := t.TempDir()
	src2Path := filepath.Join(src2Dir, "other-key.db")
	source2, err := Open(src2Path, WithDataDir(src2Dir))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := source2.EnsureRoot(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := source2.db.ExecContext(ctx, `
INSERT INTO nodes (id, parent_id, name, type, mime_type, size, status, channel_id, created_at, updated_at)
VALUES ('src2-shared', 'root', 'other.txt', 'file', 'text/plain', 1, 'ready', 7, ?, ?)`, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := source2.CreateShare(ctx, domain.ShareLink{ID: "other-share", Token: "other-key-token", NodeID: "src2-shared"}); err != nil {
		t.Fatal(err)
	}
	if err := source2.Close(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NIMBUS_ENCRYPTION_KEY", keyA)
	if _, err := target.MergeDatabase(ctx, src2Path); err == nil {
		t.Fatal("import from a differently-keyed snapshot succeeded")
	}
	if _, err := target.GetByToken(ctx, "other-key-token"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("failed import left a share row behind: %v", err)
	}
}
