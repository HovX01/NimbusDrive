package main

import (
	"errors"
	"fmt"

	"github.com/vrc/nimbus/internal/config"
	"github.com/vrc/nimbus/internal/encryption"
)

// runDecryptCommand decrypts a downloaded Nimbus database backup with the
// encryption key from the environment, so manual restore does not need Nimbus
// running or a data directory.
func runDecryptCommand(args []string) error {
	if len(args) != 2 {
		return errors.New("usage: nimbus decrypt <input.sqlite.enc> <output.sqlite>")
	}
	key, err := config.EncryptionKeyFromEnv()
	if err != nil {
		return err
	}
	if len(key) == 0 {
		return errors.New("NIMBUS_ENCRYPTION_KEY is not set")
	}
	enc, err := encryption.New(key)
	if err != nil {
		return err
	}
	encrypted, err := encryption.IsEncryptedFile(args[0])
	if err != nil {
		return err
	}
	if !encrypted {
		return fmt.Errorf("%s is not an encrypted Nimbus database backup", args[0])
	}
	if err := enc.DecryptFile(args[0], args[1]); err != nil {
		return fmt.Errorf("decrypt %s: %w", args[0], err)
	}
	fmt.Printf("wrote %s\n", args[1])
	return nil
}
