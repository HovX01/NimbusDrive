package backup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"github.com/vrc/nimbus/internal/domain"
	"github.com/vrc/nimbus/internal/encryption"
)

type fakeDatabase struct {
	data []byte
}

func (f fakeDatabase) SnapshotToFile(_ context.Context, path string) error {
	return os.WriteFile(path, f.data, 0o600)
}

func decodeAWSChunked(t *testing.T, body []byte) []byte {
	t.Helper()
	var out []byte
	for len(body) > 0 {
		lineEnd := bytes.Index(body, []byte("\r\n"))
		if lineEnd < 0 {
			t.Fatalf("malformed aws-chunked body: %q", body)
		}
		line := string(body[:lineEnd])
		body = body[lineEnd+2:]
		sizeHex := strings.SplitN(line, ";", 2)[0]
		n, err := strconv.ParseInt(sizeHex, 16, 64)
		if err != nil {
			t.Fatalf("parse chunk size %q: %v", sizeHex, err)
		}
		if n == 0 {
			return out
		}
		if int64(len(body)) < n+2 {
			t.Fatalf("short aws-chunked body: need %d bytes, have %d", n+2, len(body))
		}
		out = append(out, body[:n]...)
		body = body[n+2:]
	}
	return out
}

type fakeNodeSource struct {
	node domain.Node
}

func (f fakeNodeSource) Get(context.Context, string) (domain.Node, error) {
	return f.node, nil
}

type fakeFileSource struct {
	data []byte
}

func (f fakeFileSource) Download(_ context.Context, _ string, w io.Writer) (domain.Node, error) {
	_, err := w.Write(f.data)
	return domain.Node{}, err
}

type capturedUpload struct {
	path        string
	contentType string
	body        []byte
}

func captureS3Uploads(t *testing.T) (*minio.Client, *[]capturedUpload, func()) {
	t.Helper()
	var uploads []capturedUpload
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read body: %v", err)
		}
		if strings.Contains(r.Header.Get("Content-Encoding"), "aws-chunked") {
			body = decodeAWSChunked(t, body)
		}
		uploads = append(uploads, capturedUpload{
			path:        r.URL.Path,
			contentType: r.Header.Get("Content-Type"),
			body:        body,
		})
		w.Header().Set("ETag", `"test-etag"`)
		w.WriteHeader(http.StatusOK)
	}))
	client, err := minio.New(strings.TrimPrefix(srv.URL, "http://"), &minio.Options{
		Creds:        credentials.NewStaticV4("key", "secret", ""),
		Secure:       false,
		Region:       "us-east-1",
		BucketLookup: minio.BucketLookupPath,
	})
	if err != nil {
		srv.Close()
		t.Fatal(err)
	}
	return client, &uploads, srv.Close
}

func TestUploadFileEncryptsStreamWithKey(t *testing.T) {
	enc, err := encryption.New(bytes.Repeat([]byte{0x5a}, 32))
	if err != nil {
		t.Fatal(err)
	}
	plain := bytes.Repeat([]byte("metadata and file content "), 9_000)
	node := domain.Node{
		ID:       "node-1",
		Name:     "secret.txt",
		Type:     domain.NodeFile,
		Status:   domain.StatusReady,
		MimeType: "text/plain",
		Size:     int64(len(plain)),
	}
	svc := NewService(t.TempDir(), nil, fakeFileSource{data: plain}, fakeNodeSource{node: node}, enc)
	client, uploads, closeSrv := captureS3Uploads(t)
	defer closeSrv()

	item, err := svc.uploadFile(context.Background(), client, "bucket", "prefix", node.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !item.Encrypted {
		t.Fatal("manifest item did not record encryption")
	}
	if len(*uploads) != 1 {
		t.Fatalf("uploads = %d, want 1", len(*uploads))
	}
	up := (*uploads)[0]
	if !strings.HasSuffix(up.path, "/bucket/prefix/files/node-1/content.enc") || !strings.HasSuffix(item.Key, "/files/node-1/content.enc") {
		t.Fatalf("key = %q, uploaded path = %q", item.Key, up.path)
	}
	if up.contentType != "application/octet-stream" {
		t.Fatalf("content type = %q, want application/octet-stream", up.contentType)
	}
	if bytes.Contains(up.body, plain[:64]) || !encryption.IsEncrypted(up.body) || up.body[len(encryption.Magic)] != encryption.StreamVersion {
		t.Fatal("uploaded S3 file is not an encrypted stream")
	}
	if item.Size != int64(len(up.body)) {
		t.Fatalf("manifest size = %d, want uploaded size %d", item.Size, len(up.body))
	}
	sum := sha256.Sum256(up.body)
	if item.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("manifest sha256 = %s, want hash of uploaded ciphertext", item.SHA256)
	}
	got, err := enc.DecryptStream(up.body)
	if err != nil {
		t.Fatalf("decrypt uploaded file: %v", err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatal("decrypted uploaded file does not match plaintext")
	}
}

func TestUploadManifestEncryptsWithKeyAndStaysPlaintextWithout(t *testing.T) {
	manifest := Manifest{FormatVersion: 1, JobID: "job-1"}

	t.Run("encrypted", func(t *testing.T) {
		enc, err := encryption.New(bytes.Repeat([]byte{0x5a}, 32))
		if err != nil {
			t.Fatal(err)
		}
		svc := NewService(t.TempDir(), nil, nil, nil, enc)
		client, uploads, closeSrv := captureS3Uploads(t)
		defer closeSrv()
		if err := svc.uploadManifest(context.Background(), client, "bucket", "prefix", manifest); err != nil {
			t.Fatal(err)
		}
		if len(*uploads) != 1 {
			t.Fatalf("uploads = %d, want 1", len(*uploads))
		}
		up := (*uploads)[0]
		if !strings.HasSuffix(up.path, "/bucket/prefix/manifest.json.enc") {
			t.Fatalf("uploaded path = %q, want manifest.json.enc", up.path)
		}
		if up.contentType != "application/octet-stream" {
			t.Fatalf("content type = %q, want application/octet-stream", up.contentType)
		}
		if !encryption.IsEncrypted(up.body) {
			t.Fatal("uploaded manifest is not encrypted")
		}
		plain, err := enc.Decrypt(append([]byte(nil), up.body...))
		if err != nil {
			t.Fatalf("decrypt manifest: %v", err)
		}
		if !bytes.Contains(plain, []byte(`"job_id": "job-1"`)) {
			t.Fatalf("decrypted manifest = %s", plain)
		}
	})

	t.Run("plaintext without key", func(t *testing.T) {
		svc := NewService(t.TempDir(), nil, nil, nil)
		client, uploads, closeSrv := captureS3Uploads(t)
		defer closeSrv()
		if err := svc.uploadManifest(context.Background(), client, "bucket", "prefix", manifest); err != nil {
			t.Fatal(err)
		}
		if len(*uploads) != 1 {
			t.Fatalf("uploads = %d, want 1", len(*uploads))
		}
		up := (*uploads)[0]
		if !strings.HasSuffix(up.path, "/bucket/prefix/manifest.json") || up.contentType != "application/json" {
			t.Fatalf("path = %q content type = %q", up.path, up.contentType)
		}
		if !bytes.Contains(up.body, []byte(`"job_id": "job-1"`)) {
			t.Fatalf("plaintext manifest = %s", up.body)
		}
	})
}

func TestUploadDatabaseEncryptsSnapshotWithKey(t *testing.T) {
	enc, err := encryption.New(bytes.Repeat([]byte{0x5a}, 32))
	if err != nil {
		t.Fatal(err)
	}
	plain := []byte("sqlite snapshot with sensitive metadata")
	svc := NewService(t.TempDir(), fakeDatabase{data: plain}, nil, nil, enc)

	var (
		gotPath        string
		gotContentType string
		gotBody        []byte
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotContentType = r.Header.Get("Content-Type")
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read body: %v", err)
		}
		if strings.Contains(r.Header.Get("Content-Encoding"), "aws-chunked") {
			body = decodeAWSChunked(t, body)
		}
		gotBody = body
		w.Header().Set("ETag", `"test-etag"`)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	client, err := minio.New(strings.TrimPrefix(srv.URL, "http://"), &minio.Options{
		Creds:        credentials.NewStaticV4("key", "secret", ""),
		Secure:       false,
		Region:       "us-east-1",
		BucketLookup: minio.BucketLookupPath,
	})
	if err != nil {
		t.Fatal(err)
	}
	item, err := svc.uploadDatabase(context.Background(), client, "bucket", "prefix")
	if err != nil {
		t.Fatal(err)
	}
	if !item.Encrypted {
		t.Fatal("manifest item did not record encryption")
	}
	if !strings.HasSuffix(item.Key, "/database/nimbus.db.enc") || !strings.HasSuffix(gotPath, item.Key) {
		t.Fatalf("key = %q, uploaded path = %q", item.Key, gotPath)
	}
	if gotContentType != "application/octet-stream" {
		t.Fatalf("content type = %q, want application/octet-stream", gotContentType)
	}
	if bytes.Contains(gotBody, plain) || !encryption.IsEncrypted(gotBody) {
		t.Fatalf("uploaded S3 database snapshot is not encrypted: len=%d prefix=%q", len(gotBody), gotBody[:min(len(gotBody), 32)])
	}
	got, err := enc.Decrypt(append([]byte(nil), gotBody...))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("decrypted snapshot = %q, want %q", got, plain)
	}
	sum := sha256.Sum256(gotBody)
	if item.SHA256 != hex.EncodeToString(sum[:]) || item.Size != int64(len(gotBody)) {
		t.Fatalf("manifest item = %+v, want hash/size of stored ciphertext", item)
	}
}
