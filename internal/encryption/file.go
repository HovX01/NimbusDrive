package encryption

import (
	"errors"
	"io"
	"os"
	"path/filepath"
)

// EncryptFile encrypts srcPath into an encrypted envelope at dstPath. The
// whole file is authenticated as one AES-GCM message, so plaintext is buffered
// in memory. dstPath may equal srcPath; the write is atomic via a temp file.
func (e *Encryptor) EncryptFile(srcPath, dstPath string) error {
	plain, err := os.ReadFile(srcPath)
	if err != nil {
		return err
	}
	sealed, err := e.Encrypt(plain)
	if err != nil {
		return err
	}
	return writeFileAtomic(dstPath, sealed)
}

// DecryptFile decrypts the encrypted envelope at srcPath into dstPath. dstPath
// may equal srcPath; the write is atomic via a temp file.
func (e *Encryptor) DecryptFile(srcPath, dstPath string) error {
	data, err := os.ReadFile(srcPath)
	if err != nil {
		return err
	}
	plain, err := e.Decrypt(data)
	if err != nil {
		return err
	}
	return writeFileAtomic(dstPath, plain)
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

func writeFileAtomic(path string, data []byte) error {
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
	if _, err := tmp.Write(data); err != nil {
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
