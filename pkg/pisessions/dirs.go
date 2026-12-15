package pisessions

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/neilberkman/ccrider/pkg/ccsessions"
)

// Pi's environment variables for its directories. PI_CODING_AGENT_DIR moves
// the agent directory (default ~/.pi/agent), which holds settings.json and,
// unless something else is set, sessions/<project>/. PI_CODING_AGENT_SESSION_DIR
// puts every project's sessions in one directory.
const (
	envAgentDir   = "PI_CODING_AGENT_DIR"
	envSessionDir = "PI_CODING_AGENT_SESSION_DIR"
)

// SessionDirs lists the Pi session directories that exist. Pi writes new
// sessions to the first of: its --session-dir flag, $PI_CODING_AGENT_SESSION_DIR,
// "sessionDir" in settings.json, and sessions/ in the agent directory. The
// flag can't be seen from here; the rest are all listed, since sessions
// written before a setting changed stay where they were. The default
// directory comes first, so a directory that is also reached through one of
// the others keeps the name it has always been imported under.
//
// A relative sessionDir is left out: Pi reads it against the working
// directory of each run, so it names a different directory per project.
func SessionDirs() []string {
	var agentDirs []string
	if home, err := os.UserHomeDir(); err == nil {
		agentDirs = append(agentDirs, filepath.Join(home, ".pi", "agent"))
	}
	if dir := os.Getenv(envAgentDir); dir != "" {
		agentDirs = append(agentDirs, ccsessions.ExpandHome(dir))
	}

	var dirs []string
	for _, agentDir := range agentDirs {
		dirs = append(dirs, filepath.Join(agentDir, "sessions"))
	}
	for _, agentDir := range agentDirs {
		if dir := settingsSessionDir(filepath.Join(agentDir, "settings.json")); dir != "" {
			dirs = append(dirs, dir)
		}
	}
	if dir := os.Getenv(envSessionDir); dir != "" {
		dirs = append(dirs, ccsessions.ExpandHome(dir))
	}
	return ccsessions.ExistingDirs(dirs)
}

// settingsSessionDir returns the "sessionDir" set in a Pi settings file, or
// "" when the file is missing, unreadable or sets none.
func settingsSessionDir(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var settings struct {
		SessionDir string `json:"sessionDir"`
	}
	if err := json.Unmarshal(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")), &settings); err != nil {
		return ""
	}
	if settings.SessionDir == "" {
		return ""
	}
	return ccsessions.ExpandHome(settings.SessionDir)
}
