package httpserver

import (
	"log"
	"net/http"

	"github.com/vrc/nimbus/internal/domain"
)

// runTrashRetention triggers the configured metadata cleanup. Files in
// Telegram are kept; only database rows are removed after the pre-cleanup
// snapshot is uploaded.
func (s *Server) runTrashRetention(w http.ResponseWriter, r *http.Request) {
	if s.svc.Maintenance == nil {
		writeErr(w, domain.ErrNotConfigured)
		return
	}
	days := s.svc.TrashRetentionDays
	if days <= 0 {
		days = 30
	}
	report, err := s.svc.RunTrashRetention(r.Context(), days)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, report)
}

func (s *Server) localCompact(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackBackupRequest(r) && !secureEqual(s.svc.BackupSecret, r.Header.Get("X-Nimbus-Backup")) {
		writeErr(w, domain.ErrUnauthorized)
		return
	}
	s.compactDatabase(w, r)
}

// compactDatabase flushes FTS deletes and returns freed SQLite pages to disk.
func (s *Server) compactDatabase(w http.ResponseWriter, r *http.Request) {
	before, after, err := s.svc.CompactDatabase(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	log.Printf("database compaction: %d -> %d bytes (reclaimed %d)", before, after, before-after)
	writeJSON(w, http.StatusOK, map[string]any{
		"status":          "compacted",
		"db_bytes_before": before,
		"db_bytes_after":  after,
		"reclaimed":       before - after,
	})
}
