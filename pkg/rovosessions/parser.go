// Package rovosessions reads paired local Rovo CLI session snapshots.
package rovosessions

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/neilberkman/ccrider/pkg/ccsessions"
)

const Provider = "rovo"

var sessionID = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

type metadata struct {
	ID        *string `json:"id"`
	Workspace string  `json:"workspace_path"`
	Title     string  `json:"title"`
}

type snapshot struct {
	ID        string   `json:"id"`
	Workspace string   `json:"workspace_path"`
	Prompts   []string `json:"prompts"`
	History   []struct {
		Kind      string `json:"kind"`
		Timestamp string `json:"timestamp"`
		Parts     []struct {
			Kind      string          `json:"part_kind"`
			Content   json.RawMessage `json:"content"`
			Timestamp string          `json:"timestamp"`
		} `json:"parts"`
	} `json:"message_history"`
}

// ParseAll reads only immediate UUID directories. Skip incomplete or malformed
// pairs so a write in progress doesn't prevent syncing neighboring sessions.
func ParseAll(root string) ([]*ccsessions.ParsedSession, error) {
	root = filepath.Clean(root)
	info, err := os.Lstat(root)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("expected a Rovo session directory: %s", root)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	var sessions []*ccsessions.ParsedSession
	for _, entry := range entries {
		if entry.IsDir() && sessionID.MatchString(entry.Name()) {
			if s := parseSession(filepath.Join(root, entry.Name()), entry.Name()); s != nil {
				sessions = append(sessions, s)
			}
		}
	}
	return sessions, nil
}

// readJSON bounds the read even if the snapshot grows while being read.
// Never follow a link in place of either file.
func readJSON(path string, limit int64, dest any) os.FileInfo {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > limit {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(data)) != info.Size() {
		return nil
	}
	// A concurrent rewrite or replacement can make this an inconsistent read.
	after, err := f.Stat()
	if err != nil || !os.SameFile(info, after) || !info.ModTime().Equal(after.ModTime()) || json.Unmarshal(data, dest) != nil {
		return nil
	}
	return info
}

func parseSession(dir, id string) *ccsessions.ParsedSession {
	var meta *metadata
	if readJSON(filepath.Join(dir, "metadata.json"), 256<<10, &meta) == nil || meta == nil {
		return nil
	}
	if meta.ID != nil && *meta.ID != id {
		return nil
	}
	path := filepath.Join(dir, "session_context.json")
	var ctx snapshot
	info := readJSON(path, 64<<20, &ctx)
	if info == nil || ctx.ID != id {
		return nil
	}
	cwd := meta.Workspace
	if cwd == "" {
		cwd = ctx.Workspace
	}
	if !filepath.IsAbs(cwd) || strings.IndexFunc(cwd, unicode.IsControl) >= 0 || (ctx.Workspace != "" && ctx.Workspace != cwd) {
		return nil
	}
	messages := ctx.messages(cwd)
	if len(messages) == 0 {
		return nil
	}
	title := strings.Join(strings.Fields(visibleText(meta.Title)), " ")
	if title == "" {
		title = ccsessions.FirstUserSummary(messages)
	}
	return &ccsessions.ParsedSession{
		SessionID:   id,
		ImportID:    "rovo-" + id,
		Snapshot:    true,
		ProjectPath: cwd,
		Summary:     title,
		Messages:    messages,
		FilePath:    path,
		FileMtime:   info.ModTime(),
		FileSize:    info.Size(),
	}
}

// Store printable text for the CLI and TUI, retaining transcript layout.
func visibleText(s string) string {
	return strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

// A user-prompt part can contain automatically injected workplace context.
// Only admit exact typed prompts and subsequent assistant text. Never retain
// raw parts, which can include system instructions, tools and reasoning.
func (s *snapshot) messages(cwd string) []ccsessions.ParsedMessage {
	typed := make(map[string]bool, len(s.Prompts))
	for _, prompt := range s.Prompts {
		typed[prompt] = true
	}
	var messages []ccsessions.ParsedMessage
	for _, turn := range s.History {
		role, sender, kind := "assistant", "assistant", "text"
		if turn.Kind == "request" {
			role, sender, kind = "user", "human", "user-prompt"
		} else if turn.Kind != "response" || len(messages) == 0 {
			continue
		}
		var texts []string
		stamp := turn.Timestamp
		for _, p := range turn.Parts {
			if p.Kind != kind {
				continue
			}
			var text string
			if json.Unmarshal(p.Content, &text) != nil || (role == "user" && !typed[text]) {
				continue
			}
			text = visibleText(text)
			if strings.TrimSpace(text) == "" {
				continue
			}
			texts = append(texts, text)
			if stamp == "" {
				stamp = p.Timestamp
			}
		}
		if len(texts) == 0 {
			continue
		}
		sequence := len(messages) + 1
		when, _ := time.Parse(time.RFC3339Nano, stamp)
		messages = append(messages, ccsessions.ParsedMessage{
			UUID:        ccsessions.DeterministicUUID(fmt.Sprintf("rovo:%s:%d", s.ID, sequence)),
			Type:        role,
			Sender:      sender,
			TextContent: strings.Join(texts, "\n\n"),
			Sequence:    sequence,
			Timestamp:   when,
			CWD:         cwd,
		})
	}
	return messages
}
