// Package s3gw exposes NimbusDrive storage as an S3-compatible endpoint.
// S3 buckets map to folders in the drive; object keys map to nested folders + file names.
//
// Multiple credentials are supported. Every credential has its own bucket
// namespace, so two credentials may each own a bucket with the same name
// without colliding:
//
//   - the primary credential (the original, legacy keypair) keeps the
//     historical mapping: its buckets are the top-level drive folders, so
//     existing buckets and clients keep working unchanged;
//   - every additional credential maps its buckets to folders under a
//     per-credential container folder ".s3-<credential-id>" in the root.
//
// Deleting a credential revokes its keys only; its bucket folders (and the
// objects in them) are left in place and stay visible in the drive UI.
package s3gw

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/vrc/nimbus/internal/domain"
	"github.com/vrc/nimbus/internal/secret"
)

// PrimaryCredentialID is the stable ID of the original (legacy) credential.
const PrimaryCredentialID = "primary"

const configPurpose = "s3gw/config"

// Credential is one S3 keypair. Isolated namespaces mean a credential only
// ever sees buckets created in its own namespace, even when another
// credential owns a bucket with the same name.
type Credential struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	AccessKey string `json:"access_key"`
	SecretKey string `json:"secret_key"`
	ReadOnly  bool   `json:"read_only,omitempty"`
	// Primary marks the original credential. Its buckets are the top-level
	// drive folders (see package comment); the legacy Config.AccessKey /
	// SecretKey fields mirror this credential's keys for compatibility.
	Primary bool `json:"primary,omitempty"`
}

// isPrimary reports whether the credential owns the root (legacy) namespace.
// A zero-value Credential (ID "", as used by directly-constructed test
// servers) is treated as primary so internal helpers keep working.
func (c Credential) isPrimary() bool {
	return c.Primary || c.ID == "" || c.ID == PrimaryCredentialID
}

// namespaceKey is the stable namespace identifier stored on multipart
// uploads. Zero/primary credentials share the "primary" key.
func (c Credential) namespaceKey() string {
	if c.ID == "" {
		return PrimaryCredentialID
	}
	return c.ID
}

// namespaceFolder is the top-level container folder holding this
// credential's buckets, or "" for the primary (root) namespace.
func (c Credential) namespaceFolder() string {
	if c.isPrimary() {
		return ""
	}
	return ".s3-" + c.ID
}

// containerFolderPrefix prefixes every per-credential container folder.
// Bucket names can never start with it (they must start with a letter or
// digit), so primary-namespace listings can safely skip these folders.
const containerFolderPrefix = ".s3-"

// Config is the gateway credentials and region, persisted encrypted in
// <dataDir>/s3gw.json (mode 0600). Legacy plaintext files are migrated on load.
//
// AccessKey/SecretKey are the legacy single-keypair fields: they mirror the
// primary credential and are kept so existing files, clients and callers
// keep working. New code should use Credentials.
type Config struct {
	Enabled     bool         `json:"enabled"`
	AccessKey   string       `json:"access_key"`
	SecretKey   string       `json:"secret_key"`
	Region      string       `json:"region"`
	Credentials []Credential `json:"credentials,omitempty"`
}

func configPath(dataDir string) string { return filepath.Join(dataDir, "s3gw.json") }

// Load reads the gateway config. A primary keypair is generated on first use
// so the Settings UI can display credentials before the gateway is switched
// on. enabledSeed seeds Enabled when the file does not exist yet.
//
// A legacy file holding only access_key/secret_key is migrated in memory
// (and re-persisted) to a single primary credential with identical keys, so
// existing S3 clients are unaffected.
func Load(dataDir string, enabledSeed bool, region string) (Config, error) {
	cipher, err := secret.NewCipher(dataDir, configPurpose)
	if err != nil {
		return Config{}, fmt.Errorf("s3 gateway config key: %w", err)
	}
	b, encrypted, err := secret.ReadEncryptedFile(configPath(dataDir), cipher)
	if err != nil {
		if !os.IsNotExist(err) {
			return Config{}, fmt.Errorf("read s3 gateway config: %w", err)
		}
		ak, sk, err := newKeypair()
		if err != nil {
			return Config{}, err
		}
		cfg := Config{
			Enabled:   enabledSeed,
			Region:    region,
			AccessKey: ak,
			SecretKey: sk,
		}
		cfg.normalize()
		if err := persist(dataDir, cfg); err != nil {
			return Config{}, err
		}
		return cfg, nil
	}
	var cfg Config
	if err := json.Unmarshal(b, &cfg); err != nil {
		return Config{}, fmt.Errorf("parse s3 gateway config: %w", err)
	}
	if cfg.Region == "" {
		cfg.Region = region
	}
	legacyOnly := len(cfg.Credentials) == 0
	if cfg.normalize() {
		// Legacy fields alone cannot authenticate until a primary
		// credential exists; normalize already synthesizes one from them.
		// Only generate fresh keys when nothing usable was stored at all.
		if cfg.Primary().AccessKey == "" || cfg.Primary().SecretKey == "" {
			ak, sk, err := newKeypair()
			if err != nil {
				return Config{}, err
			}
			cfg.setPrimaryKeys(ak, sk)
		}
	}
	// Re-persist legacy shapes and migrate plaintext files to encryption.
	if legacyOnly || !encrypted {
		if err := persist(dataDir, cfg); err != nil {
			return Config{}, err
		}
	}
	return cfg, nil
}

// normalize resolves the credential list into a canonical shape: exactly one
// primary credential first, legacy fields mirroring it, unique IDs and
// access keys, and safe namespace folder names. It reports whether a
// primary credential exists afterwards.
func (c *Config) normalize() bool {
	creds := make([]Credential, 0, len(c.Credentials)+1)
	seenAccess := map[string]bool{}

	primaryIdx := -1
	for _, cred := range c.Credentials {
		if cred.AccessKey != "" {
			if seenAccess[cred.AccessKey] {
				continue // duplicate access key: first one wins
			}
			seenAccess[cred.AccessKey] = true
		}
		creds = append(creds, cred)
		if primaryIdx < 0 && (cred.Primary || cred.ID == PrimaryCredentialID ||
			(c.AccessKey != "" && cred.AccessKey == c.AccessKey)) {
			primaryIdx = len(creds) - 1
		}
	}

	if primaryIdx < 0 {
		if c.AccessKey == "" && c.SecretKey == "" && len(creds) == 0 {
			c.Credentials = nil
			return false
		}
		if c.AccessKey != "" || c.SecretKey != "" {
			// Legacy keypair with no matching credential: adopt it as
			// the primary so existing clients keep working.
			creds = append([]Credential{{
				ID: PrimaryCredentialID, Label: "Primary",
				AccessKey: c.AccessKey, SecretKey: c.SecretKey, Primary: true,
			}}, creds...)
			primaryIdx = 0
		} else {
			// Credentials exist but none is marked primary and no legacy
			// keys point at one: promote the first, keeping its ID (its
			// namespace may already hold buckets).
			primaryIdx = 0
		}
	}

	seenID := map[string]bool{}
	for i := range creds {
		creds[i].ID = sanitizeCredentialID(creds[i].ID)
		if creds[i].ID == "" {
			if i == primaryIdx {
				creds[i].ID = PrimaryCredentialID
			} else {
				creds[i].ID = fmt.Sprintf("c-%d", i+1)
			}
		}
		if seenID[creds[i].ID] {
			// Disambiguate deterministically; a renamed non-primary
			// credential simply starts with an empty namespace.
			if i == primaryIdx {
				creds[i].ID = PrimaryCredentialID
			} else {
				creds[i].ID = fmt.Sprintf("c-%d", i+1)
			}
		}
		seenID[creds[i].ID] = true
		creds[i].Label = strings.TrimSpace(creds[i].Label)
		creds[i].Primary = i == primaryIdx
		if creds[i].Label == "" {
			if creds[i].Primary {
				creds[i].Label = "Primary"
			} else {
				creds[i].Label = creds[i].ID
			}
		}
	}

	// Primary first, legacy fields mirroring it.
	ordered := append([]Credential{creds[primaryIdx]}, creds[:primaryIdx]...)
	ordered = append(ordered, creds[primaryIdx+1:]...)
	c.Credentials = ordered
	c.AccessKey = ordered[0].AccessKey
	c.SecretKey = ordered[0].SecretKey
	return true
}

// sanitizeCredentialID keeps only characters that are safe as a single
// folder-name segment (the ID becomes part of ".s3-<id>").
func sanitizeCredentialID(id string) string {
	id = strings.TrimSpace(id)
	var b strings.Builder
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		}
	}
	return b.String()
}

// Primary returns the primary credential (Credentials[0] after normalize).
// The zero value is returned when no credential is configured.
func (c Config) Primary() Credential {
	for _, cred := range c.Credentials {
		if cred.Primary || cred.ID == PrimaryCredentialID {
			return cred
		}
	}
	if c.AccessKey != "" || c.SecretKey != "" {
		return Credential{
			ID: PrimaryCredentialID, Label: "Primary", Primary: true,
			AccessKey: c.AccessKey, SecretKey: c.SecretKey,
		}
	}
	if len(c.Credentials) > 0 {
		cred := c.Credentials[0]
		cred.Primary = true
		return cred
	}
	return Credential{}
}

// CredentialByAccessKey finds the enabled credential for an access key id.
func (c Config) CredentialByAccessKey(accessKey string) (Credential, bool) {
	for _, cred := range c.Credentials {
		if cred.AccessKey != "" && subtle.ConstantTimeCompare([]byte(cred.AccessKey), []byte(accessKey)) == 1 {
			return cred, true
		}
	}
	// Un-normalized configs (e.g. in tests) with only legacy fields.
	if len(c.Credentials) == 0 && c.AccessKey != "" &&
		subtle.ConstantTimeCompare([]byte(c.AccessKey), []byte(accessKey)) == 1 {
		return Credential{
			ID: PrimaryCredentialID, Label: "Primary", Primary: true,
			AccessKey: c.AccessKey, SecretKey: c.SecretKey,
		}, true
	}
	return Credential{}, false
}

// CredentialByID finds a credential by its stable ID ("primary" for the
// original credential).
func (c Config) CredentialByID(id string) (Credential, bool) {
	for _, cred := range c.Credentials {
		if cred.ID == id {
			return cred, true
		}
	}
	if len(c.Credentials) == 0 && id == PrimaryCredentialID && c.AccessKey != "" {
		return c.Primary(), true
	}
	return Credential{}, false
}

func (c *Config) setPrimaryKeys(accessKey, secretKey string) {
	c.AccessKey, c.SecretKey = accessKey, secretKey
	for i := range c.Credentials {
		if c.Credentials[i].Primary || c.Credentials[i].ID == PrimaryCredentialID {
			c.Credentials[i].AccessKey, c.Credentials[i].SecretKey = accessKey, secretKey
			return
		}
	}
	c.Credentials = append([]Credential{{
		ID: PrimaryCredentialID, Label: "Primary", Primary: true,
		AccessKey: accessKey, SecretKey: secretKey,
	}}, c.Credentials...)
}

// CreateCredential adds a new keypair with its own isolated bucket
// namespace. The returned credential carries the secret key; store it
// somewhere safe, as it is only shown once here (and in Settings).
func CreateCredential(dataDir, label string, readOnly bool) (Config, Credential, error) {
	cfg, err := Load(dataDir, false, "us-east-1")
	if err != nil {
		return Config{}, Credential{}, err
	}
	label = strings.TrimSpace(label)
	if len(label) > 64 {
		return Config{}, Credential{}, fmt.Errorf("%w: credential label must be at most 64 characters", domain.ErrValidation)
	}
	id, err := newCredentialID(cfg)
	if err != nil {
		return Config{}, Credential{}, err
	}
	ak, sk, err := newKeypair()
	if err != nil {
		return Config{}, Credential{}, err
	}
	if label == "" {
		label = id
	}
	cred := Credential{ID: id, Label: label, AccessKey: ak, SecretKey: sk, ReadOnly: readOnly}
	cfg.Credentials = append(cfg.Credentials, cred)
	if err := persist(dataDir, cfg); err != nil {
		return Config{}, Credential{}, err
	}
	return cfg, cred, nil
}

// DeleteCredential revokes a credential's keys. The primary credential
// cannot be deleted (rotate it instead). Bucket folders owned by the
// credential are left untouched.
func DeleteCredential(dataDir, id string) (Config, error) {
	cfg, err := Load(dataDir, false, "us-east-1")
	if err != nil {
		return Config{}, err
	}
	for i, cred := range cfg.Credentials {
		if cred.ID != id {
			continue
		}
		if cred.isPrimary() {
			return Config{}, fmt.Errorf("%w: the primary credential cannot be deleted; rotate it instead", domain.ErrValidation)
		}
		cfg.Credentials = append(cfg.Credentials[:i], cfg.Credentials[i+1:]...)
		if err := persist(dataDir, cfg); err != nil {
			return Config{}, err
		}
		return cfg, nil
	}
	return Config{}, fmt.Errorf("%w: credential %q not found", domain.ErrNotFound, id)
}

// RotateCredential replaces one credential's keypair with a fresh one.
// Existing clients using that credential must be reconfigured.
func RotateCredential(dataDir, id string) (Config, Credential, error) {
	cfg, err := Load(dataDir, false, "us-east-1")
	if err != nil {
		return Config{}, Credential{}, err
	}
	for i := range cfg.Credentials {
		if cfg.Credentials[i].ID != id {
			continue
		}
		ak, sk, err := newKeypair()
		if err != nil {
			return Config{}, Credential{}, err
		}
		cfg.Credentials[i].AccessKey, cfg.Credentials[i].SecretKey = ak, sk
		if cfg.Credentials[i].isPrimary() {
			cfg.AccessKey, cfg.SecretKey = ak, sk
		}
		updated := cfg.Credentials[i]
		if err := persist(dataDir, cfg); err != nil {
			return Config{}, Credential{}, err
		}
		return cfg, updated, nil
	}
	return Config{}, Credential{}, fmt.Errorf("%w: credential %q not found", domain.ErrNotFound, id)
}

func newCredentialID(cfg Config) (string, error) {
	for range 16 {
		b := make([]byte, 6)
		if _, err := rand.Read(b); err != nil {
			return "", err
		}
		id := "c-" + hex.EncodeToString(b)
		if _, exists := cfg.CredentialByID(id); !exists {
			return id, nil
		}
	}
	return "", fmt.Errorf("generate unique credential id")
}

// Save updates the persisted region and Enabled flag, keeping the current
// credentials.
func Save(dataDir string, cfg Config) error {
	stored, err := Load(dataDir, false, cfg.Region)
	if err != nil {
		return err
	}
	stored.Enabled, stored.Region = cfg.Enabled, cfg.Region
	return persist(dataDir, stored)
}

// Rotate replaces the primary keypair with a fresh one. Existing clients
// must be reconfigured. Other credentials are untouched; use
// RotateCredential to rotate those.
func Rotate(dataDir string, cfg Config) (Config, error) {
	ak, sk, err := newKeypair()
	if err != nil {
		return Config{}, err
	}
	cfg.normalize()
	cfg.setPrimaryKeys(ak, sk)
	return cfg, persist(dataDir, cfg)
}

func persist(dataDir string, cfg Config) error {
	cfg.normalize()
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	cipher, err := secret.NewCipher(dataDir, configPurpose)
	if err != nil {
		return fmt.Errorf("s3 gateway config key: %w", err)
	}
	if err := secret.WriteEncryptedFile(configPath(dataDir), cipher, append(b, '\n'), 0o600); err != nil {
		return fmt.Errorf("save s3 gateway config: %w", err)
	}
	return nil
}

func newKeypair() (accessKey, secretKey string, err error) {
	ak := make([]byte, 10)
	sk := make([]byte, 32)
	if _, err := rand.Read(ak); err != nil {
		return "", "", err
	}
	if _, err := rand.Read(sk); err != nil {
		return "", "", err
	}
	return "nimbus" + hex.EncodeToString(ak), hex.EncodeToString(sk), nil
}
