package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/neilberkman/ccrider/internal/core/db"
	"github.com/neilberkman/ccrider/internal/core/liveness"
)

const freshID = "11111111-2222-3333-4444-555555555555"

// claudeLine is a Claude Code transcript entry. Without text it is a tool
// call, which ccrider does not store but which takes a sequence number.
func claudeLine(n int, text string) string {
	content := fmt.Sprintf(`[{"type":"text","text":%q}]`, text)
	if text == "" {
		content = `[{"type":"tool_use","id":"t1","name":"Bash","input":{}}]`
	}
	if n == 1 {
		return fmt.Sprintf(`{"type":"user","uuid":"u-1","sessionId":%q,"cwd":"/p","timestamp":%q,"message":{"role":"user","content":%q}}`+"\n",
			freshID, time.Now().UTC().Format(time.RFC3339Nano), text)
	}
	return fmt.Sprintf(`{"type":"assistant","uuid":"u-%d","sessionId":%q,"cwd":"/p","timestamp":%q,"message":{"role":"assistant","content":%s}}`+"\n",
		n, freshID, time.Now().UTC().Format(time.RFC3339Nano), content)
}

type freshEnv struct {
	db   *db.DB
	file string
}

func newFreshEnv(t *testing.T) freshEnv {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	for _, name := range []string{"CLAUDE_CONFIG_DIR", "CODEX_HOME"} {
		t.Setenv(name, "")
	}
	dir := filepath.Join(home, ".claude", "projects", "-p")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	database, err := db.New(filepath.Join(t.TempDir(), "fresh.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	return freshEnv{database, filepath.Join(dir, freshID+".jsonl")}
}

func (e freshEnv) write(t *testing.T, lines ...string) {
	t.Helper()
	f, err := os.OpenFile(e.file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(strings.Join(lines, "")); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func callJSON(t *testing.T, handler func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error), args map[string]any) (string, map[string]any) {
	t.Helper()
	var req mcp.CallToolRequest
	req.Params.Arguments = args
	result, err := handler(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	text := result.Content[0].(mcp.TextContent).Text
	var parsed map[string]any
	if err := json.Unmarshal([]byte(text), &parsed); err != nil {
		t.Fatalf("result %q: %v", text, err)
	}
	return text, parsed
}

// Every tool sees what was written just before it was called, even right after
// another sync: no recent pass is recent enough.
func TestToolsReadWhatWasJustWritten(t *testing.T) {
	env := newFreshEnv(t)
	syncer, live := newServerSyncer(env.db), &liveness.Cache{}
	messages := makeGetSessionMessagesHandler(env.db, live, syncer)
	search := makeSearchSessionsHandler(env.db, live, syncer)
	list := makeListRecentSessionsHandler(env.db, live, syncer)

	env.write(t, claudeLine(1, "alpha"))
	if text, _ := callJSON(t, search, map[string]any{"query": "alpha"}); !strings.Contains(text, freshID) {
		t.Fatalf("search right after writing: %s", text)
	}
	for i, word := range []string{"bravo", "charlie", "delta"} {
		env.write(t, claudeLine(i+2, word))
		if i == 1 {
			if text, _ := callJSON(t, search, map[string]any{"query": word}); !strings.Contains(text, word) {
				t.Errorf("search missed %q: %s", word, text)
			}
			continue
		}
		if text, _ := callJSON(t, messages, map[string]any{"session_id": freshID, "last_n": 1}); !strings.Contains(text, word) {
			t.Errorf("get_session_messages missed %q: %s", word, text)
		}
	}
	if text, _ := callJSON(t, list, nil); !strings.Contains(text, `"message_count":4`) || strings.Contains(text, "stale_warning") {
		t.Errorf("list_recent_sessions: %s", text)
	}
}

// Reading one session doesn't depend on the shared sync lease.
func TestSessionReadIsFreshWhileAnotherProcessSyncs(t *testing.T) {
	env := newFreshEnv(t)
	syncer := newServerSyncer(env.db)
	env.write(t, claudeLine(1, "alpha"))
	refreshBeforeRead(t.Context(), syncer)
	if _, err := env.db.Exec(`UPDATE sync_lease SET holder = 'other', expires_at = ? WHERE id = 1`, time.Now().Add(time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	env.write(t, claudeLine(2, "bravo"))
	start := time.Now()
	text, _ := callJSON(t, makeGetSessionMessagesHandler(env.db, &liveness.Cache{}, syncer), map[string]any{"session_id": freshID})
	if !strings.Contains(text, "bravo") || strings.Contains(text, "stale_warning") || time.Since(start) > 10*time.Second {
		t.Errorf("after %v: %s", time.Since(start), text)
	}

	warning := refreshWithin(t.Context(), syncer, 200*time.Millisecond)
	if !strings.Contains(warning, "MAY BE OUT OF DATE") || !strings.Contains(warning, "started 0s ago") && !strings.Contains(warning, "s ago") {
		t.Errorf("warning = %q, want one naming the last sync's age", warning)
	}
}

// context_size counts messages, whatever the gaps between their sequence
// numbers, and the counts say what lies outside.
func TestAroundSequenceCountsMessages(t *testing.T) {
	env := newFreshEnv(t)
	n := 0
	for i := range 7 {
		n++
		env.write(t, claudeLine(n, fmt.Sprintf("message-%d", i)))
		for range 40 {
			n++
			env.write(t, claudeLine(n, ""))
		}
	}
	handler := makeGetSessionMessagesHandler(env.db, &liveness.Cache{}, newServerSyncer(env.db))
	_, all := callJSON(t, handler, map[string]any{"session_id": freshID})
	msgs := all["messages"].([]any)
	if len(msgs) != 7 {
		t.Fatalf("stored %d messages, want 7", len(msgs))
	}
	seq := msgs[3].(map[string]any)["sequence"]
	text, got := callJSON(t, handler, map[string]any{"session_id": freshID, "around_sequence": seq, "context_size": 2})
	if n := len(got["messages"].([]any)); n != 5 || strings.Contains(text, "message-0") || !strings.Contains(text, "message-1") || !strings.Contains(text, "message-5") {
		t.Errorf("around the 4th of 7 with context 2: %s", text)
	}
	if got["messages_before"] != 1.0 || got["messages_after"] != 1.0 {
		t.Errorf("messages_before, after = %v, %v; want 1, 1", got["messages_before"], got["messages_after"])
	}
	if _, tail := callJSON(t, handler, map[string]any{"session_id": freshID, "last_n": 2}); tail["messages_before"] != 5.0 || tail["messages_after"] != 0.0 {
		t.Errorf("last 2 of 7: before %v, after %v; want 5, 0", tail["messages_before"], tail["messages_after"])
	}
}

// Cutting a response to size keeps the message that was asked about.
func TestTrimKeepsTheMessageAskedAbout(t *testing.T) {
	var msgs []MessageDetail
	for i := range 21 {
		msgs = append(msgs, MessageDetail{Sequence: i * 10, Content: strings.Repeat("x", 4000)})
	}
	msgs[10].Content = strings.Repeat("target ", 1000)
	kept, truncated := trimMessagesToFit(msgs, "s", 21, false, 100)
	if !truncated || len(kept) < 3 || kept[0].Sequence >= 100 || kept[len(kept)-1].Sequence <= 100 {
		t.Errorf("truncated %v, kept %d messages, want some on both sides of 100", truncated, len(kept))
	}
}

// A search leaves automated sessions out and says so, unless it asks for them
// or is for one session, which may be the caller's own.
func TestSearchHidesAutomatedSessions(t *testing.T) {
	env := newFreshEnv(t)
	handler := makeSearchSessionsHandler(env.db, &liveness.Cache{}, newServerSyncer(env.db))
	env.write(t, claudeLine(1, "zebra parser"))
	callJSON(t, handler, map[string]any{"query": "zebra"})
	if _, err := env.db.Exec(`UPDATE sessions SET entrypoint = 'sdk-cli'`); err != nil {
		t.Fatal(err)
	}

	text, got := callJSON(t, handler, map[string]any{"query": "zebra"})
	if got["sessions"] != nil || got["hidden_note"] != "1 automated session also matches and is not listed. Set include_headless to search them." {
		t.Errorf("default search: %s", text)
	}
	for name, args := range map[string]map[string]any{
		"include_headless":   {"query": "zebra", "include_headless": true},
		"current_session_id": {"query": "zebra", "current_session_id": freshID},
		"anchor_phrase":      {"query": "zebra", "anchor_phrase": "zebra parser"},
	} {
		if text, got := callJSON(t, handler, args); !strings.Contains(text, freshID) || got["hidden_note"] != nil {
			t.Errorf("%s: %s", name, text)
		}
	}
	list := makeListRecentSessionsHandler(env.db, &liveness.Cache{}, newServerSyncer(env.db))
	if text, got := callJSON(t, list, nil); got["sessions"] != nil || got["hidden_note"] != "1 automated session is not listed. Set include_headless to list them." {
		t.Errorf("default list: %s", text)
	}
	if text, got := callJSON(t, list, map[string]any{"include_headless": true}); !strings.Contains(text, freshID) || got["hidden_note"] != nil {
		t.Errorf("list with include_headless: %s", text)
	}
	if text, got := callJSON(t, handler, map[string]any{"query": "giraffe"}); got["hidden_note"] != nil {
		t.Errorf("nothing hidden: %s", text)
	}
}
