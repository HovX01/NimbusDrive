package config

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vrc/nimbus/internal/secret"
)

func clearBootstrapSecretEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"JWT_SECRET",
		"NIMBUS_ACCESS_SECRET",
		"NIMBUS_API_KEY",
		"NIMBUS_BACKUP_SECRET",
		"NIMBUS_ENCRYPTION_KEY",
		"NIMBUS_TELEGRAM_SESSION_KEY",
	} {
		t.Setenv(key, "")
	}
}

func TestLoadChunkDefaultsAndCap(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	t.Setenv("CHUNK_SIZE", "")
	t.Setenv("MAX_CHUNK_SIZE", "")
	t.Setenv("UPLOAD_WORKERS", "")
	t.Setenv("TELEGRAM_BOT_API_URL", "")
	t.Setenv("TELEGRAM_BOT_CHUNK_SIZE", "")

	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ChunkSize != 8<<20 {
		t.Fatalf("default chunk size = %d, want %d", cfg.ChunkSize, 8<<20)
	}
	if cfg.UploadWorkers != 3 {
		t.Fatalf("default workers = %d, want 3", cfg.UploadWorkers)
	}
}

func TestLoadJWTDefaultTTLIsOneWeek(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	t.Setenv("JWT_TTL_HOURS", "")

	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.JWTTTLHours != 7*24 {
		t.Fatalf("default JWT TTL = %dh, want %dh (1 week)", cfg.JWTTTLHours, 7*24)
	}

	t.Setenv("JWT_TTL_HOURS", "48")
	cfg, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.JWTTTLHours != 48 {
		t.Fatalf("JWT_TTL_HOURS=48 honored = %dh, want 48", cfg.JWTTTLHours)
	}
}

func TestLoadEncryptionKeyFromEnvOnly(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("DATA_DIR", dataDir)
	t.Setenv("NIMBUS_ENCRYPTION_KEY", "")

	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.EncryptionKey != nil {
		t.Fatalf("encryption key without env = %x, want nil", cfg.EncryptionKey)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "encryption.key")); !os.IsNotExist(err) {
		t.Fatalf("encryption.key file must not be auto-created (stat err = %v)", err)
	}

	envKey := bytes.Repeat([]byte{0xab}, 32)
	t.Setenv("NIMBUS_ENCRYPTION_KEY", strings.Repeat("ab", 32))
	fromEnv, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(fromEnv.EncryptionKey, envKey) {
		t.Fatal("NIMBUS_ENCRYPTION_KEY was not honored")
	}
	if _, err := os.Stat(filepath.Join(dataDir, "encryption.key")); !os.IsNotExist(err) {
		t.Fatalf("encryption.key file must not be created when env is set (stat err = %v)", err)
	}

	t.Setenv("NIMBUS_ENCRYPTION_KEY", "too-short")
	if _, err := Load(); err == nil {
		t.Fatal("short NIMBUS_ENCRYPTION_KEY must be rejected")
	}
}

func TestLoadTelegramSessionKeyFromEnv(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("DATA_DIR", dataDir)
	t.Setenv("NIMBUS_TELEGRAM_SESSION_KEY", "")
	t.Setenv("NIMBUS_ENCRYPTION_KEY", "")

	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.TelegramSessionKey != nil {
		t.Fatalf("session key without env = %x, want nil", cfg.TelegramSessionKey)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "telegram.session.key")); !os.IsNotExist(err) {
		t.Fatalf("key file must not be created by config (stat err = %v)", err)
	}

	want := bytes.Repeat([]byte{0xcd}, 32)
	t.Setenv("NIMBUS_TELEGRAM_SESSION_KEY", strings.Repeat("cd", 32))
	fromEnv, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(fromEnv.TelegramSessionKey, want) {
		t.Fatal("NIMBUS_TELEGRAM_SESSION_KEY was not honored")
	}

	t.Setenv("NIMBUS_TELEGRAM_SESSION_KEY", "too-short")
	if _, err := Load(); err == nil {
		t.Fatal("short NIMBUS_TELEGRAM_SESSION_KEY must be rejected")
	}

	// Dedicated key wins; otherwise NIMBUS_ENCRYPTION_KEY is reused as key
	// material for the session (sessionstore domain-separates it).
	t.Setenv("NIMBUS_TELEGRAM_SESSION_KEY", "")
	t.Setenv("NIMBUS_ENCRYPTION_KEY", strings.Repeat("ef", 32))
	fromStorageKey, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(fromStorageKey.TelegramSessionKey, bytes.Repeat([]byte{0xef}, 32)) {
		t.Fatal("NIMBUS_ENCRYPTION_KEY was not used as session key fallback")
	}

	t.Setenv("NIMBUS_TELEGRAM_SESSION_KEY", strings.Repeat("cd", 32))
	both, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(both.TelegramSessionKey, want) {
		t.Fatal("dedicated NIMBUS_TELEGRAM_SESSION_KEY must win over NIMBUS_ENCRYPTION_KEY")
	}
}

func TestLoadRejectsWeakJWTSecret(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())

	t.Setenv("JWT_SECRET", "too-short")
	if _, err := Load(); err == nil {
		t.Fatal("short JWT_SECRET must be rejected")
	}

	t.Setenv("JWT_SECRET", "0123456789abcdef0123456789abcdef") // exactly 32
	cfg, err := Load()
	if err != nil {
		t.Fatalf("32-char JWT_SECRET must be accepted: %v", err)
	}
	if cfg.JWTSecret != "0123456789abcdef0123456789abcdef" {
		t.Fatalf("JWT_SECRET not honored: %q", cfg.JWTSecret)
	}
}

func TestLoadEncryptsBootstrapSecretsAndMigratesPlaintext(t *testing.T) {
	dataDir := t.TempDir()
	clearBootstrapSecretEnv(t)
	t.Setenv("DATA_DIR", dataDir)
	t.Setenv("NIMBUS_ENCRYPTION_KEY", strings.Repeat("11", 32))

	const legacyJWT = "legacy-jwt-value-from-plaintext-install-0123456789"
	if err := os.WriteFile(filepath.Join(dataDir, "jwt.secret"), []byte(legacyJWT+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.JWTSecret != legacyJWT {
		t.Fatalf("migrated jwt secret = %q, want %q", cfg.JWTSecret, legacyJWT)
	}
	for _, tc := range []struct {
		name  string
		value string
	}{
		{"jwt.secret", cfg.JWTSecret},
		{"access.secret", cfg.AccessSecret},
		{"api.key", cfg.APIKey},
		{"backup.secret", cfg.BackupSecret},
	} {
		path := filepath.Join(dataDir, tc.name)
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !secret.IsEncrypted(raw) {
			t.Fatalf("%s is not encrypted: %q", tc.name, raw)
		}
		if bytes.Contains(raw, []byte(tc.value)) {
			t.Fatalf("%s still contains its plaintext value", tc.name)
		}
		st, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != 0o600 {
			t.Fatalf("%s mode = %o, want 600", tc.name, st.Mode().Perm())
		}
		got, err := ReadSecretFile(dataDir, tc.name)
		if err != nil {
			t.Fatalf("ReadSecretFile(%s): %v", tc.name, err)
		}
		if got != tc.value {
			t.Fatalf("ReadSecretFile(%s) = %q, want %q", tc.name, got, tc.value)
		}
	}
	if _, err := os.Stat(filepath.Join(dataDir, secret.KeyFileName)); !os.IsNotExist(err) {
		t.Fatalf("env-key setup must not create %s (stat err = %v)", secret.KeyFileName, err)
	}

	// Switching to a different env key after secrets were encrypted must fail
	// clearly instead of overwriting them with new values.
	t.Setenv("NIMBUS_ENCRYPTION_KEY", strings.Repeat("22", 32))
	if _, err := Load(); err == nil {
		t.Fatal("Load with a different encryption key must fail on unreadable secrets")
	}
}

func TestLoadMigratesAutoKeySecretsToEnvKey(t *testing.T) {
	dataDir := t.TempDir()
	clearBootstrapSecretEnv(t)
	t.Setenv("DATA_DIR", dataDir)

	first, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(dataDir, secret.KeyFileName)
	raw, err := os.ReadFile(filepath.Join(dataDir, "api.key"))
	if err != nil {
		t.Fatal(err)
	}
	if !secret.IsEncrypted(raw) || bytes.Contains(raw, []byte(first.APIKey)) {
		t.Fatalf("api.key not encrypted with auto key: %q", raw)
	}
	if st, err := os.Stat(keyPath); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("auto key file stat = %v, %v", st, err)
	}

	t.Setenv("NIMBUS_ENCRYPTION_KEY", strings.Repeat("33", 32))
	second, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if second.APIKey != first.APIKey || second.AccessSecret != first.AccessSecret {
		t.Fatal("secret values changed during env-key migration")
	}
	if err := os.Remove(keyPath); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadSecretFile(dataDir, "api.key"); err != nil || got != second.APIKey {
		t.Fatalf("ReadSecretFile after removing legacy key = %q, %v", got, err)
	}
}

func TestReadSecretFileReadsLegacyPlaintextWithoutCreatingKey(t *testing.T) {
	dataDir := t.TempDir()
	clearBootstrapSecretEnv(t)
	t.Setenv("DATA_DIR", dataDir)
	const plain = "legacy-plain-api-key"
	if err := os.WriteFile(filepath.Join(dataDir, "api.key"), []byte(plain+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := ReadSecretFile(dataDir, "api.key")
	if err != nil || got != plain {
		t.Fatalf("ReadSecretFile = %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, secret.KeyFileName)); !os.IsNotExist(err) {
		t.Fatalf("ReadSecretFile created %s: %v", secret.KeyFileName, err)
	}
	raw, err := os.ReadFile(filepath.Join(dataDir, "api.key"))
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != plain+"\n" {
		t.Fatal("ReadSecretFile modified the legacy plaintext file")
	}
	if _, err := ReadSecretFile(dataDir, "not-a-secret"); err == nil {
		t.Fatal("ReadSecretFile accepted an unknown secret name")
	}
}

func TestLoadHonorsChunkSizeAndCapsAtTelegramLimit(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	t.Setenv("MAX_CHUNK_SIZE", "")
	t.Setenv("UPLOAD_WORKERS", "2")
	t.Setenv("TELEGRAM_BOT_API_URL", "")
	t.Setenv("TELEGRAM_BOT_CHUNK_SIZE", "")

	for _, tc := range []struct {
		value string
		want  int
	}{
		{"20971520", 20 << 20},
		{"52428800", 50 << 20},
		{"209715200", 200 << 20},
		{"2097152000", 2000 << 20},
		{"3221225472", 2000 << 20},
		{"20MiB", 20 << 20},
		{"50mib", 50 << 20},
		{"200MB", 200_000_000},
		{"2GB", 2_000_000_000},
	} {
		t.Run(tc.value, func(t *testing.T) {
			t.Setenv("CHUNK_SIZE", tc.value)
			cfg, err := Load()
			if err != nil {
				t.Fatal(err)
			}
			if cfg.ChunkSize != tc.want || cfg.UploadWorkers != 2 {
				t.Fatalf("chunk size=%d workers=%d, want chunk size=%d workers=2", cfg.ChunkSize, cfg.UploadWorkers, tc.want)
			}
		})
	}
}

func TestLoadHonorsMaxChunkSizeEnv(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	t.Setenv("TELEGRAM_BOT_API_URL", "")
	t.Setenv("TELEGRAM_BOT_CHUNK_SIZE", "")
	t.Setenv("CHUNK_SIZE", "209715200")
	t.Setenv("MAX_CHUNK_SIZE", "104857600")

	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ChunkSize != 100<<20 {
		t.Fatalf("chunk size = %d, want %d", cfg.ChunkSize, 100<<20)
	}

	t.Setenv("MAX_CHUNK_SIZE", "1024")
	cfg, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ChunkSize != 64<<10 {
		t.Fatalf("chunk size floor = %d, want %d", cfg.ChunkSize, 64<<10)
	}
}

func TestWebDAVConfigDefaults(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	t.Setenv("NIMBUS_WEBDAV_ENABLED", "")
	t.Setenv("NIMBUS_WEBDAV_PORT", "")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.WebDAVEnabled || cfg.WebDAVPort != "9092" {
		t.Fatalf("webdav defaults = enabled:%v port:%q", cfg.WebDAVEnabled, cfg.WebDAVPort)
	}

	t.Setenv("NIMBUS_WEBDAV_ENABLED", "true")
	t.Setenv("NIMBUS_WEBDAV_PORT", "9443")
	cfg, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.WebDAVEnabled || cfg.WebDAVPort != "9443" {
		t.Fatalf("webdav overrides = enabled:%v port:%q", cfg.WebDAVEnabled, cfg.WebDAVPort)
	}
}

func TestLoadHonors50MiBBotChunkOverride(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	t.Setenv("CHUNK_SIZE", "20971520")
	t.Setenv("TELEGRAM_BOT_API_URL", "http://localhost:8081")
	t.Setenv("TELEGRAM_BOT_CHUNK_SIZE", "52428800")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ChunkSize != 50<<20 {
		t.Fatalf("bot chunk size = %d, want %d", cfg.ChunkSize, 50<<20)
	}
}

func TestTrashRetentionDefaultsAndClamps(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	t.Setenv("TRASH_RETENTION_ENABLED", "")
	t.Setenv("TRASH_RETENTION_DAYS", "0")
	t.Setenv("TRASH_RETENTION_INTERVAL_HOURS", "0")
	t.Setenv("NIMBUS_DB_BACKUP_INTERVAL_HOURS", "")

	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.TrashRetentionEnabled || cfg.TrashRetentionDays != 30 || cfg.TrashRetentionHours != 24 {
		t.Fatalf("retention defaults = %+v", cfg)
	}
	if cfg.DBBackupHours != 24 {
		t.Fatalf("auto backup default = %d, want 24", cfg.DBBackupHours)
	}

	t.Setenv("TRASH_RETENTION_ENABLED", "false")
	t.Setenv("TRASH_RETENTION_DAYS", "4000")
	t.Setenv("TRASH_RETENTION_INTERVAL_HOURS", "6")
	t.Setenv("NIMBUS_DB_BACKUP_INTERVAL_HOURS", "-1")
	cfg, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.TrashRetentionEnabled || cfg.TrashRetentionDays != 3650 || cfg.TrashRetentionHours != 6 {
		t.Fatalf("retention clamps = %+v", cfg)
	}
	if cfg.DBBackupHours != 0 {
		t.Fatalf("negative auto backup interval = %d, want 0", cfg.DBBackupHours)
	}

	t.Setenv("NIMBUS_DB_BACKUP_INTERVAL_HOURS", "99999")
	cfg, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DBBackupHours != 8760 {
		t.Fatalf("auto backup clamp = %d, want 8760", cfg.DBBackupHours)
	}
}
