package telegram

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/vrc/nimbus/internal/secret"
)

const credsPurpose = "telegram/credentials"

type storedCreds struct {
	APIID   int    `json:"api_id"`
	APIHash string `json:"api_hash"`
}

func (c *Client) credsPath() string {
	return filepath.Join(c.dataDir, "telegram_api.json")
}

func (c *Client) credsCrypto() (*secret.Cipher, error) {
	c.credsOnce.Do(func() {
		if strings.TrimSpace(c.dataDir) == "" {
			c.credsCipherErr = errors.New("telegram credentials: data directory is not configured")
			return
		}
		c.credsCipher, c.credsCipherErr = secret.NewCipher(c.dataDir, credsPurpose)
	})
	return c.credsCipher, c.credsCipherErr
}

func (c *Client) loadStoredCreds() (int, string, bool, error) {
	cipher, err := c.credsCrypto()
	if err != nil {
		return 0, "", false, err
	}
	b, encrypted, err := secret.ReadEncryptedFile(c.credsPath(), cipher)
	if errors.Is(err, os.ErrNotExist) {
		return 0, "", false, nil
	}
	if err != nil {
		return 0, "", false, fmt.Errorf("read telegram api credentials: %w", err)
	}
	if !encrypted {
		if err := secret.WriteEncryptedFile(c.credsPath(), cipher, b, 0o600); err != nil {
			return 0, "", false, fmt.Errorf("encrypt telegram api credentials: %w", err)
		}
	}
	var s storedCreds
	if err := json.Unmarshal(b, &s); err != nil {
		return 0, "", false, fmt.Errorf("parse telegram api credentials: %w", err)
	}
	if s.APIID == 0 || strings.TrimSpace(s.APIHash) == "" {
		return 0, "", false, nil
	}
	return s.APIID, strings.TrimSpace(s.APIHash), true, nil
}

func (c *Client) saveCreds(apiID int, apiHash string) error {
	if apiID <= 0 || strings.TrimSpace(apiHash) == "" {
		return fmt.Errorf("api_id and api_hash are required")
	}
	cipher, err := c.credsCrypto()
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(storedCreds{APIID: apiID, APIHash: strings.TrimSpace(apiHash)}, "", "  ")
	if err != nil {
		return err
	}
	return secret.WriteEncryptedFile(c.credsPath(), cipher, append(b, '\n'), 0o600)
}

func (c *Client) IsConfigured() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.apiID > 0 && c.apiHash != ""
}
