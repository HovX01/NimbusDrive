package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/vrc/nimbus/internal/domain"
	"github.com/vrc/nimbus/internal/secret"
)

const socialCookiePurpose = "social/cookies"

func (s *Services) socialCookieDir() string {
	return filepath.Join(s.DataDir, "social-cookies")
}

func (s *Services) socialCookieCipher() (*secret.Cipher, error) {
	if s == nil || strings.TrimSpace(s.DataDir) == "" {
		return nil, errors.New("social cookies: DATA_DIR is not configured")
	}
	return secret.NewCipher(s.DataDir, socialCookiePurpose)
}

func (s *Services) socialCookiePathForID(provider domain.SocialProvider, id string) (string, bool) {
	id = strings.TrimSpace(id)
	if id == "" || id == "." || id == ".." || strings.ContainsAny(id, `/\`) {
		return "", false
	}
	if s == nil || strings.TrimSpace(s.DataDir) == "" {
		return "", false
	}
	return filepath.Join(s.socialCookieDir(), string(provider)+"-"+id+".txt"), true
}

// MigrateSocialCookieFiles encrypts legacy plaintext cookie files in
// <DATA_DIR>/social-cookies in place. Already-encrypted files are left alone
// (the materializer transparently re-encrypts fallback-key files when read).
func (s *Services) MigrateSocialCookieFiles() error {
	dir := s.socialCookieDir()
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read social cookies: %w", err)
	}
	var cipher *secret.Cipher
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read social cookie %s: %w", path, err)
		}
		if len(data) == 0 || secret.IsEncrypted(data) {
			continue
		}
		if cipher == nil {
			cipher, err = s.socialCookieCipher()
			if err != nil {
				return err
			}
		}
		if err := secret.WriteEncryptedFile(path, cipher, data, 0o600); err != nil {
			return fmt.Errorf("encrypt social cookie %s: %w", path, err)
		}
	}
	return nil
}

// materializeSocialCookie decrypts a stored cookie file to a temporary 0600
// file for a single fetch job and returns a cleanup function. Legacy plaintext
// files are encrypted in place as part of the first read.
func (s *Services) materializeSocialCookie(path string) (string, func(), error) {
	cipher, err := s.socialCookieCipher()
	if err != nil {
		return "", nil, err
	}
	plain, encrypted, err := secret.ReadEncryptedFile(path, cipher)
	if err != nil {
		return "", nil, fmt.Errorf("read social cookie %s: %w", path, err)
	}
	if !encrypted {
		if err := secret.WriteEncryptedFile(path, cipher, plain, 0o600); err != nil {
			return "", nil, fmt.Errorf("encrypt social cookie %s: %w", path, err)
		}
	}
	if len(plain) == 0 {
		return "", nil, fmt.Errorf("social cookie %s is empty", path)
	}
	root := filepath.Join(s.DataDir, "fetch-tmp")
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", nil, err
	}
	dir, err := os.MkdirTemp(root, "cookies-")
	if err != nil {
		return "", nil, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	tmpPath := filepath.Join(dir, "cookies.txt")
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		cleanup()
		return "", nil, err
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		cleanup()
		return "", nil, err
	}
	if _, err := f.Write(plain); err != nil {
		_ = f.Close()
		cleanup()
		return "", nil, err
	}
	if err := f.Close(); err != nil {
		cleanup()
		return "", nil, err
	}
	return tmpPath, cleanup, nil
}
