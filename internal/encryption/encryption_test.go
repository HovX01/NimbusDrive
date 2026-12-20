package encryption

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestEncryptDecryptRoundTripTamperAndKeySeparation(t *testing.T) {
	enc, err := New(bytes.Repeat([]byte{0x42}, 32))
	if err != nil {
		t.Fatal(err)
	}
	plain := []byte("hello encrypted telegram storage")
	sealed, err := enc.Encrypt(plain)
	if err != nil {
		t.Fatal(err)
	}
	if !IsEncrypted(sealed) {
		t.Fatal("sealed data does not carry the magic header")
	}
	if len(sealed) != HeaderSize+len(plain)+TagSize {
		t.Fatalf("sealed length = %d, want %d", len(sealed), HeaderSize+len(plain)+TagSize)
	}
	if bytes.Contains(sealed, plain) {
		t.Fatal("ciphertext contains plaintext")
	}
	again, err := enc.Encrypt(plain)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(sealed, again) {
		t.Fatal("encrypting the same plaintext reused a nonce")
	}

	got, err := enc.Decrypt(append([]byte(nil), sealed...))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("round trip = %q, want %q", got, plain)
	}

	tampered := append([]byte(nil), sealed...)
	tampered[len(tampered)-1] ^= 0x01
	if _, err := enc.Decrypt(tampered); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("tampered error = %v, want ErrCorrupt", err)
	}

	other, err := New(bytes.Repeat([]byte{0x24}, 32))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Decrypt(append([]byte(nil), sealed...)); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("wrong-key error = %v, want ErrCorrupt", err)
	}
	if _, err := enc.Decrypt([]byte("plain legacy data")); !errors.Is(err, ErrNotEncrypted) {
		t.Fatalf("plaintext decrypt error = %v, want ErrNotEncrypted", err)
	}
	if _, err := New(make([]byte, 16)); err == nil {
		t.Fatal("16-byte key must be rejected for AES-256")
	}
}

func TestFileEncryptDecryptInPlaceAndDetect(t *testing.T) {
	enc, err := New(bytes.Repeat([]byte{0x7c}, 32))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	plainPath := filepath.Join(dir, "nimbus.sqlite")
	plain := []byte("sqlite snapshot bytes")
	if err := os.WriteFile(plainPath, plain, 0o600); err != nil {
		t.Fatal(err)
	}
	isEnc, err := IsEncryptedFile(plainPath)
	if err != nil || isEnc {
		t.Fatalf("plaintext IsEncryptedFile = %v, %v; want false, nil", isEnc, err)
	}

	if err := enc.EncryptFile(plainPath, plainPath); err != nil {
		t.Fatal(err)
	}
	sealed, err := os.ReadFile(plainPath)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, plain) || !IsEncrypted(sealed) {
		t.Fatal("file was not encrypted in place")
	}
	isEnc, err = IsEncryptedFile(plainPath)
	if err != nil || !isEnc {
		t.Fatalf("encrypted IsEncryptedFile = %v, %v; want true, nil", isEnc, err)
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
		t.Fatalf("decrypted file = %q, want %q", got, plain)
	}

	shortPath := filepath.Join(dir, "short.sqlite")
	if err := os.WriteFile(shortPath, []byte("abc"), 0o600); err != nil {
		t.Fatal(err)
	}
	isEnc, err = IsEncryptedFile(shortPath)
	if err != nil || isEnc {
		t.Fatalf("short plaintext IsEncryptedFile = %v, %v; want false, nil", isEnc, err)
	}

	wrong, err := New(bytes.Repeat([]byte{0x11}, 32))
	if err != nil {
		t.Fatal(err)
	}
	if err := wrong.DecryptFile(plainPath, outPath); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("wrong-key DecryptFile = %v, want ErrCorrupt", err)
	}
}
