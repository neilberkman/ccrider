package tui

import (
	"regexp"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

var detailANSI = regexp.MustCompile(`\x1b\[[0-9;]*m`)

func plainLines(s string) []string { return strings.Split(detailANSI.ReplaceAllString(s, ""), "\n") }

func layoutDetail() sessionDetail {
	return sessionDetail{
		Session: sessionItem{ID: "s1", Summary: "Investigate the zebra parser", Provider: "codex", Project: "/work/zoo", MessageCount: 2, UpdatedAt: "2026-12-20T10:00:00Z"},
		Messages: []messageItem{
			{Type: "user", Content: "Why does the parser reject zebra stripes?", Timestamp: "2026-12-20T09:00:00Z"},
			{Type: "assistant", Content: strings.Repeat("The tokenizer splits on stripes. ", 8), Timestamp: "2026-12-20T09:01:00Z"},
			{Type: "tool_result", Content: "ok", Timestamp: "2026-12-20T09:02:00Z"},
		},
	}
}

func TestConversationLayout(t *testing.T) {
	result := renderConversation(layoutDetail(), "", nil, -1, 80, nil)
	lines := plainLines(result.content)
	if result.headerLines != 3 {
		t.Fatalf("headerLines = %d, want 3", result.headerLines)
	}
	if lines[0] != "Investigate the zebra parser" || !strings.HasPrefix(lines[1], "codex · /work/zoo · 2 messages · updated ") || lines[2] != "" {
		t.Errorf("header = %q", lines[:3])
	}
	if !strings.HasPrefix(lines[3], "User ") || lipgloss.Width(lines[3]) != 80 || !strings.HasSuffix(lines[3], "ago") {
		t.Errorf("role line = %q (%d cells), want User at the left and the age at the right edge of 80", lines[3], lipgloss.Width(lines[3]))
	}
	if lines[4] != "  Why does the parser reject zebra stripes?" {
		t.Errorf("body line = %q, want the text indented two columns", lines[4])
	}
	for _, line := range lines {
		if strings.Contains(line, "▸") || strings.Contains(line, "────") {
			t.Errorf("line %q has a triangle or a rule", line)
		}
		if lipgloss.Width(line) > 80 {
			t.Errorf("line %q is wider than 80", line)
		}
	}
	if !strings.Contains(result.content, "Assistant") || !strings.Contains(detailANSI.ReplaceAllString(result.content, ""), "\ntool_result ") {
		t.Errorf("content lacks the Assistant and tool_result role lines:\n%s", result.content)
	}
}

// In-session search counts matches in the messages, not in the header, however
// many lines the header takes.
func TestInSessionMatchesSkipTheHeader(t *testing.T) {
	detail := layoutDetail()
	matches := findMatchesInRenderedContent(detail, "zebra", 80)
	if len(matches) != 1 {
		t.Fatalf("matches = %+v, want only the one in the user's message", matches)
	}
	lines := plainLines(renderConversation(detail, "", nil, -1, 80, nil).content)
	if !strings.Contains(lines[matches[0].LineNumber], "zebra stripes") {
		t.Errorf("match on line %d = %q", matches[0].LineNumber, lines[matches[0].LineNumber])
	}
}

func TestDetailFooterFits(t *testing.T) {
	for _, width := range []int{120, 80, 40} {
		got := detailFooter("claude", 0.42, width)
		if lipgloss.Width(got) > width && width >= 60 {
			t.Errorf("width %d: footer %q is %d cells", width, got, lipgloss.Width(got))
		}
		if !strings.HasSuffix(got, " 42%") || !strings.Contains(got, "/ search") || !strings.Contains(got, "esc back") {
			t.Errorf("width %d: footer %q", width, got)
		}
	}
	if got := detailFooter("claude", 0, 200); !strings.Contains(got, "r resume · f fork · o open · c copy") {
		t.Errorf("wide claude footer = %q, want resume, fork, open and copy", got)
	}
	if got := detailFooter("antigravity-desktop", 0, 200); strings.Contains(got, "resume") {
		t.Errorf("antigravity-desktop footer = %q, want no resume", got)
	}
}

// A resized window reflows the open session to its new width.
func TestResizeReflowsTheOpenSession(t *testing.T) {
	m := newTestModel()
	m.mode = detailView
	detail := layoutDetail()
	m.currentSession = &detail
	m.width, m.height = 120, 30
	m.viewport = createViewport(detail, m.width, m.height)
	widest := func() int {
		w := 0
		for _, line := range plainLines(m.viewport.View()) {
			w = max(w, lipgloss.Width(strings.TrimRight(line, " ")))
		}
		return w
	}
	if w := widest(); w <= 60 {
		t.Fatalf("at 120 columns the widest line is %d cells", w)
	}
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 50, Height: 30})
	m = updated.(Model)
	if w := widest(); w > 50 {
		t.Errorf("after resizing to 50 columns the widest line is %d cells", w)
	}
	if m.viewport.Height != 30-detailChromeLines {
		t.Errorf("viewport height = %d, want %d", m.viewport.Height, 30-detailChromeLines)
	}
}

// Words longer than a line are broken so nothing runs past the width, and a
// long header line is cut with an ellipsis.
func TestConversationFitsNarrowWidths(t *testing.T) {
	detail := layoutDetail()
	detail.Session.Project = "/Users/someone/Code/organisation/a-rather-long-repository-name"
	detail.Messages = append(detail.Messages, messageItem{Type: "user", Content: "<command-args>@thoughts/shared/plans/2026-04-19-fix-ci-turbo-boundaries-vendor-lib.md</command-args>", Timestamp: "2026-12-20T09:03:00Z"})
	for _, width := range []int{100, 60, 40} {
		lines := plainLines(renderConversation(detail, "", nil, -1, width, nil).content)
		for _, line := range lines {
			if lipgloss.Width(line) > width {
				t.Errorf("width %d: line %q is %d cells", width, line, lipgloss.Width(line))
			}
		}
		joined := strings.ReplaceAll(strings.Join(lines, ""), " ", "")
		if !strings.Contains(joined, "turbo-boundaries-vendor-lib.md</command-args>") {
			t.Errorf("width %d: the long path lost text:\n%s", width, strings.Join(lines, "\n"))
		}
	}
	lines := plainLines(renderConversation(detail, "", nil, -1, 40, nil).content)
	if !strings.HasSuffix(lines[1], "…") {
		t.Errorf("narrow header line = %q, want it cut with an ellipsis", lines[1])
	}
}
