package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/vrc/nimbus/internal/config"
)

// runCommand dispatches CLI subcommands. Anything not listed here is rejected
// instead of falling through to the HTTP server, which used to fail with
// "address already in use" when invoked inside a running container.
func runCommand(args []string) error {
	switch args[0] {
	case "backup":
		wait, err := parseBackupArgs(args[1:])
		if err != nil {
			return err
		}
		timeout := backupTriggerTimeout
		if wait {
			timeout = backupRequestTimeout
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		if err := runBackupCommand(ctx, wait); err != nil {
			return fmt.Errorf("backup: %w", err)
		}
		return nil
	case "db":
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
		defer cancel()
		if err := runDBCommand(ctx, args[1:]); err != nil {
			return fmt.Errorf("db: %w", err)
		}
		return nil
	case "decrypt":
		if err := runDecryptCommand(args[1:]); err != nil {
			return fmt.Errorf("decrypt: %w", err)
		}
		return nil
	case "secret":
		if err := runSecretCommand(args[1:]); err != nil {
			return fmt.Errorf("secret: %w", err)
		}
		return nil
	default:
		return fmt.Errorf("unknown command %q (available: backup, db vacuum, decrypt, secret show)", args[0])
	}
}

// localAPIBase points maintenance commands at the running server, optionally
// overridden for a separate task container.
func localAPIBase(cfg config.Config) string {
	base := strings.TrimRight(strings.TrimSpace(os.Getenv("NIMBUS_BACKUP_URL")), "/")
	if base == "" {
		base = "http://127.0.0.1:" + cfg.Port
	}
	return base
}
