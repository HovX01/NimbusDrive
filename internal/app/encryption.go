package app

import (
	"bytes"
	"context"
	"fmt"
	"io"

	"github.com/vrc/nimbus/internal/domain"
	"github.com/vrc/nimbus/internal/encryption"
)

// New file parts sent to Telegram use the chunked version 2 stream format so
// uploads can encrypt while streaming and downloads can decrypt frame by
// frame without buffering a whole part. Older version 1 parts and plaintext
// parts uploaded before encryption was enabled remain readable.
const (
	partMagicString   = encryption.Magic
	partVersion       = encryption.Version
	partStreamVersion = encryption.StreamVersion
	partNonceSize     = encryption.NonceSize
	partTagSize       = encryption.TagSize
	partHeaderSize    = encryption.HeaderSize
	partOverhead      = partHeaderSize + partTagSize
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

// uploadChunkSize returns the largest plaintext chunk whose encrypted version
// 2 envelope stays within limit bytes. Tiny test chunk sizes that cannot fit
// the stream framing are left unchanged for compatibility with legacy behavior.
func (s *Services) uploadChunkSize(limit int) int {
	if s.Encryption == nil || limit <= 0 {
		return limit
	}
	maxPlain, err := encryption.MaxStreamPlaintextSize(int64(limit), int64(encryption.StreamPartChunkSize))
	if err != nil || maxPlain <= 0 || maxPlain >= int64(limit) {
		return limit
	}
	return int(maxPlain)
}

// partUploadReader returns a reader and exact stored byte count for one part.
// With encryption enabled the reader encrypts plaintext lazily as the upload
// consumes it, avoiding a second chunk-sized ciphertext buffer.
func (s *Services) partUploadReader(chunk []byte) (io.Reader, int64, error) {
	if s.Encryption == nil {
		return bytes.NewReader(chunk), int64(len(chunk)), nil
	}
	return s.Encryption.EncryptStreamWithChunkSize(
		bytes.NewReader(chunk),
		int64(len(chunk)),
		encryption.StreamPartChunkSize,
	)
}

// downloadPart writes one part's plaintext to w. Parts uploaded before
// encryption was enabled have no magic and stream through untouched.
func (s *Services) downloadPart(ctx context.Context, part domain.FilePart, w io.Writer) error {
	if s.Encryption == nil {
		return s.Blobs.DownloadPart(ctx, part.ChannelID, part.MessageID, w)
	}
	pw := &partDecryptWriter{
		dst:          w,
		enc:          s.Encryption,
		plainSize:    part.Size,
		hasPlainSize: true,
	}
	if err := s.Blobs.DownloadPart(ctx, part.ChannelID, part.MessageID, pw); err != nil {
		return err
	}
	return pw.finish()
}

// partRangeWriter forwards only the byte range [start, end) of a decrypted
// part to dst, discarding authenticated plaintext outside that range.
type partRangeWriter struct {
	dst        io.Writer
	start, end int64
	pos        int64
}

func (r *partRangeWriter) Write(p []byte) (int, error) {
	chunkStart := r.pos
	chunkEnd := r.pos + int64(len(p))
	r.pos = chunkEnd
	if chunkEnd <= r.start || chunkStart >= r.end {
		return len(p), nil
	}
	from := max(chunkStart, r.start) - chunkStart
	to := min(chunkEnd, r.end) - chunkStart
	if err := writeAll(r.dst, p[from:to]); err != nil {
		return 0, err
	}
	return len(p), nil
}

const (
	partStateDetect = iota
	partStatePlain
	partStateV1
	partStateV2
)

// partDecryptWriter decides from the first bytes whether a part is an
// encrypted envelope. Plaintext parts stream through after a tiny prefix
// buffer, version 2 streams decrypt frame by frame, and legacy version 1
// parts are buffered because their single GCM tag verifies only at the end.
type partDecryptWriter struct {
	dst          io.Writer
	enc          *PartEncryptor
	buf          bytes.Buffer
	plainSize    int64
	hasPlainSize bool
	state        int
	stream       *encryption.StreamDecoder
}

func (p *partDecryptWriter) Write(b []byte) (int, error) {
	switch p.state {
	case partStatePlain:
		if err := writeAll(p.dst, b); err != nil {
			return 0, err
		}
		return len(b), nil
	case partStateV1:
		if _, err := p.buf.Write(b); err != nil {
			return 0, err
		}
		return len(b), nil
	case partStateV2:
		if _, err := p.stream.Write(b); err != nil {
			return 0, err
		}
		return len(b), nil
	}

	// Only buffer the magic prefix while detecting the storage format. The
	// rest of the first read goes directly to its destination instead of being
	// copied through the legacy version 1 accumulator.
	const detectSize = len(partMagicString) + 1
	take := min(len(b), detectSize-p.buf.Len())
	_, _ = p.buf.Write(b[:take])
	if p.buf.Len() < detectSize {
		return len(b), nil
	}
	prefix := p.buf.Bytes()
	rest := b[take:]
	if !IsEncryptedPart(prefix[:len(partMagicString)]) {
		p.state = partStatePlain
		if err := writeAll(p.dst, prefix); err != nil {
			return 0, err
		}
		if len(rest) > 0 {
			if err := writeAll(p.dst, rest); err != nil {
				return 0, err
			}
		}
		p.buf.Reset()
		return len(b), nil
	}
	switch version := prefix[len(partMagicString)]; version {
	case partVersion:
		p.state = partStateV1
		if p.hasPlainSize {
			expected := int(p.plainSize + int64(partOverhead))
			if extra := expected - p.buf.Len(); extra > 0 {
				p.buf.Grow(extra)
			}
		}
		if len(rest) > 0 {
			_, _ = p.buf.Write(rest)
		}
		return len(b), nil
	case partStreamVersion:
		expected := int64(-1)
		if p.hasPlainSize {
			expected = p.plainSize
		}
		p.stream = p.enc.NewStreamDecoder(p.dst, expected)
		p.state = partStateV2
		if _, err := p.stream.Write(prefix); err != nil {
			return 0, err
		}
		if len(rest) > 0 {
			if _, err := p.stream.Write(rest); err != nil {
				return 0, err
			}
		}
		// Keep the tiny detection buffer's capacity, but discard its header
		// bytes so a v1 part cannot accidentally see them if reused.
		p.buf.Reset()
		return len(b), nil
	default:
		return 0, fmt.Errorf("%w: unsupported version %d", ErrCorruptEncryptedPart, version)
	}
}

func (p *partDecryptWriter) finish() error {
	switch p.state {
	case partStateV1:
		plain, err := p.enc.Decrypt(p.buf.Bytes())
		if err != nil {
			return err
		}
		return writeAll(p.dst, plain)
	case partStateV2:
		return p.stream.Finish()
	case partStatePlain:
		return nil
	default:
		if p.buf.Len() == 0 {
			return nil
		}
		if bytes.HasPrefix(p.buf.Bytes(), []byte(partMagicString)) {
			return fmt.Errorf("%w: data is too short", ErrCorruptEncryptedPart)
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
