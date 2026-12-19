package app

import (
	"context"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/vrc/nimbus/internal/domain"
	"github.com/vrc/nimbus/internal/store/sqlite"
)

type stageTestBlobs struct {
	domain.BlobStore
	mu     sync.Mutex
	nextID int
}

func (b *stageTestBlobs) EnsureStorageChannel(context.Context) (int64, error) { return 1, nil }

func (b *stageTestBlobs) UploadPart(_ context.Context, _ int64, _ int, _ string, r io.Reader, _ int64) (int, error) {
	if _, err := io.Copy(io.Discard, r); err != nil {
		return 0, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.nextID++
	return b.nextID, nil
}

func TestStageObjectRetriesCollidingStagingName(t *testing.T) {
	dataDir := t.TempDir()
	store, err := sqlite.Open("sqlite://" + filepath.Join(dataDir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.EnsureRoot(context.Background()); err != nil {
		t.Fatal(err)
	}
	svc := &Services{
		Nodes:     store,
		Parts:     store,
		Blobs:     &stageTestBlobs{},
		DataDir:   dataDir,
		ChunkSize: 8 << 20,
	}
	first, err := svc.StageObject(context.Background(), "root", "staged.bin", "application/octet-stream", strings.NewReader("first"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := svc.StageObject(context.Background(), "root", "staged.bin", "application/octet-stream", strings.NewReader("second"))
	if err != nil {
		t.Fatal(err)
	}
	if first.ID == second.ID {
		t.Fatal("stage reused node ID")
	}
	if second.Name != "staged (1).bin" {
		t.Fatalf("colliding stage name = %q, want %q", second.Name, "staged (1).bin")
	}
	if first.Name != "staged.bin" {
		t.Fatalf("first stage name = %q", first.Name)
	}
}
