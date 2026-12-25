package mcp

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/neilberkman/ccrider/internal/core/db"
	"github.com/neilberkman/ccrider/internal/core/liveness"
)

// search_sessions ranks by relevance unless asked for sort "recent", and
// match_count counts every matching message, not only the snippets returned.
func TestSearchSessionsSortAndMatchCount(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	database, err := db.New(filepath.Join(t.TempDir(), "sort.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	res, err := database.Exec(`INSERT INTO sessions (session_id, project_path, summary, created_at, updated_at)
		VALUES ('spread', '/project', 'Release work', datetime('now'), datetime('now'))`)
	if err != nil {
		t.Fatal(err)
	}
	rowID, _ := res.LastInsertId()
	texts := []string{"use the staging cluster"}
	for i := range 6 {
		texts = append(texts, fmt.Sprintf("deploy attempt %d", i))
	}
	for i, text := range texts {
		if _, err := database.Exec(`INSERT INTO messages (uuid, session_id, type, text_content, timestamp, sequence)
			VALUES (?, ?, 'user', ?, datetime('now'), ?)`, fmt.Sprintf("m%d", i), rowID, text, i+1); err != nil {
			t.Fatal(err)
		}
	}
	handler := makeSearchSessionsHandler(database, &liveness.Cache{}, newServerSyncer(database))
	call := func(args map[string]any) (string, bool) {
		t.Helper()
		result, err := handler(context.Background(), mcp.CallToolRequest{Params: mcp.CallToolParams{Name: "search_sessions", Arguments: args}})
		if err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		for _, c := range result.Content {
			if tc, ok := c.(mcp.TextContent); ok {
				b.WriteString(tc.Text)
			}
		}
		return b.String(), result.IsError
	}

	out, isErr := call(map[string]any{"query": "deploy staging"})
	if isErr || !strings.Contains(out, "spread") {
		t.Fatalf("relevance search: %s, want the session with the words in different messages", out)
	}
	if !regexp.MustCompile(`"match_count":\s*7\b`).MatchString(out) {
		t.Errorf("relevance search: %s, want match_count 7", out)
	}
	if out, isErr = call(map[string]any{"query": "deploy staging", "sort": "recent"}); isErr || strings.Contains(out, "spread") {
		t.Errorf("recent search: %s, want no session, since no one message has both words", out)
	}
	if out, isErr = call(map[string]any{"query": "deploy", "sort": "oldest"}); !isErr || !strings.Contains(out, "sort") {
		t.Errorf("sort oldest: %s, want a tool error about the sort", out)
	}
}
