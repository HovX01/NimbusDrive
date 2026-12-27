package encryption

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestEncryptFileStreamsV2AndDecryptsLegacyV1(t *testing.T) {
	enc, err := New(bytes.Repeat([]byte{0x3c}, 32))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()

	plain := make([]byte, 2*StreamChunkSize+123)
	for i := range plain {
		plain[i] = byte(i*19 + 5)
	}
	plainPath := filepath.Join(dir, "large.sqlite")
	if err := os.WriteFile(plainPath, plain, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := enc.EncryptFile(plainPath, plainPath); err != nil {
		t.Fatal(err)
	}
	sealed, err := os.ReadFile(plainPath)
	if err != nil {
		t.Fatal(err)
	}
	if !IsEncrypted(sealed) || sealed[len(Magic)] != StreamVersion {
		t.Fatal("EncryptFile did not produce a version 2 stream")
	}
	wantSize, err := StreamEncryptedSize(int64(len(plain)))
	if err != nil {
		t.Fatal(err)
	}
	if int64(len(sealed)) != wantSize {
		t.Fatalf("encrypted file size = %d, want %d", len(sealed), wantSize)
	}

	outPath := filepath.Join(dir, "restored.sqlite")
	if err := enc.DecryptFile(plainPath, outPath); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatal("DecryptFile round trip mismatch")
	}

	// Decrypt recognizes the stream format too.
	got, err = enc.Decrypt(append([]byte(nil), sealed...))
	if err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("Decrypt(v2) = %v bytes, err=%v", len(got), err)
	}

	// A tampered stream fails authentication and leaves no output file.
	tamperedPath := filepath.Join(dir, "tampered.sqlite.enc")
	tampered := append([]byte(nil), sealed...)
	tampered[len(tampered)-1] ^= 0x40
	if err := os.WriteFile(tamperedPath, tampered, 0o600); err != nil {
		t.Fatal(err)
	}
	badOut := filepath.Join(dir, "bad.sqlite")
	if err := enc.DecryptFile(tamperedPath, badOut); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("tampered DecryptFile error = %v, want ErrCorrupt", err)
	}
	if _, err := os.Stat(badOut); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed decrypt left output behind: %v", err)
	}

	// Legacy version 1 backups remain importable.
	legacyPlain := []byte("legacy sqlite snapshot")
	legacy, err := enc.Encrypt(legacyPlain)
	if err != nil {
		t.Fatal(err)
	}
	if legacy[len(Magic)] != Version {
		t.Fatal("legacy envelope version changed")
	}
	legacyPath := filepath.Join(dir, "legacy.sqlite.enc")
	if err := os.WriteFile(legacyPath, legacy, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := enc.DecryptFile(legacyPath, outPath); err != nil {
		t.Fatal(err)
	}
	got, err = os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, legacyPlain) {
		t.Fatalf("legacy decrypt = %q, want %q", got, legacyPlain)
	}
}
