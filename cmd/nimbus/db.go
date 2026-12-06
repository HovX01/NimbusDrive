package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/vrc/nimbus/internal/config"
)

// runDBCommand talks to the running server for database maintenance. Opening
// SQLite directly here would race the live process, and starting another
// server on the same port only produces "address already in use".
func runDBCommand(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: nimbus db vacuum")
	}
	switch args[0] {
	case "vacuum", "compact":
		cfg, err := config.Load()
		if err != nil {
			return err
		}
		body, err := requestVacuum(ctx, localAPIBase(cfg), cfg.BackupSecret)
		if err != nil {
			return err
		}
		printJSON(body)
		return nil
	default:
		return fmt.Errorf("unknown db command %q (available: vacuum)", args[0])
	}
}

func requestVacuum(ctx context.Context, base, backupSecret string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(base, "/")+"/api/v1/maintenance/compact/local", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Nimbus-Backup", backupSecret)
	client := &http.Client{Timeout: 2 * time.Hour}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("vacuum request: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("read vacuum response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("vacuum failed (%s): %s", resp.Status, strings.TrimSpace(string(body)))
	}
	return body, nil
}
