package encryption

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
)

// EncryptFile encrypts srcPath into a chunked encrypted stream at dstPath so
// large files can be processed without buffering the whole plaintext or
// ciphertext in memory. dstPath may equal srcPath; the write is atomic via a
// temp file.
func (e *Encryptor) EncryptFile(srcPath, dstPath string) error {
	src, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer src.Close()
	st, err := src.Stat()
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return fmt.Errorf("encrypt %s: source is not a regular file", srcPath)
	}
	reader, size, err := e.EncryptStream(src, st.Size())
	if err != nil {
		return err
	}
	return writeAtomic(dstPath, func(w io.Writer) error {
		buf := make([]byte, 512<<10)
		n, err := io.CopyBuffer(w, reader, buf)
		if err != nil {
			return err
		}
		if n != size {
			return io.ErrShortWrite
		}
		return nil
	})
}

// DecryptFile decrypts an encrypted envelope at srcPath into dstPath. It
// accepts both legacy version 1 files and chunked version 2 streams, and does
// not buffer the file in memory for stream-format backups. dstPath may equal
// srcPath; the write is atomic via a temp file.
func (e *Encryptor) DecryptFile(srcPath, dstPath string) error {
	src, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer src.Close()
	st, err := src.Stat()
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return fmt.Errorf("decrypt %s: source is not a regular file", srcPath)
	}
	br := bufio.NewReaderSize(src, StreamHeaderSize)
	head, err := br.Peek(len(Magic) + 1)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return err
	}
	if !IsEncrypted(head) {
		return ErrNotEncrypted
	}
	if len(head) < len(Magic)+1 {
		return fmt.Errorf("%w: data is too short", ErrCorrupt)
	}
	switch head[len(Magic)] {
	case StreamVersion:
		return writeAtomic(dstPath, func(w io.Writer) error {
			return e.decryptStreamTo(br, w, st.Size())
		})
	case Version:
		data, err := io.ReadAll(br)
		if err != nil {
			return err
		}
		plain, err := e.Decrypt(data)
		if err != nil {
			return err
		}
		return writeAtomic(dstPath, func(w io.Writer) error {
			_, err := w.Write(plain)
			return err
		})
	default:
		return fmt.Errorf("%w: unsupported version %d", ErrCorrupt, head[len(Magic)])
	}
}

func (e *Encryptor) decryptStreamTo(r io.Reader, dst io.Writer, envelopeSize int64) error {
	header := make([]byte, StreamHeaderSize)
	if _, err := io.ReadFull(r, header); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return fmt.Errorf("%w: stream data is too short", ErrCorrupt)
		}
		return err
	}
	if !IsEncrypted(header) {
		return ErrNotEncrypted
	}
	if header[len(Magic)] != StreamVersion {
		return fmt.Errorf("%w: unsupported stream version %d", ErrCorrupt, header[len(Magic)])
	}
	chunkSize := int64(binary.BigEndian.Uint32(header[streamChunkSizeOffset:streamPlainSizeOffset]))
	const maxChunkSize = 64 << 20
	if chunkSize <= 0 || chunkSize > maxChunkSize {
		return fmt.Errorf("%w: invalid stream chunk size %d", ErrCorrupt, chunkSize)
	}
	plainSizeRaw := binary.BigEndian.Uint64(header[streamPlainSizeOffset:])
	if plainSizeRaw > math.MaxInt64 {
		return fmt.Errorf("%w: invalid stream plaintext size", ErrCorrupt)
	}
	plainSize := int64(plainSizeRaw)
	expectedSize, err := streamEncryptedSize(plainSize, chunkSize)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	if envelopeSize >= 0 && expectedSize != envelopeSize {
		return fmt.Errorf("%w: stream size mismatch", ErrCorrupt)
	}

	chunks := int64(1)
	if plainSize > 0 {
		chunks = (plainSize + chunkSize - 1) / chunkSize
	}
	prefix := header[len(Magic)+1 : streamChunkSizeOffset]
	remaining := plainSize
	var frameLenBuf [streamFrameHeaderSize]byte
	var frameBuf []byte
	var plainBuf []byte
	for index := int64(0); index < chunks; index++ {
		if _, err := io.ReadFull(r, frameLenBuf[:]); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return fmt.Errorf("%w: truncated stream frame", ErrCorrupt)
			}
			return err
		}
		frameLen := int64(binary.BigEndian.Uint32(frameLenBuf[:]))
		if frameLen < TagSize || frameLen > chunkSize+TagSize {
			return fmt.Errorf("%w: invalid stream frame length %d", ErrCorrupt, frameLen)
		}
		expectedPlain := chunkSize
		if remaining < expectedPlain {
			expectedPlain = remaining
		}
		if frameLen != expectedPlain+TagSize {
			return fmt.Errorf("%w: stream frame length mismatch", ErrCorrupt)
		}
		if int64(cap(frameBuf)) < frameLen {
			frameBuf = make([]byte, frameLen)
		} else {
			frameBuf = frameBuf[:frameLen]
		}
		if _, err := io.ReadFull(r, frameBuf); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return fmt.Errorf("%w: truncated stream frame", ErrCorrupt)
			}
			return err
		}
		var nonce [NonceSize]byte
		copy(nonce[:streamNoncePrefixSize], prefix)
		binary.BigEndian.PutUint32(nonce[streamNoncePrefixSize:], uint32(index))
		var aad [streamAADSize]byte
		copy(aad[:], header)
		binary.BigEndian.PutUint64(aad[StreamHeaderSize:], uint64(index))
		if int64(cap(plainBuf)) < expectedPlain {
			plainBuf = make([]byte, 0, expectedPlain)
		}
		plain, err := e.aead.Open(plainBuf[:0], nonce[:], frameBuf, aad[:])
		if err != nil {
			return fmt.Errorf("%w: authentication failed (wrong encryption key or damaged data)", ErrCorrupt)
		}
		if int64(len(plain)) != expectedPlain {
			return fmt.Errorf("%w: stream frame length mismatch", ErrCorrupt)
		}
		if _, err := dst.Write(plain); err != nil {
			return err
		}
		remaining -= expectedPlain
	}
	var trailing [1]byte
	n, err := io.ReadFull(r, trailing[:])
	if n > 0 {
		return fmt.Errorf("%w: trailing stream data", ErrCorrupt)
	}
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return err
	}
	return nil
}

// IsEncryptedFile reports whether path starts with the encrypted envelope
// magic. Plaintext files, including short files, return false.
func IsEncryptedFile(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	var header [len(Magic)]byte
	n, err := io.ReadFull(f, header[:])
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return IsEncrypted(header[:n]), nil
	}
	if err != nil {
		return false, err
	}
	return IsEncrypted(header[:]), nil
}

func writeAtomic(path string, write func(io.Writer) error) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".nimbus-enc-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return err
	}
	if err := write(tmp); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}
