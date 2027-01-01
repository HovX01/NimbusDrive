package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/vrc/nimbus/internal/config"
)

// runSecretCommand reveals an auto-managed bootstrap secret (api.key,
// access.secret, backup.secret, jwt.secret). The files are encrypted at rest,
// so `cat` no longer works; this command uses the same key resolution as the
// server (NIMBUS_ENCRYPTION_KEY or the host-bound data/secrets.key).
func runSecretCommand(args []string) error {
	if len(args) != 2 || args[0] != "show" {
		return errors.New("usage: nimbus secret show <jwt.secret|access.secret|api.key|backup.secret>")
	}
	config.LoadEnvFile()
	dataDir := strings.TrimSpace(os.Getenv("DATA_DIR"))
	if dataDir == "" {
		dataDir = "./data"
	}
	value, err := config.ReadSecretFile(dataDir, args[1])
	if err != nil {
		return err
	}
	fmt.Println(value)
	return nil
}
