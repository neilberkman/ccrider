package importer

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func sessionFileID(path, provider string) string {
	name := filepath.Base(path)
	if provider == "codex" {
		name = strings.TrimSuffix(name, ".zst")
	}
	return strings.TrimSuffix(name, ".jsonl")
}

// dirs lists every directory a file source reads: Path, then ExtraPaths.
func (s Source) dirs() []string {
	return append([]string{s.Path}, s.ExtraPaths...)
}

// sessionFile finds the file a sync would import the session from, or "" when
// there is none.
func (s Source) sessionFile(sessionID string) (string, error) {
	// Claude Code keeps a session at <project>/<id>.jsonl, so look there
	// before listing every file. A session in several directories is read
	// from its newest file, as in sourceFiles.
	if s.Provider == "claude" && !strings.ContainsAny(sessionID, `*?[\/`) {
		newest, newestTime := "", time.Time{}
		for _, dir := range s.dirs() {
			projects, err := os.ReadDir(dir)
			if err != nil {
				continue
			}
			for _, project := range projects {
				path := filepath.Join(dir, project.Name(), sessionID+".jsonl")
				if info, err := os.Stat(path); err == nil && (newest == "" || info.ModTime().After(newestTime)) {
					newest, newestTime = path, info.ModTime()
				}
			}
		}
		if newest != "" {
			return newest, nil
		}
	}
	files, err := sourceFiles(s.dirs(), s.SkipSubagents, s.Provider)
	if err != nil {
		return "", err
	}
	for _, file := range files {
		if sessionFileID(file, s.Provider) == sessionID {
			return file, nil
		}
	}
	return "", nil
}

// sourceFiles lists the session files in dirs. A session found in more than
// one directory is read only from its most recently modified file, so the
// stored copy doesn't switch between files on every sync, with each switch
// reading both in full. Within one directory, files are listed as
// sessionFiles lists them. An extra directory that has gone since the source
// was listed is passed over; the first directory must exist.
func sourceFiles(dirs []string, skipSubagents bool, provider string) ([]string, error) {
	if len(dirs) == 1 {
		return sessionFiles(dirs[0], skipSubagents, provider)
	}

	perDir := make([][]string, len(dirs))
	dirsByID := make(map[string]map[int]bool)
	for d, dir := range dirs {
		files, err := sessionFiles(dir, skipSubagents, provider)
		if err != nil {
			if d > 0 && errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return nil, err
		}
		perDir[d] = files
		for _, file := range files {
			id := sessionFileID(file, provider)
			if dirsByID[id] == nil {
				dirsByID[id] = make(map[int]bool)
			}
			dirsByID[id][d] = true
		}
	}

	// For a session in several directories, the directory holding its newest
	// file keeps it; on a tie, the earlier directory does.
	owner := make(map[string]int)
	newest := make(map[string]time.Time)
	for d, files := range perDir {
		for _, file := range files {
			id := sessionFileID(file, provider)
			if len(dirsByID[id]) < 2 {
				continue
			}
			info, err := os.Stat(file)
			if err != nil {
				continue
			}
			if best, ok := newest[id]; !ok || info.ModTime().After(best) {
				newest[id] = info.ModTime()
				owner[id] = d
			}
		}
	}

	var out []string
	for d, files := range perDir {
		for _, file := range files {
			id := sessionFileID(file, provider)
			if d2, shared := owner[id]; shared && d2 != d {
				continue
			}
			out = append(out, file)
		}
	}
	return out, nil
}

// sessionFiles is shared by discovery, import, and resume metadata backfills.
// Codex can archive cold rollouts in place. Prefer the plain sibling when both
// exist, as Codex does, so a stale archive never overwrites the live transcript.
func sessionFiles(dirPath string, skipSubagents bool, provider string) ([]string, error) {
	var files []string
	plain := make(map[string]bool)
	err := filepath.WalkDir(dirPath, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		compressed := provider == "codex" && strings.HasSuffix(path, ".jsonl.zst")
		if filepath.Ext(path) != ".jsonl" && !compressed {
			return nil
		}
		name := entry.Name()
		if strings.Contains(name, "Edit conflict") {
			return nil
		}
		if skipSubagents && (strings.Contains(filepath.ToSlash(path), "/subagents/") || strings.HasPrefix(name, "agent-")) {
			return nil
		}
		files = append(files, path)
		if !compressed {
			plain[path] = true
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	selected := files[:0]
	for _, path := range files {
		if strings.HasSuffix(path, ".jsonl.zst") && plain[strings.TrimSuffix(path, ".zst")] {
			continue
		}
		selected = append(selected, path)
	}
	return selected, nil
}
