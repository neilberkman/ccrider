package tui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

func (m Model) updateHelp(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "q", "?":
		m.mode = listView
		return m, nil
	}

	return m, nil
}

func (m Model) viewHelp() string {
	help := `
CCRider Session Browser - Help
══════════════════════════════

SESSION LIST VIEW
─────────────────
  ↑/↓, j/k     Navigate sessions
  Enter        View session details
  e            Export session (opens path dialog with default)
  E            Export session (blank path, type your own)
  o            Open session in new terminal tab
  y            Copy session ID to clipboard
  /            Search messages
  a            Show/hide headless sessions (claude -p, SDK) in the list and search
  ?            Show this help
  q            Quit

SESSION DETAIL VIEW
───────────────────
  e            Export session (opens path dialog with default)
  E            Export session (blank path, type your own)
  r            Resume session with provider CLI (replaces TUI)
  R            Continue session in another agent (replaces TUI)
  f            Fork session (new session ID, replaces TUI)
  o            Open session in new terminal window
  c            Copy resume command to clipboard
  y            Copy session ID to clipboard
  t            Show/hide the rest of tool output
  /            Search within session
  j/k          Scroll line by line
  d/u          Scroll half page
  g/G          Jump to top/bottom
  esc          Back to session list
  q            Quit

SEARCH VIEW
───────────
  Type         Enter search query (all keys work, min 2 chars)
  Ctrl+j/k     Navigate results (or use arrow keys ↑↓)
  Enter        Open selected session
  Ctrl+r       Newest first, or back to best match first
  Ctrl+y       Copy selected session's ID to clipboard
  esc          Back to session list

Press any key to return to session list
`

	// Accent the title and section headings; render key/description lines at
	// the terminal's default foreground so they stay readable on any theme.
	var b strings.Builder
	for _, line := range strings.Split(help, "\n") {
		switch {
		case line == "CCRider Session Browser - Help" || isRule(line, '═'):
			b.WriteString(helpTitleStyle.Render(line))
		case isHeading(line) || isRule(line, '─'):
			b.WriteString(helpHeadingStyle.Render(line))
		default:
			b.WriteString(helpStyle.Render(line))
		}
		b.WriteString("\n")
	}
	return b.String()
}

// isHeading reports whether a line is an all-caps section header (e.g.
// "SESSION LIST VIEW") rather than a key/description row, which is indented.
func isHeading(line string) bool {
	return line != "" && line == strings.ToUpper(line) &&
		!strings.HasPrefix(line, " ") && strings.ToUpper(line) != strings.ToLower(line)
}

// isRule reports whether a line is composed solely of the given box-drawing
// rule character (the ═══ / ─── underlines).
func isRule(line string, r rune) bool {
	if line == "" {
		return false
	}
	for _, c := range line {
		if c != r {
			return false
		}
	}
	return true
}
