package encryption

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
)

// Stored blobs sent to Telegram use a self-describing AES-256-GCM envelope
// with magic "NIMBUS-ENC-PART". Version 1 is the single-message format below:
//
//	magic "NIMBUS-ENC-PART" | version (1) | nonce (12) | ciphertext | tag (16)
//
// Version 2 is the chunked stream format in stream.go used for database
// backups, S3 backup objects, and new file parts. Both share the magic prefix,
// so encrypted blobs remain distinguishable from legacy plaintext and old
// version 1 data keeps working without a schema migration.
const (
	Magic      = "NIMBUS-ENC-PART"
	Version    = byte(1)
	NonceSize  = 12
	TagSize    = 16
	HeaderSize = len(Magic) + 1 + NonceSize
)

var aad = append([]byte(Magic), Version)

var (
	ErrNotEncrypted = errors.New("data is not encrypted")
	ErrCorrupt      = errors.New("corrupt encrypted data")
)

// Encryptor encrypts storage blobs before they are uploaded. cipher.AEAD is
// safe for concurrent use.
type Encryptor struct {
	aead cipher.AEAD
}

// New builds an AES-256-GCM encryptor from a 32-byte key.
func New(key []byte) (*Encryptor, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("file encryption key must be 32 bytes (got %d)", len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Encryptor{aead: aead}, nil
}

// Encrypt wraps plaintext in the encrypted envelope with a fresh random nonce.
func (e *Encryptor) Encrypt(plain []byte) ([]byte, error) {
	out := make([]byte, HeaderSize, HeaderSize+len(plain)+e.aead.Overhead())
	copy(out, Magic)
	out[len(Magic)] = Version
	nonce := out[len(Magic)+1 : HeaderSize]
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return e.aead.Seal(out, nonce, plain, aad), nil
}

// Decrypt verifies and decrypts an envelope. It may reuse data's storage for
// the plaintext, so callers must not use data afterwards. Both the legacy
// single-message format (version 1) and the chunked stream format (version 2)
// are supported.
func (e *Encryptor) Decrypt(data []byte) ([]byte, error) {
	if !IsEncrypted(data) {
		return nil, ErrNotEncrypted
	}
	if len(data) < len(Magic)+1 {
		return nil, fmt.Errorf("%w: data is too short", ErrCorrupt)
	}
	if data[len(Magic)] == StreamVersion {
		return e.DecryptStream(data)
	}
	if len(data) < HeaderSize+TagSize {
		return nil, fmt.Errorf("%w: data is too short", ErrCorrupt)
	}
	if data[len(Magic)] != Version {
		return nil, fmt.Errorf("%w: unsupported version %d", ErrCorrupt, data[len(Magic)])
	}
	nonce := data[len(Magic)+1 : HeaderSize]
	ciphertext := data[HeaderSize:]
	plain, err := e.aead.Open(ciphertext[:0], nonce, ciphertext, aad)
	if err != nil {
		return nil, fmt.Errorf("%w: authentication failed (wrong encryption key or damaged data)", ErrCorrupt)
	}
	return plain, nil
}

// IsEncrypted reports whether data starts with the encrypted envelope magic.
func IsEncrypted(data []byte) bool {
	return bytes.HasPrefix(data, []byte(Magic))
}
