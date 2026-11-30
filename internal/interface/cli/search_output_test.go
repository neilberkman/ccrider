package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neilberkman/ccrider/internal/core/db"
)

// A session titled by a multi-line pasted first prompt must print as one
// title line, the same as `ccrider list`, and each match as one line.
func TestSearchPrintsPastedFirstPromptOnOneLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "search-output.db")
	database, err := db.New(path)
	if err != nil {
		t.Fatal(err)
	}
	res, err := database.Exec(`
		INSERT INTO sessions (session_id, project_path, summary, created_at, updated_at)
		VALUES ('pasted', '/p', '', datetime('now'), datetime('now'))
	`)
	if err != nil {
		t.Fatal(err)
	}
	rowID, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`
		INSERT INTO messages (uuid, session_id, type, text_content, timestamp, sequence)
		VALUES ('pasted-msg', ?, 'user', ?, datetime('now'), 1)
	`, rowID, "\n\n<pasted_content>\nRefactor the parser\nso it streams\n</pasted_content>"); err != nil {
		t.Fatal(err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}

	savedDBPath, savedStdout := dbPath, os.Stdout
	defer func() { dbPath, os.Stdout = savedDBPath, savedStdout }()
	dbPath = path
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	runErr := runSearch(searchCmd, []string{"parser"})
	_ = w.Close()
	os.Stdout = savedStdout
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	if runErr != nil {
		t.Fatalf("runSearch() error = %v", runErr)
	}

	if !strings.Contains(string(out), "=== Session 1 ===\nRefactor the parser so it streams\nID: pasted\n") {
		t.Errorf("output = %q, want the title on one line between the header and the ID", out)
	}
	if !strings.Contains(string(out), "  Match 1:\n  <pasted_content> Refactor the parser so it streams </pasted_content>\n") {
		t.Errorf("output = %q, want the match on one line under its heading", out)
	}
}

// --role limits matches to one side of the conversation, like role: in the
// query, and an unknown role is an error.
func TestSearchRoleFlag(t *testing.T) {
	path := filepath.Join(t.TempDir(), "search-role.db")
	database, err := db.New(path)
	if err != nil {
		t.Fatal(err)
	}
	res, err := database.Exec(`
		INSERT INTO sessions (session_id, project_path, summary, created_at, updated_at)
		VALUES ('s', '/p', 'Parser work', datetime('now'), datetime('now'))
	`)
	if err != nil {
		t.Fatal(err)
	}
	rowID, _ := res.LastInsertId()
	for i, m := range []struct{ typ, text string }{
		{"user", "please fix the parser"},
		{"assistant", "the parser is fixed now"},
	} {
		if _, err := database.Exec(`
			INSERT INTO messages (uuid, session_id, type, text_content, timestamp, sequence)
			VALUES (?, ?, ?, ?, datetime('now'), ?)
		`, fmt.Sprintf("m%d", i), rowID, m.typ, m.text, i+1); err != nil {
			t.Fatal(err)
		}
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}

	run := func(role string) (string, error) {
		t.Helper()
		savedDBPath, savedRole, savedStdout := dbPath, searchRole, os.Stdout
		defer func() { dbPath, searchRole, os.Stdout = savedDBPath, savedRole, savedStdout }()
		dbPath, searchRole = path, role
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		os.Stdout = w
		runErr := runSearch(searchCmd, []string{"parser"})
		_ = w.Close()
		os.Stdout = savedStdout
		out, _ := io.ReadAll(r)
		return string(out), runErr
	}
	for role, want := range map[string]struct{ has, hasNot string }{
		"user":  {"please fix the parser", "is fixed now"},
		"agent": {"the parser is fixed now", "please fix"},
	} {
		out, err := run(role)
		if err != nil {
			t.Fatalf("--role %s: %v", role, err)
		}
		if !strings.Contains(out, want.has) || strings.Contains(out, want.hasNot) {
			t.Errorf("--role %s output:\n%s\nwant %q and not %q", role, out, want.has, want.hasNot)
		}
	}
	if _, err := run("tool"); err == nil || !strings.Contains(err.Error(), "role") {
		t.Errorf("--role tool: error = %v, want an unknown-role error", err)
	}
}
