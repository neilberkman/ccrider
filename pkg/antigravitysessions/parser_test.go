package antigravitysessions

import (
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/neilberkman/ccrider/pkg/ccsessions"
)

func TestParseAll(t *testing.T) {
	root := filepath.Join("testdata", "basic")
	sessions, err := ParseAll(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 {
		t.Fatalf("ParseAll() returned %d sessions, want 1", len(sessions))
	}
	session := sessions[0]
	if session.SessionID != "11111111-2222-3333-4444-555555555555" || session.ImportID != session.SessionID {
		t.Fatalf("session identifiers = %q/%q", session.SessionID, session.ImportID)
	}
	if session.ProjectPath != "/redacted/antigravity-project" {
		t.Fatalf("ProjectPath = %q", session.ProjectPath)
	}
	if session.Summary != "Fix Antigravity support" {
		t.Fatalf("Summary = %q", session.Summary)
	}
	if len(session.Messages) != 2 {
		t.Fatalf("message count = %d, want 2", len(session.Messages))
	}
	user := session.Messages[0]
	if user.Type != "user" || user.Sender != "human" || user.TextContent != "Fix Antigravity support" {
		t.Fatalf("user = %#v", user)
	}
	if user.CWD != session.ProjectPath {
		t.Fatalf("user CWD = %q, want %q", user.CWD, session.ProjectPath)
	}
	assistant := session.Messages[1]
	if assistant.Type != "assistant" || assistant.Sender != "assistant" || assistant.TextContent != "Antigravity support is ready." {
		t.Fatalf("assistant = %#v", assistant)
	}
	if assistant.UUID == "" || assistant.UUID == user.UUID {
		t.Fatalf("message UUIDs = %q/%q", user.UUID, assistant.UUID)
	}
}

func TestParseAllReturnsNoSessionsForMissingRoot(t *testing.T) {
	sessions, err := ParseAll(filepath.Join(t.TempDir(), "missing"))
	if err != nil {
		t.Fatal(err)
	}
	if sessions != nil {
		t.Fatalf("sessions = %v, want nil", sessions)
	}
}

func TestWorkspaceIndexFallsBackToHistory(t *testing.T) {
	index := workspaceIndex{history: []historyEntry{{
		Display:   "old conversation",
		Timestamp: 1783715875448,
		Workspace: "/redacted/older-project",
	}}}
	got := index.workspaceFor("not-the-latest", "old conversation", time.UnixMilli(1783715875448))
	if got != "/redacted/older-project" {
		t.Fatalf("workspaceFor() = %q", got)
	}
}

func TestDefaultRoots(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	want := []Root{
		{Path: filepath.Join(home, ".gemini", "antigravity-cli"), Provider: "antigravity"},
		{Path: filepath.Join(home, ".gemini", "antigravity-ide"), Provider: "antigravity-ide"},
		{Path: filepath.Join(home, ".gemini", "antigravity"), Provider: "antigravity-desktop"},
	}
	got := DefaultRoots()
	if len(got) != len(want) {
		t.Fatalf("DefaultRoots() = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("DefaultRoots()[%d] = %v, want %v", i, got[i], want[i])
		}
	}
	if DefaultRoot() != want[0].Path {
		t.Errorf("DefaultRoot() = %q, want the CLI root %q", DefaultRoot(), want[0].Path)
	}
}

// The desktop app writes no cache/last_conversations.json or history.jsonl;
// its workspaces are only in conversation_summaries.db.
func TestParseAllResolvesWorkspaceFromSummaries(t *testing.T) {
	const conversationID = "22222222-3333-4444-5555-666666666666"
	root := t.TempDir()
	writeTranscript(t, root, conversationID)
	execSQL(t, filepath.Join(root, "conversation_summaries.db"),
		"CREATE TABLE conversation_summaries (conversation_id text PRIMARY KEY, workspace_uris text NOT NULL)",
		`INSERT INTO conversation_summaries VALUES ('`+conversationID+`', '["file:///redacted/desktop%20project","file:///redacted/other"]')`,
	)

	sessions, err := ParseAll(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 || sessions[0].ProjectPath != "/redacted/desktop project" {
		t.Fatalf("sessions = %+v, want one session in /redacted/desktop project", sessions)
	}
}

// The IDE writes no conversation_summaries.db either; the workspace is only
// in the conversation's own database.
func TestParseAllResolvesWorkspaceFromConversationDB(t *testing.T) {
	const conversationID = "33333333-4444-5555-6666-777777777777"
	root := t.TempDir()
	writeTranscript(t, root, conversationID)
	if err := os.MkdirAll(filepath.Join(root, "conversations"), 0755); err != nil {
		t.Fatal(err)
	}
	workspace := protoField(1, []byte("file:///redacted/ide-project"))
	workspace = append(workspace, protoField(2, []byte("file:///redacted/ide-project"))...)
	metadata := append([]byte{0x10, 0x07}, protoField(1, workspace)...) // a varint field, then the workspace
	execSQL(t, filepath.Join(root, "conversations", conversationID+".db"),
		"CREATE TABLE trajectory_metadata_blob (id text PRIMARY KEY, data blob)",
		"INSERT INTO trajectory_metadata_blob VALUES ('main', x'"+hex.EncodeToString(metadata)+"')",
	)

	sessions, err := ParseAll(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 || sessions[0].ProjectPath != "/redacted/ide-project" {
		t.Fatalf("sessions = %+v, want one session in /redacted/ide-project", sessions)
	}
}

func TestWorkspaceForTrustsSummariesOverConversationDB(t *testing.T) {
	index := workspaceIndex{
		summaries:        map[string]string{"listed": ""},
		conversationsDir: filepath.Join(t.TempDir(), "missing"),
	}
	if got := index.workspaceFor("listed", "", time.Time{}); got != "" {
		t.Fatalf("workspaceFor(listed) = %q, want no workspace", got)
	}
	if got := index.workspaceFor("unlisted", "", time.Time{}); got != "" {
		t.Fatalf("workspaceFor(unlisted) = %q, want no workspace", got)
	}
}

func TestProtoBytesFieldsStopsAtMalformedInput(t *testing.T) {
	message := append(protoField(1, []byte("ok")), 0x0a, 0x7f, 'x') // second field claims 127 bytes
	got := protoBytesFields(message, 1)
	if len(got) != 1 || string(got[0]) != "ok" {
		t.Fatalf("protoBytesFields() = %q, want only the well-formed field", got)
	}
}

func writeTranscript(t *testing.T, root, conversationID string) {
	t.Helper()
	dir := filepath.Join(root, "brain", conversationID, ".system_generated", "logs")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	transcript := `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-10-01T14:07:33Z","content":"<USER_REQUEST>\nhello\n</USER_REQUEST>"}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "transcript.jsonl"), []byte(transcript), 0644); err != nil {
		t.Fatal(err)
	}
}

func execSQL(t *testing.T, dbPath string, statements ...string) {
	t.Helper()
	conn, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	for _, statement := range statements {
		if _, err := conn.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
}

// protoField encodes one length-delimited protobuf field (payloads under 128 bytes).
func protoField(number byte, payload []byte) []byte {
	return append([]byte{number<<3 | 2, byte(len(payload))}, payload...)
}

func TestParseAllReadsOnlyCanonicalTranscripts(t *testing.T) {
	root := t.TempDir()
	writeTranscript(t, root, "canonical")
	for _, rel := range []string{
		"brain/elsewhere/notes/transcript.jsonl",
		"brain/full-only/.system_generated/logs/transcript_full.jsonl",
		"brain/stray.jsonl",
	} {
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(`{"type":"USER_INPUT","content":"x"}`+"\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	// A conversation directory whose .system_generated is a file.
	if err := os.MkdirAll(filepath.Join(root, "brain", "odd"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "brain", "odd", ".system_generated"), nil, 0644); err != nil {
		t.Fatal(err)
	}

	sessions, err := ParseAll(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 || sessions[0].SessionID != "canonical" {
		ids := make([]string, len(sessions))
		for i, s := range sessions {
			ids[i] = s.SessionID
		}
		t.Fatalf("ParseAll() sessions = %v, want [canonical]", ids)
	}
}

func TestFingerprintChangesWithParseAllInputs(t *testing.T) {
	root := t.TempDir()
	writeTranscript(t, root, "first")
	fingerprint := func() string {
		t.Helper()
		fp, err := Fingerprint(root)
		if err != nil {
			t.Fatal(err)
		}
		return fp
	}
	write := func(rel, content string) {
		t.Helper()
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	transcript := filepath.Join(root, "brain", "first", ".system_generated", "logs", "transcript.jsonl")

	previous := fingerprint()
	if again := fingerprint(); again != previous {
		t.Fatal("fingerprint changed with nothing changed")
	}
	steps := []struct {
		name    string
		change  func()
		changes bool
	}{
		{"artifact outside the transcript path", func() { write("brain/first/notes.md", "notes") }, false},
		{"transcript appended", func() {
			f, err := os.OpenFile(transcript, os.O_APPEND|os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = f.WriteString(`{"type":"PLANNER_RESPONSE","content":"more"}` + "\n")
			_ = f.Close()
		}, true},
		{"transcript touched", func() {
			later := time.Now().Add(time.Hour)
			if err := os.Chtimes(transcript, later, later); err != nil {
				t.Fatal(err)
			}
		}, true},
		{"new conversation", func() { writeTranscript(t, root, "second") }, true},
		{"history written", func() { write("history.jsonl", `{"display":"x"}`+"\n") }, true},
		{"workspace cache written", func() { write("cache/last_conversations.json", `{}`) }, true},
		{"summaries database written", func() { write("conversation_summaries.db", "x") }, true},
		{"conversation database written", func() { write("conversations/first.db", "x") }, true},
		{"unrelated file in conversations", func() { write("conversations/readme.txt", "x") }, false},
	}
	for _, step := range steps {
		step.change()
		current := fingerprint()
		if changed := current != previous; changed != step.changes {
			t.Errorf("%s: fingerprint changed = %v, want %v", step.name, changed, step.changes)
		}
		previous = current
	}
}

func TestFingerprintOfMissingRoot(t *testing.T) {
	if _, err := Fingerprint(filepath.Join(t.TempDir(), "missing")); err != nil {
		t.Fatalf("Fingerprint(missing root) error = %v, want nil", err)
	}
}

// writeLastConversations writes the CLI's workspace -> latest conversation
// cache.
func writeLastConversations(t *testing.T, root string, latest map[string]string) {
	t.Helper()
	data, err := json.Marshal(latest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "cache"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "cache", "last_conversations.json"), data, 0644); err != nil {
		t.Fatal(err)
	}
}

// projectPaths parses root repeatedly and returns every project path seen
// for each conversation, so order-dependent results show up as several.
func projectPaths(t *testing.T, root string) map[string]map[string]bool {
	t.Helper()
	seen := make(map[string]map[string]bool)
	for range 30 {
		sessions, err := ParseAll(root)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range sessions {
			if seen[s.SessionID] == nil {
				seen[s.SessionID] = make(map[string]bool)
			}
			seen[s.SessionID][s.ProjectPath] = true
		}
	}
	return seen
}

func TestAmbiguousCacheEntryResolvesThroughRecords(t *testing.T) {
	root := t.TempDir()
	writeTranscript(t, root, "continued")
	writeTranscript(t, root, "solo")
	// "continued" was started in one directory and resumed from another, so
	// the cache lists it as the latest conversation of both.
	writeLastConversations(t, root, map[string]string{
		"/redacted/worktree": "continued",
		"/redacted/lane":     "continued",
		"/redacted/solo":     "solo",
	})
	execSQL(t, filepath.Join(root, "conversation_summaries.db"),
		"CREATE TABLE conversation_summaries (conversation_id text PRIMARY KEY, workspace_uris text NOT NULL)",
		`INSERT INTO conversation_summaries VALUES ('continued', '["file:///redacted/lane"]')`,
	)

	seen := projectPaths(t, root)
	if len(seen["continued"]) != 1 || !seen["continued"]["/redacted/lane"] {
		t.Errorf("continued: project paths %v, want only /redacted/lane from conversation_summaries.db", seen["continued"])
	}
	if len(seen["solo"]) != 1 || !seen["solo"]["/redacted/solo"] {
		t.Errorf("solo: project paths %v, want only /redacted/solo from the cache", seen["solo"])
	}
}

func TestAmbiguousCacheEntryWithoutRecordsIsStable(t *testing.T) {
	root := t.TempDir()
	writeTranscript(t, root, "continued")
	writeLastConversations(t, root, map[string]string{
		"/redacted/b-second": "continued",
		"/redacted/a-first":  "continued",
		"/redacted/c-third":  "continued",
	})

	seen := projectPaths(t, root)
	if len(seen["continued"]) != 1 || !seen["continued"]["/redacted/a-first"] {
		t.Errorf("continued: project paths %v, want only /redacted/a-first, the first candidate", seen["continued"])
	}
}

// ParseChanged leaves out the transcripts the caller has already imported
// and parses the rest; with nothing skipped it is ParseAll.
func TestParseChangedSkipsUnchangedTranscripts(t *testing.T) {
	root := t.TempDir()
	writeTranscript(t, root, "conversation-a")
	writeTranscript(t, root, "conversation-b")

	ids := func(sessions []*ccsessions.ParsedSession) []string {
		var out []string
		for _, s := range sessions {
			out = append(out, s.ImportID)
		}
		return out
	}

	all, err := ParseChanged(root, nil)
	if err != nil {
		t.Fatalf("ParseChanged(nil) error = %v", err)
	}
	if got := ids(all); len(got) != 2 {
		t.Fatalf("ParseChanged(nil) sessions = %v, want both", got)
	}

	// The predicate is asked about each transcript with its current stat.
	asked := map[string]int64{}
	changed, err := ParseChanged(root, func(id string, size int64, mtime time.Time) bool {
		if mtime.IsZero() {
			t.Errorf("%s: zero modification time", id)
		}
		asked[id] = size
		return id == "conversation-a"
	})
	if err != nil {
		t.Fatalf("ParseChanged() error = %v", err)
	}
	if got := ids(changed); len(got) != 1 || got[0] != "conversation-b" {
		t.Errorf("ParseChanged() sessions = %v, want only conversation-b", got)
	}
	for _, s := range all {
		if asked[s.ImportID] != s.FileSize {
			t.Errorf("%s: predicate saw size %d, session records %d", s.ImportID, asked[s.ImportID], s.FileSize)
		}
	}
}
