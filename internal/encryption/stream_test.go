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

func TestMaxStreamPlaintextSizeFitsEncryptedLimit(t *testing.T) {
	for _, limit := range []int64{64 << 10, 1 << 20, 8 << 20, 50 << 20} {
		maxPlain, err := MaxStreamPlaintextSize(limit, StreamPartChunkSize)
		if err != nil {
			t.Fatalf("limit %d: %v", limit, err)
		}
		if maxPlain <= 0 {
			t.Fatalf("limit %d: max plaintext = %d", limit, maxPlain)
		}
		encrypted, err := streamEncryptedSize(maxPlain, StreamPartChunkSize)
		if err != nil || encrypted > limit {
			t.Fatalf("limit %d: encrypted(%d) = %d, %v", limit, maxPlain, encrypted, err)
		}
		next, err := streamEncryptedSize(maxPlain+1, StreamPartChunkSize)
		if err != nil {
			t.Fatalf("limit %d: next size: %v", limit, err)
		}
		if next <= limit {
			t.Fatalf("limit %d: %d is not maximal (next = %d)", limit, maxPlain, next)
		}
	}
	if maxPlain, err := MaxStreamPlaintextSize(10, StreamPartChunkSize); err != nil || maxPlain != 0 {
		t.Fatalf("tiny limit = %d, err=%v; want 0, nil", maxPlain, err)
	}
	if _, err := MaxStreamPlaintextSize(1024, 0); err == nil {
		t.Fatal("zero chunk size must fail")
	}
}

func TestStreamDecoderStreamsFramesAndValidates(t *testing.T) {
	enc, err := New(bytes.Repeat([]byte{0x2d}, 32))
	if err != nil {
		t.Fatal(err)
	}
	const frameSize = 1024
	plain := make([]byte, 3*frameSize+123)
	for i := range plain {
		plain[i] = byte(i*29 + 11)
	}
	reader, wantSize, err := enc.EncryptStreamWithChunkSize(bytes.NewReader(plain), int64(len(plain)), frameSize)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	if int64(len(sealed)) != wantSize {
		t.Fatalf("encrypted length = %d, want %d", len(sealed), wantSize)
	}

	var out bytes.Buffer
	dec := enc.NewStreamDecoder(&out, int64(len(plain)))
	firstFrame := StreamHeaderSize + streamFrameHeaderSize + frameSize + TagSize
	n, err := dec.Write(sealed[:firstFrame])
	if err != nil || n != firstFrame {
		t.Fatalf("write first frame = %d, %v", n, err)
	}
	if out.Len() != frameSize {
		t.Fatalf("after first frame decoded %d bytes, want %d", out.Len(), frameSize)
	}
	rest := sealed[firstFrame:]
	for len(rest) > 0 {
		take := min(len(rest), 777)
		if n, err := dec.Write(rest[:take]); err != nil || n != take {
			t.Fatalf("write chunk = %d, %v", n, err)
		}
		rest = rest[take:]
	}
	if err := dec.Finish(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out.Bytes(), plain) {
		t.Fatal("stream decoder output does not match plaintext")
	}

	// A tampered frame must fail authentication instead of emitting bad data.
	tampered := append([]byte(nil), sealed...)
	tampered[firstFrame-1] ^= 0x01
	bad := enc.NewStreamDecoder(io.Discard, int64(len(plain)))
	_, writeErr := bad.Write(tampered)
	if !errors.Is(writeErr, ErrCorrupt) && !errors.Is(bad.Finish(), ErrCorrupt) {
		t.Fatalf("tampered stream error = %v, %v; want ErrCorrupt", writeErr, bad.Finish())
	}

	// Truncated streams are detected by Finish.
	truncated := enc.NewStreamDecoder(io.Discard, int64(len(plain)))
	if _, err := truncated.Write(sealed[:len(sealed)-1]); err != nil {
		t.Fatal(err)
	}
	if err := truncated.Finish(); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("truncated Finish error = %v, want ErrCorrupt", err)
	}

	// Trailing bytes after the final frame are rejected.
	trailing := enc.NewStreamDecoder(io.Discard, int64(len(plain)))
	if _, err := trailing.Write(append(append([]byte(nil), sealed...), 0)); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("trailing stream error = %v, want ErrCorrupt", err)
	}

	// The header must match the caller's expected plaintext size.
	wrongSize := enc.NewStreamDecoder(io.Discard, int64(len(plain)+1))
	if _, err := wrongSize.Write(sealed); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("wrong expected size error = %v, want ErrCorrupt", err)
	}
}
