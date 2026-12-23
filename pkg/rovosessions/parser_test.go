package rovosessions

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const id = "08d49ef2-7d64-431f-be89-5e0f334c781a"
const conversation = `{
	"id":"` + id + `",
	"prompts":["Find the flowers"],
	"message_history":[
		{"kind":"response","parts":[{"part_kind":"text","content":"hidden introduction"}]},
		{"kind":"request","parts":[
			{"part_kind":"system-prompt","content":"hidden instructions"},
			{"part_kind":"user-prompt","content":"hidden injected context"},
			{"part_kind":"user-prompt","content":"Find the flowers","timestamp":"2026-04-05T09:00:00Z"},
			{"part_kind":"tool-return","content":{"file":"hidden output"}}
		]},
		{"kind":"response","timestamp":"2026-04-05T09:02:00Z","parts":[
			{"part_kind":"thinking","content":"hidden reasoning"},
			{"part_kind":"tool-call","content":"hidden command"},
			{"part_kind":"text","content":"I found"},
			{"part_kind":"text","content":"violets"}
		]}
	]
}`

func writePair(t *testing.T, root, name, meta, ctx string) string {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for file, data := range map[string]string{"metadata.json": meta, "session_context.json": ctx} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestParseAll(t *testing.T) {
	root := t.TempDir()
	meta := fmt.Sprintf(`{"workspace_path":%q,"title":"My\ngarden","other":"hidden metadata"}`, root)
	writePair(t, root, id, meta, conversation)
	writePair(t, root, "18d49ef2-7d64-431f-be89-5e0f334c781a", meta, "{")
	sessions, err := ParseAll(root)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("ParseAll: got %d sessions, %v", len(sessions), err)
	}
	s := sessions[0]
	if s.SessionID != id || s.ImportID != "rovo-"+id || s.ProjectPath != root || s.Summary != "My garden" || !s.Snapshot || len(s.Messages) != 2 {
		t.Fatalf("unexpected session: %+v", s)
	}
	user, answer := s.Messages[0], s.Messages[1]
	if user.Type != "user" || user.Sender != "human" || user.TextContent != "Find the flowers" || user.Sequence != 1 || user.Timestamp.Format(time.RFC3339) != "2026-04-05T09:00:00Z" {
		t.Errorf("unexpected user: %+v", user)
	}
	if answer.Type != "assistant" || answer.Sender != "assistant" || answer.TextContent != "I found\n\nviolets" || answer.Sequence != 2 || answer.Timestamp.Format(time.RFC3339) != "2026-04-05T09:02:00Z" {
		t.Errorf("unexpected response: %+v", answer)
	}
	if len(user.Content) != 0 || len(answer.Content) != 0 || user.UUID == "" || user.UUID == answer.UUID {
		t.Errorf("unexpected raw content or message IDs: %+v", s.Messages)
	}
	writePair(t, root, id, `{}`, strings.Replace(conversation, `"prompts"`, fmt.Sprintf(`"workspace_path":%q,"prompts"`, root), 1))
	again, err := ParseAll(root)
	if err != nil || len(again) != 1 || again[0].Summary != "Find the flowers" || again[0].Messages[0].UUID != user.UUID {
		t.Fatalf("unexpected fallback or changed message ID: %v, %v", again, err)
	}
}

func TestSkipInvalidPair(t *testing.T) {
	root := t.TempDir()
	meta := fmt.Sprintf(`{"workspace_path":%q}`, root)
	for _, tc := range []struct{ name, folder, metadata, context string }{
		{"bad folder", "not-a-uuid", meta, strings.Replace(conversation, id, "not-a-uuid", 1)},
		{"wrong ID", id, meta, strings.Replace(conversation, id, "other", 1)},
		{"wrong metadata ID", id, `{"id":"other",` + meta[1:], conversation},
		{"truncated context", id, meta, conversation[:len(conversation)-1]},
		{"truncated metadata", id, "{", conversation},
		{"null metadata", id, "null", conversation},
		{"oversized metadata", id, meta + strings.Repeat(" ", 256<<10), conversation},
		{"empty context", id, meta, ""},
		{"non-text prompt", id, meta, strings.Replace(conversation, `"content":"Find the flowers"`, `"content":["Find the flowers"]`, 1)},
		{"mismatched workspace", id, meta, strings.Replace(conversation, `"prompts"`, `"workspace_path":"different","prompts"`, 1)},
		{"relative workspace", id, `{"workspace_path":"relative"}`, conversation},
		{"no typed prompt", id, meta, strings.Replace(conversation, `"Find the flowers"`, `"something else"`, 1)},
		{"wrong part type", id, meta, strings.ReplaceAll(conversation, "user-prompt", "text")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writePair(t, dir, tc.folder, tc.metadata, tc.context)
			if sessions, err := ParseAll(dir); err != nil || len(sessions) != 0 {
				t.Fatalf("unexpected sessions: %v, %v", sessions, err)
			}
		})
	}
}

func TestSkipLinkedSources(t *testing.T) {
	for _, name := range []string{"session", "metadata.json", "session_context.json"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			dir := writePair(t, root, id, fmt.Sprintf(`{"workspace_path":%q}`, root), conversation)
			file := dir
			if name != "session" {
				file = filepath.Join(dir, name)
			}
			outside := filepath.Join(t.TempDir(), "real")
			if err := os.Rename(file, outside); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, file); err != nil {
				t.Skip(err)
			}
			if sessions, err := ParseAll(root); err != nil || len(sessions) != 0 {
				t.Fatalf("followed link: %v, %v", sessions, err)
			}
		})
	}
}

func TestVisibleText(t *testing.T) {
	root := t.TempDir()
	meta := fmt.Sprintf(`{"workspace_path":%q,"title":"My\u0007 garden"}`, root)
	ctx := strings.ReplaceAll(conversation, "Find the flowers", `Find\u0000 the flowers`)
	ctx = strings.Replace(ctx, "I found", `I\tfo\u001bund`, 1)
	writePair(t, root, id, meta, ctx)
	got, err := ParseAll(root)
	if err != nil || len(got) != 1 || len(got[0].Messages) != 2 {
		t.Fatalf("unexpected sessions: %+v, %v", got, err)
	}
	s := got[0]
	if s.Summary != "My garden" || s.Messages[0].TextContent != "Find the flowers" || s.Messages[1].TextContent != "I\tfound\n\nviolets" {
		t.Fatal("expected printable text with tabs and newlines preserved")
	}
}
