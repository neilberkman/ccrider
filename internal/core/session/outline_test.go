package session

import (
	"strings"
	"testing"
)

func TestOutlineJSON(t *testing.T) {
	for _, tc := range []struct{ name, text, want string }{
		{"search result", `{"sessions":[{"session_id":"c41d","summary":"","match_count":3,"matches":[{"snippet":"Scratch that.\n\nTwo \u0026 four","sequence":193}]},{"session_id":"019f","live":false}]}`,
			`sessions: 2
  - session_id: c41d
    match_count: 3
    matches: 1
      - snippet:
          Scratch that.

          Two & four
        sequence: 193
  - session_id: 019f
    live: false`},
		{"keeps order, big numbers and scalars", `{"z":12345678901234567890,"a":[1,"two",true],"none":null,"gone":[],"empty":{}}`,
			"z: 12345678901234567890\na: 3\n  - 1\n  - two\n  - true"},
		{"JSON in a string", `[{"type":"text","text":"{\"ok\":true,\"n\":1}"}]`, "- type: text\n  text:\n    ok: true\n    n: 1"},
		{"empty", `{}`, "(empty)"},
	} {
		got, ok := OutlineJSON(tc.text)
		// Blank lines inside a value carry its indent.
		lines := strings.Split(got, "\n")
		for i := range lines {
			lines[i] = strings.TrimRight(lines[i], " ")
		}
		if got = strings.Join(lines, "\n"); !ok || got != tc.want {
			t.Errorf("%s: got %v\n%s\nwant\n%s", tc.name, ok, got, tc.want)
		}
	}
	for _, text := range []string{"", "plain text", "[2025-12-30] INFO started", `{"a":1} {"b":2}`, `{"a":`, `"just a string"`, "42"} {
		if got, ok := OutlineJSON(text); ok {
			t.Errorf("OutlineJSON(%q) = %q, want not ok", text, got)
		}
	}
	if _, ok := OutlineJSON(strings.Repeat("[", 5000) + "1" + strings.Repeat("]", 5000)); !ok {
		t.Error("deeply nested JSON was not read")
	}
}
