package codexsessions

import (
	"os"
	"path/filepath"

	"github.com/neilberkman/ccrider/pkg/ccsessions"
)

// SessionDirs lists the Codex sessions directories that exist:
// ~/.codex/sessions and $CODEX_HOME/sessions, each once even when one is a
// link to the other.
func SessionDirs() []string {
	var dirs []string
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(home, ".codex", "sessions"))
	}
	if dir := os.Getenv("CODEX_HOME"); dir != "" {
		dirs = append(dirs, filepath.Join(ccsessions.ExpandHome(dir), "sessions"))
	}
	return ccsessions.ExistingDirs(dirs)
}
