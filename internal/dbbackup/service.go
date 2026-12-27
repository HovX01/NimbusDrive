package dbbackup

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/vrc/nimbus/internal/domain"
	"github.com/vrc/nimbus/internal/encryption"
)

const (
	defaultPrefix     = "nimbus-db-backup"
	maxUploadAttempts = 5
	defaultRunTimeout = 2 * time.Hour
)

// DatabaseSource creates a consistent SQLite snapshot at path.
type DatabaseSource interface {
	SnapshotToFile(ctx context.Context, path string) error
}

// Entry is one database backup stored in the Telegram channel.
type Entry struct {
	Name      string    `json:"name"`
	MessageID int       `json:"message_id"`
	ChannelID int64     `json:"channel_id"`
	Size      int64     `json:"size"`
	SHA256    string    `json:"sha256"`
	Encrypted bool      `json:"encrypted,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

type indexFile struct {
	Backups []Entry `json:"backups"`
}

// Service snapshots the metadata database and uploads it as one named
// Telegram document. Database backups are deliberately named so they are easy
// to find in the channel.
type Service struct {
	dataDir    string
	db         DatabaseSource
	blobs      domain.BlobStore
	prefix     string
	keep       int
	encryption *encryption.Encryptor
	now        func() time.Time
	timeout    time.Duration

	// mu serializes backup runs; indexMu only guards the small local index so
	// List()/status checks stay responsive while a long upload is running.
	mu      sync.Mutex
	indexMu sync.Mutex
}

// NewService builds a Telegram database backup service. When an encryptor is
// supplied, snapshots are wrapped in the AES-256-GCM envelope before upload.
func NewService(dataDir string, db DatabaseSource, blobs domain.BlobStore, prefix string, keep int, encryptors ...*encryption.Encryptor) *Service {
	if keep < 0 {
		keep = 0
	}
	var enc *encryption.Encryptor
	if len(encryptors) > 0 {
		enc = encryptors[0]
	}
	return &Service{
		dataDir:    dataDir,
		db:         db,
		blobs:      blobs,
		prefix:     sanitizePrefix(prefix),
		keep:       keep,
		encryption: enc,
		now:        time.Now,
		timeout:    defaultRunTimeout,
	}
}

func (s *Service) runContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if s.timeout > 0 {
		return context.WithTimeout(ctx, s.timeout)
	}
	return context.WithCancel(ctx)
}

func (s *Service) Enabled() bool {
	return s != nil && s.db != nil && s.blobs != nil
}

// RunOnce creates a snapshot, uploads it, records it in the local index, and
// prunes old backups when keep > 0. It is safe to call concurrently.
func (s *Service) RunOnce(ctx context.Context) (Entry, error) {
	return s.RunOnceWithCaption(ctx, "")
}

// RunOnceWithCaption is RunOnce with an extra caption line. Maintenance jobs
// use it to attach their report to the database snapshot.
func (s *Service) RunOnceWithCaption(ctx context.Context, note string) (Entry, error) {
	if !s.Enabled() {
		return Entry{}, fmt.Errorf("%w: telegram database backup not configured", domain.ErrNotConfigured)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	runCtx, cancel := s.runContext(ctx)
	defer cancel()
	return s.runLocked(runCtx, note)
}

// RunOnceIfDue uploads a snapshot only when the newest indexed backup is older
// than interval. The check and upload share the service lock, so a concurrent
// retention or manual backup is not duplicated. interval <= 0 disables the run.
func (s *Service) RunOnceIfDue(ctx context.Context, interval time.Duration) (Entry, bool, error) {
	if !s.Enabled() {
		return Entry{}, false, fmt.Errorf("%w: telegram database backup not configured", domain.ErrNotConfigured)
	}
	if interval <= 0 {
		return Entry{}, false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	s.indexMu.Lock()
	idx, err := s.loadIndex()
	s.indexMu.Unlock()
	if err == nil && newestBackup(idx.Backups).Add(interval).After(s.now()) {
		return Entry{}, false, nil
	}
	runCtx, cancel := s.runContext(ctx)
	defer cancel()
	entry, err := s.runLocked(runCtx, "")
	return entry, err == nil, err
}

func (s *Service) runLocked(ctx context.Context, note string) (Entry, error) {
	started := time.Now()
	if err := ctx.Err(); err != nil {
		return Entry{}, err
	}
	channelID, err := s.blobs.EnsureStorageChannel(ctx)
	if err != nil {
		return Entry{}, fmt.Errorf("ensure storage channel: %w", err)
	}
	if err := os.MkdirAll(s.dataDir, 0o700); err != nil {
		return Entry{}, fmt.Errorf("backup dir: %w", err)
	}
	tmpPath := filepath.Join(s.dataDir, "db-backup-"+uuid.NewString()+".sqlite")
	defer os.Remove(tmpPath)

	snapshotStart := time.Now()
	if err := s.db.SnapshotToFile(ctx, tmpPath); err != nil {
		return Entry{}, fmt.Errorf("snapshot database: %w", err)
	}
	log.Printf("db backup: snapshot created in %s", time.Since(snapshotStart).Round(time.Millisecond))
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		return Entry{}, fmt.Errorf("chmod snapshot: %w", err)
	}
	encrypted := s.encryption != nil
	if encrypted {
		encryptStart := time.Now()
		if err := s.encryption.EncryptFile(tmpPath, tmpPath); err != nil {
			return Entry{}, fmt.Errorf("encrypt snapshot: %w", err)
		}
		log.Printf("db backup: snapshot encrypted in %s", time.Since(encryptStart).Round(time.Millisecond))
	}
	hashStart := time.Now()
	sum, size, err := hashFile(tmpPath)
	if err != nil {
		return Entry{}, err
	}
	log.Printf("db backup: hashed %d bytes in %s", size, time.Since(hashStart).Round(time.Millisecond))

	created := s.now().UTC()
	suffix, err := randomSuffix()
	if err != nil {
		return Entry{}, err
	}
	ext := ".sqlite"
	if encrypted {
		ext = ".sqlite.enc"
	}
	name := fmt.Sprintf("%s-%s-%s%s", s.prefix, created.Format("20060102T150405Z"), suffix, ext)
	caption := fmt.Sprintf("Nimbus database backup | %s | %d bytes | sha256:%s", created.Format(time.RFC3339), size, sum)
	if encrypted {
		caption += " | AES-256-GCM encrypted"
	}
	if note = strings.TrimSpace(note); note != "" {
		caption += "\n" + note
	}

	uploadStart := time.Now()
	messageID, err := s.uploadWithRetry(ctx, channelID, name, caption, tmpPath, size)
	if err != nil {
		return Entry{}, fmt.Errorf("upload database backup: %w", err)
	}
	log.Printf("db backup: uploaded %s (%d bytes) in %s", name, size, time.Since(uploadStart).Round(time.Millisecond))

	entry := Entry{
		Name:      name,
		MessageID: messageID,
		ChannelID: channelID,
		Size:      size,
		SHA256:    sum,
		Encrypted: encrypted,
		CreatedAt: created,
	}
	if err := s.record(entry); err != nil {
		log.Printf("db backup: index update failed for %s: %v", name, err)
	}
	s.prune(ctx)
	log.Printf("db backup: %s completed in %s", name, time.Since(started).Round(time.Millisecond))
	return entry, nil
}

// uploadWithRetry retries only explicit provider rate limits; the temp
// snapshot is reopened so each attempt streams the complete file again.
func (s *Service) uploadWithRetry(ctx context.Context, channelID int64, name, caption, path string, size int64) (int, error) {
	for attempt := 1; attempt <= maxUploadAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		f, err := os.Open(path)
		if err != nil {
			return 0, fmt.Errorf("open snapshot: %w", err)
		}
		messageID, uploadErr := s.blobs.UploadDocument(ctx, channelID, name, caption, f, size)
		_ = f.Close()
		if uploadErr == nil {
			return messageID, nil
		}
		var limited *domain.RateLimitError
		if !errors.As(uploadErr, &limited) {
			return 0, uploadErr
		}
		if attempt == maxUploadAttempts {
			return 0, uploadErr
		}
		delay := limited.RetryAfter
		if delay <= 0 {
			delay = time.Second
		}
		log.Printf("db backup: upload rate limited, retrying in %s (attempt %d/%d): %v", delay, attempt+1, maxUploadAttempts, uploadErr)
		if err := waitContext(ctx, delay); err != nil {
			return 0, err
		}
	}
	return 0, errors.New("upload database backup: retry attempts exhausted")
}

func waitContext(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// List returns the local backup index, oldest first. The index is a
// convenience for pruning and verification; the Telegram messages remain the
// source of truth if it is lost.
func (s *Service) List() ([]Entry, error) {
	if s == nil {
		return nil, fmt.Errorf("%w: telegram database backup not configured", domain.ErrNotConfigured)
	}
	s.indexMu.Lock()
	defer s.indexMu.Unlock()
	idx, err := s.loadIndex()
	if err != nil {
		return nil, err
	}
	if idx.Backups == nil {
		return []Entry{}, nil
	}
	return append([]Entry(nil), idx.Backups...), nil
}

func (s *Service) record(entry Entry) error {
	s.indexMu.Lock()
	defer s.indexMu.Unlock()
	idx, err := s.loadIndex()
	if err != nil {
		return err
	}
	idx.Backups = append(idx.Backups, entry)
	return s.saveIndex(idx)
}

func newestBackup(entries []Entry) time.Time {
	var newest time.Time
	for _, entry := range entries {
		if entry.CreatedAt.After(newest) {
			newest = entry.CreatedAt
		}
	}
	return newest
}

func (s *Service) prune(ctx context.Context) {
	if s.keep <= 0 {
		return
	}
	s.indexMu.Lock()
	idx, err := s.loadIndex()
	s.indexMu.Unlock()
	if err != nil {
		log.Printf("db backup: load index for prune: %v", err)
		return
	}
	sort.Slice(idx.Backups, func(i, j int) bool {
		return idx.Backups[i].CreatedAt.Before(idx.Backups[j].CreatedAt)
	})
	changed := false
	for len(idx.Backups) > s.keep {
		oldest := idx.Backups[0]
		if err := s.blobs.DeleteMessages(ctx, oldest.ChannelID, []int{oldest.MessageID}); err != nil {
			log.Printf("db backup: prune %s: %v", oldest.Name, err)
			break
		}
		log.Printf("db backup: pruned %s (message %d)", oldest.Name, oldest.MessageID)
		idx.Backups = idx.Backups[1:]
		changed = true
	}
	if changed {
		s.indexMu.Lock()
		err := s.saveIndex(idx)
		s.indexMu.Unlock()
		if err != nil {
			log.Printf("db backup: save pruned index: %v", err)
		}
	}
}

func (s *Service) indexPath() string {
	return filepath.Join(s.dataDir, "db-backup-index.json")
}

func (s *Service) loadIndex() (indexFile, error) {
	var idx indexFile
	b, err := os.ReadFile(s.indexPath())
	if os.IsNotExist(err) {
		return idx, nil
	}
	if err != nil {
		return idx, err
	}
	if err := json.Unmarshal(b, &idx); err != nil {
		return idx, err
	}
	return idx, nil
}

func (s *Service) saveIndex(idx indexFile) error {
	b, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.indexPath() + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.indexPath())
}

func hashFile(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func randomSuffix() (string, error) {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("random backup suffix: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

func sanitizePrefix(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	for _, r := range raw {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		}
	}
	out := strings.Trim(b.String(), "-_")
	if out == "" {
		return defaultPrefix
	}
	if len(out) > 80 {
		out = out[:80]
	}
	return out
}
