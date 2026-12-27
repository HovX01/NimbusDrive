package encryption

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
)

// Large backup objects use a chunked AES-256-GCM stream so they can be
// encrypted without buffering the whole file in memory:
//
//	header: magic "NIMBUS-ENC-PART" | version (2) | nonce prefix (8)
//	        | chunk size (uint32 BE) | plaintext size (uint64 BE)
//	frames: ciphertext length (uint32 BE) | ciphertext | tag (16)
//
// Every frame uses a nonce made from the random per-stream prefix plus the
// frame counter. The authenticated data covers the whole header and frame
// index, so reordering, truncation, or changing the declared size fails
// authentication. Version 1 is the legacy single-message envelope still used
// for file parts and old backups; database snapshots now use version 2.
const (
	StreamVersion         = byte(2)
	StreamChunkSize       = 4 << 20
	streamNoncePrefixSize = 8
	streamChunkSizeOffset = len(Magic) + 1 + streamNoncePrefixSize
	streamPlainSizeOffset = streamChunkSizeOffset + 4
	StreamHeaderSize      = streamPlainSizeOffset + 8
	streamFrameHeaderSize = 4
	streamAADSize         = StreamHeaderSize + 8
)

// StreamEncryptedSize returns the exact encrypted stream size for a plaintext
// of plaintextSize bytes.
func StreamEncryptedSize(plaintextSize int64) (int64, error) {
	return streamEncryptedSize(plaintextSize, StreamChunkSize)
}

func streamEncryptedSize(plaintextSize int64, chunkSize int64) (int64, error) {
	if plaintextSize < 0 {
		return 0, fmt.Errorf("invalid plaintext size %d", plaintextSize)
	}
	if chunkSize <= 0 {
		return 0, fmt.Errorf("invalid encryption chunk size %d", chunkSize)
	}
	chunks := int64(1)
	if plaintextSize > 0 {
		chunks = (plaintextSize + chunkSize - 1) / chunkSize
	}
	if chunks > math.MaxUint32 {
		return 0, errors.New("file is too large to encrypt")
	}
	overhead := int64(StreamHeaderSize) + chunks*(int64(streamFrameHeaderSize)+int64(TagSize))
	if plaintextSize > math.MaxInt64-overhead {
		return 0, errors.New("file is too large to encrypt")
	}
	return plaintextSize + overhead, nil
}

// EncryptStream returns a reader that emits the encrypted stream for exactly
// plaintextSize bytes read from r, along with the encrypted byte count.
func (e *Encryptor) EncryptStream(r io.Reader, plaintextSize int64) (io.Reader, int64, error) {
	size, err := StreamEncryptedSize(plaintextSize)
	if err != nil {
		return nil, 0, err
	}
	chunks := int64(1)
	if plaintextSize > 0 {
		chunks = (plaintextSize + int64(StreamChunkSize) - 1) / int64(StreamChunkSize)
	}
	header := make([]byte, StreamHeaderSize)
	copy(header, Magic)
	header[len(Magic)] = StreamVersion
	prefix := header[len(Magic)+1 : streamChunkSizeOffset]
	if _, err := rand.Read(prefix); err != nil {
		return nil, 0, err
	}
	binary.BigEndian.PutUint32(header[streamChunkSizeOffset:streamPlainSizeOffset], uint32(StreamChunkSize))
	binary.BigEndian.PutUint64(header[streamPlainSizeOffset:], uint64(plaintextSize))
	return &streamEncryptReader{
		enc:         e,
		src:         r,
		header:      header,
		prefix:      append([]byte(nil), prefix...),
		remaining:   plaintextSize,
		totalChunks: chunks,
	}, size, nil
}

type streamEncryptReader struct {
	enc         *Encryptor
	src         io.Reader
	header      []byte
	prefix      []byte
	remaining   int64
	totalChunks int64
	index       uint32
	started     bool
	done        bool
	pending     []byte
	plainBuf    []byte
	frameBuf    []byte
	err         error
}

func (r *streamEncryptReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for {
		if len(r.pending) > 0 {
			n := copy(p, r.pending)
			r.pending = r.pending[n:]
			return n, nil
		}
		if r.err != nil {
			return 0, r.err
		}
		if r.done {
			return 0, io.EOF
		}
		if !r.started {
			r.started = true
			r.pending = r.header
			continue
		}
		if int64(r.index) >= r.totalChunks {
			r.done = true
			return 0, io.EOF
		}
		plainLen := int64(StreamChunkSize)
		if r.remaining < plainLen {
			plainLen = r.remaining
		}
		if cap(r.plainBuf) < int(plainLen) {
			r.plainBuf = make([]byte, plainLen)
		} else {
			r.plainBuf = r.plainBuf[:plainLen]
		}
		if _, err := io.ReadFull(r.src, r.plainBuf); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				err = io.ErrUnexpectedEOF
			}
			r.err = err
			return 0, err
		}
		var nonce [NonceSize]byte
		copy(nonce[:streamNoncePrefixSize], r.prefix)
		binary.BigEndian.PutUint32(nonce[streamNoncePrefixSize:], r.index)
		var aad [streamAADSize]byte
		copy(aad[:], r.header)
		binary.BigEndian.PutUint64(aad[StreamHeaderSize:], uint64(r.index))

		frameCap := streamFrameHeaderSize + len(r.plainBuf) + TagSize
		if cap(r.frameBuf) < frameCap {
			r.frameBuf = make([]byte, streamFrameHeaderSize, frameCap)
		} else {
			r.frameBuf = r.frameBuf[:streamFrameHeaderSize]
		}
		sealed := r.enc.aead.Seal(r.frameBuf[streamFrameHeaderSize:streamFrameHeaderSize], nonce[:], r.plainBuf, aad[:])
		binary.BigEndian.PutUint32(r.frameBuf[:streamFrameHeaderSize], uint32(len(sealed)))
		r.pending = r.frameBuf[:streamFrameHeaderSize+len(sealed)]
		r.remaining -= plainLen
		r.index++
	}
}

// DecryptStream authenticates and decrypts a complete chunked stream. It is
// intended for verification and small payloads; callers should enforce their
// own input size limits.
func (e *Encryptor) DecryptStream(data []byte) ([]byte, error) {
	if !IsEncrypted(data) {
		return nil, ErrNotEncrypted
	}
	if len(data) < StreamHeaderSize+streamFrameHeaderSize+TagSize {
		return nil, fmt.Errorf("%w: stream data is too short", ErrCorrupt)
	}
	if data[len(Magic)] != StreamVersion {
		return nil, fmt.Errorf("%w: unsupported stream version %d", ErrCorrupt, data[len(Magic)])
	}
	header := data[:StreamHeaderSize]
	chunkSize := int64(binary.BigEndian.Uint32(header[streamChunkSizeOffset:streamPlainSizeOffset]))
	const maxChunkSize = 64 << 20
	if chunkSize <= 0 || chunkSize > maxChunkSize {
		return nil, fmt.Errorf("%w: invalid stream chunk size %d", ErrCorrupt, chunkSize)
	}
	plainSizeRaw := binary.BigEndian.Uint64(header[streamPlainSizeOffset:])
	if plainSizeRaw > math.MaxInt64 {
		return nil, fmt.Errorf("%w: invalid stream plaintext size", ErrCorrupt)
	}
	plainSize := int64(plainSizeRaw)
	envelopeSize := int64(len(data))
	expectedSize, err := streamEncryptedSize(plainSize, chunkSize)
	if err != nil || expectedSize != envelopeSize {
		return nil, fmt.Errorf("%w: stream size mismatch", ErrCorrupt)
	}
	chunks := int64(1)
	if plainSize > 0 {
		chunks = (plainSize + chunkSize - 1) / chunkSize
	}
	out := make([]byte, 0, plainSize)
	prefix := header[len(Magic)+1 : streamChunkSizeOffset]
	offset := StreamHeaderSize
	remaining := plainSize
	for index := int64(0); index < chunks; index++ {
		if offset+streamFrameHeaderSize > len(data) {
			return nil, fmt.Errorf("%w: truncated stream frame", ErrCorrupt)
		}
		frameLen := int64(binary.BigEndian.Uint32(data[offset : offset+streamFrameHeaderSize]))
		offset += streamFrameHeaderSize
		if frameLen < TagSize || frameLen > chunkSize+TagSize {
			return nil, fmt.Errorf("%w: invalid stream frame length %d", ErrCorrupt, frameLen)
		}
		if int64(len(data)-offset) < frameLen {
			return nil, fmt.Errorf("%w: truncated stream frame", ErrCorrupt)
		}
		expectedPlain := chunkSize
		if remaining < expectedPlain {
			expectedPlain = remaining
		}
		if frameLen != expectedPlain+TagSize {
			return nil, fmt.Errorf("%w: stream frame length mismatch", ErrCorrupt)
		}
		var nonce [NonceSize]byte
		copy(nonce[:streamNoncePrefixSize], prefix)
		binary.BigEndian.PutUint32(nonce[streamNoncePrefixSize:], uint32(index))
		var aad [streamAADSize]byte
		copy(aad[:], header)
		binary.BigEndian.PutUint64(aad[StreamHeaderSize:], uint64(index))
		plain, err := e.aead.Open(out, nonce[:], data[offset:offset+int(frameLen)], aad[:])
		if err != nil {
			return nil, fmt.Errorf("%w: authentication failed (wrong encryption key or damaged data)", ErrCorrupt)
		}
		out = plain
		offset += int(frameLen)
		remaining -= expectedPlain
	}
	if offset != len(data) {
		return nil, fmt.Errorf("%w: trailing stream data", ErrCorrupt)
	}
	return out, nil
}
