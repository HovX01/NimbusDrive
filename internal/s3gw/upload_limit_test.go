package s3gw

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	minio "github.com/minio/minio-go/v7"
	"github.com/vrc/nimbus/internal/domain"
)

type blockedUploads struct {
	domain.BlobStore
	s3, web chan time.Time
	release chan struct{}
}

func (b *blockedUploads) UploadPart(ctx context.Context, channelID int64, partNo int, name string, r io.Reader, size int64) (int, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return 0, err
	}
	entered := b.s3
	if string(data) == "ww" {
		entered = b.web
	}
	entered <- time.Now()
	select {
	case <-ctx.Done():
		return 0, ctx.Err()
	case <-b.release:
		return b.BlobStore.UploadPart(ctx, channelID, partNo, name, strings.NewReader(string(data)), size)
	}
}

func TestGatewayHandlesSimultaneousS3UploadsWhileWebKeepsWorkers(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	svc, ts, _ := newTestServer(t)
	if _, err := CreateBucket(ctx, svc, "backups"); err != nil {
		t.Fatal(err)
	}
	blobs := &blockedUploads{
		BlobStore: svc.Blobs, s3: make(chan time.Time, 6), web: make(chan time.Time, 4), release: make(chan struct{}),
	}
	var once sync.Once
	release := func() { once.Do(func() { close(blobs.release) }) }
	defer release()
	svc.Blobs = blobs
	svc.ChunkSize = 2
	svc.UploadWorkers = 3
	client := minioClient(t, ts)
	done := make(chan error, 7)
	for i := range 6 {
		go func() {
			_, err := client.PutObject(ctx, "backups", fmt.Sprintf("db-%d", i), strings.NewReader("s"), 1, minio.PutObjectOptions{})
			done <- err
		}()
	}
	for range 6 {
		select {
		case <-blobs.s3:
		case <-ctx.Done():
			t.Fatal("simultaneous S3 uploads were serialized")
		}
	}
	go func() {
		_, err := svc.Upload(ctx, rootID, "web.txt", "text/plain", strings.NewReader("wwwwwwww"), 8)
		done <- err
	}()
	for range 3 {
		select {
		case <-blobs.web:
		case <-ctx.Done():
			t.Fatal("S3 uploads blocked web workers")
		}
	}
	select {
	case <-blobs.web:
		t.Fatal("web upload exceeded UploadWorkers")
	case <-time.After(100 * time.Millisecond):
	}
	release()
	for range 7 {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal("uploads did not finish")
		}
	}
	for i := range 6 {
		object, err := client.GetObject(ctx, "backups", fmt.Sprintf("db-%d", i), minio.GetObjectOptions{})
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(object)
		_ = object.Close()
		if err != nil || string(body) != "s" {
			t.Fatalf("backup %d did not round trip: %q %v", i, body, err)
		}
	}
}

func TestGatewayMultipartReservesDecodedLength(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, srv, ts, _ := newTestServerWithServer(t)

	var mu sync.Mutex
	var reserved []int64
	srv.multipart.reserve = func(_ string, size int64) (int64, func(), error) {
		mu.Lock()
		reserved = append(reserved, size)
		mu.Unlock()
		return size, func() {}, nil
	}

	client := minioClient(t, ts)
	if err := client.MakeBucket(ctx, "bigbucket", minio.MakeBucketOptions{}); err != nil {
		t.Fatal(err)
	}
	payload := testData(12 << 20)
	if _, err := client.PutObject(ctx, "bigbucket", "backup.tar", bytes.NewReader(payload), int64(len(payload)), minio.PutObjectOptions{PartSize: 5 << 20}); err != nil {
		t.Fatalf("multipart put: %v", err)
	}

	mu.Lock()
	got := append([]int64(nil), reserved...)
	mu.Unlock()
	if len(got) != 3 {
		t.Fatalf("reserved parts = %d, want 3 (%v)", len(got), got)
	}
	var total int64
	for _, size := range got {
		total += size
	}
	if total != int64(len(payload)) {
		t.Fatalf("reserved total = %d, want decoded payload size %d (parts %v)", total, len(payload), got)
	}
}
