package config

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/joho/godotenv"
	"github.com/vrc/nimbus/internal/domain"
	"github.com/vrc/nimbus/internal/secret"
)

type Config struct {
	Port         string
	DataDir      string
	WebDir       string
	DatabaseURL  string
	JWTSecret    string
	AccessSecret string
	APIKey       string
	// EncryptionKey is the optional 32-byte AES-256-GCM key for new storage
	// uploads and backups, read only from NIMBUS_ENCRYPTION_KEY. Nil disables
	// encryption; losing the key makes encrypted data and backups unrecoverable,
	// so back it up securely outside the server.
	EncryptionKey []byte
	// TelegramSessionKey optionally encrypts data/telegram.session with a key
	// kept only in NIMBUS_TELEGRAM_SESSION_KEY. Nil makes the telegram
	// package auto-create a host-bound key file in DataDir.
	TelegramSessionKey    []byte
	Public                bool
	JWTTTLHours           int
	TelegramAPIID         int
	TelegramAPIHash       string
	TelegramBotAPIURL     string
	TelegramBotToken      string
	TelegramStorageChatID string
	ChunkSize             int
	UploadWorkers         int
	DBBackupEnabled       bool
	DBBackupPrefix        string
	DBBackupKeep          int
	DBBackupHours         int
	TrashRetentionEnabled bool
	TrashRetentionDays    int
	TrashRetentionHours   int
	BackupSecret          string
	CORSOrigins           []string
	PublicBaseURL         string
	TikTokClientKey       string
	TikTokSecret          string
	MetaAppID             string
	MetaAppSecret         string
	S3Enabled             bool
	S3Port                string
	S3Region              string
	WebDAVEnabled         bool
	WebDAVPort            string
	// IP guard: see internal/app.IPGuard. Mode is off|monitor|enforce.
	IPGuardMode    string
	IPAllowlist    []string // NIMBUS_IP_ALLOWLIST (IPs/CIDRs, always allowed)
	IPBlocklist    []string // NIMBUS_IP_BLOCKLIST (IPs/CIDRs, always blocked)
	TrustedProxies []string // NIMBUS_TRUSTED_PROXIES (empty = loopback+private defaults)
	// Telegram alert delivery for new-IP reports. The destination is
	// normally chosen in Settings → Security (persisted); env is only the
	// initial fallback: NIMBUS_IP_ALERT_DEST (storage|saved|bot|custom),
	// then NIMBUS_IP_ALERT_TO_STORAGE_CHANNEL presence, then bot when a bot
	// is configured, otherwise the storage channel.
	IPAlertBotToken  string
	IPAlertChatID    string
	IPAlertBotAPIURL string
	IPAlertDestEnv   string
	// IPAlertToStorageChannel is nil when the env var is unset.
	IPAlertToStorageChannel *bool
	// IP2Geo databases (app.IPGeoService): free DB-IP Lite .geoc/.mmdb files
	// auto-downloaded into IP2GeoDir. Empty dir = <DATA_DIR>/ip2geo.
	IP2GeoDir     string
	IP2GeoOff     bool
	IP2GeoCityURL string
	IP2GeoASNURL  string
}

func Load() (Config, error) {
	_ = godotenv.Load()

	cfg := Config{
		Port:                  getenv("PORT", "8080"),
		DataDir:               getenv("DATA_DIR", "./data"),
		WebDir:                strings.TrimSpace(os.Getenv("WEB_DIR")),
		DatabaseURL:           getenv("DATABASE_URL", "sqlite://./data/nimbus.db"),
		JWTSecret:             os.Getenv("JWT_SECRET"),
		AccessSecret:          strings.TrimSpace(os.Getenv("NIMBUS_ACCESS_SECRET")),
		APIKey:                strings.TrimSpace(os.Getenv("NIMBUS_API_KEY")),
		Public:                getenvBool("NIMBUS_PUBLIC", false),
		JWTTTLHours:           getenvInt("JWT_TTL_HOURS", 7*24),
		TelegramAPIHash:       strings.TrimSpace(os.Getenv("TELEGRAM_API_HASH")),
		TelegramBotAPIURL:     strings.TrimRight(strings.TrimSpace(os.Getenv("TELEGRAM_BOT_API_URL")), "/"),
		TelegramBotToken:      strings.TrimSpace(os.Getenv("TELEGRAM_BOT_TOKEN")),
		TelegramStorageChatID: strings.TrimSpace(os.Getenv("TELEGRAM_STORAGE_CHAT_ID")),
		ChunkSize:             getenvSize("CHUNK_SIZE", 8*1024*1024),
		UploadWorkers:         getenvInt("UPLOAD_WORKERS", 3),
		DBBackupEnabled:       getenvBool("NIMBUS_DB_BACKUP_ENABLED", true),
		DBBackupPrefix:        getenv("NIMBUS_DB_BACKUP_PREFIX", "nimbus-db-backup"),
		DBBackupKeep:          getenvInt("NIMBUS_DB_BACKUP_KEEP", 0),
		DBBackupHours:         getenvInt("NIMBUS_DB_BACKUP_INTERVAL_HOURS", 24),
		TrashRetentionEnabled: getenvBool("TRASH_RETENTION_ENABLED", true),
		TrashRetentionDays:    getenvInt("TRASH_RETENTION_DAYS", 30),
		TrashRetentionHours:   getenvInt("TRASH_RETENTION_INTERVAL_HOURS", 24),
		BackupSecret:          strings.TrimSpace(os.Getenv("NIMBUS_BACKUP_SECRET")),
		CORSOrigins:           splitCSV(getenv("CORS_ORIGINS", "http://localhost:5173")),
		PublicBaseURL:         strings.TrimRight(strings.TrimSpace(os.Getenv("NIMBUS_PUBLIC_BASE_URL")), "/"),
		TikTokClientKey:       strings.TrimSpace(os.Getenv("TIKTOK_CLIENT_KEY")),
		TikTokSecret:          strings.TrimSpace(os.Getenv("TIKTOK_CLIENT_SECRET")),
		MetaAppID:             strings.TrimSpace(os.Getenv("META_APP_ID")),
		MetaAppSecret:         strings.TrimSpace(os.Getenv("META_APP_SECRET")),
		S3Enabled:             getenvBool("NIMBUS_S3_ENABLED", false),
		S3Port:                getenv("NIMBUS_S3_PORT", "9091"),
		S3Region:              strings.TrimSpace(os.Getenv("NIMBUS_S3_REGION")),
		WebDAVEnabled:         getenvBool("NIMBUS_WEBDAV_ENABLED", false),
		WebDAVPort:            getenv("NIMBUS_WEBDAV_PORT", "9092"),
		IPGuardMode:           strings.ToLower(getenv("NIMBUS_IP_GUARD_MODE", "monitor")),
		IPAllowlist:           splitCSV(os.Getenv("NIMBUS_IP_ALLOWLIST")),
		IPBlocklist:           splitCSV(os.Getenv("NIMBUS_IP_BLOCKLIST")),
		// TRUST_PROXY is deliberately not an alias: some platforms set it to
		// "1"/"true", which is not an IP list and must not break startup.
		TrustedProxies:   splitCSV(firstNonEmptyEnv("NIMBUS_TRUSTED_PROXIES", "TRUSTED_PROXIES")),
		IPAlertBotToken:  firstNonEmptyEnv("NIMBUS_IP_ALERT_BOT_TOKEN", "TELEGRAM_BOT_TOKEN"),
		IPAlertChatID:    firstNonEmptyEnv("NIMBUS_IP_ALERT_CHAT_ID", "TELEGRAM_STORAGE_CHAT_ID"),
		IPAlertBotAPIURL: strings.TrimRight(firstNonEmptyEnv("NIMBUS_IP_ALERT_BOT_API_URL", "TELEGRAM_BOT_API_URL"), "/"),
		IPAlertDestEnv:   strings.ToLower(strings.TrimSpace(os.Getenv("NIMBUS_IP_ALERT_DEST"))),
		IP2GeoDir:        strings.TrimSpace(os.Getenv("NIMBUS_IP2GEO_DIR")),
		IP2GeoOff:        getenvBool("NIMBUS_IP2GEO_OFF", false),
		IP2GeoCityURL:    strings.TrimSpace(os.Getenv("NIMBUS_IP2GEO_CITY_URL")),
		IP2GeoASNURL:     strings.TrimSpace(os.Getenv("NIMBUS_IP2GEO_ASN_URL")),
	}
	if cfg.IPAlertBotAPIURL == "" {
		cfg.IPAlertBotAPIURL = "https://api.telegram.org"
	}
	if _, set := os.LookupEnv("NIMBUS_IP_ALERT_TO_STORAGE_CHANNEL"); set {
		b := getenvBool("NIMBUS_IP_ALERT_TO_STORAGE_CHANNEL", false)
		cfg.IPAlertToStorageChannel = &b
	}

	if id := strings.TrimSpace(os.Getenv("TELEGRAM_API_ID")); id != "" {
		n, err := strconv.Atoi(id)
		if err != nil {
			return Config{}, fmt.Errorf("TELEGRAM_API_ID: %w", err)
		}
		cfg.TelegramAPIID = n
	}

	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return Config{}, fmt.Errorf("DATA_DIR: %w", err)
	}

	// Encryption key (AES-256-GCM), supplied via the environment only. An
	// unset/blank key disables file encryption for new uploads and backups;
	// an invalid value fails startup instead of silently falling back to
	// plaintext. Local secret/session encryption can still use the
	// auto-created host-bound secrets.key fallback in DataDir.
	if encKey, err := EncryptionKeyFromEnv(); err != nil {
		return Config{}, err
	} else {
		cfg.EncryptionKey = encKey
	}
	if sessionKey, err := TelegramSessionKeyFromEnv(); err != nil {
		return Config{}, err
	} else {
		cfg.TelegramSessionKey = sessionKey
	}
	// Fall back to the existing storage-encryption key when no dedicated
	// session key is configured. sessionstore applies domain separation, so
	// the same key material is never reused directly across AES-GCM contexts.
	if len(cfg.TelegramSessionKey) == 0 && len(cfg.EncryptionKey) > 0 {
		cfg.TelegramSessionKey = cfg.EncryptionKey
	}

	// Auto-create JWT secret (Telegram-Drive style: no manual .env dance required).
	// An operator-supplied secret must be long enough to resist offline
	// HS256 brute-force from any captured token; short values fail closed
	// instead of silently protecting real sessions.
	if cfg.JWTSecret != "" && cfg.JWTSecret != "change-me-to-a-long-random-string" && len(cfg.JWTSecret) < 32 {
		return Config{}, fmt.Errorf("JWT_SECRET must be at least 32 characters (or unset to auto-generate one in %s)", filepath.Join(cfg.DataDir, "jwt.secret"))
	}
	if cfg.JWTSecret == "" || cfg.JWTSecret == "change-me-to-a-long-random-string" {
		value, err := loadOrCreateSecretFile(cfg.DataDir, "jwt.secret")
		if err != nil {
			return Config{}, err
		}
		cfg.JWTSecret = value
	}

	// Access secret gates /auth/resume and all API routes (prevents open resume).
	if cfg.AccessSecret == "" {
		value, err := loadOrCreateSecretFile(cfg.DataDir, "access.secret")
		if err != nil {
			return Config{}, err
		}
		cfg.AccessSecret = value
	}

	// API key for programmatic upload/import/download (Cloudinary-style dev API).
	if cfg.APIKey == "" {
		value, err := loadOrCreateSecretFile(cfg.DataDir, "api.key")
		if err != nil {
			return Config{}, err
		}
		cfg.APIKey = value
	}

	// Local backup command secret: lets `nimbus backup` trigger the running
	// server over loopback without needing the access key or API key.
	if cfg.BackupSecret == "" {
		value, err := loadOrCreateSecretFile(cfg.DataDir, "backup.secret")
		if err != nil {
			return Config{}, err
		}
		cfg.BackupSecret = value
	}

	if cfg.ChunkSize < 64*1024 {
		return Config{}, fmt.Errorf("CHUNK_SIZE must be at least 64KiB")
	}
	if cfg.UploadWorkers < 1 {
		cfg.UploadWorkers = 1
	}
	if cfg.UploadWorkers > 8 {
		cfg.UploadWorkers = 8
	}
	if cfg.DBBackupKeep < 0 {
		cfg.DBBackupKeep = 0
	}
	if cfg.DBBackupHours < 0 {
		cfg.DBBackupHours = 0
	}
	if cfg.DBBackupHours > 8760 {
		cfg.DBBackupHours = 8760
	}
	if cfg.TrashRetentionDays < 1 {
		cfg.TrashRetentionDays = 30
	}
	if cfg.TrashRetentionDays > 3650 {
		cfg.TrashRetentionDays = 3650
	}
	if cfg.TrashRetentionHours < 1 {
		cfg.TrashRetentionHours = 24
	}

	if cfg.TelegramBotAPIURL != "" {
		if botChunk := getenvSize("TELEGRAM_BOT_CHUNK_SIZE", 0); botChunk > 0 {
			if botChunk >= 64*1024 {
				cfg.ChunkSize = botChunk
			}
		}
	}

	// Every worker holds one chunk in memory, so large values are expensive but
	// valid. MAX_CHUNK_SIZE lets operators tune the safety ceiling; the default
	// matches Telegram's practical document limit.
	maxChunkSize := getenvSize("MAX_CHUNK_SIZE", 2000<<20)
	if maxChunkSize < 64*1024 {
		maxChunkSize = 64 * 1024
	}
	if cfg.ChunkSize > maxChunkSize {
		cfg.ChunkSize = maxChunkSize
	}

	if cfg.S3Region == "" {
		cfg.S3Region = "us-east-1"
	}

	switch cfg.IPGuardMode {
	case "off", "monitor", "enforce":
	default:
		return Config{}, fmt.Errorf("NIMBUS_IP_GUARD_MODE must be off, monitor or enforce (got %q)", cfg.IPGuardMode)
	}
	var err error
	if cfg.IPAllowlist, err = normalizeNetworkList("NIMBUS_IP_ALLOWLIST", cfg.IPAllowlist); err != nil {
		return Config{}, err
	}
	if cfg.IPBlocklist, err = normalizeNetworkList("NIMBUS_IP_BLOCKLIST", cfg.IPBlocklist); err != nil {
		return Config{}, err
	}
	if cfg.TrustedProxies, err = normalizeNetworkList("NIMBUS_TRUSTED_PROXIES", cfg.TrustedProxies); err != nil {
		return Config{}, err
	}

	return cfg, nil
}

// normalizeNetworkList validates IP/CIDR entries and returns canonical forms.
func normalizeNetworkList(envName string, values []string) ([]string, error) {
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		normalized, err := domain.NormalizeIPNetwork(value)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", envName, err)
		}
		out = append(out, normalized)
	}
	return out, nil
}

func firstNonEmptyEnv(keys ...string) string {
	for _, key := range keys {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			return v
		}
	}
	return ""
}

// EncryptionKeyFromEnv reads and decodes NIMBUS_ENCRYPTION_KEY from the
// environment. An unset or blank value returns nil without error.
func EncryptionKeyFromEnv() ([]byte, error) {
	raw := strings.TrimSpace(os.Getenv("NIMBUS_ENCRYPTION_KEY"))
	if raw == "" {
		return nil, nil
	}
	return decodeEncryptionKey(raw)
}

// TelegramSessionKeyFromEnv reads and decodes NIMBUS_TELEGRAM_SESSION_KEY.
// An unset or blank value returns nil without error, letting the telegram
// package auto-create a host-bound key file inside the data directory.
func TelegramSessionKeyFromEnv() ([]byte, error) {
	raw := strings.TrimSpace(os.Getenv("NIMBUS_TELEGRAM_SESSION_KEY"))
	if raw == "" {
		return nil, nil
	}
	return decodeKey32(raw, "NIMBUS_TELEGRAM_SESSION_KEY")
}

func decodeEncryptionKey(raw string) ([]byte, error) {
	return decodeKey32(raw, "NIMBUS_ENCRYPTION_KEY")
}

// decodeKey32 accepts a 32-byte key encoded as hex or base64. Requiring the
// full 32 bytes keeps AES-256 (rather than a truncated key) and avoids
// silently hashing weak passphrases.
func decodeKey32(raw, envName string) ([]byte, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("%s is empty", envName)
	}
	if key, err := hex.DecodeString(raw); err == nil && len(key) == 32 {
		return key, nil
	}
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if key, err := enc.DecodeString(raw); err == nil && len(key) == 32 {
			return key, nil
		}
	}
	return nil, fmt.Errorf("%s must be 32 bytes encoded as hex or base64 (got %d characters)", envName, len(raw))
}

// LoadEnvFile loads a local .env file when present, matching config.Load.
// CLI commands that read only one secret use this instead of Load so they do
// not create or migrate unrelated files.
func LoadEnvFile() {
	_ = godotenv.Load()
}

var bootstrapSecretNames = map[string]bool{
	"jwt.secret":    true,
	"access.secret": true,
	"api.key":       true,
	"backup.secret": true,
}

func bootstrapSecretPurpose(name string) string {
	return "config/" + name
}

// ReadSecretFile returns the decrypted value of one auto-managed secret file
// without modifying it. It is used by `nimbus secret show`.
func ReadSecretFile(dataDir, name string) (string, error) {
	if !bootstrapSecretNames[name] {
		return "", fmt.Errorf("unknown secret %q (available: jwt.secret, access.secret, api.key, backup.secret)", name)
	}
	if strings.TrimSpace(dataDir) == "" {
		return "", errors.New("DATA_DIR is empty")
	}
	path := filepath.Join(dataDir, name)
	cipher, err := secret.LoadCipher(dataDir, bootstrapSecretPurpose(name))
	if err != nil {
		if errors.Is(err, secret.ErrNoKey) {
			// A legacy plaintext file can still be read without key material.
			b, rerr := os.ReadFile(path)
			if rerr != nil {
				return "", fmt.Errorf("read %s: %w", path, rerr)
			}
			if secret.IsEncrypted(b) {
				return "", err
			}
			return strings.TrimSpace(string(b)), nil
		}
		return "", err
	}
	plain, _, err := secret.ReadEncryptedFile(path, cipher)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", path, err)
	}
	return strings.TrimSpace(string(plain)), nil
}

func loadOrCreateSecretFile(dataDir, name string) (string, error) {
	path := filepath.Join(dataDir, name)
	cipher, err := secret.NewCipher(dataDir, bootstrapSecretPurpose(name))
	if err != nil {
		return "", fmt.Errorf("secret key for %s: %w", name, err)
	}
	plain, encrypted, readErr := secret.ReadEncryptedFile(path, cipher)
	if readErr == nil {
		s := strings.TrimSpace(string(plain))
		if s != "" {
			if !encrypted {
				if err := secret.WriteEncryptedFile(path, cipher, []byte(s), 0o600); err != nil {
					return "", fmt.Errorf("encrypt %s: %w", path, err)
				}
			}
			return s, nil
		}
		if encrypted {
			return "", fmt.Errorf("secret file %s is empty", path)
		}
		// Empty legacy plaintext file: treat it as missing, like before.
	} else if !errors.Is(readErr, os.ErrNotExist) {
		return "", fmt.Errorf("read %s: %w", path, readErr)
	}

	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	s := hex.EncodeToString(buf)
	if err := secret.WriteEncryptedFile(path, cipher, []byte(s), 0o600); err != nil {
		return "", err
	}
	return s, nil
}

func getenv(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func getenvInt(k string, def int) int {
	v := os.Getenv(k)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}

// getenvSize parses byte sizes given either as a plain integer or with a
// binary (KiB/MiB/GiB) or decimal (KB/MB/GB) suffix. It falls back to def on
// invalid input, matching getenvInt.
func getenvSize(k string, def int) int {
	v := strings.TrimSpace(os.Getenv(k))
	if v == "" {
		return def
	}
	lower := strings.ToLower(v)
	multipliers := []struct {
		suffix string
		mult   int64
	}{
		{"kib", 1 << 10},
		{"mib", 1 << 20},
		{"gib", 1 << 30},
		{"kb", 1000},
		{"mb", 1000 * 1000},
		{"gb", 1000 * 1000 * 1000},
		{"k", 1 << 10},
		{"m", 1 << 20},
		{"g", 1 << 30},
	}
	mult := int64(1)
	num := lower
	for _, entry := range multipliers {
		if strings.HasSuffix(lower, entry.suffix) {
			num = strings.TrimSpace(strings.TrimSuffix(lower, entry.suffix))
			mult = entry.mult
			break
		}
	}
	n, err := strconv.ParseInt(strings.TrimSpace(num), 10, 64)
	if err != nil || n < 0 {
		return def
	}
	if n > int64(^uint64(0)>>1)/mult {
		return def
	}
	return int(n * mult)
}

func getenvBool(k string, def bool) bool {
	v := strings.TrimSpace(strings.ToLower(os.Getenv(k)))
	if v == "" {
		return def
	}
	switch v {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return def
	}
}

func splitCSV(s string) []string {
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}
