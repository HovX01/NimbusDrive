package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/vrc/nimbus/internal/config"
)

// backupRequestTimeout matches the server's long-request budget with a small
// margin so a server-side timeout response is read instead of cancelled by
// the CLI. Slow Telegram uploads used to hit the old 30 minute limit.
const backupRequestTimeout = 2*time.Hour + time.Minute

// runBackupCommand triggers the local backup endpoint. Coolify scheduled tasks
// can run `/app/nimbus backup` without embedding secrets in the command.
func runBackupCommand(ctx context.Context) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	body, err := requestBackup(ctx, localAPIBase(cfg), cfg.BackupSecret)
	if err != nil {
		return err
	}
	printJSON(body)
	return nil
}

func printJSON(body []byte) {
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, body, "", "  "); err == nil {
		fmt.Println(pretty.String())
		return
	}
	fmt.Println(strings.TrimSpace(string(body)))
}

func requestBackup(ctx context.Context, base, backupSecret string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(base, "/")+"/api/v1/backups/telegram/local", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Nimbus-Backup", backupSecret)
	client := &http.Client{Timeout: backupRequestTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("backup request: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("read backup response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("backup failed (%s): %s", resp.Status, strings.TrimSpace(string(body)))
	}
	return body, nil
}
