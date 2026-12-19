package app

import (
	"bytes"
	"context"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vrc/nimbus/internal/domain"
)

type countingBlobs struct {
	domain.BlobStore
	mu    sync.Mutex
	calls int
	data  []byte
}

func (b *countingBlobs) DownloadPart(_ context.Context, _ int64, _ int, w io.Writer) error {
	b.mu.Lock()
	b.calls++
	data := b.data
	b.mu.Unlock()
	_, err := w.Write(data)
	return err
}

func (b *countingBlobs) count() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.calls
}

type fixedParts struct {
	domain.PartRepository
	parts []domain.FilePart
}

func (p fixedParts) ListByFile(context.Context, string) ([]domain.FilePart, error) {
	return p.parts, nil
}

func TestDownloadNodeRangeWarmsOnlyPartialLargeReads(t *testing.T) {
	const total = int64(80<<20) + 1
	blobs := &countingBlobs{data: []byte("data")}
	svc := &Services{
		Parts:   fixedParts{parts: []domain.FilePart{{FileID: "big-full-partial-test", PartNo: 0, MessageID: 1, ChannelID: 1, Size: total}}},
		Blobs:   blobs,
		DataDir: t.TempDir(),
	}
	node := domain.Node{ID: "big-full-partial-test", Type: domain.NodeFile, Status: domain.StatusReady, Size: total}

	var full bytes.Buffer
	if _, err := svc.DownloadNodeRange(context.Background(), node, &full, 0, -1); err != nil {
		t.Fatalf("full download: %v", err)
	}
	if got := blobs.count(); got != 1 {
		t.Fatalf("full download blob calls = %d, want 1", got)
	}
	// A full-file read must not start a background cache fill.
	time.Sleep(50 * time.Millisecond)
	if got := blobs.count(); got != 1 {
		t.Fatalf("full download warmed cache: blob calls = %d", got)
	}
	if _, err := os.Stat(svc.mediaCachePath(node.ID)); !os.IsNotExist(err) {
		t.Fatalf("full download created media cache: %v", err)
	}

	var partial bytes.Buffer
	if _, err := svc.DownloadNodeRange(context.Background(), node, &partial, 0, 1); err != nil {
		t.Fatalf("partial download: %v", err)
	}
	if got := partial.String(); got != "da" {
		t.Fatalf("partial body = %q, want %q", got, "da")
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		st, statErr := os.Stat(svc.mediaCachePath(node.ID))
		if statErr == nil && st.Size() > 0 && blobs.count() >= 3 && len(mediaCacheWarmSlots) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("partial range did not warm cache: calls=%d statErr=%v slots=%d",
				blobs.count(), statErr, len(mediaCacheWarmSlots))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

type blockingBlobs struct {
	domain.BlobStore
	release   chan struct{}
	active    atomic.Int32
	maxActive atomic.Int32
	started   atomic.Int32
}

func (b *blockingBlobs) DownloadPart(ctx context.Context, _ int64, _ int, w io.Writer) error {
	n := b.active.Add(1)
	for {
		max := b.maxActive.Load()
		if n <= max || b.maxActive.CompareAndSwap(max, n) {
			break
		}
	}
	b.started.Add(1)
	select {
	case <-b.release:
	case <-ctx.Done():
		b.active.Add(-1)
		return ctx.Err()
	}
	b.active.Add(-1)
	_, err := w.Write([]byte("data"))
	return err
}

func TestWarmMediaCacheBoundsConcurrentWarmers(t *testing.T) {
	deadline := time.Now().Add(2 * time.Second)
	for len(mediaCacheWarmSlots) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("background media cache slots did not drain")
		}
		time.Sleep(5 * time.Millisecond)
	}

	blobs := &blockingBlobs{release: make(chan struct{})}
	var closeOnce sync.Once
	closeRelease := func() { closeOnce.Do(func() { close(blobs.release) }) }
	svc := &Services{Blobs: blobs, DataDir: t.TempDir()}
	defer func() {
		closeRelease()
		wait := time.Now().Add(2 * time.Second)
		for blobs.active.Load() != 0 || len(mediaCacheWarmSlots) != 0 {
			if time.Now().After(wait) {
				t.Errorf("warmers did not finish: active=%d slots=%d",
					blobs.active.Load(), len(mediaCacheWarmSlots))
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()

	for i := 0; i < mediaCacheWarmMax+3; i++ {
		id := "bounded-warm-" + string(rune('a'+i))
		node := domain.Node{ID: id, Type: domain.NodeFile, Status: domain.StatusReady, Size: 4}
		parts := []domain.FilePart{{FileID: id, PartNo: 0, MessageID: 1, ChannelID: 1, Size: 4}}
		svc.warmMediaCache(node, parts)
	}
	deadline = time.Now().Add(2 * time.Second)
	for blobs.started.Load() < int32(mediaCacheWarmMax) {
		if time.Now().After(deadline) {
			t.Fatalf("warmers started = %d, want %d", blobs.started.Load(), mediaCacheWarmMax)
		}
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	if got := blobs.maxActive.Load(); got != mediaCacheWarmMax {
		t.Fatalf("max concurrent warm downloads = %d, want %d", got, mediaCacheWarmMax)
	}
	closeRelease()
}
