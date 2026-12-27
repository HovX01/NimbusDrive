package dbbackup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vrc/nimbus/internal/domain"
	"github.com/vrc/nimbus/internal/encryption"
)

type fakeDB struct {
	data []byte
	err  error
}

func (f *fakeDB) SnapshotToFile(_ context.Context, path string) error {
	if f.err != nil {
		return f.err
	}
	return os.WriteFile(path, f.data, 0o600)
}

type fakeBlobs struct {
	mu         sync.Mutex
	name       string
	caption    string
	data       []byte
	deleted    []int
	nextID     int
	attempts   int
	uploadErr  error
	uploadErrs []error
}

func (f *fakeBlobs) EnsureStorageChannel(context.Context) (int64, error) { return 42, nil }

func (f *fakeBlobs) UploadPart(context.Context, int64, int, string, io.Reader, int64) (int, error) {
	return 0, nil
}

func (f *fakeBlobs) UploadDocument(_ context.Context, _ int64, name, caption string, r io.Reader, _ int64) (int, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return 0, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.attempts++
	uploadErr := f.uploadErr
	if len(f.uploadErrs) > 0 {
		uploadErr = f.uploadErrs[0]
		f.uploadErrs = f.uploadErrs[1:]
	}
	if uploadErr != nil {
		return 0, uploadErr
	}
	f.nextID++
	f.name = name
	f.caption = caption
	f.data = data
	return f.nextID, nil
}

func (f *fakeBlobs) uploadAttempts() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.attempts
}

func (f *fakeBlobs) DownloadPart(context.Context, int64, int, io.Writer) error { return nil }

func (f *fakeBlobs) DeleteMessages(_ context.Context, _ int64, ids []int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleted = append(f.deleted, ids...)
	return nil
}

func (f *fakeBlobs) lastUpload() (string, string, []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.name, f.caption, append([]byte(nil), f.data...)
}

func TestRunOnceUploadsNamedBackup(t *testing.T) {
	dir := t.TempDir()
	blobs := &fakeBlobs{}
	svc := NewService(dir, &fakeDB{data: []byte("sqlite snapshot")}, blobs, "nimbus-db-backup", 0)

	entry, err := svc.RunOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	name, caption, data := blobs.lastUpload()
	if name != entry.Name {
		t.Fatalf("entry name %q != uploaded name %q", entry.Name, name)
	}
	if !strings.HasPrefix(name, "nimbus-db-backup-") || !strings.HasSuffix(name, ".sqlite") {
		t.Fatalf("backup name is not easy to find: %q", name)
	}
	if !strings.Contains(caption, "Nimbus database backup") || !strings.Contains(caption, "sha256:") {
		t.Fatalf("caption does not identify the backup: %q", caption)
	}
	if string(data) != "sqlite snapshot" {
		t.Fatalf("uploaded data mismatch: %q", data)
	}
	if entry.MessageID != 1 || entry.ChannelID != 42 {
		t.Fatalf("unexpected entry: %+v", entry)
	}
	if entry.Size != int64(len("sqlite snapshot")) {
		t.Fatalf("unexpected size: %d", entry.Size)
	}
	if len(entry.SHA256) != 64 {
		t.Fatalf("unexpected sha256: %q", entry.SHA256)
	}

	indexed, err := svc.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(indexed) != 1 || indexed[0].Name != entry.Name {
		t.Fatalf("index mismatch: %+v", indexed)
	}
}

func TestRunOnceEncryptsSnapshotWithKey(t *testing.T) {
	dir := t.TempDir()
	enc, err := encryption.New(bytes.Repeat([]byte{0x5a}, 32))
	if err != nil {
		t.Fatal(err)
	}
	plain := []byte("sqlite snapshot with sensitive metadata")
	blobs := &fakeBlobs{}
	svc := NewService(dir, &fakeDB{data: plain}, blobs, "nimbus-db-backup", 0, enc)

	entry, err := svc.RunOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	name, caption, data := blobs.lastUpload()
	if !strings.HasPrefix(name, "nimbus-db-backup-") || !strings.HasSuffix(name, ".sqlite.enc") {
		t.Fatalf("encrypted backup name = %q, want .sqlite.enc suffix", name)
	}
	if !strings.Contains(caption, "AES-256-GCM encrypted") {
		t.Fatalf("caption does not mention encryption: %q", caption)
	}
	if bytes.Contains(data, plain) {
		t.Fatal("uploaded database backup still contains plaintext")
	}
	if !encryption.IsEncrypted(data) {
		t.Fatal("uploaded database backup is not encrypted")
	}
	if !entry.Encrypted {
		t.Fatal("entry did not record encryption")
	}
	if entry.Size != int64(len(data)) {
		t.Fatalf("entry size = %d, want uploaded size %d", entry.Size, len(data))
	}
	sum := sha256.Sum256(data)
	if entry.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("entry sha256 = %s, want hash of uploaded ciphertext", entry.SHA256)
	}
	got, err := enc.Decrypt(append([]byte(nil), data...))
	if err != nil {
		t.Fatalf("decrypt uploaded backup: %v", err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("decrypted backup = %q, want %q", got, plain)
	}

	other, err := encryption.New(bytes.Repeat([]byte{0x11}, 32))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Decrypt(append([]byte(nil), data...)); !errors.Is(err, encryption.ErrCorrupt) {
		t.Fatalf("wrong-key decrypt error = %v, want ErrCorrupt", err)
	}
}

func TestRunOnceNamesAreUnique(t *testing.T) {
	dir := t.TempDir()
	blobs := &fakeBlobs{}
	svc := NewService(dir, &fakeDB{data: []byte("db")}, blobs, "nimbus-db-backup", 0)

	first, err := svc.RunOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	second, err := svc.RunOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if first.Name == second.Name {
		t.Fatalf("duplicate backup name: %q", first.Name)
	}
}

func TestRunOncePrunesOldBackups(t *testing.T) {
	dir := t.TempDir()
	blobs := &fakeBlobs{}
	svc := NewService(dir, &fakeDB{data: []byte("db")}, blobs, "nimbus-db-backup", 1)

	first, err := svc.RunOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	indexed, err := svc.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(indexed) != 1 {
		t.Fatalf("keep=1 left %d entries", len(indexed))
	}
	blobs.mu.Lock()
	deleted := append([]int(nil), blobs.deleted...)
	blobs.mu.Unlock()
	if len(deleted) != 1 || deleted[0] != first.MessageID {
		t.Fatalf("old backup not pruned: %v", deleted)
	}
}

func TestRunOnceRejectsUnconfigured(t *testing.T) {
	svc := NewService(t.TempDir(), nil, nil, "", 0)
	if _, err := svc.RunOnce(context.Background()); err == nil || !strings.Contains(err.Error(), "not configured") {
		t.Fatalf("expected not configured, got %v", err)
	}
}

func TestRunOnceIfDueSkipsFreshBackup(t *testing.T) {
	dir := t.TempDir()
	blobs := &fakeBlobs{}
	svc := NewService(dir, &fakeDB{data: []byte("db")}, blobs, "nimbus-db-backup", 0)
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return now }

	if _, ran, err := svc.RunOnceIfDue(context.Background(), 24*time.Hour); err != nil || !ran {
		t.Fatalf("first run = %v, %v", ran, err)
	}
	if _, ran, err := svc.RunOnceIfDue(context.Background(), 24*time.Hour); err != nil || ran {
		t.Fatalf("fresh backup should be skipped: ran=%v err=%v", ran, err)
	}

	now = now.Add(25 * time.Hour)
	if _, ran, err := svc.RunOnceIfDue(context.Background(), 24*time.Hour); err != nil || !ran {
		t.Fatalf("due backup = %v, %v", ran, err)
	}
}

func TestRunOnceIfDueDisabledInterval(t *testing.T) {
	blobs := &fakeBlobs{}
	svc := NewService(t.TempDir(), &fakeDB{data: []byte("db")}, blobs, "nimbus-db-backup", 0)
	if _, ran, err := svc.RunOnceIfDue(context.Background(), 0); err != nil || ran {
		t.Fatalf("interval 0 = %v, %v", ran, err)
	}
	if name, _, _ := blobs.lastUpload(); name != "" {
		t.Fatalf("uploaded unexpectedly: %q", name)
	}
}

func TestServiceImplementsUsableBlobShape(t *testing.T) {
	var _ domain.BlobStore = (*fakeBlobs)(nil)
}

func TestRunOnceWithCaptionAppendsNote(t *testing.T) {
	dir := t.TempDir()
	blobs := &fakeBlobs{}
	svc := NewService(dir, &fakeDB{data: []byte("db")}, blobs, "nimbus-db-backup", 0)

	if _, err := svc.RunOnceWithCaption(context.Background(), "  Trash retention | 30 days  "); err != nil {
		t.Fatal(err)
	}
	_, caption, _ := blobs.lastUpload()
	if !strings.Contains(caption, "Nimbus database backup") ||
		!strings.Contains(caption, "\nTrash retention | 30 days") {
		t.Fatalf("caption = %q", caption)
	}
	if strings.Contains(caption, "  Trash retention") {
		t.Fatalf("note was not trimmed: %q", caption)
	}
}

func TestRunOnceRetriesRateLimitedUpload(t *testing.T) {
	dir := t.TempDir()
	blobs := &fakeBlobs{uploadErrs: []error{
		&domain.RateLimitError{Err: errors.New("FLOOD_WAIT_1"), RetryAfter: 10 * time.Millisecond},
	}}
	svc := NewService(dir, &fakeDB{data: []byte("sqlite snapshot")}, blobs, "nimbus-db-backup", 0)

	entry, err := svc.RunOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := blobs.uploadAttempts(); got != 2 {
		t.Fatalf("upload attempts = %d, want 2", got)
	}
	_, _, data := blobs.lastUpload()
	if string(data) != "sqlite snapshot" {
		t.Fatalf("retried upload data = %q", data)
	}
	if entry.Size != int64(len("sqlite snapshot")) {
		t.Fatalf("retried entry size = %d", entry.Size)
	}
}

func TestRunOnceDoesNotRetryNonRateLimitUploadError(t *testing.T) {
	dir := t.TempDir()
	blobs := &fakeBlobs{uploadErr: errors.New("document rejected")}
	svc := NewService(dir, &fakeDB{data: []byte("db")}, blobs, "nimbus-db-backup", 0)

	_, err := svc.RunOnce(context.Background())
	if err == nil || !strings.Contains(err.Error(), "document rejected") {
		t.Fatalf("RunOnce error = %v", err)
	}
	if got := blobs.uploadAttempts(); got != 1 {
		t.Fatalf("upload attempts = %d, want 1", got)
	}
}

func TestRunOnceStopsRetryWhenContextCanceled(t *testing.T) {
	dir := t.TempDir()
	blobs := &fakeBlobs{uploadErrs: []error{
		&domain.RateLimitError{Err: errors.New("FLOOD_WAIT_3600"), RetryAfter: time.Hour},
	}}
	svc := NewService(dir, &fakeDB{data: []byte("db")}, blobs, "nimbus-db-backup", 0)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err := svc.RunOnce(ctx)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("RunOnce error = %v, want deadline exceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("retry wait ignored context cancellation: %s", elapsed)
	}
	if got := blobs.uploadAttempts(); got != 1 {
		t.Fatalf("upload attempts = %d, want 1", got)
	}
}

type blockingBlobs struct {
	*fakeBlobs
	started chan struct{}
	release chan struct{}
}

func (b *blockingBlobs) UploadDocument(ctx context.Context, channelID int64, name, caption string, r io.Reader, size int64) (int, error) {
	close(b.started)
	select {
	case <-ctx.Done():
		return 0, ctx.Err()
	case <-b.release:
	}
	return b.fakeBlobs.UploadDocument(ctx, channelID, name, caption, r, size)
}

func TestListStaysResponsiveDuringUpload(t *testing.T) {
	blobs := &blockingBlobs{
		fakeBlobs: &fakeBlobs{},
		started:   make(chan struct{}),
		release:   make(chan struct{}),
	}
	svc := NewService(t.TempDir(), &fakeDB{data: []byte("db")}, blobs, "nimbus-db-backup", 0)
	runDone := make(chan error, 1)
	go func() {
		_, err := svc.RunOnce(context.Background())
		runDone <- err
	}()

	select {
	case <-blobs.started:
	case <-time.After(2 * time.Second):
		t.Fatal("upload did not start")
	}

	listDone := make(chan error, 1)
	go func() {
		_, err := svc.List()
		listDone <- err
	}()
	select {
	case err := <-listDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("List blocked while an upload was in progress")
	}

	close(blobs.release)
	if err := <-runDone; err != nil {
		t.Fatal(err)
	}
}

func waitForBackupStatus(t *testing.T, svc *Service, check func(Status) bool) Status {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		st := svc.Status()
		if check(st) {
			return st
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("backup status condition not met: %+v", svc.Status())
	return Status{}
}

func TestStartRunsInBackgroundAndCoalescesTriggers(t *testing.T) {
	blobs := &blockingBlobs{
		fakeBlobs: &fakeBlobs{},
		started:   make(chan struct{}),
		release:   make(chan struct{}),
	}
	svc := NewService(t.TempDir(), &fakeDB{data: []byte("db")}, blobs, "nimbus-db-backup", 0)

	st, started, err := svc.Start(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !started || !st.Running || st.StartedAt.IsZero() {
		t.Fatalf("first Start = %+v, started=%v", st, started)
	}
	select {
	case <-blobs.started:
	case <-time.After(2 * time.Second):
		t.Fatal("background upload did not start")
	}

	st, started, err = svc.Start(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if started || !st.Running {
		t.Fatalf("second Start = %+v, started=%v", st, started)
	}

	close(blobs.release)
	st = waitForBackupStatus(t, svc, func(st Status) bool { return !st.Running && st.LastEntry != nil })
	if st.LastError != "" {
		t.Fatalf("unexpected last error: %q", st.LastError)
	}
	if got := blobs.uploadAttempts(); got != 1 {
		t.Fatalf("upload attempts = %d, want 1", got)
	}
	indexed, err := svc.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(indexed) != 1 || indexed[0].Name != st.LastEntry.Name {
		t.Fatalf("index = %+v, last entry = %+v", indexed, st.LastEntry)
	}
}

func TestStartSurvivesCanceledContext(t *testing.T) {
	blobs := &fakeBlobs{}
	svc := NewService(t.TempDir(), &fakeDB{data: []byte("db")}, blobs, "nimbus-db-backup", 0)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, started, err := svc.Start(ctx); err != nil || !started {
		t.Fatalf("Start = started %v, err %v", started, err)
	}
	st := waitForBackupStatus(t, svc, func(st Status) bool { return !st.Running && st.LastEntry != nil })
	if st.LastError != "" {
		t.Fatalf("last error = %q", st.LastError)
	}
	if got := blobs.uploadAttempts(); got != 1 {
		t.Fatalf("upload attempts = %d, want 1", got)
	}
}

func TestStartRecordsFailureStatus(t *testing.T) {
	blobs := &fakeBlobs{uploadErr: errors.New("document rejected")}
	svc := NewService(t.TempDir(), &fakeDB{data: []byte("db")}, blobs, "nimbus-db-backup", 0)

	if _, started, err := svc.Start(context.Background()); err != nil || !started {
		t.Fatalf("Start = started %v, err %v", started, err)
	}
	st := waitForBackupStatus(t, svc, func(st Status) bool { return !st.Running && st.LastError != "" })
	if !strings.Contains(st.LastError, "document rejected") {
		t.Fatalf("last error = %q", st.LastError)
	}
	if st.LastEntry != nil {
		t.Fatalf("unexpected last entry: %+v", st.LastEntry)
	}
}

func TestRunOnceIfIdleRejectsWhileRunning(t *testing.T) {
	blobs := &blockingBlobs{
		fakeBlobs: &fakeBlobs{},
		started:   make(chan struct{}),
		release:   make(chan struct{}),
	}
	svc := NewService(t.TempDir(), &fakeDB{data: []byte("db")}, blobs, "nimbus-db-backup", 0)
	runDone := make(chan error, 1)
	go func() {
		_, err := svc.RunOnce(context.Background())
		runDone <- err
	}()
	select {
	case <-blobs.started:
	case <-time.After(2 * time.Second):
		t.Fatal("upload did not start")
	}
	if _, err := svc.RunOnceIfIdle(context.Background()); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("RunOnceIfIdle error = %v, want ErrAlreadyRunning", err)
	}
	close(blobs.release)
	if err := <-runDone; err != nil {
		t.Fatal(err)
	}
}

func TestRunOnceHasBoundedRunTimeout(t *testing.T) {
	blobs := &blockingBlobs{
		fakeBlobs: &fakeBlobs{},
		started:   make(chan struct{}),
		release:   make(chan struct{}),
	}
	svc := NewService(t.TempDir(), &fakeDB{data: []byte("db")}, blobs, "nimbus-db-backup", 0)
	svc.timeout = 40 * time.Millisecond

	_, err := svc.RunOnce(context.Background())
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("RunOnce error = %v, want deadline exceeded", err)
	}
	close(blobs.release)
}
