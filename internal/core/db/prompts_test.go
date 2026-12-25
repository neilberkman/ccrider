package db

import (
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func TestInjectedPatternsAreSafeToInline(t *testing.T) {
	for _, p := range injectedUserMessagePatterns {
		if strings.Contains(p, "'") {
			t.Errorf("pattern %q contains a quote; UserPromptSQL inlines patterns", p)
		}
	}
}

// UserPromptSQL keeps what the user wrote and leaves out tool output and text
// the harness injected, including on a prompt that merely quotes a wrapper.
func TestUserPromptSQL(t *testing.T) {
	database, err := New(filepath.Join(t.TempDir(), "prompts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	res, err := database.Exec(`INSERT INTO sessions (session_id, project_path) VALUES ('s', '/p')`)
	if err != nil {
		t.Fatal(err)
	}
	sessionRow, _ := res.LastInsertId()

	messages := []struct {
		id, typ, text, content string
		prompt                 bool
	}{
		{"typed", "user", "fix the parser", `{"role":"user","content":"fix the parser"}`, true},
		{"typed-array", "user", "fix the parser", `{"role":"user","content":[{"type":"text","text":"fix the parser"}]}`, true},
		{"codex", "user", "fix the parser", ``, true},
		{"quotes-wrapper", "user", "why did I get <task-notification> here?", ``, true},
		{"image", "user", "[Image #1] what is this", ``, true},
		{"slash-command", "user", "<command-name>/model</command-name>", ``, true},
		{"tool-result", "user", "parser output", `{"role":"user","content":[{"tool_use_id":"t1","type":"tool_result","content":[{"type":"text","text":"parser output"}]}]}`, false},
		{"tool-result-key-order", "user", "parser output", `{"role":"user","content":[{"type":"tool_result","tool_use_id":"t2","content":"parser output"}]}`, false},
		{"not-json", "user", "fix the parser", `not json`, true},
		{"task", "user", "<task-notification>\n<task-id>b1</task-id> parser done", ``, false},
		{"interrupt", "user", "[Request interrupted by user for tool use]", ``, false},
		{"compaction", "user", "This session is being continued from a previous conversation", ``, false},
		{"command-output", "user", "<local-command-stdout>Set model</local-command-stdout>", ``, false},
		{"shell-output", "user", "<bash-stdout>/tmp</bash-stdout>", ``, false},
		{"reminder", "user", "<system-reminder>\nhook output", ``, false},
		{"peer-message", "user", "Another Claude session sent a message:\n<agent-message from=\"a1\">\nDone.\n</agent-message>", ``, false},
		{"loop-skill", "user", "# /loop — schedule a recurring or self-paced prompt", ``, false},
		{"loop-typed", "user", "/loop 5m check the deploy", ``, true},
		{"image-source", "user", "[Image: source: /tmp/a.png]", ``, false},
		{"image-size", "user", "[Image: original 2880x1800, displayed at 2420x1512.]", ``, false},
		{"assistant", "assistant", "the parser is fixed", ``, false},
	}
	var want []string
	for i, m := range messages {
		if _, err := database.Exec(`
			INSERT INTO messages (uuid, session_id, type, text_content, content, timestamp, sequence)
			VALUES (?, ?, ?, ?, ?, datetime('now'), ?)
		`, m.id, sessionRow, m.typ, m.text, m.content, i+1); err != nil {
			t.Fatal(err)
		}
		if m.prompt {
			want = append(want, m.id)
		}
	}
	rows, err := database.Query(`SELECT m.uuid FROM messages m WHERE ` + UserPromptSQL("m"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var got []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		got = append(got, id)
	}
	sort.Strings(got)
	sort.Strings(want)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("user prompts = %v\nwant %v", got, want)
	}
}
