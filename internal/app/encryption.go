package app

import (
	"bytes"
	"context"
	"io"

	"github.com/vrc/nimbus/internal/domain"
	"github.com/vrc/nimbus/internal/encryption"
)

// File parts sent to Telegram are stored as self-describing AES-256-GCM
// envelopes (see internal/encryption). The part's plaintext size stays in
// FilePart.Size; only the bytes at the blob store grow by partOverhead.
const (
	partMagicString = encryption.Magic
	partVersion     = encryption.Version
	partNonceSize   = encryption.NonceSize
	partTagSize     = encryption.TagSize
	partHeaderSize  = encryption.HeaderSize
	partOverhead    = partHeaderSize + partTagSize
)

var (
	ErrNotEncryptedPart     = encryption.ErrNotEncrypted
	ErrCorruptEncryptedPart = encryption.ErrCorrupt
)

// PartEncryptor encrypts file parts before they are uploaded to Telegram.
// cipher.AEAD is safe for concurrent use.
type PartEncryptor = encryption.Encryptor

// NewPartEncryptor builds an AES-256-GCM encryptor from a 32-byte key.
func NewPartEncryptor(key []byte) (*PartEncryptor, error) {
	return encryption.New(key)
}

// IsEncryptedPart reports whether data starts with the encrypted-part magic.
func IsEncryptedPart(data []byte) bool {
	return encryption.IsEncrypted(data)
}

// downloadPart writes one part's plaintext to w. Parts uploaded before
// encryption was enabled have no magic and stream through untouched.
func (s *Services) downloadPart(ctx context.Context, part domain.FilePart, w io.Writer) error {
	if s.Encryption == nil {
		return s.Blobs.DownloadPart(ctx, part.ChannelID, part.MessageID, w)
	}
	pw := &partDecryptWriter{dst: w, enc: s.Encryption, size: int(part.Size + int64(partOverhead))}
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
		if s.Encryption != nil {
			buf.Grow(int(part.Size + int64(partOverhead)))
		} else {
			buf.Grow(int(part.Size))
		}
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
	size  int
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
		if extra := p.size - p.buf.Len(); extra > 0 {
			p.buf.Grow(extra)
		}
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
