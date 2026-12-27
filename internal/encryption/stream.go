package encryption

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
)

// Large backups and new file parts use a chunked AES-256-GCM stream so they
// can be encrypted and decrypted without buffering a whole object in memory:
//
//	header: magic "NIMBUS-ENC-PART" | version (2) | nonce prefix (8)
//	        | chunk size (uint32 BE) | plaintext size (uint64 BE)
//	frames: ciphertext length (uint32 BE) | ciphertext | tag (16)
//
// Every frame uses a nonce made from the random per-stream prefix plus the
// frame counter. The authenticated data covers the whole header and frame
// index, so reordering, truncation, or changing the declared size fails
// authentication. Version 1 is the legacy single-message envelope still
// accepted for old file parts and backups.
const (
	StreamVersion = byte(2)
	// StreamChunkSize is the default frame size used by EncryptFile and
	// EncryptStream for databases and backup objects.
	StreamChunkSize = 4 << 20
	// StreamPartChunkSize is the frame size used for file parts stored in the
	// blob store. Smaller frames keep first-byte latency and buffering low
	// while adding only 20 bytes of overhead per frame.
	StreamPartChunkSize   = 256 << 10
	maxStreamChunkSize    = 64 << 20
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

// MaxStreamPlaintextSize returns the largest plaintext size whose encrypted
// stream with frames of chunkSize bytes fits within limit bytes.
func MaxStreamPlaintextSize(limit, chunkSize int64) (int64, error) {
	if limit <= 0 {
		return 0, nil
	}
	if chunkSize <= 0 || chunkSize > maxStreamChunkSize {
		return 0, fmt.Errorf("invalid encryption chunk size %d", chunkSize)
	}
	lo, hi := int64(0), limit
	for lo < hi {
		mid := lo + (hi-lo+1)/2
		size, err := streamEncryptedSize(mid, chunkSize)
		if err != nil || size > limit {
			hi = mid - 1
			continue
		}
		lo = mid
	}
	return lo, nil
}

func streamEncryptedSize(plaintextSize int64, chunkSize int64) (int64, error) {
	if plaintextSize < 0 {
		return 0, fmt.Errorf("invalid plaintext size %d", plaintextSize)
	}
	if chunkSize <= 0 || chunkSize > maxStreamChunkSize {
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
	return e.EncryptStreamWithChunkSize(r, plaintextSize, StreamChunkSize)
}

// EncryptStreamWithChunkSize is EncryptStream with an explicit frame size.
func (e *Encryptor) EncryptStreamWithChunkSize(r io.Reader, plaintextSize, chunkSize int64) (io.Reader, int64, error) {
	size, err := streamEncryptedSize(plaintextSize, chunkSize)
	if err != nil {
		return nil, 0, err
	}
	chunks := int64(1)
	if plaintextSize > 0 {
		chunks = (plaintextSize + chunkSize - 1) / chunkSize
	}
	header := make([]byte, StreamHeaderSize)
	copy(header, Magic)
	header[len(Magic)] = StreamVersion
	prefix := header[len(Magic)+1 : streamChunkSizeOffset]
	if _, err := rand.Read(prefix); err != nil {
		return nil, 0, err
	}
	binary.BigEndian.PutUint32(header[streamChunkSizeOffset:streamPlainSizeOffset], uint32(chunkSize))
	binary.BigEndian.PutUint64(header[streamPlainSizeOffset:], uint64(plaintextSize))
	return &streamEncryptReader{
		enc:         e,
		src:         r,
		header:      header,
		prefix:      append([]byte(nil), prefix...),
		remaining:   plaintextSize,
		chunkSize:   chunkSize,
		totalChunks: chunks,
	}, size, nil
}

type streamEncryptReader struct {
	enc         *Encryptor
	src         io.Reader
	header      []byte
	prefix      []byte
	remaining   int64
	chunkSize   int64
	totalChunks int64
	index       uint32
	started     bool
	done        bool
	pending     []byte
	frameBuf    []byte
	nonce       [NonceSize]byte
	aad         [streamAADSize]byte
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
		plainLen := int64(r.chunkSize)
		if r.remaining < plainLen {
			plainLen = r.remaining
		}
		frameCap := streamFrameHeaderSize + int(plainLen) + TagSize
		if cap(r.frameBuf) < frameCap {
			r.frameBuf = make([]byte, frameCap)
		} else {
			r.frameBuf = r.frameBuf[:frameCap]
		}
		plain := r.frameBuf[streamFrameHeaderSize : streamFrameHeaderSize+int(plainLen)]
		if _, err := io.ReadFull(r.src, plain); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				err = io.ErrUnexpectedEOF
			}
			r.err = err
			return 0, err
		}
		copy(r.nonce[:streamNoncePrefixSize], r.prefix)
		binary.BigEndian.PutUint32(r.nonce[streamNoncePrefixSize:], r.index)
		copy(r.aad[:], r.header)
		binary.BigEndian.PutUint64(r.aad[StreamHeaderSize:], uint64(r.index))

		sealed := r.enc.aead.Seal(plain[:0], r.nonce[:], plain, r.aad[:])
		binary.BigEndian.PutUint32(r.frameBuf[:streamFrameHeaderSize], uint32(len(sealed)))
		r.pending = r.frameBuf[:streamFrameHeaderSize+len(sealed)]
		r.remaining -= plainLen
		r.index++
	}
}

// StreamDecoder incrementally authenticates and decrypts a version 2 stream
// as ciphertext arrives, writing each authenticated frame's plaintext to dst.
// Call Finish after the final Write to verify that the stream is complete.
type StreamDecoder struct {
	enc               *Encryptor
	dst               io.Writer
	expectedPlainSize int64
	header            [StreamHeaderSize]byte
	headerLen         int
	headerReady       bool
	chunkSize         int64
	remaining         int64
	totalChunks       int64
	index             int64
	state             int
	frameLenBuf       [streamFrameHeaderSize]byte
	frameLenHave      int
	frameLen          int
	frameBuf          []byte
	frameHave         int
	nonce             [NonceSize]byte
	aad               [streamAADSize]byte
}

const (
	streamDecodeHeader = iota
	streamDecodeFrameLen
	streamDecodeFrameBody
	streamDecodeDone
)

// NewStreamDecoder returns a streaming decoder for a version 2 envelope. If
// expectedPlainSize is non-negative, the stream header must declare exactly
// that plaintext size.
func (e *Encryptor) NewStreamDecoder(dst io.Writer, expectedPlainSize int64) *StreamDecoder {
	return &StreamDecoder{
		enc:               e,
		dst:               dst,
		expectedPlainSize: expectedPlainSize,
		state:             streamDecodeHeader,
	}
}

func (d *StreamDecoder) Write(p []byte) (int, error) {
	consumed := 0
	for len(p) > 0 {
		switch d.state {
		case streamDecodeHeader:
			n := copy(d.header[d.headerLen:], p)
			d.headerLen += n
			consumed += n
			p = p[n:]
			if d.headerLen < StreamHeaderSize {
				continue
			}
			if err := d.initHeader(); err != nil {
				return consumed, err
			}
		case streamDecodeFrameLen:
			n := copy(d.frameLenBuf[d.frameLenHave:], p)
			d.frameLenHave += n
			consumed += n
			p = p[n:]
			if d.frameLenHave < streamFrameHeaderSize {
				continue
			}
			if err := d.startFrame(); err != nil {
				return consumed, err
			}
		case streamDecodeFrameBody:
			n := copy(d.frameBuf[d.frameHave:d.frameLen], p)
			d.frameHave += n
			consumed += n
			p = p[n:]
			if d.frameHave < d.frameLen {
				continue
			}
			if err := d.finishFrame(); err != nil {
				return consumed, err
			}
		case streamDecodeDone:
			return consumed, fmt.Errorf("%w: trailing stream data", ErrCorrupt)
		}
	}
	return consumed, nil
}

func (d *StreamDecoder) initHeader() error {
	header := d.header[:]
	if !IsEncrypted(header) {
		return ErrNotEncrypted
	}
	if header[len(Magic)] != StreamVersion {
		return fmt.Errorf("%w: unsupported stream version %d", ErrCorrupt, header[len(Magic)])
	}
	chunkSize := int64(binary.BigEndian.Uint32(header[streamChunkSizeOffset:streamPlainSizeOffset]))
	if chunkSize <= 0 || chunkSize > maxStreamChunkSize {
		return fmt.Errorf("%w: invalid stream chunk size %d", ErrCorrupt, chunkSize)
	}
	plainSizeRaw := binary.BigEndian.Uint64(header[streamPlainSizeOffset:])
	if plainSizeRaw > math.MaxInt64 {
		return fmt.Errorf("%w: invalid stream plaintext size", ErrCorrupt)
	}
	plainSize := int64(plainSizeRaw)
	if d.expectedPlainSize >= 0 && plainSize != d.expectedPlainSize {
		return fmt.Errorf("%w: stream size mismatch", ErrCorrupt)
	}
	if _, err := streamEncryptedSize(plainSize, chunkSize); err != nil {
		return fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	chunks := int64(1)
	if plainSize > 0 {
		chunks = (plainSize + chunkSize - 1) / chunkSize
	}
	d.headerReady = true
	d.chunkSize = chunkSize
	d.remaining = plainSize
	d.totalChunks = chunks
	d.index = 0
	d.state = streamDecodeFrameLen
	return nil
}

func (d *StreamDecoder) startFrame() error {
	frameLen := int(binary.BigEndian.Uint32(d.frameLenBuf[:]))
	if frameLen < TagSize || int64(frameLen) > d.chunkSize+TagSize {
		return fmt.Errorf("%w: invalid stream frame length %d", ErrCorrupt, frameLen)
	}
	expectedPlain := d.chunkSize
	if d.remaining < expectedPlain {
		expectedPlain = d.remaining
	}
	if int64(frameLen) != expectedPlain+TagSize {
		return fmt.Errorf("%w: stream frame length mismatch", ErrCorrupt)
	}
	if cap(d.frameBuf) < frameLen {
		d.frameBuf = make([]byte, frameLen)
	} else {
		d.frameBuf = d.frameBuf[:frameLen]
	}
	d.frameLen = frameLen
	d.frameHave = 0
	d.state = streamDecodeFrameBody
	return nil
}

func (d *StreamDecoder) finishFrame() error {
	copy(d.nonce[:streamNoncePrefixSize], d.header[len(Magic)+1:streamChunkSizeOffset])
	binary.BigEndian.PutUint32(d.nonce[streamNoncePrefixSize:], uint32(d.index))
	copy(d.aad[:], d.header[:])
	binary.BigEndian.PutUint64(d.aad[StreamHeaderSize:], uint64(d.index))
	expectedPlain := d.chunkSize
	if d.remaining < expectedPlain {
		expectedPlain = d.remaining
	}
	plain, err := d.enc.aead.Open(d.frameBuf[:0], d.nonce[:], d.frameBuf[:d.frameLen], d.aad[:])
	if err != nil {
		return fmt.Errorf("%w: authentication failed (wrong encryption key or damaged data)", ErrCorrupt)
	}
	if int64(len(plain)) != expectedPlain {
		return fmt.Errorf("%w: stream frame length mismatch", ErrCorrupt)
	}
	d.remaining -= expectedPlain
	d.index++
	if d.index >= d.totalChunks {
		d.state = streamDecodeDone
	} else {
		d.frameLenHave = 0
		d.state = streamDecodeFrameLen
	}
	if err := writeAll(d.dst, plain); err != nil {
		return err
	}
	return nil
}

// Finish verifies that every declared frame was received and authenticated.
func (d *StreamDecoder) Finish() error {
	if !d.headerReady {
		return fmt.Errorf("%w: stream data is too short", ErrCorrupt)
	}
	if d.state != streamDecodeDone {
		return fmt.Errorf("%w: truncated stream frame", ErrCorrupt)
	}
	return nil
}

func writeAll(w io.Writer, b []byte) error {
	n, err := w.Write(b)
	if err == nil && n != len(b) {
		err = io.ErrShortWrite
	}
	return err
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
	if chunkSize <= 0 || chunkSize > maxStreamChunkSize {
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
	var nonce [NonceSize]byte
	var aad [streamAADSize]byte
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
		copy(nonce[:streamNoncePrefixSize], prefix)
		binary.BigEndian.PutUint32(nonce[streamNoncePrefixSize:], uint32(index))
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
