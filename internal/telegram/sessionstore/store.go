package sessionstore

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// ErrNotFound matches gotd's session.ErrNotFound semantics: no usable stored
// session exists, so the client should start a fresh authorization.
var ErrNotFound = errors.New("session storage: not found")

// The MTProto session file contains the account's permanent auth key, so
// possession of the file is equivalent to being logged into Telegram. Keep it
// encrypted at rest (AES-256-GCM) with a key that is never stored in the
// session file itself.
//
//	"NIMBUS-TG-SESSION" | version (1) | nonce (12) | ciphertext | tag (16)
const (
	sessionMagic          = "NIMBUS-TG-SESSION"
	sessionEnvelopeVer    = byte(1)
	sessionNonceSize      = 12
	sessionKeySize        = 32
	sessionKeyFileSuffix  = ".key"
	sessionEnvelopeHeader = len(sessionMagic) + 1 + sessionNonceSize
)

var sessionAAD = append([]byte(sessionMagic), sessionEnvelopeVer)

// Store is an encrypted replacement for gotd's plaintext FileStorage. It
// satisfies gotd's session.Storage method set through a tiny adapter in the
// parent telegram package.
type Store struct {
	path string
	aead cipher.AEAD
	mu   sync.Mutex
}

// New creates encrypted session storage at path. When envKey is non-empty
// (NIMBUS_TELEGRAM_SESSION_KEY), it is used directly as key material and
// nothing key-related is written to the data directory. Otherwise a random
// key is loaded from/created at "<path>.key" and mixed with the host identity,
// so copying the data directory (or just telegram.session) to another host
// yields a session that cannot be decrypted.
func New(path string, envKey []byte) (*Store, error) {
	return newWithHost(path, envKey, hostIdentity)
}

func newWithHost(path string, envKey []byte, hostFn func() string) (*Store, error) {
	var master []byte
	host := ""
	if len(envKey) > 0 {
		if len(envKey) != sessionKeySize {
			return nil, fmt.Errorf("telegram session key must be %d bytes (got %d)", sessionKeySize, len(envKey))
		}
		master = envKey
	} else {
		keyPath := path + sessionKeyFileSuffix
		key, err := loadOrCreateSessionKey(keyPath)
		if err != nil {
			return nil, err
		}
		master = key
		if hostFn != nil {
			host = strings.TrimSpace(hostFn())
		}
		if host == "" {
			log.Printf("telegram session: host identity unavailable; using key file %s only (set NIMBUS_TELEGRAM_SESSION_KEY to keep the key outside the data directory)", keyPath)
		}
	}

	key := deriveSessionKey(master, host)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Store{path: path, aead: aead}, nil
}

// deriveSessionKey applies domain separation and, for the auto-generated
// key-file path, binds the encryption key to the host identity.
func deriveSessionKey(master []byte, host string) []byte {
	mac := hmac.New(sha256.New, master)
	mac.Write([]byte("nimbus telegram session v1"))
	if host != "" {
		mac.Write([]byte{0})
		mac.Write([]byte(host))
	}
	return mac.Sum(nil)
}

// hostIdentity returns a stable fingerprint for the current host (machine ID,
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

func loadOrCreateSessionKey(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if err == nil {
		return decodeSessionKeyFile(path, b)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read telegram session key: %w", err)
	}

	key := make([]byte, sessionKeySize)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("generate telegram session key: %w", err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			b, rerr := os.ReadFile(path)
			if rerr != nil {
				return nil, fmt.Errorf("read telegram session key: %w", rerr)
			}
			return decodeSessionKeyFile(path, b)
		}
		return nil, fmt.Errorf("create telegram session key: %w", err)
	}
	encoded := []byte(hex.EncodeToString(key) + "\n")
	if _, err := f.Write(encoded); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return nil, fmt.Errorf("write telegram session key: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return nil, fmt.Errorf("write telegram session key: %w", err)
	}
	return key, nil
}

func decodeSessionKeyFile(path string, b []byte) ([]byte, error) {
	key, err := hex.DecodeString(strings.TrimSpace(string(b)))
	if err != nil || len(key) != sessionKeySize {
		return nil, fmt.Errorf("telegram session key file %s is invalid (want %d-byte key encoded as hex)", path, sessionKeySize)
	}
	if st, err := os.Stat(path); err == nil && st.Mode().Perm()&0o077 != 0 {
		_ = os.Chmod(path, 0o600)
	}
	return key, nil
}

func (s *Store) LoadSession(_ context.Context) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read telegram session: %w", err)
	}
	if len(data) == 0 {
		return nil, ErrNotFound
	}

	if bytes.HasPrefix(data, []byte(sessionMagic)) {
		plain, err := s.decrypt(data)
		if err != nil {
			// A copied session from another host, a rotated key, or a
			// tampered file must never be used. Quarantine it so the user can
			// sign in again instead of failing every startup.
			s.quarantineLocked(err)
			return nil, ErrNotFound
		}
		return plain, nil
	}

	// Legacy plaintext session from a previous version: keep it usable and
	// migrate it to the encrypted format immediately.
	if err := s.writeEncryptedLocked(data); err != nil {
		return nil, fmt.Errorf("migrate telegram session: %w", err)
	}
	return data, nil
}

func (s *Store) StoreSession(_ context.Context, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.writeEncryptedLocked(data)
}

func (s *Store) encrypt(plain []byte) ([]byte, error) {
	out := make([]byte, sessionEnvelopeHeader, sessionEnvelopeHeader+len(plain)+s.aead.Overhead())
	copy(out, sessionMagic)
	out[len(sessionMagic)] = sessionEnvelopeVer
	nonce := out[len(sessionMagic)+1 : sessionEnvelopeHeader]
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("telegram session nonce: %w", err)
	}
	return s.aead.Seal(out, nonce, plain, sessionAAD), nil
}

func (s *Store) decrypt(data []byte) ([]byte, error) {
	if len(data) < sessionEnvelopeHeader+s.aead.Overhead() {
		return nil, errors.New("encrypted session is truncated")
	}
	if !bytes.Equal(data[:len(sessionMagic)], []byte(sessionMagic)) {
		return nil, errors.New("session magic mismatch")
	}
	if data[len(sessionMagic)] != sessionEnvelopeVer {
		return nil, fmt.Errorf("unsupported session envelope version %d", data[len(sessionMagic)])
	}
	nonce := data[len(sessionMagic)+1 : sessionEnvelopeHeader]
	ciphertext := data[sessionEnvelopeHeader:]
	plain, err := s.aead.Open(nil, nonce, ciphertext, sessionAAD)
	if err != nil {
		return nil, errors.New("authentication failed (wrong key, different host, or damaged session)")
	}
	return plain, nil
}

func (s *Store) writeEncryptedLocked(plain []byte) error {
	sealed, err := s.encrypt(plain)
	if err != nil {
		return err
	}
	dir := filepath.Dir(s.path)
	tmp, err := os.CreateTemp(dir, ".telegram.session-*")
	if err != nil {
		return fmt.Errorf("create telegram session temp file: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return fmt.Errorf("chmod telegram session temp file: %w", err)
	}
	if _, err := tmp.Write(sealed); err != nil {
		cleanup()
		return fmt.Errorf("write telegram session: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("close telegram session: %w", err)
	}
	if err := os.Rename(tmpName, s.path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("replace telegram session: %w", err)
	}
	return nil
}

func (s *Store) quarantineLocked(cause error) {
	dst := fmt.Sprintf("%s.unreadable-%d", s.path, time.Now().UTC().UnixNano())
	if err := os.Rename(s.path, dst); err != nil {
		log.Printf("telegram session: cannot decrypt %s: %v; quarantine failed: %v", s.path, cause, err)
		return
	}
	log.Printf("telegram session: cannot decrypt %s: %v; moved to %s (sign in again to create a new encrypted session)", s.path, cause, dst)
}
