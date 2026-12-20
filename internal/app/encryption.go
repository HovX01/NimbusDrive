package app

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
	"io"

	"github.com/vrc/nimbus/internal/domain"
)

// File parts sent to Telegram are stored as self-describing AES-256-GCM
// envelopes:
//
//	magic "NIMBUS-ENC-PART" | version (1) | nonce (12) | ciphertext | tag (16)
//
// The envelope makes encrypted parts distinguishable from plaintext parts
// uploaded before encryption existed, so old files keep working without a
// schema migration. The part's plaintext size stays in FilePart.Size; only the
// bytes at the blob store grow by partOverhead.
const (
	partMagicString = "NIMBUS-ENC-PART"
	partVersion     = byte(1)
	partNonceSize   = 12
	partTagSize     = 16
	partHeaderSize  = len(partMagicString) + 1 + partNonceSize
)

var partAAD = append([]byte(partMagicString), partVersion)

var (
	ErrNotEncryptedPart     = errors.New("part is not encrypted")
	ErrCorruptEncryptedPart = errors.New("corrupt encrypted part")
)

// PartEncryptor encrypts file parts before they are uploaded to Telegram.
// cipher.AEAD is safe for concurrent use.
type PartEncryptor struct {
	aead cipher.AEAD
}

// NewPartEncryptor builds an AES-256-GCM encryptor from a 32-byte key.
func NewPartEncryptor(key []byte) (*PartEncryptor, error) {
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
	return &PartEncryptor{aead: aead}, nil
}

// Encrypt wraps plaintext in the encrypted-part envelope. A fresh random
// nonce is used for every part.
func (e *PartEncryptor) Encrypt(plain []byte) ([]byte, error) {
	out := make([]byte, partHeaderSize, partHeaderSize+len(plain)+e.aead.Overhead())
	copy(out, partMagicString)
	out[len(partMagicString)] = partVersion
	nonce := out[len(partMagicString)+1 : partHeaderSize]
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return e.aead.Seal(out, nonce, plain, partAAD), nil
}

// Decrypt verifies and decrypts an envelope. It may reuse data's storage for
// the plaintext, so callers must not use data afterwards.
func (e *PartEncryptor) Decrypt(data []byte) ([]byte, error) {
	if !IsEncryptedPart(data) {
		return nil, ErrNotEncryptedPart
	}
	if len(data) < partHeaderSize+partTagSize {
		return nil, fmt.Errorf("%w: part is too short", ErrCorruptEncryptedPart)
	}
	if data[len(partMagicString)] != partVersion {
		return nil, fmt.Errorf("%w: unsupported version %d", ErrCorruptEncryptedPart, data[len(partMagicString)])
	}
	nonce := data[len(partMagicString)+1 : partHeaderSize]
	ciphertext := data[partHeaderSize:]
	plain, err := e.aead.Open(ciphertext[:0], nonce, ciphertext, partAAD)
	if err != nil {
		return nil, fmt.Errorf("%w: authentication failed (wrong encryption key or damaged data)", ErrCorruptEncryptedPart)
	}
	return plain, nil
}

// IsEncryptedPart reports whether data starts with the encrypted-part magic.
func IsEncryptedPart(data []byte) bool {
	return bytes.HasPrefix(data, []byte(partMagicString))
}

// downloadPart writes one part's plaintext to w. Parts uploaded before
// encryption was enabled have no magic and stream through untouched.
func (s *Services) downloadPart(ctx context.Context, part domain.FilePart, w io.Writer) error {
	if s.Encryption == nil {
		return s.Blobs.DownloadPart(ctx, part.ChannelID, part.MessageID, w)
	}
	pw := &partDecryptWriter{dst: w, enc: s.Encryption}
	if err := s.Blobs.DownloadPart(ctx, part.ChannelID, part.MessageID, pw); err != nil {
		return err
	}
	return pw.finish()
}

// readPart downloads and decrypts a whole part into memory. It is used for
// partial range reads, which already buffered the part before encryption.
func (s *Services) readPart(ctx context.Context, part domain.FilePart) ([]byte, error) {
	var buf bytes.Buffer
	if part.Size > 0 {
		buf.Grow(int(part.Size))
	}
	if err := s.Blobs.DownloadPart(ctx, part.ChannelID, part.MessageID, &buf); err != nil {
		return nil, err
	}
	data := buf.Bytes()
	if s.Encryption != nil && IsEncryptedPart(data) {
		return s.Encryption.Decrypt(data)
	}
	return data, nil
}

const (
	partStateDetect = iota
	partStatePlain
	partStateEncrypted
)

// partDecryptWriter decides from the first bytes whether a part is an
// encrypted envelope. Plaintext parts are streamed through after a tiny
// prefix buffer; encrypted parts are buffered whole because GCM verifies the
// tag only after the last byte.
type partDecryptWriter struct {
	dst   io.Writer
	enc   *PartEncryptor
	buf   bytes.Buffer
	state int
}

func (p *partDecryptWriter) Write(b []byte) (int, error) {
	switch p.state {
	case partStatePlain:
		if err := writeAll(p.dst, b); err != nil {
			return 0, err
		}
		return len(b), nil
	case partStateEncrypted:
		if _, err := p.buf.Write(b); err != nil {
			return 0, err
		}
		return len(b), nil
	}

	if _, err := p.buf.Write(b); err != nil {
		return 0, err
	}
	if p.buf.Len() < len(partMagicString) {
		return len(b), nil
	}
	if IsEncryptedPart(p.buf.Bytes()) {
		p.state = partStateEncrypted
		return len(b), nil
	}
	p.state = partStatePlain
	if err := writeAll(p.dst, p.buf.Bytes()); err != nil {
		return 0, err
	}
	p.buf.Reset()
	return len(b), nil
}

func (p *partDecryptWriter) finish() error {
	switch p.state {
	case partStateEncrypted:
		plain, err := p.enc.Decrypt(p.buf.Bytes())
		if err != nil {
			return err
		}
		return writeAll(p.dst, plain)
	case partStatePlain:
		return nil
	default:
		if p.buf.Len() == 0 {
			return nil
		}
		return writeAll(p.dst, p.buf.Bytes())
	}
}

func writeAll(w io.Writer, b []byte) error {
	n, err := w.Write(b)
	if err == nil && n != len(b) {
		err = io.ErrShortWrite
	}
	return err
}
