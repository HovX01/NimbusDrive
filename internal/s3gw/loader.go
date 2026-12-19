package s3gw

import (
	"os"
	"sync"
	"sync/atomic"
)

type credentialSnapshot struct {
	info  os.FileInfo
	cfg   Config
	creds map[string]Credential
}

// CredentialLoader caches the persisted s3gw.json credentials in memory while
// noticing credential changes (add/delete/rotate, including atomic rewrites)
// by comparing the file identity on each request. The old approach re-read and
// re-parsed the file for every S3/WebDAV request, which becomes a hot-path
// bottleneck under load.
type CredentialLoader struct {
	dataDir     string
	enabledSeed bool
	region      string

	reloadMu sync.Mutex // serializes slow-path reloads
	snapshot atomic.Pointer[credentialSnapshot]
}

// NewCredentialLoader returns a loader for <dataDir>/s3gw.json. enabledSeed
// and region are used only when the file does not exist yet, matching Load.
func NewCredentialLoader(dataDir string, enabledSeed bool, region string) *CredentialLoader {
	return &CredentialLoader{dataDir: dataDir, enabledSeed: enabledSeed, region: region}
}

// Load returns the current gateway config, reusing the cached copy when the
// config file has not changed.
func (l *CredentialLoader) Load() (Config, error) {
	cfg, _, err := l.refresh()
	return cfg, err
}

// Authenticate validates a Basic-auth access key/secret pair against the
// cached credential map. It returns a load error separately so callers can
// distinguish a broken config (500) from bad credentials (401).
func (l *CredentialLoader) Authenticate(accessKey, secretKey string) (Credential, bool, error) {
	_, creds, err := l.refresh()
	if err != nil {
		return Credential{}, false, err
	}
	cred, ok := creds[accessKey]
	if !ok {
		// Keep the rejection path roughly comparable for unknown keys.
		constantTimeEqual(accessKey, secretKey)
		return Credential{}, false, nil
	}
	if !constantTimeEqual(cred.SecretKey, secretKey) {
		return Credential{}, false, nil
	}
	return cred, true, nil
}

func (l *CredentialLoader) refresh() (Config, map[string]Credential, error) {
	path := configPath(l.dataDir)
	fi, statErr := os.Stat(path)
	if statErr == nil {
		if snap := l.snapshot.Load(); snap != nil && sameConfigFile(snap.info, fi) {
			return snap.cfg, snap.creds, nil
		}
	}

	l.reloadMu.Lock()
	defer l.reloadMu.Unlock()
	// Re-check under the write lock: another request may have refreshed while
	// this one waited.
	fi, statErr = os.Stat(path)
	if statErr == nil {
		if snap := l.snapshot.Load(); snap != nil && sameConfigFile(snap.info, fi) {
			return snap.cfg, snap.creds, nil
		}
	}
	cfg, err := Load(l.dataDir, l.enabledSeed, l.region)
	if err != nil {
		return Config{}, nil, err
	}
	creds := make(map[string]Credential, len(cfg.Credentials))
	for _, cred := range cfg.Credentials {
		if cred.AccessKey != "" {
			creds[cred.AccessKey] = cred
		}
	}
	if len(creds) == 0 && cfg.AccessKey != "" {
		primary := cfg.Primary()
		creds[primary.AccessKey] = primary
	}
	snap := &credentialSnapshot{cfg: cfg, creds: creds}
	if fi, err := os.Stat(path); err == nil {
		snap.info = fi
	}
	// Publish last. When the config file could not be observed (rare: Load
	// generated it but stat raced/failed), snap.info stays nil so the next
	// request reloads instead of trusting a snapshot without file identity.
	l.snapshot.Store(snap)
	return cfg, creds, nil
}

// sameConfigFile reports whether fi still identifies the config file version
// that was cached. os.SameFile catches atomic rename persistence even if the
// replacement happens to have the same size and timestamp.
func sameConfigFile(cached, fi os.FileInfo) bool {
	return cached != nil && fi != nil &&
		cached.Size() == fi.Size() &&
		cached.ModTime().Equal(fi.ModTime()) &&
		os.SameFile(cached, fi)
}

// constantTimeEqual compares two strings without allocating byte slices.
func constantTimeEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	var diff byte
	for i := 0; i < len(a); i++ {
		diff |= a[i] ^ b[i]
	}
	return diff == 0
}
