package tui

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/list"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/dustin/go-humanize"
	"github.com/mattn/go-runewidth"
)

type sessionListItem struct {
	session sessionItem
}

func (i sessionListItem) FilterValue() string {
	return i.session.Summary + " " + i.session.LastCwd
}

// The session list shows each session on two lines that line up in columns:
//
//	> claude   Fix the flaky parser test on Windows                 14m
//	           ~/work/ccrider · 42 msgs · here                     LIVE
//
// The gutter marks the selected session, the provider and age sit in fixed
// columns, and the folder line starts under the summary. Being selected,
// being in the current folder and being live each have a place of their own,
// so none of them moves the text.
const (
	listGutterWidth   = 2
	listProviderWidth = 8
	listAgeWidth      = 5
	// Below this width the provider moves to the folder line.
	listNarrowWidth = 50
)

// Short provider names that fit the provider column.
var providerLabels = map[string]string{
	"antigravity":         "agy",
	"antigravity-ide":     "agy-ide",
	"antigravity-desktop": "agy-desk",
}

func providerLabel(provider string) string {
	if label, ok := providerLabels[provider]; ok {
		return label
	}
	return provider
}

// sessionTitle is the session's summary, or the start of its ID when it has
// none.
func sessionTitle(s sessionItem) string {
	if s.Summary != "" {
		return s.Summary
	}
	if len(s.ID) > 12 {
		return s.ID[:12] + "…"
	}
	return s.ID
}

// Custom delegate that draws each session as two aligned lines.
type sessionDelegate struct {
	list.DefaultDelegate
}

func (d sessionDelegate) Height() int  { return 2 }
func (d sessionDelegate) Spacing() int { return 0 }

func (d sessionDelegate) Render(w io.Writer, m list.Model, index int, item list.Item) {
	s, ok := item.(sessionListItem)
	if !ok {
		d.DefaultDelegate.Render(w, m, index, item)
		return
	}
	first, second := renderSessionRow(s.session, m.Width(), index == m.Index(), time.Now())
	_, _ = fmt.Fprintf(w, "%s\n%s", first, second)
}

// renderSessionRow draws a session's two lines at width cells.
func renderSessionRow(s sessionItem, width int, selected bool, now time.Time) (string, string) {
	tail := fmt.Sprintf("%d %s", s.MessageCount, map[bool]string{true: "msg", false: "msgs"}[s.MessageCount == 1])
	if s.MatchesCurrentDir {
		tail += " · here"
	}
	return renderRow(rowFields{
		title:    sessionTitle(s),
		provider: s.Provider,
		age:      compactAge(s.UpdatedAt, now),
		path:     s.LastCwd,
		tail:     tail,
		live:     s.Live,
	}, width, selected)
}

// rowFields is what a session row shows: the session list and search results
// draw the same two lines from them.
type rowFields struct {
	title, provider, age, path string
	tail                       string // after the folder, such as "42 msgs · here"
	live                       bool
}

// rowIndent is where a row's text starts, after the gutter and the provider
// column; lines shown under a row, such as search snippets, line up with it.
func rowIndent(width int) int {
	if width < listNarrowWidth {
		return listGutterWidth
	}
	return listGutterWidth + listProviderWidth + 1
}

// renderRow draws a row's two lines at width cells.
func renderRow(r rowFields, width int, selected bool) (string, string) {
	providerWidth := rowIndent(width) - listGutterWidth
	main := max(width-rowIndent(width)-1-listAgeWidth, 8)

	gutter := "  "
	if selected {
		gutter = "> "
	}
	title := runewidth.FillRight(runewidth.Truncate(r.title, main, "…"), main)
	age := runewidth.FillLeft(r.age, listAgeWidth)

	var head, tail string
	if providerWidth == 0 && r.provider != "" {
		head = providerLabel(r.provider)
	}
	if r.tail != "" {
		tail = r.tail
	}
	budget := main - runewidth.StringWidth(head) - runewidth.StringWidth(tail) - 6
	var parts []string
	for _, part := range []string{head, shortenPath(r.path, max(budget, 8)), tail} {
		if part != "" {
			parts = append(parts, part)
		}
	}
	meta := runewidth.FillRight(runewidth.Truncate(strings.Join(parts, " · "), main, "…"), main)
	live := strings.Repeat(" ", listAgeWidth)
	if r.live {
		live = runewidth.FillLeft("LIVE", listAgeWidth)
	}

	titleStyle := lipgloss.NewStyle()
	if selected {
		titleStyle = listSelectedStyle
	}
	provider := ""
	indent := ""
	if providerWidth > 0 {
		provider = listProviderStyle.Render(runewidth.FillRight(runewidth.Truncate(providerLabel(r.provider), listProviderWidth, "…"), listProviderWidth)) + " "
		indent = strings.Repeat(" ", providerWidth)
	}
	first := listSelectedStyle.Render(gutter) + provider + titleStyle.Render(title) + " " + listMetaStyle.Render(age)
	second := "  " + indent + listMetaStyle.Render(meta) + " " + listLiveStyle.Render(live)
	return first, second
}

// shortenPath fits a folder in width cells: the home folder becomes ~, and a
// long path keeps its first part and its last folders.
func shortenPath(path string, width int) string {
	if home, err := os.UserHomeDir(); err == nil && home != "" && (path == home || strings.HasPrefix(path, home+string(os.PathSeparator))) {
		path = "~" + path[len(home):]
	}
	if runewidth.StringWidth(path) <= width {
		return path
	}
	parts := strings.Split(path, "/")
	for keep := len(parts) - 2; keep >= 1; keep-- {
		if short := parts[0] + "/…/" + strings.Join(parts[len(parts)-keep:], "/"); runewidth.StringWidth(short) <= width {
			return short
		}
	}
	return runewidth.TruncateLeft(path, runewidth.StringWidth(path)-width+1, "…")
}

// compactAge is how long ago t was in a few characters: now, 14m, 3h, 2d,
// 5w, 8mo or 2y.
func compactAge(t string, now time.Time) string {
	parsed, ok := parseTime(t)
	if !ok {
		return ""
	}
	age := now.Sub(parsed)
	switch {
	case age < time.Minute:
		return "now"
	case age < time.Hour:
		return fmt.Sprintf("%dm", int(age.Minutes()))
	case age < 24*time.Hour:
		return fmt.Sprintf("%dh", int(age.Hours()))
	case age < 14*24*time.Hour:
		return fmt.Sprintf("%dd", int(age.Hours()/24))
	case age < 60*24*time.Hour:
		return fmt.Sprintf("%dw", int(age.Hours()/24/7))
	case age < 365*24*time.Hour:
		return fmt.Sprintf("%dmo", int(age.Hours()/24/30))
	}
	return fmt.Sprintf("%dy", int(age.Hours()/24/365))
}

func createSessionList(sessions []sessionItem, width, height int) list.Model {
	items := make([]list.Item, len(sessions))
	for i, s := range sessions {
		items[i] = sessionListItem{session: s}
	}

	delegate := sessionDelegate{DefaultDelegate: list.NewDefaultDelegate()}

	// Give list full height minus 1 line for help text
	listHeight := height - 1
	if listHeight < 10 {
		listHeight = 10
	}

	l := list.New(items, delegate, width, listHeight)
	l.Title = ""                 // No title
	l.SetShowStatusBar(false)    // No status bar
	l.SetShowHelp(false)         // No built-in help
	l.SetShowTitle(false)        // No title rendering
	l.SetFilteringEnabled(false) // Disable built-in filter (we have dedicated search with /)

	// Disable paginator entirely to remove bottom spacing
	l.SetShowPagination(false)

	// Remove ALL internal margins and padding to eliminate wasted space
	l.Styles.PaginationStyle = l.Styles.PaginationStyle.Margin(0).Padding(0)
	l.Styles.HelpStyle = l.Styles.HelpStyle.Margin(0).Padding(0)
	l.Styles.StatusBar = l.Styles.StatusBar.Margin(0).Padding(0)
	l.Styles.Title = l.Styles.Title.Margin(0).Padding(0)

	return l
}

func (m Model) updateList(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "enter":
		if selected, ok := m.list.SelectedItem().(sessionListItem); ok {
			return m, loadSessionDetail(m.db, selected.session.ID)
		}
		return m, nil

	case "o":
		// Open selected session in new terminal
		if selected, ok := m.list.SelectedItem().(sessionListItem); ok {
			m.err = nil
			// Load session info (including lastCwd) then launch
			return m, loadSessionForLaunch(m.db, selected.session.ID)
		}
		return m, nil

	case "y":
		// Copy the selected session's id
		if selected, ok := m.list.SelectedItem().(sessionListItem); ok {
			return m, copySessionID(selected.session.ID)
		}
		return m, nil

	case "/":
		m.mode = searchView
		return m, nil

	case "p":
		// Toggle project filter
		m.projectFilterEnabled = !m.projectFilterEnabled
		// Reload sessions with new filter
		m.sessionsLoadGeneration++
		return m, loadSessions(m.db, m.projectFilterEnabled, m.showHeadless, m.currentDirectory, m.sessionsLoadGeneration, false)

	case "a":
		// Toggle headless (`claude -p`) sessions
		m.showHeadless = !m.showHeadless
		m.sessionsLoadGeneration++
		return m, loadSessions(m.db, m.projectFilterEnabled, m.showHeadless, m.currentDirectory, m.sessionsLoadGeneration, false)

	case "s":
		if m.syncing {
			return m, nil
		}
		// Trigger sync - save cursor position first
		m.syncing = true
		m.syncCurrent = 0
		m.syncTotal = 0
		m.syncProvider = ""
		m.syncCurrentFile = ""
		m.savedCursorIndex = m.list.Index()
		if selected, ok := m.list.SelectedItem().(sessionListItem); ok {
			m.savedSessionID = selected.session.ID
		} else {
			m.savedSessionID = ""
		}
		return m, syncSessions(m.syncManager, m.db)

	case "e":
		// Open export dialog with repo-aware default path
		if selected, ok := m.list.SelectedItem().(sessionListItem); ok {
			m.exportSessionID = selected.session.ID
			m.exportSessionProject = selected.session.Project
			defaultPath := resolveDefaultExportPath(selected.session.ID, selected.session.Project)
			m.exportInput.SetValue(defaultPath)
			m.exportInput.CursorEnd()
			m.exportInput.Focus()
			m.mode = exportDialogView
		}
		return m, nil

	case "E":
		// Open export dialog with blank path (user types their own)
		if selected, ok := m.list.SelectedItem().(sessionListItem); ok {
			m.exportSessionID = selected.session.ID
			m.exportSessionProject = selected.session.Project
			m.exportInput.SetValue("")
			m.exportInput.Focus()
			m.mode = exportDialogView
		}
		return m, nil
	}

	var cmd tea.Cmd
	m.list, cmd = m.list.Update(msg)
	return m, cmd
}

func (m Model) viewList() string {
	// Build help text / sync status
	var helpText string
	if m.syncing && m.syncTotal > 0 {
		// Account for the provider label when sizing the progress bar.
		progressWidth := m.width
		if m.syncProvider != "" {
			progressWidth -= len("Syncing " + m.syncProvider + " ")
		}
		progressBar := renderProgressBar(m.syncCurrent, m.syncTotal, progressWidth)
		progressStatus := progressBar
		if m.syncProvider != "" {
			progressStatus = fmt.Sprintf("Syncing %s %s", m.syncProvider, progressBar)
		}
		sessionInfo := ""
		if m.syncCurrentFile != "" {
			sessionInfo = " | " + m.syncCurrentFile

			// Truncate session info to fit within terminal width
			// Account for progress bar length (already uses most of m.width)
			// Progress bar format: "[====>    ] 5/10" is roughly 20 chars + bar width
			// Leave room for the separator and ensure no overflow
			maxSessionLen := m.width - len(progressStatus) - 3 // -3 for safety margin
			if maxSessionLen < 10 {
				maxSessionLen = 10 // Minimum useful length
			}
			sessionInfo = runewidth.Truncate(sessionInfo, maxSessionLen, "...")
		}
		helpText = progressStatus + sessionInfo
	} else if m.syncing {
		helpText = "⏳ Syncing..."
	} else {
		headlessKey := "a show headless"
		if !m.showHeadless && m.hiddenHeadless > 0 {
			headlessKey = fmt.Sprintf("a show headless (%d hidden)", m.hiddenHeadless)
		}
		if m.showHeadless {
			headlessKey = "a hide headless"
		}
		helpText = listFooter(m.width, headlessKey)
		if m.notice != "" {
			helpText = m.notice
		}
	}

	if len(m.sessions) == 0 {
		if m.initialLoad {
			return "Loading sessions...\n\n" + helpText
		}
		if !m.showHeadless {
			return "No sessions found. Headless sessions are hidden: press 'a' to show them, or 's' to sync.\n\n" + helpText
		}
		return "No sessions found. Press 's' to sync.\n\n" + helpText
	}

	// JoinVertical preserves the list's Height()-padded output and places
	// helpText on the very last line, regardless of trailing padding.
	return lipgloss.JoinVertical(lipgloss.Left, m.list.View(), helpText)
}

func formatTime(t string) string {
	parsed, ok := parseTime(t)
	if !ok {
		return t
	}
	return humanize.Time(parsed)
}

// parseTime reads a stored timestamp. One without a time zone is local time.
func parseTime(t string) (time.Time, bool) {
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05.999Z07:00", "2006-01-02 15:04:05.999999999 -0700 MST"} {
		if parsed, err := time.Parse(layout, t); err == nil {
			return parsed, true
		}
	}
	if parsed, err := time.ParseInLocation("2006-01-02 15:04:05", t, time.Local); err == nil {
		return parsed, true
	}
	return time.Time{}, false
}

// listFooter is the list's shortcut line, leaving out the least needed
// shortcuts until it fits width cells.
func listFooter(width int, headlessKey string) string {
	items := []string{"↑↓ move", "/ search", headlessKey, "e export", "y copy ID", "? help", "q quit"}
	for _, drop := range []string{"y copy ID", "e export", "↑↓ move", ""} {
		footer := strings.Join(items, " · ")
		if drop == "" || runewidth.StringWidth(footer) <= width {
			return footer
		}
		for i, item := range items {
			if item == drop {
				items = append(items[:i], items[i+1:]...)
				break
			}
		}
	}
	return strings.Join(items, " · ")
}
