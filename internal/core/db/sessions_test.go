package db

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// newSessionTestDB creates a temp database seeded with one claude-style
// session (bare UUID id) and one codex-style session (rollout-prefixed id),
// each with a couple of messages.
func newSessionTestDB(t *testing.T) *DB {
	t.Helper()

	tmpfile, err := os.CreateTemp("", "test-*.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(tmpfile.Name()) })
	_ = tmpfile.Close()

	database, err := New(tmpfile.Name())
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	seed := []struct {
		sessionID string
		provider  string
	}{
		{"8650b828-b3a9-4db4-81c0-64d0fee6dd70", "claude"},
		{"rollout-2026-07-24T08-08-11-019f94ab-7288-7043-b7ef-5e5b852ed3a5", "codex"},
	}
	for _, s := range seed {
		res, err := database.Exec(`
			INSERT INTO sessions (session_id, project_path, summary, provider, created_at, updated_at)
			VALUES (?, ?, ?, ?, datetime('now'), datetime('now'))
		`, s.sessionID, "/test/project", "Test session", s.provider)
		if err != nil {
			t.Fatalf("failed to insert session %s: %v", s.sessionID, err)
		}
		rowID, err := res.LastInsertId()
		if err != nil {
			t.Fatal(err)
		}
		for seq := 1; seq <= 2; seq++ {
			_, err := database.Exec(`
				INSERT INTO messages (uuid, session_id, type, sender, text_content, timestamp, sequence)
				VALUES (?, ?, 'user', 'user', 'hello', datetime('now'), ?)
			`, s.sessionID+"-msg-"+string(rune('0'+seq)), rowID, seq)
			if err != nil {
				t.Fatalf("failed to insert message: %v", err)
			}
		}
	}

	return database
}

func TestResolveSessionID(t *testing.T) {
	database := newSessionTestDB(t)

	codexFull := "rollout-2026-07-24T08-08-11-019f94ab-7288-7043-b7ef-5e5b852ed3a5"
	codexUUID := "019f94ab-7288-7043-b7ef-5e5b852ed3a5"
	claudeUUID := "8650b828-b3a9-4db4-81c0-64d0fee6dd70"

	t.Run("exact match claude", func(t *testing.T) {
		got, err := database.ResolveSessionID(claudeUUID)
		if err != nil {
			t.Fatalf("ResolveSessionID() error = %v", err)
		}
		if got != claudeUUID {
			t.Errorf("got %q, want %q", got, claudeUUID)
		}
	})

	t.Run("exact match codex full id", func(t *testing.T) {
		got, err := database.ResolveSessionID(codexFull)
		if err != nil {
			t.Fatalf("ResolveSessionID() error = %v", err)
		}
		if got != codexFull {
			t.Errorf("got %q, want %q", got, codexFull)
		}
	})

	t.Run("bare uuid resolves to codex full id", func(t *testing.T) {
		got, err := database.ResolveSessionID(codexUUID)
		if err != nil {
			t.Fatalf("ResolveSessionID() error = %v", err)
		}
		if got != codexFull {
			t.Errorf("got %q, want %q", got, codexFull)
		}
	})

	t.Run("bare uuid resolves to pi file name", func(t *testing.T) {
		piFull := "2026-06-18T13-47-19-786Z_019edafc-796a-79ce-a42b-f1d986bd3e8c"
		if _, err := database.Exec(`
			INSERT INTO sessions (session_id, project_path, summary, provider, created_at, updated_at)
			VALUES (?, '/p', 's', 'pi', datetime('now'), datetime('now'))
		`, piFull); err != nil {
			t.Fatal(err)
		}
		got, err := database.ResolveSessionID("019edafc-796a-79ce-a42b-f1d986bd3e8c")
		if err != nil {
			t.Fatalf("ResolveSessionID() error = %v", err)
		}
		if got != piFull {
			t.Errorf("got %q, want %q", got, piFull)
		}
	})

	t.Run("unknown id returns ErrSessionNotFound", func(t *testing.T) {
		_, err := database.ResolveSessionID("00000000-0000-0000-0000-000000000000")
		if !errors.Is(err, ErrSessionNotFound) {
			t.Errorf("got %v, want ErrSessionNotFound", err)
		}
	})

	t.Run("ambiguous suffix is an error", func(t *testing.T) {
		_, err := database.ResolveSessionID("de5936619") // no session ends with -de5936619
		if !errors.Is(err, ErrSessionNotFound) {
			t.Errorf("got %v, want ErrSessionNotFound", err)
		}

		// Two sessions sharing a suffix must not silently pick one
		for _, id := range []string{"rollout-2026-01-01T00-00-00-dupe-suffix", "rollout-2026-01-02T00-00-00-dupe-suffix"} {
			if _, err := database.Exec(`
				INSERT INTO sessions (session_id, project_path, summary, provider, created_at, updated_at)
				VALUES (?, '/p', 's', 'codex', datetime('now'), datetime('now'))
			`, id); err != nil {
				t.Fatal(err)
			}
		}
		_, err = database.ResolveSessionID("dupe-suffix")
		if err == nil || errors.Is(err, ErrSessionNotFound) {
			t.Errorf("got %v, want ambiguity error", err)
		}
	})
}

func TestGetSessionMessagesResolvesBareUUID(t *testing.T) {
	database := newSessionTestDB(t)

	msgs, total, err := database.GetSessionMessages("019f94ab-7288-7043-b7ef-5e5b852ed3a5", GetSessionMessagesOptions{})
	if err != nil {
		t.Fatalf("GetSessionMessages() error = %v", err)
	}
	if total != 2 || len(msgs) != 2 {
		t.Errorf("got %d messages (total %d), want 2", len(msgs), total)
	}
}

func TestGetSessionMessagesUnknownSessionErrors(t *testing.T) {
	database := newSessionTestDB(t)

	_, _, err := database.GetSessionMessages("00000000-0000-0000-0000-000000000000", GetSessionMessagesOptions{})
	if !errors.Is(err, ErrSessionNotFound) {
		t.Errorf("got %v, want ErrSessionNotFound", err)
	}
}

func TestGetSessionDetailResolvesBareUUID(t *testing.T) {
	database := newSessionTestDB(t)

	codexFull := "rollout-2026-07-24T08-08-11-019f94ab-7288-7043-b7ef-5e5b852ed3a5"
	detail, err := database.GetSessionDetail("019f94ab-7288-7043-b7ef-5e5b852ed3a5")
	if err != nil {
		t.Fatalf("GetSessionDetail() error = %v", err)
	}
	if detail.SessionID != codexFull {
		t.Errorf("SessionID = %q, want %q", detail.SessionID, codexFull)
	}
	if len(detail.Messages) != 2 {
		t.Errorf("got %d messages, want 2", len(detail.Messages))
	}
}

func TestGetSessionLaunchInfoResolvesBareUUID(t *testing.T) {
	database := newSessionTestDB(t)

	codexFull := "rollout-2026-07-24T08-08-11-019f94ab-7288-7043-b7ef-5e5b852ed3a5"
	info, _, err := database.GetSessionLaunchInfo("019f94ab-7288-7043-b7ef-5e5b852ed3a5")
	if err != nil {
		t.Fatalf("GetSessionLaunchInfo() error = %v", err)
	}
	if info.SessionID != codexFull {
		t.Errorf("SessionID = %q, want %q", info.SessionID, codexFull)
	}
}

func TestListSessionsHideHeadless(t *testing.T) {
	database := newSessionTestDB(t)
	seed := []struct {
		sessionID  string
		entrypoint sql.NullString
	}{
		{"interactive", sql.NullString{String: "cli", Valid: true}},
		{"headless-cli", sql.NullString{String: "sdk-cli", Valid: true}},
		{"headless-ts", sql.NullString{String: "sdk-ts", Valid: true}},
		{"unrecorded", sql.NullString{}},
		{"unknown", sql.NullString{String: "", Valid: true}},
		{"codex-ide", sql.NullString{String: "vscode", Valid: true}},
		{"codex-exec", sql.NullString{String: "exec", Valid: true}},
		{"codex-subagent", sql.NullString{String: "subagent", Valid: true}},
	}
	for _, s := range seed {
		res, err := database.Exec(`
			INSERT INTO sessions (session_id, project_path, summary, provider, entrypoint, created_at, updated_at)
			VALUES (?, '/test/project', 'Test session', 'claude', ?, datetime('now'), datetime('now'))
		`, s.sessionID, s.entrypoint)
		if err != nil {
			t.Fatalf("failed to insert session %s: %v", s.sessionID, err)
		}
		rowID, err := res.LastInsertId()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := database.Exec(`
			INSERT INTO messages (uuid, session_id, type, sender, text_content, timestamp, sequence)
			VALUES (?, ?, 'user', 'user', 'hello', datetime('now'), 1)
		`, s.sessionID+"-msg", rowID); err != nil {
			t.Fatalf("failed to insert message: %v", err)
		}
	}

	ids := func(hideHeadless bool) map[string]bool {
		t.Helper()
		sessions, err := database.ListSessions(ListSessionsOptions{HideHeadless: hideHeadless})
		if err != nil {
			t.Fatalf("ListSessions(hideHeadless=%v) error = %v", hideHeadless, err)
		}
		got := make(map[string]bool)
		for _, s := range sessions {
			got[s.SessionID] = true
		}
		return got
	}

	shown := ids(true)
	for _, id := range []string{"interactive", "unrecorded", "unknown", "codex-ide", "8650b828-b3a9-4db4-81c0-64d0fee6dd70"} {
		if !shown[id] {
			t.Errorf("hideHeadless=true hid %s, want it shown", id)
		}
	}
	for _, id := range []string{"headless-cli", "headless-ts", "codex-exec", "codex-subagent"} {
		if shown[id] {
			t.Errorf("hideHeadless=true showed %s, want it hidden", id)
		}
	}

	all := ids(false)
	for _, s := range seed {
		if !all[s.sessionID] {
			t.Errorf("hideHeadless=false hid %s, want every session shown", s.sessionID)
		}
	}
}

// CountHeadlessSessions counts the sessions pressing 'a' would add to the
// list: headless sessions that pass every other ListSessions filter.
func TestCountHeadlessSessions(t *testing.T) {
	database := newSessionTestDB(t)
	seed := []struct {
		sessionID, project, entrypoint string
		withMessage                    bool
	}{
		{"interactive", "/test/project", "cli", true},
		{"headless-here", "/test/project", "sdk-cli", true},
		{"headless-there", "/other/project", "sdk-ts", true},
		{"headless-empty", "/test/project", "sdk-cli", false}, // no messages: never listed
		{"codex-exec", "/test/project", "exec", true},
		{"codex-subagent", "/other/project", "subagent", true},
	}
	for _, s := range seed {
		res, err := database.Exec(`
			INSERT INTO sessions (session_id, project_path, summary, provider, entrypoint, created_at, updated_at)
			VALUES (?, ?, 'Test session', 'claude', ?, datetime('now'), datetime('now'))
		`, s.sessionID, s.project, s.entrypoint)
		if err != nil {
			t.Fatal(err)
		}
		if !s.withMessage {
			continue
		}
		rowID, err := res.LastInsertId()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := database.Exec(`
			INSERT INTO messages (uuid, session_id, type, sender, text_content, timestamp, sequence)
			VALUES (?, ?, 'user', 'user', 'hello', datetime('now'), 1)
		`, s.sessionID+"-msg", rowID); err != nil {
			t.Fatal(err)
		}
	}

	for _, tc := range []struct {
		opts ListSessionsOptions
		want int
	}{
		{ListSessionsOptions{}, 4},
		{ListSessionsOptions{ProjectPath: "/other"}, 2},
		{ListSessionsOptions{Provider: "codex"}, 0},
	} {
		got, err := database.CountHeadlessSessions(tc.opts)
		if err != nil {
			t.Fatalf("CountHeadlessSessions(%+v) error = %v", tc.opts, err)
		}
		if got != tc.want {
			t.Errorf("CountHeadlessSessions(%+v) = %d, want %d", tc.opts, got, tc.want)
		}
		shown, hidden := tc.opts, tc.opts
		hidden.HideHeadless = true
		all, err := database.ListSessions(shown)
		if err != nil {
			t.Fatal(err)
		}
		visible, err := database.ListSessions(hidden)
		if err != nil {
			t.Fatal(err)
		}
		if diff := len(all) - len(visible); got != diff {
			t.Errorf("CountHeadlessSessions(%+v) = %d, but pressing 'a' adds %d sessions", tc.opts, got, diff)
		}
	}
}

// A session's fallback title skips Claude Code's records of slash commands,
// and a session with no user message is titled with its first assistant
// message instead of having no title.
func TestSummaryFallbackSkipsCommandsAndUsesAssistant(t *testing.T) {
	database := newSessionTestDB(t)
	sessions := map[string][][2]string{
		"after-command": {
			{"user", "<local-command-caveat>The command below was run directly in Claude Code, not sent to you as a request.</local-command-caveat>"},
			{"user", "<command-name>/model</command-name>"},
			{"user", "<local-command-stdout>Set model to opus</local-command-stdout>"},
			{"user", "find the pelican session"},
		},
		"assistant-only": {
			{"assistant", "Phase 3 audit complete across all 9 repositories."},
		},
	}
	for id, msgs := range sessions {
		res, err := database.Exec(`
			INSERT INTO sessions (session_id, project_path, summary, provider, created_at, updated_at)
			VALUES (?, '/p', '', 'claude', datetime('now'), datetime('now'))
		`, id)
		if err != nil {
			t.Fatal(err)
		}
		rowID, err := res.LastInsertId()
		if err != nil {
			t.Fatal(err)
		}
		for i, m := range msgs {
			if _, err := database.Exec(`
				INSERT INTO messages (uuid, session_id, type, sender, text_content, timestamp, sequence)
				VALUES (?, ?, ?, ?, ?, datetime('now'), ?)
			`, fmt.Sprintf("%s-%d", id, i), rowID, m[0], m[0], m[1], i+1); err != nil {
				t.Fatal(err)
			}
		}
	}
	want := map[string]string{
		"after-command":  "find the pelican session",
		"assistant-only": "Phase 3 audit complete across all 9 repositories.",
	}
	for id, title := range want {
		var got string
		if err := database.QueryRow(`
			SELECT `+SummaryExpr+` FROM sessions s LEFT JOIN session_summaries ss ON s.id = ss.session_id
			WHERE s.session_id = ?`, id).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != title {
			t.Errorf("%s: title = %q, want %q", id, got, title)
		}
	}
}

// A session's detail has the same title as its row in the session list: with
// no stored summary, its first prompt.
func TestGetSessionDetailSummaryFallsBackToFirstPrompt(t *testing.T) {
	database, err := New(filepath.Join(t.TempDir(), "detail.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	res, err := database.Exec(`INSERT INTO sessions (session_id, project_path, summary, created_at, updated_at)
		VALUES ('untitled', '/p', '', datetime('now'), datetime('now'))`)
	if err != nil {
		t.Fatal(err)
	}
	row, _ := res.LastInsertId()
	if _, err := database.Exec(`INSERT INTO messages (uuid, session_id, type, sender, text_content, timestamp, sequence)
		VALUES ('m1', ?, 'user', 'human', 'Plan the migration', datetime('now'), 1)`, row); err != nil {
		t.Fatal(err)
	}
	detail, err := database.GetSessionDetail("untitled")
	if err != nil {
		t.Fatal(err)
	}
	if detail.Summary != "Plan the migration" {
		t.Errorf("Summary = %q, want the first prompt", detail.Summary)
	}
}
