package ccsessions

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// summarize reduces messages to what an import stores from them.
func summarize(messages []ParsedMessage) []string {
	var out []string
	for _, m := range messages {
		out = append(out, fmt.Sprintf("%s|%s|%d", m.UUID, strings.TrimSpace(m.TextContent), m.Sequence))
	}
	return out
}

// Parsing a file in two steps, the second from the first's SyncState, yields
// the same messages with the same sequence numbers as parsing it whole, at
// every line boundary, including the one between a subagent call and its
// report.
func TestParseFileTail_MatchesWholeParse(t *testing.T) {
	data, err := os.ReadFile("testdata/tool-results.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	whole, err := ParseFile("testdata/tool-results.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	want := summarize(whole.Messages)

	lines := strings.SplitAfter(string(data), "\n")
	path := filepath.Join(t.TempDir(), "s.jsonl")
	for cut := 0; cut <= len(lines); cut++ {
		if err := os.WriteFile(path, []byte(strings.Join(lines[:cut], "")), 0o600); err != nil {
			t.Fatal(err)
		}
		head, err := ParseFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		tail, ok, err := ParseFileTail(path, head.SyncState)
		if err != nil || !ok {
			t.Fatalf("cut %d: ParseFileTail() ok = %v, err = %v", cut, ok, err)
		}
		got := append(summarize(head.Messages), summarize(tail.Messages)...)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("cut %d:\n got %v\nwant %v", cut, got, want)
		}
		if tail.SyncState != whole.SyncState {
			t.Errorf("cut %d: SyncState after tail = %s, want %s", cut, tail.SyncState, whole.SyncState)
		}
	}
}

// A final line without a newline may still be being written: it is parsed,
// but the next parse starts before it, so the finished line is read again.
func TestParseFileTail_UnterminatedFinalLine(t *testing.T) {
	line := func(uuid, text string) string {
		return `{"type":"user","uuid":"` + uuid + `","timestamp":"2026-01-01T00:00:00Z","message":{"role":"user","content":"` + text + `"}}`
	}
	path := filepath.Join(t.TempDir(), "s.jsonl")
	write := func(data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	write(line("u1", "one") + "\n" + line("u2", "two"))
	head, err := ParseFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(head.Messages) != 2 {
		t.Fatalf("head parsed %d messages, want 2 (the unterminated line included)", len(head.Messages))
	}

	write(line("u1", "one") + "\n" + line("u2", "two") + "\n" + line("u3", "three") + "\n")
	tail, ok, err := ParseFileTail(path, head.SyncState)
	if err != nil || !ok {
		t.Fatalf("ParseFileTail() ok = %v, err = %v", ok, err)
	}
	var got []string
	for _, m := range tail.Messages {
		got = append(got, m.UUID)
	}
	if want := []string{"u2", "u3"}; !reflect.DeepEqual(got, want) {
		t.Errorf("tail messages = %v, want %v", got, want)
	}
	if tail.Messages[0].Sequence != 2 || tail.Messages[1].Sequence != 3 {
		t.Errorf("tail sequences = %d, %d, want 2, 3", tail.Messages[0].Sequence, tail.Messages[1].Sequence)
	}
}

// A file that was not simply appended to can't be continued.
func TestParseFileTail_DeclinesRewrittenFile(t *testing.T) {
	line := func(uuid, text string) string {
		return `{"type":"user","uuid":"` + uuid + `","timestamp":"2026-01-01T00:00:00Z","message":{"role":"user","content":"` + text + `"}}` + "\n"
	}
	path := filepath.Join(t.TempDir(), "s.jsonl")
	original := line("u1", "one") + line("u2", "two")
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	head, err := ParseFile(path)
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name    string
		content string
		state   string
		wantOK  bool
	}{
		{name: "appended", content: original + line("u3", "three"), state: head.SyncState, wantOK: true},
		{name: "untouched", content: original, state: head.SyncState, wantOK: true},
		{name: "truncated", content: line("u1", "one"), state: head.SyncState},
		{name: "rewritten, same length", content: line("u1", "one") + line("u2", "TWO") + line("u3", "three"), state: head.SyncState},
		{name: "no state", content: original, state: ""},
		{name: "malformed state", content: original, state: "{"},
		{name: "other version", content: original, state: strings.Replace(head.SyncState, `"v":1`, `"v":99`, 1)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(tt.content), 0o600); err != nil {
				t.Fatal(err)
			}
			_, ok, err := ParseFileTail(path, tt.state)
			if err != nil {
				t.Fatalf("ParseFileTail() error = %v", err)
			}
			if ok != tt.wantOK {
				t.Errorf("ParseFileTail() ok = %v, want %v", ok, tt.wantOK)
			}
		})
	}
}
