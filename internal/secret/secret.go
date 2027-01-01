// Package secret encrypts NimbusDrive's locally stored credentials and
// session material at rest with AES-256-GCM.
//
// Key material is resolved in this order:
//
//  1. NIMBUS_ENCRYPTION_KEY (32 bytes, hex or base64) from the environment.
//  2. An auto-created <dataDir>/secrets.key file (0600), mixed with the host
//     identity so copying the data directory to another host cannot decrypt
//     the secrets.
//
// Every consumer uses a purpose string, and the AES key is derived with
// HMAC-SHA256 from the master key and that purpose. The same master key can
// therefore safely encrypt session files, database columns, and config files
// without key reuse across contexts.
package secret

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
)

const (
	// KeySize is the AES-256 key size in bytes.
	KeySize = 32
	// NonceSize is the GCM nonce size in bytes.
	NonceSize = 12
	// TagSize is the GCM authentication tag size in bytes.
	TagSize = 16
	// KeyFileName is the auto-created key file inside the data directory.
	KeyFileName = "secrets.key"

	// Magic prefixes encrypted binary files.
	Magic = "NIMBUS-SECRET"
	// Version is the current binary envelope version.
	Version = byte(1)
	// SealedPrefix marks encrypted database/text values.
	SealedPrefix = "nimbus:v1:"
)

const headerSize = len(Magic) + 1 + NonceSize

var (
	// ErrNotEncrypted is returned when decrypting plaintext data.
	ErrNotEncrypted = errors.New("data is not encrypted")
	// ErrDecrypt is returned when authentication/decryption fails.
	ErrDecrypt = errors.New("decrypt failed")
	// ErrNoKey is returned by LoadCipher when no key material is available.
	ErrNoKey = errors.New("no secret encryption key is configured")
)

// Cipher encrypts and decrypts one purpose's data. It is safe for concurrent
// use by multiple goroutines.
type Cipher struct {
	aead     cipher.AEAD
	fallback cipher.AEAD
	lookup   []byte
	purpose  string
	aad      []byte
}

// NewCipher returns a Cipher for purpose, resolving the master key from
// NIMBUS_ENCRYPTION_KEY or <dataDir>/secrets.key. When neither exists, a new
// random key file is created at <dataDir>/secrets.key (0600). When the
// environment key is set and an older secrets.key still exists, decryption
// also falls back to the key file so enabling NIMBUS_ENCRYPTION_KEY on an
// existing install does not make previously auto-key-encrypted data
// unreadable.
func NewCipher(dataDir, purpose string) (*Cipher, error) {
	return newCipher(dataDir, purpose, hostIdentity, true)
}

// LoadCipher is like NewCipher but never creates a key file. It is used by
// read-only commands so inspecting a plaintext legacy file has no side
// effects.
func LoadCipher(dataDir, purpose string) (*Cipher, error) {
	return newCipher(dataDir, purpose, hostIdentity, false)
}

func newCipher(dataDir, purpose string, hostFn func() string, autoCreate bool) (*Cipher, error) {
	if strings.TrimSpace(purpose) == "" {
		return nil, errors.New("secret cipher purpose is required")
	}

	var primary, fallback []byte
	var primaryHost, fallbackHost string
	rawEnv := strings.TrimSpace(os.Getenv("NIMBUS_ENCRYPTION_KEY"))
	if rawEnv != "" {
		key, err := DecodeKey32(rawEnv, "NIMBUS_ENCRYPTION_KEY")
		if err != nil {
			return nil, err
		}
		primary = key
		if dataDir != "" {
			if old, err := readKeyFile(filepath.Join(dataDir, KeyFileName)); err == nil && old != nil {
				fallback = old
				if hostFn != nil {
					fallbackHost = strings.TrimSpace(hostFn())
				}
			} else if err != nil {
				log.Printf("secrets: ignoring legacy %s: %v", filepath.Join(dataDir, KeyFileName), err)
			}
		}
	} else {
		if strings.TrimSpace(dataDir) == "" {
			return nil, errors.New("NIMBUS_ENCRYPTION_KEY is not set and DATA_DIR is empty")
		}
		keyPath := filepath.Join(dataDir, KeyFileName)
		var key []byte
		var err error
		if autoCreate {
			key, err = loadOrCreateKeyFile(keyPath)
		} else {
			key, err = readKeyFile(keyPath)
			if err == nil && key == nil {
				err = fmt.Errorf("%w: set NIMBUS_ENCRYPTION_KEY or create %s", ErrNoKey, keyPath)
			}
		}
		if err != nil {
			return nil, err
		}
		primary = key
		if hostFn != nil {
			primaryHost = strings.TrimSpace(hostFn())
		}
		if primaryHost == "" {
			log.Printf("secrets: host identity unavailable; using key file %s only (set NIMBUS_ENCRYPTION_KEY to keep the key outside the data directory)", keyPath)
		}
	}

	aead, err := newAEAD(deriveKey(primary, purpose, primaryHost))
	if err != nil {
		return nil, err
	}
	var fallbackAEAD cipher.AEAD
	if len(fallback) > 0 {
		fallbackAEAD, err = newAEAD(deriveKey(fallback, purpose, fallbackHost))
		if err != nil {
			return nil, err
		}
	}
	aad := make([]byte, 0, len(Magic)+2+len(purpose))
	aad = append(aad, Magic...)
	aad = append(aad, Version, 0)
	aad = append(aad, purpose...)
	return &Cipher{
		aead:     aead,
		fallback: fallbackAEAD,
		lookup:   deriveKey(primary, "lookup:"+purpose, ""),
		purpose:  purpose,
		aad:      aad,
	}, nil
}

func newAEAD(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func deriveKey(master []byte, purpose, host string) []byte {
	mac := hmac.New(sha256.New, master)
	mac.Write([]byte("nimbus secret v1"))
	mac.Write([]byte{0})
	mac.Write([]byte(purpose))
	if host != "" {
		mac.Write([]byte{0})
		mac.Write([]byte(host))
	}
	return mac.Sum(nil)
}

// DecodeKey32 accepts a 32-byte key encoded as hex or base64.
func DecodeKey32(raw, label string) ([]byte, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("%s is empty", label)
	}
	if key, err := hex.DecodeString(raw); err == nil && len(key) == KeySize {
		return key, nil
	}
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if key, err := enc.DecodeString(raw); err == nil && len(key) == KeySize {
			return key, nil
		}
	}
	return nil, fmt.Errorf("%s must be 32 bytes encoded as hex or base64 (got %d characters)", label, len(raw))
}

// Encrypt wraps plaintext in the binary envelope.
func (c *Cipher) Encrypt(plain []byte) ([]byte, error) {
	if c == nil || c.aead == nil {
		return nil, errors.New("secret cipher is not configured")
	}
	out := make([]byte, headerSize, headerSize+len(plain)+c.aead.Overhead())
	copy(out, Magic)
	out[len(Magic)] = Version
	nonce := out[len(Magic)+1 : headerSize]
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("secret nonce: %w", err)
	}
	return c.aead.Seal(out, nonce, plain, c.aad), nil
}

// Decrypt verifies and decrypts a binary envelope.
func (c *Cipher) Decrypt(data []byte) ([]byte, error) {
	if !IsEncrypted(data) {
		return nil, ErrNotEncrypted
	}
	if c == nil || c.aead == nil {
		return nil, fmt.Errorf("%w: secret cipher is not configured", ErrDecrypt)
	}
	if len(data) < headerSize+TagSize {
		return nil, fmt.Errorf("%w: encrypted data is truncated", ErrDecrypt)
	}
	if data[len(Magic)] != Version {
		return nil, fmt.Errorf("%w: unsupported envelope version %d", ErrDecrypt, data[len(Magic)])
	}
	nonce := data[len(Magic)+1 : headerSize]
	ciphertext := data[headerSize:]
	if plain, err := c.aead.Open(nil, nonce, ciphertext, c.aad); err == nil {
		return plain, nil
	}
	if c.fallback != nil {
		if plain, err := c.fallback.Open(nil, nonce, ciphertext, c.aad); err == nil {
			return plain, nil
		}
	}
	return nil, fmt.Errorf("%w: authentication failed (wrong key, different host, or damaged data)", ErrDecrypt)
}

// needsReencrypt reports whether data authenticated with the legacy fallback
// key rather than the current primary key.
func (c *Cipher) needsReencrypt(data []byte) bool {
	if c == nil || c.aead == nil || c.fallback == nil || !IsEncrypted(data) || len(data) < headerSize+TagSize {
		return false
	}
	if data[len(Magic)] != Version {
		return false
	}
	nonce := data[len(Magic)+1 : headerSize]
	ciphertext := data[headerSize:]
	_, err := c.aead.Open(nil, nonce, ciphertext, c.aad)
	return err != nil
}

// SealString encrypts a string for database/text storage. Empty strings are
// left empty. The result starts with SealedPrefix.
func (c *Cipher) SealString(plain string) (string, error) {
	if plain == "" {
		return "", nil
	}
	sealed, err := c.Encrypt([]byte(plain))
	if err != nil {
		return "", err
	}
	return SealedPrefix + base64.StdEncoding.EncodeToString(sealed), nil
}

// OpenString decrypts a value created by SealString. Legacy plaintext values
// (anything without SealedPrefix) are returned unchanged for transparent
// migration.
func (c *Cipher) OpenString(stored string) (string, error) {
	if stored == "" || !IsSealedString(stored) {
		return stored, nil
	}
	if c == nil {
		return "", fmt.Errorf("%w: encrypted value cannot be read without an encryption key", ErrDecrypt)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(stored, SealedPrefix))
	if err != nil {
		return "", fmt.Errorf("%w: invalid base64", ErrDecrypt)
	}
	plain, err := c.Decrypt(raw)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// ReencryptString re-seals a stored value when it was encrypted with the
// legacy fallback key, so enabling NIMBUS_ENCRYPTION_KEY eventually allows
// removing the old auto-created key file. Plaintext and primary-key values
// are returned unchanged.
func (c *Cipher) ReencryptString(stored string) (string, error) {
	if stored == "" || !IsSealedString(stored) || c == nil {
		return stored, nil
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(stored, SealedPrefix))
	if err != nil {
		return "", fmt.Errorf("%w: invalid base64", ErrDecrypt)
	}
	if !c.needsReencrypt(raw) {
		return stored, nil
	}
	plain, err := c.Decrypt(raw)
	if err != nil {
		return "", err
	}
	return c.SealString(string(plain))
}

// Lookup returns a deterministic keyed fingerprint for equality lookups
// (for example share-link tokens) without storing the plaintext value.
func (c *Cipher) Lookup(value string) string {
	if c == nil || len(c.lookup) == 0 || value == "" {
		return ""
	}
	mac := hmac.New(sha256.New, c.lookup)
	mac.Write([]byte(value))
	return hex.EncodeToString(mac.Sum(nil))
}

// IsEncrypted reports whether data starts with the binary envelope magic.
func IsEncrypted(data []byte) bool {
	return bytes.HasPrefix(data, []byte(Magic))
}

// IsSealedString reports whether a stored value uses the text envelope.
func IsSealedString(s string) bool {
	return strings.HasPrefix(s, SealedPrefix)
}

// ReadEncryptedFile reads path, decrypting it when it starts with the binary
// envelope. Plaintext files are returned with encrypted=false so callers can
// parse and migrate them.
func ReadEncryptedFile(path string, c *Cipher) (plain []byte, encrypted bool, err error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, false, err
	}
	if !IsEncrypted(b) {
		return b, false, nil
	}
	if c == nil {
		return nil, true, fmt.Errorf("%w: secret cipher is not configured", ErrDecrypt)
	}
	plain, err = c.Decrypt(b)
	if err != nil {
		return nil, true, err
	}
	if c.needsReencrypt(b) {
		if werr := WriteEncryptedFile(path, c, plain, 0o600); werr != nil {
			return nil, true, fmt.Errorf("re-encrypt %s: %w", path, werr)
		}
	}
	return plain, true, nil
}

// WriteEncryptedFile atomically writes plaintext encrypted with c to path.
func WriteEncryptedFile(path string, c *Cipher, plain []byte, perm os.FileMode) error {
	if c == nil {
		return errors.New("secret cipher is not configured")
	}
	sealed, err := c.Encrypt(plain)
	if err != nil {
		return err
	}
	if perm == 0 {
		perm = 0o600
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	cleanup := func() {
		_ = f.Close()
		_ = os.Remove(tmp)
	}
	if err := f.Chmod(perm); err != nil {
		cleanup()
		return err
	}
	if _, err := f.Write(sealed); err != nil {
		cleanup()
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func readKeyFile(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	key, err := hex.DecodeString(strings.TrimSpace(string(b)))
	if err != nil || len(key) != KeySize {
		return nil, fmt.Errorf("key file %s is invalid (want %d-byte key encoded as hex)", path, KeySize)
	}
	if st, err := os.Stat(path); err == nil && st.Mode().Perm()&0o077 != 0 {
		_ = os.Chmod(path, 0o600)
	}
	return key, nil
}

func loadOrCreateKeyFile(path string) ([]byte, error) {
	if key, err := readKeyFile(path); key != nil || err != nil {
		return key, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create secrets directory: %w", err)
	}
	key := make([]byte, KeySize)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("generate secrets key: %w", err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			existing, rerr := readKeyFile(path)
			if rerr != nil {
				return nil, rerr
			}
			if existing == nil {
				return nil, fmt.Errorf("read secrets key %s: file disappeared", path)
			}
			return existing, nil
		}
		return nil, fmt.Errorf("create secrets key: %w", err)
	}
	encoded := []byte(hex.EncodeToString(key) + "\n")
	if _, err := f.Write(encoded); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return nil, fmt.Errorf("write secrets key: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return nil, fmt.Errorf("write secrets key: %w", err)
	}
	return key, nil
}

// HostIdentity returns a stable fingerprint for the current host (machine ID,
// D-Bus machine ID, DMI product UUID), or "" when none can be read. Container
// hostnames are deliberately excluded because they change on redeploy.
func hostIdentity() string {
	var ids []string
	seen := make(map[string]struct{})
	for _, path := range []string{
		"/etc/machine-id",
		"/var/lib/dbus/machine-id",
		"/sys/class/dmi/id/product_uuid",
	} {
		b, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		id := strings.TrimSpace(string(b))
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return ""
	}
	sum := sha256.Sum256([]byte(strings.Join(ids, "\x00")))
	return hex.EncodeToString(sum[:])
}
