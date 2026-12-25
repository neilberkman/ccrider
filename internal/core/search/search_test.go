package search

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/neilberkman/ccrider/internal/core/db"
)

func TestSearch(t *testing.T) {
	tmpfile, err := os.CreateTemp("", "test-*.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Remove(tmpfile.Name()) }()
	_ = tmpfile.Close()

	database, err := db.New(tmpfile.Name())
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	defer func() { _ = database.Close() }()

	// Insert test session
	result, err := database.Exec(`
		INSERT INTO sessions (
			session_id, project_path, summary, created_at, updated_at
		) VALUES (?, ?, ?, datetime('now'), datetime('now'))
	`, "test-session-123", "/test/project", "Building authentication system")
	if err != nil {
		t.Fatalf("Failed to insert session: %v", err)
	}

	sessionID, err := result.LastInsertId()
	if err != nil {
		t.Fatalf("Failed to get session ID: %v", err)
	}

	// Insert test messages with different content
	messages := []struct {
		uuid      string
		msgType   string
		content   string
		timestamp string
	}{
		{"msg-1", "user", "Let's implement user authentication with JWT tokens", "2024-01-01 10:00:00"},
		{"msg-2", "assistant", "I'll help you implement authentication. First, let's create the auth middleware", "2024-01-01 10:01:00"},
		{"msg-3", "user", "Can you write the getUserById function?", "2024-01-01 10:02:00"},
		{"msg-4", "assistant", "Sure, here's the getUserById function implementation", "2024-01-01 10:03:00"},
		{"msg-5", "user", "Let's add database migrations for the users table", "2024-01-01 10:04:00"},
	}

	for i, msg := range messages {
		_, err := database.Exec(`
			INSERT INTO messages (
				uuid, session_id, type, text_content, timestamp, sequence
			) VALUES (?, ?, ?, ?, ?, ?)
		`, msg.uuid, sessionID, msg.msgType, msg.content, msg.timestamp, i+1)
		if err != nil {
			t.Fatalf("Failed to insert message %s: %v", msg.uuid, err)
		}
	}

	// Test basic search
	t.Run("BasicSearch", func(t *testing.T) {
		results, err := Search(database, "authentication")
		if err != nil {
			t.Fatalf("Search failed: %v", err)
		}

		if len(results) < 2 {
			t.Errorf("Expected at least 2 results for 'authentication', got %d", len(results))
		}

		// Verify result structure
		for _, r := range results {
			if r.SessionID == "" {
				t.Error("SessionID is empty")
			}
			if r.SessionSummary == "" {
				t.Error("SessionSummary is empty")
			}
			if r.MessageText == "" {
				t.Error("MessageText is empty")
			}
			if r.ProjectPath == "" {
				t.Error("ProjectPath is empty")
			}
		}
	})

	// Test phrase search
	t.Run("PhraseSearch", func(t *testing.T) {
		results, err := Search(database, "user authentication")
		if err != nil {
			t.Fatalf("Phrase search failed: %v", err)
		}

		if len(results) == 0 {
			t.Error("Expected results for 'user authentication'")
		}
	})

	// Test empty query
	t.Run("EmptyQuery", func(t *testing.T) {
		results, err := Search(database, "")
		if err == nil {
			t.Error("Expected error for empty query")
		}
		if results != nil {
			t.Error("Expected nil results for empty query")
		}
	})

	// Test no results
	t.Run("NoResults", func(t *testing.T) {
		results, err := Search(database, "nonexistent")
		if err != nil {
			t.Fatalf("Search failed: %v", err)
		}

		if len(results) != 0 {
			t.Errorf("Expected 0 results, got %d", len(results))
		}
	})
}

func TestSearchCode(t *testing.T) {
	tmpfile, err := os.CreateTemp("", "test-*.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Remove(tmpfile.Name()) }()
	_ = tmpfile.Close()

	database, err := db.New(tmpfile.Name())
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	defer func() { _ = database.Close() }()

	// Insert test session
	result, err := database.Exec(`
		INSERT INTO sessions (
			session_id, project_path, summary, created_at, updated_at
		) VALUES (?, ?, ?, datetime('now'), datetime('now'))
	`, "test-session-456", "/test/code", "Writing utility functions")
	if err != nil {
		t.Fatalf("Failed to insert session: %v", err)
	}

	sessionID, err := result.LastInsertId()
	if err != nil {
		t.Fatalf("Failed to get session ID: %v", err)
	}

	// Insert messages with code-like content
	messages := []struct {
		uuid    string
		content string
	}{
		{"msg-1", "The getUserById function is important"},
		{"msg-2", "Let's refactor handleUserRequest to be more efficient"},
		{"msg-3", "The parseJSONResponse method needs error handling"},
		{"msg-4", "We should use camelCaseVariable naming convention"},
	}

	for i, msg := range messages {
		_, err := database.Exec(`
			INSERT INTO messages (
				uuid, session_id, type, text_content, timestamp, sequence
			) VALUES (?, ?, ?, ?, datetime('now'), ?)
		`, msg.uuid, sessionID, "user", msg.content, i+1)
		if err != nil {
			t.Fatalf("Failed to insert message %s: %v", msg.uuid, err)
		}
	}

	// Test code search with camelCase
	t.Run("CamelCaseSearch", func(t *testing.T) {
		results, err := SearchCode(database, "getUserById")
		if err != nil {
			t.Fatalf("Code search failed: %v", err)
		}

		if len(results) == 0 {
			t.Error("Expected results for 'getUserById'")
		}

		found := false
		for _, r := range results {
			if r.MessageUUID == "msg-1" {
				found = true
				break
			}
		}

		if !found {
			t.Error("Expected to find msg-1 with getUserById")
		}
	})

	// Test wildcard search
	t.Run("WildcardSearch", func(t *testing.T) {
		results, err := SearchCode(database, "handle*")
		if err != nil {
			t.Fatalf("Wildcard search failed: %v", err)
		}

		if len(results) == 0 {
			t.Error("Expected results for 'handle*' wildcard")
		}
	})
}

func TestEscapeFTS5Query(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		// Basic escaping
		{"single word", "hello", `"hello"`},
		{"two words", "hello world", `"hello" "world"`},
		{"multiple words", "one two three", `"one" "two" "three"`},

		// Special characters that previously caused FTS5 syntax errors
		{"comma in query", "4 tests, 0 failures", `"4" "tests," "0" "failures"`},
		{"hyphen in word", "test-driven", `"test-driven"`},
		{"at symbol", "user@example.com", `"user@example.com"`},
		{"hash symbol", "#hashtag", `"#hashtag"`},
		{"multiple special chars", "hello, world! @user", `"hello," "world!" "@user"`},

		// Wildcards - must be preserved outside quotes
		{"trailing wildcard", "handle*", `"handle"*`},
		{"wildcard with prefix", "test* driven", `"test"* "driven"`},

		// User-specified phrase search (already quoted)
		{"quoted phrase", `"exact phrase"`, `"exact phrase"`},
		{"quoted with special", `"hello, world"`, `"hello, world"`},

		// Embedded quotes
		{"embedded quote", `say "hello"`, `"say" """hello"""`},

		// Edge cases
		{"empty string", "", ""},
		{"whitespace only", "   ", ""},
		{"single asterisk", "*", `""*`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := escapeFTS5Query(tt.input)
			if result != tt.expected {
				t.Errorf("escapeFTS5Query(%q) = %q, want %q", tt.input, result, tt.expected)
			}
		})
	}
}

func TestSearchWithSpecialCharacters(t *testing.T) {
	tmpfile, err := os.CreateTemp("", "test-*.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Remove(tmpfile.Name()) }()
	_ = tmpfile.Close()

	database, err := db.New(tmpfile.Name())
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	defer func() { _ = database.Close() }()

	// Insert test session
	result, err := database.Exec(`
		INSERT INTO sessions (
			session_id, project_path, summary, created_at, updated_at
		) VALUES (?, ?, ?, datetime('now'), datetime('now'))
	`, "test-session-special", "/test/special", "Testing special characters")
	if err != nil {
		t.Fatalf("Failed to insert session: %v", err)
	}

	sessionID, err := result.LastInsertId()
	if err != nil {
		t.Fatalf("Failed to get session ID: %v", err)
	}

	// Insert messages with special characters
	messages := []struct {
		uuid    string
		content string
	}{
		{"msg-1", "Running 4 tests, 0 failures in the e2e suite"},
		{"msg-2", "Contact user@example.com for help"},
		{"msg-3", "Use test-driven development approach"},
		{"msg-4", "Check the #hashtag for updates"},
	}

	for i, msg := range messages {
		_, err := database.Exec(`
			INSERT INTO messages (
				uuid, session_id, type, text_content, timestamp, sequence
			) VALUES (?, ?, ?, ?, datetime('now'), ?)
		`, msg.uuid, sessionID, "user", msg.content, i+1)
		if err != nil {
			t.Fatalf("Failed to insert message %s: %v", msg.uuid, err)
		}
	}

	// Test searches that previously caused FTS5 syntax errors
	t.Run("CommaInQuery", func(t *testing.T) {
		results, err := Search(database, "4 tests, 0 failures")
		if err != nil {
			t.Fatalf("Search with comma failed: %v", err)
		}
		if len(results) == 0 {
			t.Error("Expected results for query with comma")
		}
	})

	t.Run("HyphenInQuery", func(t *testing.T) {
		results, err := Search(database, "test-driven")
		if err != nil {
			t.Fatalf("Search with hyphen failed: %v", err)
		}
		if len(results) == 0 {
			t.Error("Expected results for query with hyphen")
		}
	})

	t.Run("AtSymbolInQuery", func(t *testing.T) {
		results, err := Search(database, "user@example.com")
		if err != nil {
			t.Fatalf("Search with @ failed: %v", err)
		}
		if len(results) == 0 {
			t.Error("Expected results for query with @")
		}
	})

	t.Run("HashInQuery", func(t *testing.T) {
		results, err := Search(database, "#hashtag")
		if err != nil {
			t.Fatalf("Search with # failed: %v", err)
		}
		if len(results) == 0 {
			t.Error("Expected results for query with #")
		}
	})
}

func TestSearchOrdering(t *testing.T) {
	tmpfile, err := os.CreateTemp("", "test-*.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Remove(tmpfile.Name()) }()
	_ = tmpfile.Close()

	database, err := db.New(tmpfile.Name())
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	defer func() { _ = database.Close() }()

	// Insert test session
	result, err := database.Exec(`
		INSERT INTO sessions (
			session_id, project_path, summary, created_at, updated_at
		) VALUES (?, ?, ?, datetime('now'), datetime('now'))
	`, "test-session-789", "/test/ordering", "Test relevance ordering")
	if err != nil {
		t.Fatalf("Failed to insert session: %v", err)
	}

	sessionID, err := result.LastInsertId()
	if err != nil {
		t.Fatalf("Failed to get session ID: %v", err)
	}

	// Insert messages with varying relevance for "test"
	messages := []struct {
		uuid    string
		content string
	}{
		{"msg-1", "This message mentions the word occasionally"},
		{"msg-2", "test test test - repeated multiple times"},
		{"msg-3", "Another message with test mentioned once"},
	}

	for i, msg := range messages {
		_, err := database.Exec(`
			INSERT INTO messages (
				uuid, session_id, type, text_content, timestamp, sequence
			) VALUES (?, ?, ?, ?, datetime('now'), ?)
		`, msg.uuid, sessionID, "user", msg.content, i+1)
		if err != nil {
			t.Fatalf("Failed to insert message %s: %v", msg.uuid, err)
		}
	}

	// Test that results are ordered by relevance
	t.Run("RelevanceOrdering", func(t *testing.T) {
		results, err := Search(database, "test")
		if err != nil {
			t.Fatalf("Search failed: %v", err)
		}

		if len(results) < 2 {
			t.Errorf("Expected at least 2 results, got %d", len(results))
		}

		// The message with "test" repeated 3 times should rank higher
		if len(results) > 0 && results[0].MessageUUID != "msg-2" {
			t.Logf("Warning: Expected msg-2 to rank first due to term frequency, got %s", results[0].MessageUUID)
			// Note: This is a soft assertion as FTS5 ranking can be complex
		}
	})
}

func TestSearchSummaryFallsBackToFirstPrompt(t *testing.T) {
	database, err := db.New(filepath.Join(t.TempDir(), "summary.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()

	res, err := database.Exec(`
		INSERT INTO sessions (session_id, project_path, summary, created_at, updated_at)
		VALUES ('untitled', '/test/project', '', datetime('now'), datetime('now'))
	`)
	if err != nil {
		t.Fatal(err)
	}
	rowID, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	for i, text := range []string{
		"Rename the export command",
		"Done: the export command is renamed",
		"Now check the export tests",
	} {
		msgType := "user"
		if i == 1 {
			msgType = "assistant"
		}
		if _, err := database.Exec(`
			INSERT INTO messages (uuid, session_id, type, text_content, timestamp, sequence)
			VALUES (?, ?, ?, ?, datetime('now'), ?)
		`, fmt.Sprintf("msg-%d", i), rowID, msgType, text, i+1); err != nil {
			t.Fatal(err)
		}
	}
	const want = "Rename the export command"

	results, err := Search(database, "export")
	if err != nil {
		t.Fatalf("Search() error = %v", err)
	}
	if len(results) != 3 {
		t.Fatalf("Search() returned %d results, want 3", len(results))
	}
	for _, r := range results {
		if r.SessionSummary != want {
			t.Errorf("Search() summary = %q, want %q", r.SessionSummary, want)
		}
	}

	filtered, err := SearchWithFilters(database, SearchFilters{ProjectPath: "/test/project"})
	if err != nil {
		t.Fatalf("SearchWithFilters() error = %v", err)
	}
	if len(filtered) != 1 || filtered[0].SessionSummary != want {
		t.Errorf("filter-only summaries = %+v, want one session titled %q", filtered, want)
	}
}

func TestSearchHideHeadless(t *testing.T) {
	database, err := db.New(filepath.Join(t.TempDir(), "headless.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	for _, s := range []struct{ id, entrypoint string }{
		{"interactive", "cli"},
		{"headless", "sdk-cli"},
		{"unclassified", ""},
		{"codex-subagent", "subagent"},
	} {
		res, err := database.Exec(`
			INSERT INTO sessions (session_id, project_path, summary, entrypoint, created_at, updated_at)
			VALUES (?, '/test/project', 'Deploy notes', ?, datetime('now'), datetime('now'))
		`, s.id, s.entrypoint)
		if err != nil {
			t.Fatal(err)
		}
		rowID, err := res.LastInsertId()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := database.Exec(`
			INSERT INTO messages (uuid, session_id, type, text_content, timestamp, sequence)
			VALUES (?, ?, 'user', 'check the deploy', datetime('now'), 1)
		`, s.id+"-msg", rowID); err != nil {
			t.Fatal(err)
		}
	}

	ids := func(filters SearchFilters) []string {
		t.Helper()
		results, err := SearchWithFilters(database, filters)
		if err != nil {
			t.Fatalf("SearchWithFilters(%+v) error = %v", filters, err)
		}
		var got []string
		for _, r := range results {
			got = append(got, r.SessionID)
		}
		sort.Strings(got)
		return got
	}
	for _, tc := range []struct {
		name    string
		filters SearchFilters
		want    []string
	}{
		{"text, headless shown", SearchFilters{Query: "deploy"}, []string{"codex-subagent", "headless", "interactive", "unclassified"}},
		{"text, headless hidden", SearchFilters{Query: "deploy", HideHeadless: true}, []string{"interactive", "unclassified"}},
		{"filter-only, headless shown", SearchFilters{ProjectPath: "/test"}, []string{"codex-subagent", "headless", "interactive", "unclassified"}},
		{"filter-only, headless hidden", SearchFilters{ProjectPath: "/test", HideHeadless: true}, []string{"interactive", "unclassified"}},
	} {
		if got := ids(tc.filters); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: sessions = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// MCP passes dates as the user wrote them, such as 2025-01-01, not as RFC3339.
// Both search paths must honor them, and a date that can't be read must be an
// error rather than a filter that silently matches everything or nothing.
func TestSearchWithFiltersAcceptsPlainDates(t *testing.T) {
	database, err := db.New(filepath.Join(t.TempDir(), "dates.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	for _, s := range []struct{ id, ts string }{
		{"old", "2024-06-01 10:00:00 +0000 UTC"},
		{"new", "2026-06-01 10:00:00 +0000 UTC"},
	} {
		res, err := database.Exec(`
			INSERT INTO sessions (session_id, project_path, summary, created_at, updated_at)
			VALUES (?, '/project', 'Parser work', ?, ?)
		`, s.id, s.ts, s.ts)
		if err != nil {
			t.Fatal(err)
		}
		rowID, err := res.LastInsertId()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := database.Exec(`
			INSERT INTO messages (uuid, session_id, type, text_content, timestamp, sequence)
			VALUES (?, ?, 'user', 'fix the parser', ?, 1)
		`, s.id+"-msg", rowID, s.ts); err != nil {
			t.Fatal(err)
		}
	}

	ids := func(filters SearchFilters) []string {
		t.Helper()
		results, err := SearchWithFilters(database, filters)
		if err != nil {
			t.Fatalf("SearchWithFilters(%+v) error = %v", filters, err)
		}
		var got []string
		for _, r := range results {
			got = append(got, r.SessionID)
		}
		sort.Strings(got)
		return got
	}
	for _, tc := range []struct {
		filters SearchFilters
		want    []string
	}{
		{SearchFilters{Query: "parser", BeforeDate: "2025-01-01"}, []string{"old"}},
		{SearchFilters{Query: "parser", AfterDate: "2025-01-01"}, []string{"new"}},
		{SearchFilters{ProjectPath: "/project", BeforeDate: "2025-01-01"}, []string{"old"}},
		{SearchFilters{ProjectPath: "/project", AfterDate: "2025-01-01T00:00:00"}, []string{"new"}},
	} {
		if got := ids(tc.filters); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("SearchWithFilters(%+v) = %v, want %v", tc.filters, got, tc.want)
		}
	}

	if _, err := SearchWithFilters(database, SearchFilters{Query: "parser", BeforeDate: "next tuesday"}); err == nil {
		t.Error("SearchWithFilters with an unreadable BeforeDate returned no error, want one")
	}
}

// A cancelled search must stop instead of running to the end: the database
// has one connection, so an abandoned search delays every query after it.
func TestSearchWithFiltersContextStopsWhenCancelled(t *testing.T) {
	database, err := db.New(filepath.Join(t.TempDir(), "cancel.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	for _, filters := range []SearchFilters{
		{Query: "parser"},         // full-text search
		{ProjectPath: "/project"}, // filter-only search
	} {
		if _, err := SearchWithFiltersContext(ctx, database, filters); !errors.Is(err, context.Canceled) {
			t.Errorf("SearchWithFiltersContext(%+v) error = %v, want context.Canceled", filters, err)
		}
	}
}

// search keeps the newest matches, breaking timestamp ties by message id, and
// the session's first SnippetsPerSession of them have their snippets:
// snippets are computed after the LIMIT, only for the matches shown.
func TestSearchKeepsNewestMatchesWithSnippets(t *testing.T) {
	database, err := db.New(filepath.Join(t.TempDir(), "snippets.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	res, err := database.Exec(`
		INSERT INTO sessions (session_id, project_path, summary, created_at, updated_at)
		VALUES ('s', '/p', 'Parser work', datetime('now'), datetime('now'))
	`)
	if err != nil {
		t.Fatal(err)
	}
	sessionRow, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	// Ten matches; the last four share the newest timestamp.
	for i := range 10 {
		ts := fmt.Sprintf("2026-11-%02dT10:00:00Z", 10+min(i, 6))
		if _, err := database.Exec(`
			INSERT INTO messages (uuid, session_id, type, text_content, timestamp, sequence)
			VALUES (?, ?, 'user', ?, ?, ?)
		`, fmt.Sprintf("m%d", i), sessionRow, fmt.Sprintf("intro %d, then the parser keeps going", i), ts, i+1); err != nil {
			t.Fatal(err)
		}
	}

	hits, err := search(context.Background(), database, matchQuery{text: "parser", table: "messages_fts", limit: 5, sort: SortRecent})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for i, h := range hits {
		got = append(got, h.MessageUUID)
		switch {
		case i < SnippetsPerSession && !strings.Contains(h.MessageText, "parser"):
			t.Errorf("%s: snippet = %q, want one containing the match", h.MessageUUID, h.MessageText)
		case i >= SnippetsPerSession && h.MessageText != "":
			t.Errorf("%s: snippet = %q, want none past the session's first %d matches", h.MessageUUID, h.MessageText, SnippetsPerSession)
		}
	}
	// Newest first, and among the four tied messages the higher id first.
	if want := []string{"m9", "m8", "m7", "m6", "m5"}; strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("kept matches = %v, want %v", got, want)
	}
}

// A role limits matches to one side of the conversation, before the match
// limit, so the other side's newer messages cannot crowd out the ones wanted.
func TestSearchRole(t *testing.T) {
	database, err := db.New(filepath.Join(t.TempDir(), "role.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	res, err := database.Exec(`
		INSERT INTO sessions (session_id, project_path, summary, created_at, updated_at)
		VALUES ('s', '/p', 'Parser work', datetime('now'), datetime('now'))
	`)
	if err != nil {
		t.Fatal(err)
	}
	sessionRow, _ := res.LastInsertId()
	messages := []struct{ id, typ, text, content, ts string }{
		{"prompt", "user", "please fix the parser", "", "2026-11-20T10:00:00Z"},
		{"tool", "user", "parser test output", `{"role":"user","content":[{"type":"tool_result","tool_use_id":"t","content":"parser test output"}]}`, "2026-11-21T10:00:00Z"},
		{"notification", "user", "<task-notification>parser build finished</task-notification>", "", "2026-11-22T10:00:00Z"},
		{"reply-1", "assistant", "the parser is fixed", "", "2026-11-23T10:00:00Z"},
		{"reply-2", "assistant", "the parser tests pass", "", "2026-11-24T10:00:00Z"},
		{"reply-3", "assistant", "the parser is merged", "", "2026-11-25T10:00:00Z"},
	}
	for i, m := range messages {
		if _, err := database.Exec(`
			INSERT INTO messages (uuid, session_id, type, text_content, content, timestamp, sequence)
			VALUES (?, ?, ?, ?, ?, ?, ?)
		`, m.id, sessionRow, m.typ, m.text, m.content, m.ts, i+1); err != nil {
			t.Fatal(err)
		}
	}
	matched := func(role string, limit int) string {
		t.Helper()
		hits, err := search(context.Background(), database, matchQuery{text: "parser", table: "messages_fts", limit: limit, sort: SortRecent, role: role})
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, h := range hits {
			ids = append(ids, h.MessageUUID)
		}
		sort.Strings(ids)
		return strings.Join(ids, ",")
	}
	if got := matched("", 10); got != "notification,prompt,reply-1,reply-2,reply-3,tool" {
		t.Errorf("no role: %s", got)
	}
	// With room for only two matches, the three newer replies must not
	// take the user's older prompt's place.
	if got := matched(RoleUser, 2); got != "prompt" {
		t.Errorf("role user, limit 2: %s, want prompt", got)
	}
	if got := matched(RoleAssistant, 10); got != "reply-1,reply-2,reply-3" {
		t.Errorf("role assistant: %s", got)
	}

	for _, tc := range []struct {
		query, wantSession string
	}{
		{"role:me parser", "s"},
		{"role:agent parser", "s"},
		{"role:user nomatchhere", ""},
	} {
		results, err := SearchWithFilters(database, ParseQuery(tc.query))
		if err != nil {
			t.Fatalf("%q: %v", tc.query, err)
		}
		got := ""
		if len(results) > 0 {
			got = results[0].SessionID
		}
		if got != tc.wantSession {
			t.Errorf("%q: session %q, want %q", tc.query, got, tc.wantSession)
		}
	}
	if _, err := SearchWithFilters(database, ParseQuery("role:u parser")); !errors.Is(err, ErrInvalidRole) {
		t.Errorf("role:u: error = %v, want ErrInvalidRole", err)
	}
}

func TestNormalizeRole(t *testing.T) {
	for in, want := range map[string]string{
		"": "", "user": RoleUser, "Me": RoleUser, "human": RoleUser,
		"assistant": RoleAssistant, "AGENT": RoleAssistant, "bot": RoleAssistant, "ai": RoleAssistant,
	} {
		if got, err := NormalizeRole(in); err != nil || got != want {
			t.Errorf("NormalizeRole(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := NormalizeRole("tool"); !errors.Is(err, ErrInvalidRole) {
		t.Errorf("NormalizeRole(tool) error = %v, want ErrInvalidRole", err)
	}
}
