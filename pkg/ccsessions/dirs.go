package ccsessions

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// ProjectDirs lists the Claude Code projects directories that exist:
// ~/.claude/projects, $CLAUDE_CONFIG_DIR/projects, and the projects directory
// of each ~/.claude-<name> config directory (several accounts side by side).
// A directory reached by more than one of these paths, such as through a
// link, is listed once, under the first.
func ProjectDirs() []string {
	var dirs []string
	home, homeErr := os.UserHomeDir()
	if homeErr == nil {
		dirs = append(dirs, filepath.Join(home, ".claude", "projects"))
	}
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		dirs = append(dirs, filepath.Join(ExpandHome(dir), "projects"))
	}
	if homeErr == nil {
		more, _ := filepath.Glob(filepath.Join(home, ".claude-*"))
		for _, root := range more {
			dirs = append(dirs, filepath.Join(root, "projects"))
		}
	}
	return ExistingDirs(dirs)
}

// ExistingDirs returns the directories in dirs that exist, in order, each
// once: a directory reached by several of the paths, such as through a link,
// keeps the first path. Relative paths are left out, since they would be
// read against this process's working directory rather than the one the
// tool that wrote them meant.
func ExistingDirs(dirs []string) []string {
	seen := make(map[string]bool)
	var out []string
	for _, dir := range dirs {
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		real, err := filepath.EvalSymlinks(dir)
		if err != nil {
			continue
		}
		info, err := os.Stat(real)
		if err != nil || !info.IsDir() || seen[real] {
			continue
		}
		seen[real] = true
		out = append(out, filepath.Clean(dir))
	}
	return out
}

// ExpandHome replaces a leading ~ with the home directory, as shells and
// agents that read a directory from an environment variable or settings file
// do. Other paths are returned unchanged.
func ExpandHome(path string) string {
	if path != "~" && !strings.HasPrefix(path, "~/") && (runtime.GOOS != "windows" || !strings.HasPrefix(path, `~\`)) {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	if path == "~" {
		return home
	}
	return filepath.Join(home, path[2:])
}
