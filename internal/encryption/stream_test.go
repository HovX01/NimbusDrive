package encryption

import (
	"bytes"
	"errors"
	"io"
	"testing"
)

func TestEncryptStreamRoundTripAcrossChunkBoundaries(t *testing.T) {
	enc, err := New(bytes.Repeat([]byte{0x2d}, 32))
	if err != nil {
		t.Fatal(err)
	}
	for _, size := range []int{0, 1, StreamChunkSize - 1, StreamChunkSize, StreamChunkSize + 1, 2*StreamChunkSize + 123} {
		plain := make([]byte, size)
		for i := range plain {
			plain[i] = byte(i*31 + 7)
		}
		reader, wantSize, err := enc.EncryptStream(bytes.NewReader(plain), int64(size))
		if err != nil {
			t.Fatalf("size %d: %v", size, err)
		}
		sealed, err := io.ReadAll(reader)
		if err != nil {
			t.Fatalf("size %d: read encrypted stream: %v", size, err)
		}
		if int64(len(sealed)) != wantSize {
			t.Fatalf("size %d: encrypted length = %d, want %d", size, len(sealed), wantSize)
		}
		formulaSize, err := StreamEncryptedSize(int64(size))
		if err != nil || formulaSize != wantSize {
			t.Fatalf("size %d: StreamEncryptedSize = %d, %v; want %d", size, formulaSize, err, wantSize)
		}
		if !IsEncrypted(sealed) || sealed[len(Magic)] != StreamVersion {
			t.Fatalf("size %d: encrypted stream missing header", size)
		}
		if size >= 16 && bytes.Contains(sealed, plain[:min(size, 64)]) {
			t.Fatalf("size %d: encrypted stream contains plaintext", size)
		}
		got, err := enc.DecryptStream(sealed)
		if err != nil {
			t.Fatalf("size %d: decrypt stream: %v", size, err)
		}
		if !bytes.Equal(got, plain) {
			t.Fatalf("size %d: decrypted stream does not match plaintext", size)
		}

		tampered := append([]byte(nil), sealed...)
		tampered[len(tampered)-1] ^= 0x80
		if _, err := enc.DecryptStream(tampered); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("size %d: tampered stream error = %v, want ErrCorrupt", size, err)
		}
		if size > 0 {
			truncated := sealed[:len(sealed)-1]
			if _, err := enc.DecryptStream(truncated); !errors.Is(err, ErrCorrupt) {
				t.Fatalf("size %d: truncated stream error = %v, want ErrCorrupt", size, err)
			}
		}
		other, err := New(bytes.Repeat([]byte{0x71}, 32))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := other.DecryptStream(append([]byte(nil), sealed...)); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("size %d: wrong-key stream error = %v, want ErrCorrupt", size, err)
		}
	}
}

func TestEncryptStreamReusedBuffersAcrossSmallReads(t *testing.T) {
	enc, err := New(bytes.Repeat([]byte{0x2d}, 32))
	if err != nil {
		t.Fatal(err)
	}
	plain := make([]byte, 2*StreamChunkSize+123)
	for i := range plain {
		plain[i] = byte(i*17 + 3)
	}
	reader, wantSize, err := enc.EncryptStream(bytes.NewReader(plain), int64(len(plain)))
	if err != nil {
		t.Fatal(err)
	}
	var sealed bytes.Buffer
	buf := make([]byte, 1000)
	for {
		n, err := reader.Read(buf)
		sealed.Write(buf[:n])
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if int64(sealed.Len()) != wantSize {
		t.Fatalf("encrypted length = %d, want %d", sealed.Len(), wantSize)
	}
	got, err := enc.DecryptStream(sealed.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatal("decrypted stream does not match plaintext")
	}
}

func TestEncryptStreamRejectsShortSource(t *testing.T) {
	enc, err := New(bytes.Repeat([]byte{0x2d}, 32))
	if err != nil {
		t.Fatal(err)
	}
	reader, _, err := enc.EncryptStream(bytes.NewReader([]byte("short")), 100)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadAll(reader); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("short source error = %v, want io.ErrUnexpectedEOF", err)
	}
}
