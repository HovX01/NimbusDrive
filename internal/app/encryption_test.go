package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/vrc/nimbus/internal/domain"
	"github.com/vrc/nimbus/internal/encryption"
	"github.com/vrc/nimbus/internal/store/sqlite"
)

type encryptingTestBlobs struct {
	domain.BlobStore
	mu     sync.Mutex
	nextID int
	stored map[int][]byte
	legacy map[int][]byte
}

func newEncryptingTestBlobs() *encryptingTestBlobs {
	return &encryptingTestBlobs{stored: map[int][]byte{}, legacy: map[int][]byte{}}
}

func (b *encryptingTestBlobs) EnsureStorageChannel(context.Context) (int64, error) { return 1, nil }

func (b *encryptingTestBlobs) UploadPart(_ context.Context, _ int64, _ int, _ string, r io.Reader, size int64) (int, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return 0, err
	}
	if int64(len(data)) != size {
		return 0, fmt.Errorf("upload size = %d, want %d", len(data), size)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.nextID++
	b.stored[b.nextID] = data
	return b.nextID, nil
}

func (b *encryptingTestBlobs) DownloadPart(_ context.Context, _ int64, messageID int, w io.Writer) error {
	b.mu.Lock()
	data, ok := b.stored[messageID]
	if !ok {
		data, ok = b.legacy[messageID]
	}
	b.mu.Unlock()
	if !ok {
		return fmt.Errorf("unknown message %d", messageID)
	}
	_, err := w.Write(data)
	return err
}

func testEncryptor(t *testing.T) *PartEncryptor {
	t.Helper()
	enc, err := NewPartEncryptor(bytes.Repeat([]byte{0x42}, 32))
	if err != nil {
		t.Fatal(err)
	}
	return enc
}

func TestPartEncryptorRoundTripTamperAndKeySeparation(t *testing.T) {
	enc := testEncryptor(t)
	plain := []byte("hello encrypted telegram part")

	sealed, err := enc.Encrypt(plain)
	if err != nil {
		t.Fatal(err)
	}
	if !IsEncryptedPart(sealed) {
		t.Fatal("encrypted part does not carry the magic header")
	}
	if len(sealed) != partHeaderSize+len(plain)+partTagSize {
		t.Fatalf("sealed length = %d, want %d", len(sealed), partHeaderSize+len(plain)+partTagSize)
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
	if _, err := enc.Decrypt(tampered); !errors.Is(err, ErrCorruptEncryptedPart) {
		t.Fatalf("tampered part error = %v, want ErrCorruptEncryptedPart", err)
	}

	other, err := NewPartEncryptor(bytes.Repeat([]byte{0x24}, 32))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Decrypt(append([]byte(nil), sealed...)); !errors.Is(err, ErrCorruptEncryptedPart) {
		t.Fatalf("wrong-key error = %v, want ErrCorruptEncryptedPart", err)
	}

	if _, err := enc.Decrypt([]byte("plain legacy part")); !errors.Is(err, ErrNotEncryptedPart) {
		t.Fatalf("plaintext decrypt error = %v, want ErrNotEncryptedPart", err)
	}
	if _, err := NewPartEncryptor(make([]byte, 16)); err == nil {
		t.Fatal("16-byte key must be rejected for AES-256")
	}
}

func TestPartDecryptWriterHandlesSmallWrites(t *testing.T) {
	enc := testEncryptor(t)

	for _, tc := range []struct {
		name string
		data []byte
	}{
		{name: "encrypted", data: mustEncrypt(t, enc, []byte("streamed in one-byte chunks"))},
		{name: "legacy plaintext", data: []byte("legacy streamed in one-byte chunks")},
		{name: "short plaintext", data: []byte("abc")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			pw := &partDecryptWriter{dst: &out, enc: enc}
			for _, b := range tc.data {
				if _, err := pw.Write([]byte{b}); err != nil {
					t.Fatal(err)
				}
			}
			if err := pw.finish(); err != nil {
				t.Fatal(err)
			}
			want := tc.data
			if tc.name == "encrypted" {
				want = []byte("streamed in one-byte chunks")
			}
			if !bytes.Equal(out.Bytes(), want) {
				t.Fatalf("output = %q, want %q", out.Bytes(), want)
			}
		})
	}
}

func mustEncrypt(t *testing.T, enc *PartEncryptor, plain []byte) []byte {
	t.Helper()
	sealed, err := enc.Encrypt(plain)
	if err != nil {
		t.Fatal(err)
	}
	return sealed
}

func TestUploadPartsEncryptsAtRestAndReadsBack(t *testing.T) {
	ctx := context.Background()
	enc := testEncryptor(t)
	blobs := newEncryptingTestBlobs()
	svc := &Services{Blobs: blobs, Encryption: enc, ChunkSize: 4}

	parts, total, hash, err := svc.uploadParts(ctx, 1, "node-1", strings.NewReader("hello world"), 4, 3, true)
	if err != nil {
		t.Fatal(err)
	}
	if total != 11 {
		t.Fatalf("plaintext total = %d, want 11", total)
	}
	sum := sha256.Sum256([]byte("hello world"))
	if hash != hex.EncodeToString(sum[:]) {
		t.Fatalf("content hash = %s, want plaintext sha256", hash)
	}
	if len(parts) != 3 {
		t.Fatalf("parts = %d, want 3", len(parts))
	}

	wantChunks := []string{"hell", "o wo", "rld"}
	for i, part := range parts {
		if part.Size != int64(len(wantChunks[i])) {
			t.Fatalf("part %d size = %d, want plaintext size %d", i, part.Size, len(wantChunks[i]))
		}
		stored := blobs.stored[part.MessageID]
		if !IsEncryptedPart(stored) {
			t.Fatalf("part %d was stored without encryption", i)
		}
		if bytes.Contains(stored, []byte(wantChunks[i])) {
			t.Fatalf("part %d stored plaintext bytes", i)
		}
		plain, err := enc.Decrypt(append([]byte(nil), stored...))
		if err != nil {
			t.Fatalf("decrypt stored part %d: %v", i, err)
		}
		if string(plain) != wantChunks[i] {
			t.Fatalf("stored part %d = %q, want %q", i, plain, wantChunks[i])
		}

		var full bytes.Buffer
		if err := svc.writePartSlice(ctx, part, 0, part.Size, &full); err != nil {
			t.Fatal(err)
		}
		if full.String() != wantChunks[i] {
			t.Fatalf("full read part %d = %q, want %q", i, full.String(), wantChunks[i])
		}
	}

	var partial bytes.Buffer
	if err := svc.writePartSlice(ctx, parts[1], 1, 2, &partial); err != nil {
		t.Fatal(err)
	}
	if partial.String() != " w" {
		t.Fatalf("partial read = %q, want %q", partial.String(), " w")
	}

	// A legacy plaintext part (uploaded before encryption existed) must still
	// stream whole and partial reads unchanged.
	blobs.legacy[99] = []byte("legacy data")
	legacy := domain.FilePart{ChannelID: 1, MessageID: 99, Size: int64(len("legacy data"))}
	var old bytes.Buffer
	if err := svc.writePartSlice(ctx, legacy, 0, legacy.Size, &old); err != nil {
		t.Fatal(err)
	}
	if old.String() != "legacy data" {
		t.Fatalf("legacy full read = %q, want %q", old.String(), "legacy data")
	}
	old.Reset()
	if err := svc.writePartSlice(ctx, legacy, 7, 4, &old); err != nil {
		t.Fatal(err)
	}
	if old.String() != "data" {
		t.Fatalf("legacy partial read = %q, want %q", old.String(), "data")
	}
}

func TestUploadPartsKeepsEncryptedPayloadWithinChunkSize(t *testing.T) {
	ctx := context.Background()
	enc := testEncryptor(t)
	blobs := newEncryptingTestBlobs()
	const chunkSize = 1024
	svc := &Services{Blobs: blobs, Encryption: enc, ChunkSize: chunkSize}
	content := bytes.Repeat([]byte("01234567"), 300)

	parts, total, _, err := svc.uploadParts(ctx, 1, "node-enc", bytes.NewReader(content), chunkSize, 1, true)
	if err != nil {
		t.Fatal(err)
	}
	if total != int64(len(content)) {
		t.Fatalf("total = %d, want %d", total, len(content))
	}
	for i, part := range parts {
		stored := blobs.stored[part.MessageID]
		if len(stored) > chunkSize {
			t.Fatalf("part %d stored size = %d, exceeds chunk size %d", i, len(stored), chunkSize)
		}
		if part.Size > int64(chunkSize-partOverhead) {
			t.Fatalf("part %d plaintext size = %d, want <= %d", i, part.Size, chunkSize-partOverhead)
		}
	}
	var out bytes.Buffer
	for _, part := range parts {
		if err := svc.downloadPart(ctx, part, &out); err != nil {
			t.Fatalf("download part %d: %v", part.PartNo, err)
		}
	}
	if !bytes.Equal(out.Bytes(), content) {
		t.Fatal("decrypted parts do not match uploaded content")
	}
}

func TestUploadPartsUsesStreamingVersion2Envelope(t *testing.T) {
	ctx := context.Background()
	enc := testEncryptor(t)
	blobs := newEncryptingTestBlobs()
	svc := &Services{Blobs: blobs, Encryption: enc, ChunkSize: 8 << 20}
	content := bytes.Repeat([]byte("0123456789abcdef"), (2<<20+123)/16+1)[:2<<20+123]

	parts, total, _, err := svc.uploadParts(ctx, 1, "node-v2", bytes.NewReader(content), svc.ChunkSize, 2, true)
	if err != nil {
		t.Fatal(err)
	}
	if total != int64(len(content)) || len(parts) != 1 {
		t.Fatalf("total=%d parts=%d, want %d in 1 part", total, len(parts), len(content))
	}
	stored := blobs.stored[parts[0].MessageID]
	if len(stored) <= len(partMagicString) || stored[len(partMagicString)] != partStreamVersion {
		t.Fatalf("stored part version = %v, want stream version %d", stored[len(partMagicString):], partStreamVersion)
	}
	plain, err := enc.Decrypt(append([]byte(nil), stored...))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(plain, content) {
		t.Fatal("decrypted stored part does not match uploaded content")
	}
	var downloaded bytes.Buffer
	if err := svc.downloadPart(ctx, parts[0], &downloaded); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(downloaded.Bytes(), content) {
		t.Fatal("streaming download of uploaded part does not match content")
	}
}

type scriptedDownloadBlobs struct {
	domain.BlobStore
	write func(io.Writer) error
}

func (b scriptedDownloadBlobs) DownloadPart(_ context.Context, _ int64, _ int, w io.Writer) error {
	return b.write(w)
}

func TestDownloadPartStreamsVersion2FramesAndSupportsRanges(t *testing.T) {
	ctx := context.Background()
	enc := testEncryptor(t)
	const frameSize = 1024
	plain := bytes.Repeat([]byte("streaming encrypted frames "), 120)
	reader, _, err := enc.EncryptStreamWithChunkSize(bytes.NewReader(plain), int64(len(plain)), frameSize)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	firstFrame := encryption.StreamHeaderSize + 4 + frameSize + partTagSize
	part := domain.FilePart{ChannelID: 1, MessageID: 1, Size: int64(len(plain))}

	var out bytes.Buffer
	svc := &Services{
		Encryption: enc,
		Blobs: scriptedDownloadBlobs{write: func(w io.Writer) error {
			if _, err := w.Write(sealed[:firstFrame]); err != nil {
				return err
			}
			if out.Len() != frameSize {
				return fmt.Errorf("first frame was not streamed: got %d bytes", out.Len())
			}
			_, err := w.Write(sealed[firstFrame:])
			return err
		}},
	}
	if err := svc.downloadPart(ctx, part, &out); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out.Bytes(), plain) {
		t.Fatal("streamed download does not match plaintext")
	}

	// A range spanning multiple frames decrypts only the requested bytes.
	out.Reset()
	rangeBlobs := scriptedDownloadBlobs{write: func(w io.Writer) error {
		_, err := w.Write(sealed)
		return err
	}}
	svc.Blobs = rangeBlobs
	if err := svc.writePartSlice(ctx, part, 900, 500, &out); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out.Bytes(), plain[900:1400]) {
		t.Fatal("streamed range download mismatch")
	}

	// Legacy version 1 encrypted parts still download whole and by range.
	legacyPlain := []byte("legacy v1 encrypted part content")
	legacySealed := mustEncrypt(t, enc, legacyPlain)
	legacyPart := domain.FilePart{ChannelID: 1, MessageID: 77, Size: int64(len(legacyPlain))}
	legacyBlobs := newEncryptingTestBlobs()
	legacyBlobs.legacy[77] = legacySealed
	svc.Blobs = legacyBlobs
	out.Reset()
	if err := svc.downloadPart(ctx, legacyPart, &out); err != nil {
		t.Fatal(err)
	}
	if out.String() != string(legacyPlain) {
		t.Fatalf("legacy v1 full read = %q", out.String())
	}
	out.Reset()
	if err := svc.writePartSlice(ctx, legacyPart, 7, 2, &out); err != nil {
		t.Fatal(err)
	}
	if out.String() != string(legacyPlain[7:9]) {
		t.Fatalf("legacy v1 range read = %q", out.String())
	}
}

func TestUploadChunkRateLimitRetryReplaysEncryptedStream(t *testing.T) {
	enc := testEncryptor(t)
	plain := []byte("encrypted backup chunk")
	attempts := 0
	var sealed [][]byte
	svc := &Services{
		Encryption: enc,
		Blobs: s3RetryBlobs{upload: func(_ context.Context, r io.Reader) (int, error) {
			attempts++
			body, err := io.ReadAll(r)
			if err != nil {
				t.Errorf("attempt %d read: %v", attempts, err)
				return 0, err
			}
			got, err := enc.Decrypt(append([]byte(nil), body...))
			if err != nil || !bytes.Equal(got, plain) {
				t.Errorf("attempt %d decrypt = %q, %v", attempts, got, err)
				return 0, fmt.Errorf("bad encrypted attempt: %w", err)
			}
			sealed = append(sealed, body)
			if attempts == 1 {
				return 0, &domain.RateLimitError{Err: errors.New("rate limited")}
			}
			return 42, nil
		}},
	}
	id, err := svc.uploadChunk(context.Background(), 1, 0, "backup", plain)
	if err != nil || id != 42 || attempts != 2 {
		t.Fatalf("id=%d err=%v attempts=%d", id, err, attempts)
	}
	if len(sealed) != 2 || bytes.Equal(sealed[0], sealed[1]) {
		t.Fatal("retry did not generate a fresh encrypted stream")
	}
}

func TestLegacyPlaintextFileStillDownloadsAfterUpgrade(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	store, err := sqlite.Open("sqlite://" + filepath.Join(dataDir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.EnsureRoot(ctx); err != nil {
		t.Fatal(err)
	}
	blobs := newEncryptingTestBlobs()

	// Simulate a pre-upgrade server: plaintext parts, no encryptor.
	oldSvc := &Services{
		Nodes: store, Parts: store, Blobs: blobs, DataDir: dataDir, ChunkSize: 4,
	}
	legacyContent := "legacy content"
	oldNode, err := oldSvc.Upload(ctx, "root", "old.txt", "text/plain", strings.NewReader(legacyContent), int64(len(legacyContent)))
	if err != nil {
		t.Fatal(err)
	}
	oldParts, err := store.ListByFile(ctx, oldNode.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(oldParts) != 4 {
		t.Fatalf("legacy parts = %d, want 4", len(oldParts))
	}
	for _, p := range oldParts {
		if IsEncryptedPart(blobs.stored[p.MessageID]) {
			t.Fatal("pre-upgrade upload should still be plaintext")
		}
	}

	// After upgrade the same node must download and range-read unchanged.
	newSvc := &Services{
		Nodes: store, Parts: store, Blobs: blobs, DataDir: dataDir,
		ChunkSize: 4, Encryption: testEncryptor(t),
	}
	var out bytes.Buffer
	if _, err := newSvc.Download(ctx, oldNode.ID, &out); err != nil {
		t.Fatal(err)
	}
	if out.String() != legacyContent {
		t.Fatalf("legacy download = %q, want %q", out.String(), legacyContent)
	}
	out.Reset()
	if _, err := newSvc.DownloadRange(ctx, oldNode.ID, &out, 7, 13); err != nil {
		t.Fatal(err)
	}
	if out.String() != "content" {
		t.Fatalf("legacy range download = %q, want %q", out.String(), "content")
	}

	// A new upload beside the legacy file is encrypted at rest and both work.
	newContent := "new encrypted file"
	newNode, err := newSvc.Upload(ctx, "root", "new.txt", "text/plain", strings.NewReader(newContent), int64(len(newContent)))
	if err != nil {
		t.Fatal(err)
	}
	newParts, err := store.ListByFile(ctx, newNode.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(newParts) == 0 || !IsEncryptedPart(blobs.stored[newParts[0].MessageID]) {
		t.Fatal("post-upgrade upload was not encrypted")
	}
	out.Reset()
	if _, err := newSvc.Download(ctx, newNode.ID, &out); err != nil {
		t.Fatal(err)
	}
	if out.String() != newContent {
		t.Fatalf("new download = %q, want %q", out.String(), newContent)
	}
}

func TestEncryptedUploadDownloadAndLegacyWithSQLite(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	store, err := sqlite.Open("sqlite://" + filepath.Join(dataDir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.EnsureRoot(ctx); err != nil {
		t.Fatal(err)
	}

	blobs := newEncryptingTestBlobs()
	svc := &Services{
		Nodes:      store,
		Parts:      store,
		Blobs:      blobs,
		DataDir:    dataDir,
		ChunkSize:  8 << 20,
		Encryption: testEncryptor(t),
	}

	content := "hello world, this is encrypted before telegram"
	node, err := svc.Upload(ctx, "root", "secret.txt", "text/plain", strings.NewReader(content), int64(len(content)))
	if err != nil {
		t.Fatal(err)
	}
	rate := svc.LastUploadBytesPerSecond.Load()
	if rate <= 0 {
		t.Fatal("missing encrypted upload speed")
	}
	duplicate, err := svc.Upload(ctx, "root", "copy.txt", "text/plain", strings.NewReader(content), int64(len(content)))
	if err != nil || !duplicate.Duplicate || svc.LastUploadBytesPerSecond.Load() != rate {
		t.Fatalf("deduplication should preserve the last transfer rate: %+v, %v", duplicate, err)
	}
	parts, err := store.ListByFile(ctx, node.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(parts) != 1 || !IsEncryptedPart(blobs.stored[parts[0].MessageID]) {
		t.Fatal("uploaded part was not encrypted at rest")
	}

	var out bytes.Buffer
	if _, err := svc.Download(ctx, node.ID, &out); err != nil {
		t.Fatal(err)
	}
	if out.String() != content {
		t.Fatalf("download = %q, want %q", out.String(), content)
	}

	out.Reset()
	if _, err := svc.DownloadRange(ctx, node.ID, &out, 6, 10); err != nil {
		t.Fatal(err)
	}
	if out.String() != "world" {
		t.Fatalf("range download = %q, want %q", out.String(), "world")
	}
}
