package httpserver

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/vrc/nimbus/internal/domain"
	"github.com/vrc/nimbus/internal/encryption"
)

const maxDatabaseImportBytes = 512 << 20

func (s *Server) importDatabase(w http.ResponseWriter, r *http.Request) {
	if s.svc.DBImport == nil {
		writeErr(w, fmt.Errorf("%w: database import is not available", domain.ErrNotConfigured))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxDatabaseImportBytes)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeErr(w, fmt.Errorf("%w: upload a Nimbus .sqlite or .sqlite.enc backup (max 512 MiB)", domain.ErrValidation))
		return
	}
	file, _, err := r.FormFile("file")
	if err != nil {
		writeErr(w, fmt.Errorf("%w: choose a .sqlite or .sqlite.enc backup to import", domain.ErrValidation))
		return
	}
	defer file.Close()

	dir := filepath.Join(s.svc.DataDir, "imports")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		writeErr(w, err)
		return
	}
	tmp, err := os.CreateTemp(dir, "import-*.sqlite")
	if err != nil {
		writeErr(w, err)
		return
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	defer tmp.Close()

	n, err := io.Copy(tmp, io.LimitReader(file, maxDatabaseImportBytes+1))
	if err != nil {
		writeErr(w, err)
		return
	}
	if n > maxDatabaseImportBytes {
		writeErr(w, fmt.Errorf("%w: backup is larger than 512 MiB", domain.ErrValidation))
		return
	}
	if err := tmp.Close(); err != nil {
		writeErr(w, err)
		return
	}

	encrypted, err := encryption.IsEncryptedFile(tmpName)
	if err != nil {
		writeErr(w, err)
		return
	}
	if encrypted {
		if s.svc.Encryption == nil {
			writeErr(w, fmt.Errorf("%w: backup is encrypted; set NIMBUS_ENCRYPTION_KEY to import it", domain.ErrValidation))
			return
		}
		if err := s.svc.Encryption.DecryptFile(tmpName, tmpName); err != nil {
			writeErr(w, fmt.Errorf("%w: decrypt backup: %v", domain.ErrValidation, err))
			return
		}
	}

	snapshotDir := filepath.Join(s.svc.DataDir, "import-backups")
	if err := os.MkdirAll(snapshotDir, 0o700); err != nil {
		writeErr(w, err)
		return
	}
	snapshotPath := filepath.Join(snapshotDir, "pre-import-"+time.Now().UTC().Format("20060102T150405.000000000Z")+".sqlite")
	if err := s.svc.DBImport.SnapshotToFile(r.Context(), snapshotPath); err != nil {
		writeErr(w, fmt.Errorf("create pre-import safety copy: %w", err))
		return
	}

	var summary domain.ImportSummary
	if r.FormValue("mode") == "restore_deleted" {
		summary, err = s.svc.DBImport.RestoreDeletedDatabase(r.Context(), tmpName)
	} else {
		summary, err = s.svc.DBImport.MergeDatabase(r.Context(), tmpName)
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, summary)
}
