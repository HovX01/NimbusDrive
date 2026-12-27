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
const (
	backupRequestTimeout = 2*time.Hour + time.Minute
	backupTriggerTimeout = 30 * time.Second
)

func parseBackupArgs(args []string) (bool, error) {
	switch len(args) {
	case 0:
		return false, nil
	case 1:
		if args[0] == "--wait" || args[0] == "-w" {
			return true, nil
		}
		return false, fmt.Errorf("unknown backup option %q (usage: nimbus backup [--wait])", args[0])
	default:
		return false, fmt.Errorf("usage: nimbus backup [--wait]")
	}
}

// runBackupCommand triggers the local backup endpoint. Coolify scheduled tasks
// can run `/app/nimbus backup` without embedding secrets in the command. By
// default the server accepts the trigger and uploads in the background so a
// task timeout cannot kill the HTTP request mid-upload. Pass wait=true to
// block until the backup finishes and return its Telegram metadata.
func runBackupCommand(ctx context.Context, wait bool) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	body, err := requestBackup(ctx, localAPIBase(cfg), cfg.BackupSecret, !wait)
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

func requestBackup(ctx context.Context, base, backupSecret string, async bool) ([]byte, error) {
	endpoint := strings.TrimRight(base, "/") + "/api/v1/backups/telegram/local"
	if async {
		endpoint += "?async=1"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, nil)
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
