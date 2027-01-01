package sqlite

import (
	"errors"
	"fmt"

	"github.com/vrc/nimbus/internal/secret"
)

func sealStoredSecret(c *secret.Cipher, value string) (string, error) {
	if value == "" {
		return "", nil
	}
	if c == nil {
		return "", errors.New("secret cipher is not configured")
	}
	return c.SealString(value)
}

func openStoredSecret(c *secret.Cipher, value string) (string, error) {
	if value == "" {
		return "", nil
	}
	if c == nil {
		if secret.IsSealedString(value) {
			return "", fmt.Errorf("%w: encrypted value cannot be read without a secret key", secret.ErrDecrypt)
		}
		return value, nil
	}
	return c.OpenString(value)
}

// migrateStoredSecret transparently encrypts legacy plaintext values and
// re-encrypts fallback-key ciphertext with the current primary key. It reports
// whether the stored value changed.
func migrateStoredSecret(c *secret.Cipher, value string) (string, bool, error) {
	if value == "" {
		return value, false, nil
	}
	if c == nil {
		return "", false, errors.New("secret cipher is not configured")
	}
	if !secret.IsSealedString(value) {
		sealed, err := c.SealString(value)
		if err != nil {
			return "", false, err
		}
		return sealed, sealed != value, nil
	}
	if _, err := c.OpenString(value); err != nil {
		return "", false, err
	}
	updated, err := c.ReencryptString(value)
	if err != nil {
		return "", false, err
	}
	return updated, updated != value, nil
}

// rewrapStoredSecret decrypts (allowing legacy plaintext) and re-encrypts a
// value with this store's cipher, used when importing another database.
func rewrapStoredSecret(c *secret.Cipher, value string) (string, error) {
	plain, err := openStoredSecret(c, value)
	if err != nil {
		return "", err
	}
	if plain == "" {
		return "", nil
	}
	return sealStoredSecret(c, plain)
}
