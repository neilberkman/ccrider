package tui

import (
	"fmt"
	"io"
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

func (i sessionListItem) Title() string {
	title := i.session.Summary
	if title == "" {
		if len(i.session.ID) > 12 {
			title = i.session.ID[:12] + "..."
		} else {
			title = i.session.ID
		}
	}
	if i.session.Provider != "" {
		title = "[" + i.session.Provider + "] " + title
	}
	if i.session.Live {
		title = "● " + title
	}
	return title
}

func (i sessionListItem) Description() string {
	return fmt.Sprintf("%s | %d messages | Updated: %s",
		i.session.LastCwd, i.session.MessageCount, formatTime(i.session.UpdatedAt))
}

// Custom delegate to handle current directory highlighting
type sessionDelegate struct {
	list.DefaultDelegate
}

func (d sessionDelegate) Render(w io.Writer, m list.Model, index int, item list.Item) {
	s, ok := item.(sessionListItem)
	if !ok {
		d.DefaultDelegate.Render(w, m, index, item)
		return
	}

	// Get title and description
	title := s.Title()
	desc := s.Description()

	// Apply current directory styling if needed
	if s.session.MatchesCurrentDir {
		if index == m.Index() {
			// Selected item - use selected style
			title = selectedItemStyle.Render(title)
			desc = selectedItemStyle.Faint(true).Render(desc)
		} else {
			// Not selected - use current directory style
			title = currentDirItemStyle.Render(title)
			desc = itemStyle.Render(desc)
		}
	} else {
		if index == m.Index() {
			// Selected item
			title = selectedItemStyle.Render(title)
			desc = selectedItemStyle.Faint(true).Render(desc)
		} else {
			// Normal item
			title = itemStyle.Render(title)
			desc = itemStyle.Render(desc)
		}
	}

	_, _ = fmt.Fprintf(w, "%s\n%s", title, desc)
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
		helpText = "↑/k up • ↓/j down • / filter • " + headlessKey + " • e export • y copy ID • q quit • ? more"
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
	// Try RFC3339 first (preferred — preserves timezone)
	parsed, err := time.Parse(time.RFC3339, t)
	if err != nil {
		// Try with fractional seconds
		parsed, err = time.Parse("2006-01-02T15:04:05.999Z07:00", t)
		if err != nil {
			// Legacy: no timezone (treated as local time)
			parsed, err = time.Parse("2006-01-02 15:04:05", t)
			if err != nil {
				return t
			}
			// Assume local time since no timezone was provided
			parsed = parsed.In(time.Local)
		}
	}
	return humanize.Time(parsed)
}
