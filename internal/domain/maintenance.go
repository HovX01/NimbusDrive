package domain

import (
	"context"
	"time"
)

// TrashStats summarizes one trash subtree.
type TrashStats struct {
	Files   int64 `json:"files"`
	Folders int64 `json:"folders"`
	Bytes   int64 `json:"bytes"`
}

// TrashRetentionReport is one completed trash cleanup.
type TrashRetentionReport struct {
	ID              string    `json:"-"`
	RanAt           time.Time `json:"ran_at"`
	Days            int       `json:"days"`
	Files           int64     `json:"files"`
	Folders         int64     `json:"folders"`
	Bytes           int64     `json:"bytes"`
	DBBytesBefore   int64     `json:"db_bytes_before"`
	DBBytesAfter    int64     `json:"db_bytes_after"`
	BackupChannelID int64     `json:"backup_channel_id,omitempty"`
	BackupMessageID int       `json:"backup_message_id,omitempty"`
	BlobsKept       bool      `json:"blobs_kept"`
	Note            string    `json:"note,omitempty"`
}

// MaintenanceRepository stores retention bookkeeping and reclaims SQLite space.
type MaintenanceRepository interface {
	DatabaseBytes(ctx context.Context) (int64, error)
	ExpiredTrashRoots(ctx context.Context, before time.Time, limit int) ([]Node, error)
	TrashSubtreeStats(ctx context.Context, id string) (TrashStats, error)
	SaveTrashRetentionReport(ctx context.Context, report TrashRetentionReport) error
	LastTrashRetentionReport(ctx context.Context) (TrashRetentionReport, error)
	Compact(ctx context.Context) error
}
