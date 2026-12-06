package app

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/vrc/nimbus/internal/dbbackup"
	"github.com/vrc/nimbus/internal/domain"
)

type retentionNodes struct {
	domain.NodeRepository
	nodes         map[string]domain.Node
	children      map[string][]domain.Node
	snapshotReady *bool
	deleted       []string
}

func (n *retentionNodes) GetDeleted(_ context.Context, id string) (domain.Node, error) {
	node, ok := n.nodes[id]
	if !ok {
		return domain.Node{}, domain.ErrNotFound
	}
	return node, nil
}

func (n *retentionNodes) ListDeletedChildren(_ context.Context, parentID string) ([]domain.Node, error) {
	return n.children[parentID], nil
}

func (n *retentionNodes) HardDelete(_ context.Context, id string) error {
	if n.snapshotReady == nil || !*n.snapshotReady {
		return errors.New("row deleted before the pre-cleanup snapshot")
	}
	n.deleted = append(n.deleted, id)
	return nil
}

type retentionParts struct {
	domain.PartRepository
	deleted []string
}

func (p *retentionParts) DeleteByFile(_ context.Context, fileID string) error {
	p.deleted = append(p.deleted, fileID)
	return nil
}

type retentionShares struct {
	domain.ShareRepository
	deleted []string
}

func (s *retentionShares) DeleteByNode(_ context.Context, nodeID string) error {
	s.deleted = append(s.deleted, nodeID)
	return nil
}

type retentionMaintenance struct {
	roots      []domain.Node
	stats      domain.TrashStats
	sizes      []int64
	saved      []domain.TrashRetentionReport
	compacted  bool
	lastReport domain.TrashRetentionReport
}

func (m *retentionMaintenance) DatabaseBytes(context.Context) (int64, error) {
	if len(m.sizes) == 0 {
		return 0, nil
	}
	size := m.sizes[0]
	m.sizes = m.sizes[1:]
	return size, nil
}

func (m *retentionMaintenance) ExpiredTrashRoots(context.Context, time.Time, int) ([]domain.Node, error) {
	return m.roots, nil
}

func (m *retentionMaintenance) TrashSubtreeStats(context.Context, string) (domain.TrashStats, error) {
	return m.stats, nil
}

func (m *retentionMaintenance) SaveTrashRetentionReport(_ context.Context, report domain.TrashRetentionReport) error {
	m.saved = append(m.saved, report)
	return nil
}

func (m *retentionMaintenance) LastTrashRetentionReport(context.Context) (domain.TrashRetentionReport, error) {
	if m.lastReport.RanAt.IsZero() {
		return domain.TrashRetentionReport{}, domain.ErrNotFound
	}
	return m.lastReport, nil
}

func (m *retentionMaintenance) Compact(context.Context) error {
	m.compacted = true
	return nil
}

type retentionDB struct {
	ready *bool
	err   error
}

func (d *retentionDB) SnapshotToFile(_ context.Context, path string) error {
	if d.err != nil {
		return d.err
	}
	*d.ready = true
	return os.WriteFile(path, []byte("sqlite snapshot"), 0o600)
}

type retentionBlobs struct {
	domain.BlobStore
	uploadErr error
	deleted   []int
	caption   string
	name      string
}

func (b *retentionBlobs) EnsureStorageChannel(context.Context) (int64, error) {
	return 42, nil
}

func (b *retentionBlobs) UploadDocument(_ context.Context, _ int64, name, caption string, r io.Reader, _ int64) (int, error) {
	if b.uploadErr != nil {
		return 0, b.uploadErr
	}
	if _, err := io.Copy(io.Discard, r); err != nil {
		return 0, err
	}
	b.name, b.caption = name, caption
	return 99, nil
}

func (b *retentionBlobs) DeleteMessages(_ context.Context, _ int64, ids []int) error {
	b.deleted = append(b.deleted, ids...)
	return nil
}

func retentionServices(t *testing.T, nodes *retentionNodes, parts *retentionParts, shares *retentionShares, db *retentionDB, maintenance *retentionMaintenance, blobs *retentionBlobs) *Services {
	t.Helper()
	dir := t.TempDir()
	return &Services{
		Nodes:       nodes,
		Parts:       parts,
		Shares:      shares,
		DataDir:     dir,
		Maintenance: maintenance,
		DBBackup:    dbbackup.NewService(dir, db, blobs, "test", 0),
	}
}

func retentionFixture(ready *bool) (*retentionNodes, *retentionParts, *retentionShares, *retentionDB, *retentionMaintenance, *retentionBlobs) {
	folder := domain.Node{ID: "old-folder", Name: "Old", Type: domain.NodeFolder, Status: domain.StatusDeleted}
	file := domain.Node{ID: "old-file", Name: "gone.bin", Type: domain.NodeFile, Status: domain.StatusDeleted, Size: 5}
	nodes := &retentionNodes{
		nodes:         map[string]domain.Node{"old-folder": folder, "old-file": file},
		children:      map[string][]domain.Node{"old-folder": {file}},
		snapshotReady: ready,
	}
	parts := &retentionParts{}
	shares := &retentionShares{}
	db := &retentionDB{ready: ready}
	maintenance := &retentionMaintenance{
		roots: []domain.Node{folder},
		stats: domain.TrashStats{Files: 1, Folders: 1, Bytes: 5},
		sizes: []int64{1000, 900},
	}
	blobs := &retentionBlobs{}
	return nodes, parts, shares, db, maintenance, blobs
}

func TestRunTrashRetentionKeepsBlobsAndBacksUpFirst(t *testing.T) {
	ready := false
	nodes, parts, shares, db, maintenance, blobs := retentionFixture(&ready)
	svc := retentionServices(t, nodes, parts, shares, db, maintenance, blobs)

	report, err := svc.RunTrashRetention(context.Background(), 30)
	if err != nil {
		t.Fatal(err)
	}
	if !ready {
		t.Fatal("metadata was removed before the snapshot completed")
	}
	if report.Files != 1 || report.Folders != 1 || report.Bytes != 5 {
		t.Fatalf("report = %+v", report)
	}
	if report.BackupChannelID != 42 || report.BackupMessageID != 99 || !report.BlobsKept {
		t.Fatalf("backup fields = %+v", report)
	}
	if report.DBBytesBefore != 1000 || report.DBBytesAfter != 900 {
		t.Fatalf("db sizes = %+v", report)
	}
	if !maintenance.compacted {
		t.Fatal("database was not compacted")
	}
	if len(blobs.deleted) != 0 {
		t.Fatalf("telegram messages were deleted: %v", blobs.deleted)
	}
	if !strings.Contains(blobs.caption, "Trash retention") || !strings.Contains(blobs.caption, "Telegram files kept") {
		t.Fatalf("caption = %q", blobs.caption)
	}
	if strings.Join(nodes.deleted, ",") != "old-file,old-folder" {
		t.Fatalf("deleted nodes = %v", nodes.deleted)
	}
	if strings.Join(parts.deleted, ",") != "old-file" || strings.Join(shares.deleted, ",") != "old-file,old-folder" {
		t.Fatalf("parts=%v shares=%v", parts.deleted, shares.deleted)
	}
	if len(maintenance.saved) != 1 || maintenance.saved[0].BackupMessageID != 99 {
		t.Fatalf("saved reports = %+v", maintenance.saved)
	}
}

func TestRunTrashRetentionAbortsWhenBackupFails(t *testing.T) {
	ready := false
	nodes, parts, shares, db, maintenance, blobs := retentionFixture(&ready)
	blobs.uploadErr = errors.New("telegram down")
	svc := retentionServices(t, nodes, parts, shares, db, maintenance, blobs)

	_, err := svc.RunTrashRetention(context.Background(), 30)
	if err == nil || !strings.Contains(err.Error(), "nothing was deleted") {
		t.Fatalf("err = %v", err)
	}
	if len(nodes.deleted) != 0 || len(maintenance.saved) != 0 {
		t.Fatalf("deleted=%v saved=%v", nodes.deleted, maintenance.saved)
	}
	if !strings.Contains(err.Error(), "telegram down") {
		t.Fatalf("backup error was lost: %v", err)
	}
}

func TestRunTrashRetentionRequiresBackupWhenTrashExpires(t *testing.T) {
	ready := false
	nodes, parts, shares, db, maintenance, blobs := retentionFixture(&ready)
	svc := retentionServices(t, nodes, parts, shares, db, maintenance, blobs)
	svc.DBBackup = nil

	_, err := svc.RunTrashRetention(context.Background(), 30)
	if !errors.Is(err, domain.ErrNotConfigured) {
		t.Fatalf("err = %v", err)
	}
	if len(nodes.deleted) != 0 {
		t.Fatalf("deleted = %v", nodes.deleted)
	}
}

func TestRunTrashRetentionEmptyRunNeedsNoBackup(t *testing.T) {
	maintenance := &retentionMaintenance{}
	svc := &Services{
		Nodes:       &retentionNodes{},
		Maintenance: maintenance,
	}
	report, err := svc.RunTrashRetention(context.Background(), 30)
	if err != nil {
		t.Fatal(err)
	}
	if report.Files != 0 || report.Note != "No trash older than 30 days." {
		t.Fatalf("report = %+v", report)
	}
	if len(maintenance.saved) != 1 || maintenance.saved[0].Note == "" {
		t.Fatalf("saved = %+v", maintenance.saved)
	}
}
