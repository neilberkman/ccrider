package tui

import (
	"reflect"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
)

func TestSplitCodeBlocks(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		want       []textBlock
	}{
		{"none", "a\n\nb", []textBlock{{text: "a\n\nb"}}},
		{"between text", "before\n```go\nx := 1\n\ny\n```\nafter", []textBlock{{text: "before"}, {text: "x := 1\n\ny", code: true}, {text: "after"}}},
		{"fence inside a longer fence", "````\n# Hi\n```python\np()\n```\n````", []textBlock{{text: "# Hi\n```python\np()\n```", code: true}}},
		{"tildes hold backticks", "~~~\n```\n~~~", []textBlock{{text: "```", code: true}}},
		{"in a list", "- run\n  ```sh\n  if x\n    y\n  ```", []textBlock{{text: "- run"}, {text: "if x\n  y", code: true, indent: 2}}},
		{"never closed", "a\n```\nb", []textBlock{{text: "a"}, {text: "b", code: true}}},
		{"empty", "a\n```\n```\nb", []textBlock{{text: "a"}, {text: "b"}}},
		{"inline code", "```x``` is inline\nb", []textBlock{{text: "```x``` is inline\nb"}}},
	} {
		if got := splitCodeBlocks(tc.text); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

// A code block has a bar down its side, keeps its spacing, and is found by a
// search inside the session.
func TestConversationMarksCodeBlocks(t *testing.T) {
	detail := layoutDetail()
	detail.Messages = []messageItem{{Type: "assistant", Timestamp: "2026-12-20T09:00:00Z",
		Content: "Run this:\n\n```sh\nif  a;   then\n\tzebra " + strings.Repeat("x", 90) + "\n\nfi\n```\n\n- one\n  ```\n  listed\n  ```\n\nDone."}}
	for _, width := range []int{80, 40} {
		lines := plainLines(renderConversation(detail, "", nil, -1, width, nil).content)
		text := strings.Join(lines, "\n")
		if !strings.Contains(text, "\n  ▏ if  a;   then\n  ▏     zebra x") || !strings.Contains(text, "\n  ▏\n  ▏ fi\n  \n  - one\n    ▏ listed\n  \n  Done.\n") || strings.Contains(text, "```") {
			t.Errorf("width %d:\n%s", width, text)
		}
		for _, line := range lines {
			if lipgloss.Width(line) > width {
				t.Errorf("width %d: line %q is too wide", width, line)
			}
		}
	}
	matches := findMatchesInRenderedContent(detail, "zebra", 80)
	if lines := plainLines(renderConversation(detail, "", nil, -1, 80, nil).content); len(matches) != 1 || !strings.Contains(lines[matches[0].LineNumber], "zebra") {
		t.Errorf("matches = %+v", matches)
	}
}
