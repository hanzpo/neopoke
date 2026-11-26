package matrix

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// Config is the daemon's configuration (was daemon/config.ts DaemonConfig).
type Config struct {
	// Home is the state dir: $NEOPOKE_HOME or ~/.neopoke.
	Home   string
	Matrix MatrixConfig
	// Owners are the MXIDs allowed to talk to the bot. Others are ignored.
	Owners []string
	// Workspace is the cwd for pi RPC sessions (a scratch workspace the agent can use).
	Workspace string
	// Local is a cell's chat: no homeserver, the board is the only way in.
	Local bool
}

// LoadConfig reads ~/.neopoke/matrix.json (the bot login); NEOPOKE_OWNERS overrides
// the allowlist and NEOPOKE_WORKSPACE the workspace.
func LoadConfig() (*Config, error) {
	// `??` in the TS: a variable set to "" is used as is.
	dir, ok := os.LookupEnv("NEOPOKE_HOME")
	if !ok {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".neopoke")
	}
	local := os.Getenv("NEOPOKE_CHAT") == "local"
	var mx MatrixConfig
	if !local {
		raw, err := os.ReadFile(filepath.Join(dir, "matrix.json"))
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &mx); err != nil {
			return nil, err
		}
	}
	ownersEnv, ok := os.LookupEnv("NEOPOKE_OWNERS")
	if !ok {
		ownersEnv = "@hanz:hanzpo.com"
		if local {
			ownersEnv = LocalOwner
		}
	}
	owners := []string{}
	for _, s := range strings.Split(ownersEnv, ",") {
		if s = strings.TrimSpace(s); s != "" {
			owners = append(owners, s)
		}
	}
	workspace, ok := os.LookupEnv("NEOPOKE_WORKSPACE")
	if !ok {
		workspace = filepath.Join(dir, "workspace")
	}
	return &Config{Home: dir, Matrix: mx, Owners: owners, Workspace: workspace, Local: local}, nil
}

// LocalOwner is the sender of everything typed on a cell's board.
const LocalOwner = "@owner:local"
