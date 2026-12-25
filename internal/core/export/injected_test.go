package export

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/neilberkman/ccrider/internal/core/db"
)

// Text the agent's harness added is exported whole but not as the user's.
func TestGenerateMarkdownLabelsInjectedMessages(t *testing.T) {
	database, err := db.New(filepath.Join(t.TempDir(), "injected.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	if _, err := database.Exec(`INSERT INTO sessions (id, session_id, project_path, summary, updated_at) VALUES (1, 's1', '/p', 'Alerts', datetime('now'))`); err != nil {
		t.Fatal(err)
	}
	for i, m := range [][2]string{
		{"typed", "merge it"},
		{"news", "<task-notification>\n<task-id>b1</task-id>\n<summary>Done</summary>\n</task-notification>"},
	} {
		if _, err := database.Exec(`INSERT INTO messages (uuid, session_id, type, sender, content, text_content, timestamp, sequence)
			VALUES (?, 1, 'user', 'human', '', ?, datetime('now'), ?)`, m[0], m[1], i); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := database.Exec(`INSERT INTO messages (uuid, session_id, type, sender, content, text_content, timestamp, sequence)
		VALUES ('tool', 1, 'user', 'human', '{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"{}"}]}', '{"ok":true}', datetime('now'), 9)`); err != nil {
		t.Fatal(err)
	}
	md, err := GenerateMarkdown(database, "s1")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(md, "**HUMAN**") != 1 || strings.Count(md, "**SYSTEM**") != 1 {
		t.Errorf("want one HUMAN and one SYSTEM message:\n%s", md)
	}
	if !strings.Contains(md, "**TOOL RESULT**") || !strings.Contains(md, `{"ok":true}`) {
		t.Errorf("want the tool's output whole under TOOL RESULT:\n%s", md)
	}
	if !strings.Contains(md, "<task-id>b1</task-id>") {
		t.Errorf("export lost part of the notification:\n%s", md)
	}
}
