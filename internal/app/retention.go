package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/vrc/nimbus/internal/domain"
)

// RunTrashRetention deletes metadata for trash items older than days while
// keeping their Telegram messages. A database snapshot is uploaded before any
// row is removed, so the deleted entries can be merged back into Trash.
func (s *Services) RunTrashRetention(ctx context.Context, days int) (domain.TrashRetentionReport, error) {
	if days <= 0 {
		days = 30
	}
	if s.Nodes == nil || s.Maintenance == nil {
		return domain.TrashRetentionReport{}, domain.ErrNotConfigured
	}
	s.retentionMu.Lock()
	defer s.retentionMu.Unlock()

	report := domain.TrashRetentionReport{
		RanAt:     time.Now().UTC(),
		Days:      days,
		BlobsKept: true,
	}
	before := report.RanAt.AddDate(0, 0, -days)
	roots, err := s.Maintenance.ExpiredTrashRoots(ctx, before, 5000)
	if err != nil {
		return report, err
	}
	if len(roots) == 0 {
		report.Note = fmt.Sprintf("No trash older than %d days.", days)
		if err := s.Maintenance.SaveTrashRetentionReport(ctx, report); err != nil {
			return report, err
		}
		log.Printf("trash retention: nothing older than %d days", days)
		return report, nil
	}

	for _, root := range roots {
		st, err := s.Maintenance.TrashSubtreeStats(ctx, root.ID)
		if err != nil {
			return report, err
		}
		report.Files += st.Files
		report.Folders += st.Folders
		report.Bytes += st.Bytes
	}

	if s.DBBackup == nil || !s.DBBackup.Enabled() {
		return report, fmt.Errorf("%w: trash retention needs Telegram database backups (NIMBUS_DB_BACKUP_ENABLED=true); nothing was deleted", domain.ErrNotConfigured)
	}
	if report.DBBytesBefore, err = s.Maintenance.DatabaseBytes(ctx); err != nil {
		return report, err
	}

	note := fmt.Sprintf(
		"Trash retention | %d days | %d files | %d folders | %s logical | DB %s before cleanup | Telegram files kept\n"+
			"Restore: Settings → Import old database → Restore trashed items.",
		days, report.Files, report.Folders, humanBytes(report.Bytes), humanBytes(report.DBBytesBefore),
	)
	entry, err := s.DBBackup.RunOnceWithCaption(ctx, note)
	if err != nil {
		return report, fmt.Errorf("pre-cleanup backup failed, nothing was deleted: %w", err)
	}
	report.BackupChannelID = entry.ChannelID
	report.BackupMessageID = entry.MessageID

	deletedRoots := 0
	for _, root := range roots {
		if err := s.purgeTrashMetadata(ctx, root.ID); err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				continue
			}
			return report, fmt.Errorf("purge trash metadata: %w", err)
		}
		deletedRoots++
	}

	if err := s.Maintenance.Compact(ctx); err != nil {
		// The rows are already gone; report the compaction problem but keep the
		// run successful so the report is still persisted.
		log.Printf("trash retention: compact database: %v", err)
		report.Note = "Deleted metadata, but database compaction failed: " + err.Error()
	}
	if report.DBBytesAfter, err = s.Maintenance.DatabaseBytes(ctx); err != nil {
		return report, err
	}

	summary := fmt.Sprintf("Removed metadata for %d trash items (%d roots): %d files, %d folders, %s; Telegram files kept; DB %s → %s",
		report.Files+report.Folders, deletedRoots, report.Files, report.Folders,
		humanBytes(report.Bytes), humanBytes(report.DBBytesBefore), humanBytes(report.DBBytesAfter))
	if report.Note != "" {
		report.Note = summary + "\n" + report.Note
	} else {
		report.Note = summary
	}
	if err := s.Maintenance.SaveTrashRetentionReport(ctx, report); err != nil {
		return report, err
	}
	log.Printf("trash retention: %s (backup message %d)", summary, report.BackupMessageID)
	return report, nil
}

// CompactDatabase returns free SQLite pages to disk. It shares the retention
// mutex so a manual vacuum cannot overlap a trash cleanup.
func (s *Services) CompactDatabase(ctx context.Context) (before, after int64, err error) {
	if s.Maintenance == nil {
		return 0, 0, domain.ErrNotConfigured
	}
	s.retentionMu.Lock()
	defer s.retentionMu.Unlock()
	if before, err = s.Maintenance.DatabaseBytes(ctx); err != nil {
		return 0, 0, err
	}
	if err = s.Maintenance.Compact(ctx); err != nil {
		return before, 0, err
	}
	after, err = s.Maintenance.DatabaseBytes(ctx)
	return before, after, err
}

// purgeTrashMetadata deletes database rows for a trashed subtree but leaves
// the Telegram messages untouched.
func (s *Services) purgeTrashMetadata(ctx context.Context, id string) error {
	node, err := s.Nodes.GetDeleted(ctx, id)
	if err != nil {
		return err
	}
	if node.Type == domain.NodeFolder {
		children, err := s.Nodes.ListDeletedChildren(ctx, id)
		if err != nil {
			return err
		}
		for _, child := range children {
			if err := s.purgeTrashMetadata(ctx, child.ID); err != nil {
				return err
			}
		}
	} else {
		if s.Parts != nil {
			if err := s.Parts.DeleteByFile(ctx, id); err != nil {
				return err
			}
		}
		s.removeThumb(id)
		s.removeMediaCache(id)
	}
	return s.hardDeleteNode(ctx, id)
}
