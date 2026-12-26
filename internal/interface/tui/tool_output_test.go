package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

func toolModel() Model {
	const at = "2026-12-20T09:00:00Z"
	var output []string
	for i := range 40 {
		output = append(output, fmt.Sprintf("  field%d: value %d", i, i))
	}
	detail := sessionDetail{Session: sessionItem{ID: "s1", Summary: "Tools"}}
	for i := range 6 {
		detail.Messages = append(detail.Messages,
			messageItem{Type: "assistant", Content: fmt.Sprintf("step %d", i), Timestamp: at},
			messageItem{Type: "user", Content: "result:\n" + strings.Join(output, "\n"), Timestamp: at, Injected: true, ToolOutput: true})
	}
	m := newTestModel()
	m.mode = detailView
	m.width, m.height = 80, 14
	m.currentSession = &detail
	m.viewport = createViewport(detail, m.width, m.height)
	return m
}

func pressKeys(m Model, keys ...tea.KeyMsg) Model {
	for _, k := range keys {
		updated, _ := m.updateDetail(k)
		m = updated.(Model)
	}
	return m
}

func typed(s string) (keys []tea.KeyMsg) {
	for _, r := range s {
		keys = append(keys, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	return keys
}

func allLines(m Model) string {
	return strings.Join(plainLines(renderConversation(*m.currentSession, "", nil, -1, m.width, nil).content), "\n")
}

// A tool's output starts cut to a few lines; t shows it whole and cuts it
// again, with the message at the top of the screen staying there.
func TestToolOutputOpensWithT(t *testing.T) {
	m := toolModel()
	closed := allLines(m)
	if !strings.Contains(closed, "\nTool result ") || !strings.Contains(closed, "\n    field1: value 1\n  … 38 more lines · t to show\n") || strings.Contains(closed, "field2:") {
		t.Fatalf("closed tool output:\n%s", closed)
	}
	for m.viewport.YOffset < 14 {
		m.viewport.ScrollDown(1)
	}
	top := plainLines(m.viewport.View())[0]
	for i := range 2 {
		m = pressKeys(m, typed("t")...)
		if got := plainLines(m.viewport.View())[0]; got != top {
			t.Errorf("press %d: top line = %q, want %q", i+1, got, top)
		}
		if open := strings.Contains(allLines(m), "field39:"); open != (i == 0) {
			t.Errorf("press %d: open = %v", i+1, open)
		}
	}
	// Closing from deep inside a long output stays on that message.
	m = pressKeys(m, typed("t")...)
	m.viewport.SetYOffset(35)
	m = pressKeys(m, typed("t")...)
	if view := strings.Join(plainLines(m.viewport.View()), "\n"); !strings.Contains(view, "step 1") {
		t.Errorf("after closing from inside the first output:\n%s", view)
	}
}

// A search inside the session finds hidden tool output and shows it, and
// ending the search leaves it in view.
func TestSearchOpensMatchingToolOutput(t *testing.T) {
	m := toolModel()
	m.currentSession.Messages[3].Content += "\n  needle: here"
	m = pressKeys(m, typed("/needle")...)
	if len(m.matchOccurrences) != 1 || !strings.Contains(strings.Join(plainLines(m.viewport.View()), "\n"), "needle: here") {
		t.Fatalf("matches = %v, view:\n%s", m.matchOccurrences, m.viewport.View())
	}
	m = pressKeys(m, tea.KeyMsg{Type: tea.KeyEsc})
	if view := strings.Join(plainLines(m.viewport.View()), "\n"); !strings.Contains(view, "needle: here") {
		t.Errorf("after esc the match is out of view:\n%s", view)
	}
	if n := strings.Count(allLines(m), "field39:"); n != 1 {
		t.Errorf("%d outputs open after the search, want only the matched one", n)
	}
}

func TestToolOutputKeepsIndentWhenWrapped(t *testing.T) {
	lines := wrapToolOutput("matches: 1\n    - snippet: "+strings.Repeat("words ", 20)+"\n"+strings.Repeat(" ", 200)+strings.Repeat("x", 90), 40)
	for _, line := range lines {
		if lipgloss.Width(line) > 40 {
			t.Errorf("line %q is wider than 40", line)
		}
	}
	if !strings.HasPrefix(lines[1], "    - snippet") || !strings.HasPrefix(lines[2], "      words") {
		t.Errorf("lines = %q, want continuation lines two past the field", lines[:3])
	}
}
