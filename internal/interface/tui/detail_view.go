package tui

import (
	"fmt"
	"os"
	"strings"
	"unicode"

	"github.com/atotto/clipboard"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/mattn/go-runewidth"
	"github.com/muesli/reflow/wrap"
	"github.com/neilberkman/ccrider/internal/core/config"
	"github.com/neilberkman/ccrider/internal/core/session"
	"github.com/neilberkman/ccrider/internal/core/terminal"
)

// detailChromeLines is how many lines the session view keeps below the
// conversation: the shortcut line, or the search box and its hint.
const detailChromeLines = 2

func createViewport(detail sessionDetail, width, height int) viewport.Model {
	vp := viewport.New(width, height-detailChromeLines)
	result := renderConversation(detail, "", nil, -1, width, nil)
	vp.SetContent(result.content)
	return vp
}

type renderResult struct {
	content string
	// headerLines is how many lines of content come before the first
	// message.
	headerLines int
	// messageLines is the line each message starts on.
	messageLines []int
}

// toolPreviewLines is how much of a tool's output shows until it is opened.
const toolPreviewLines = 3

// toolOpen reports whether a tool's output shows whole: t opens them all, and
// a search inside the session opens the ones it matches.
func (d sessionDetail) toolOpen(msg messageItem) bool {
	return d.showTools || msg.Open ||
		(d.searching != "" && strings.Contains(strings.ToLower(msg.Content), strings.ToLower(d.searching)))
}

// wrapToolOutput wraps a tool's output to width cells, keeping each line's
// indent and setting its continuation lines two further in.
func wrapToolOutput(text string, width int) []string {
	var out []string
	for _, line := range strings.Split(strings.ReplaceAll(text, "\t", "    "), "\n") {
		body := strings.TrimLeft(line, " ")
		indent := min(len(line)-len(body), width/2)
		for i, part := range strings.Split(wrapText(body, max(width-indent-2, 10)), "\n") {
			pad := indent
			if i > 0 {
				pad += 2
			}
			out = append(out, strings.TrimRight(strings.Repeat(" ", pad)+part, " "))
		}
	}
	return out
}

// toggleTools opens or closes every tool's output, keeping the message at the
// top of the screen where it is.
func (m *Model) toggleTools() {
	if m.currentSession == nil {
		return
	}
	render := func() renderResult {
		return renderConversation(*m.currentSession, "", nil, -1, m.width, nil)
	}
	top, offset := -1, m.viewport.YOffset
	for i, line := range render().messageLines {
		if line > m.viewport.YOffset {
			break
		}
		top, offset = i, m.viewport.YOffset-line
	}
	m.currentSession.showTools = !m.currentSession.showTools
	for i := range m.currentSession.Messages {
		m.currentSession.Messages[i].Open = false
	}
	result := render()
	m.viewport.SetContent(result.content)
	if top < 0 {
		m.viewport.SetYOffset(offset)
		return
	}
	// Closing may leave the message shorter than how far into it we were.
	end := strings.Count(result.content, "\n")
	if top+1 < len(result.messageLines) {
		end = result.messageLines[top+1]
	}
	m.viewport.SetYOffset(min(result.messageLines[top]+offset, end-1))
}

// keepMatchedToolsOpen leaves the tool output a search opened open once the
// search ends, so the text being read stays put.
func (m *Model) keepMatchedToolsOpen() {
	query := m.inSessionSearch.Value()
	if query == "" || m.currentSession == nil {
		return
	}
	detail := *m.currentSession
	detail.searching = query
	for i, msg := range detail.Messages {
		if msg.ToolOutput && detail.toolOpen(msg) {
			m.currentSession.Messages[i].Open = true
		}
	}
}

func renderConversation(detail sessionDetail, query string, matches []int, currentMatchIdx int, width int, matchOccurrences []matchOccurrenceInfo) renderResult {
	if query != "" {
		detail.searching = query
	}
	// Render everything with yellow highlighting first
	var b strings.Builder

	// Header: the summary on one line, then the provider, project, message
	// count and when the session was last active.
	title := detail.Session.Summary
	if title == "" {
		title = detail.Session.ID
	}
	b.WriteString(titleStyle.Render(runewidth.Truncate(strings.Join(strings.Fields(title), " "), max(width, 20), "…")) + "\n")
	var meta []string
	if detail.Session.Provider != "" {
		meta = append(meta, detail.Session.Provider)
	}
	if detail.Session.Project != "" {
		meta = append(meta, detail.Session.Project)
	}
	meta = append(meta, fmt.Sprintf("%d messages", detail.Session.MessageCount))
	if detail.Session.UpdatedAt != "" {
		meta = append(meta, "updated "+formatTime(detail.Session.UpdatedAt))
	}
	b.WriteString(timestampStyle.Render(runewidth.Truncate(strings.Join(meta, " · "), max(width, 20), "…")) + "\n\n")
	headerLines := 3
	lineCount := headerLines
	messageLines := make([]int, 0, len(detail.Messages))
	written := b.Len()

	// Each message: its role and age on one line, then its text indented by
	// two columns and wrapped to the width, then a blank line.
	wrapWidth := max(width-2, 20)
	for _, msg := range detail.Messages {
		lineCount += strings.Count(b.String()[written:], "\n")
		written = b.Len()
		messageLines = append(messageLines, lineCount)
		var style lipgloss.Style
		var label string

		switch msg.Type {
		case "user":
			style = userStyle
			label = "User"
		case "assistant":
			style = assistantStyle
			label = "Assistant"
		case "system":
			style = systemStyle
			label = "System"
		default:
			style = lipgloss.NewStyle().Bold(true)
			label = msg.Type
		}
		if msg.Injected {
			style = systemStyle
			label = "System"
		}
		if msg.ToolOutput {
			style = timestampStyle
			label = "Tool result"
		}

		when := formatTime(msg.Timestamp)
		content := strings.TrimRight(msg.Content, " \t\r\n")
		// News from a background task shows its summary, dimmed, in place of a
		// role, then whatever the task reported.
		var more []string
		if summary, body, ok := session.ParseTaskNotification(content); ok && msg.Injected {
			lines := strings.Split(wrapText(summary, max(width-lipgloss.Width(when)-2, 20)), "\n")
			style, label, more, content = timestampStyle, lines[0], lines[1:], body
		} else if from, body, ok := session.ParsePeerMessage(content); ok && msg.Injected {
			// A message from another session: who sent it, then what it says.
			if from == "" {
				from = "another agent"
			}
			label = runewidth.Truncate("Message from "+from, max(width-lipgloss.Width(when)-2, 20), "…")
			content = body
		}
		gap := max(width-lipgloss.Width(label)-lipgloss.Width(when), 1)
		b.WriteString(style.Render(label) + strings.Repeat(" ", gap) + timestampStyle.Render(when) + "\n")
		for _, line := range more {
			b.WriteString(style.Render(line) + "\n")
		}
		if content == "" {
			b.WriteString("\n")
			continue
		}
		if msg.ToolOutput {
			lines := wrapToolOutput(content, wrapWidth)
			hidden := len(lines) - toolPreviewLines
			if hidden < 2 || detail.toolOpen(msg) {
				hidden = 0
			}
			for _, line := range lines[:len(lines)-hidden] {
				b.WriteString("  " + line + "\n")
			}
			if hidden > 0 {
				b.WriteString("  " + timestampStyle.Render(fmt.Sprintf("… %d more lines · t to show", hidden)) + "\n")
			}
			b.WriteString("\n")
			continue
		}
		// Words longer than the line, such as paths and URLs, are broken
		// too, so no line runs past the width.
		for _, block := range splitCodeBlocks(content) {
			if !block.code {
				for _, line := range strings.Split(wrapText(block.text, wrapWidth), "\n") {
					b.WriteString("  " + line + "\n")
				}
				continue
			}
			// Code keeps its spacing and breaks only at the edge. The bar has
			// no colour during a search, whose highlighting reads the text
			// with its colour codes.
			bar := codeBar
			if detail.searching == "" {
				bar = timestampStyle.Render(codeBar)
			}
			code := strings.ReplaceAll(block.text, "\t", "    ")
			indent := min(block.indent, wrapWidth/3)
			for _, line := range strings.Split(wrap.String(code, max(wrapWidth-indent-lipgloss.Width(codeBar)-1, 10)), "\n") {
				b.WriteString(strings.TrimRight("  "+strings.Repeat(" ", indent)+bar+" "+line, " ") + "\n")
			}
		}
		b.WriteString("\n")
	}

	baseContent := b.String()

	// If no query, return base content
	if query == "" {
		return renderResult{content: baseContent, headerLines: headerLines, messageLines: messageLines}
	}

	// Split into lines and highlight
	lines := strings.Split(baseContent, "\n")

	// Get current match info
	currentLineNum := -1
	currentOccurrenceIdx := -1
	if currentMatchIdx >= 0 && currentMatchIdx < len(matchOccurrences) {
		currentLineNum = matchOccurrences[currentMatchIdx].LineNumber
		currentOccurrenceIdx = matchOccurrences[currentMatchIdx].OccurrenceOnLine
	}

	var result strings.Builder
	for lineNum, line := range lines {
		// Check if this line has the current match
		isCurrent := (lineNum == currentLineNum)
		// Highlight line, passing which occurrence should be current
		highlighted := highlightLineWithOccurrence(line, query, isCurrent, currentOccurrenceIdx)
		result.WriteString(highlighted)
		if lineNum < len(lines)-1 {
			result.WriteString("\n")
		}
	}

	return renderResult{
		content:      result.String(),
		headerLines:  headerLines,
		messageLines: messageLines,
	}
}

func (m Model) updateDetail(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	// Handle in-session search mode
	if m.inSessionSearchMode {
		// In navigation mode (after Enter) - handle n/p for cycling
		if m.inSessionNavigationMode {
			switch msg.String() {
			case "esc":
				m.keepMatchedToolsOpen()
				m.inSessionSearchMode = false
				m.inSessionNavigationMode = false
				m.inSessionSearch.SetValue("")
				m.inSessionMatches = nil
				m.matchOccurrences = nil
				m.inSessionMatchIdx = 0
				// Clear highlighting when exiting search
				if m.currentSession != nil {
					result := renderConversation(*m.currentSession, "", nil, -1, m.width, nil)
					m.viewport.SetContent(result.content)
				}
				return m, nil

			case "n":
				// Next match
				if len(m.matchOccurrences) > 0 {
					m.inSessionMatchIdx++
					if m.inSessionMatchIdx >= len(m.matchOccurrences) {
						m.inSessionMatchIdx = 0
					}
					// Re-render with updated current match highlighting
					query := m.inSessionSearch.Value()
					result := renderConversation(*m.currentSession, query, m.inSessionMatches, m.inSessionMatchIdx, m.width, m.matchOccurrences)
					m.viewport.SetContent(result.content)
					scrollToMatchSmart(&m)
				}
				return m, nil

			case "p":
				// Previous match
				if len(m.matchOccurrences) > 0 {
					m.inSessionMatchIdx--
					if m.inSessionMatchIdx < 0 {
						m.inSessionMatchIdx = len(m.matchOccurrences) - 1
					}
					// Re-render with updated current match highlighting
					query := m.inSessionSearch.Value()
					result := renderConversation(*m.currentSession, query, m.inSessionMatches, m.inSessionMatchIdx, m.width, m.matchOccurrences)
					m.viewport.SetContent(result.content)
					scrollToMatchSmart(&m)
				}
				return m, nil

			case "j", "down", "k", "up":
				// Manual scrolling
				if msg.String() == "j" || msg.String() == "down" {
					m.viewport.ScrollDown(1)
				} else {
					m.viewport.ScrollUp(1)
				}
				return m, nil

			default:
				// Unhandled keys in navigation mode - do nothing
				return m, nil
			}
		} else {
			// NOT in navigation mode - typing in search box
			switch msg.String() {
			case "esc":
				m.keepMatchedToolsOpen()
				m.inSessionSearchMode = false
				m.inSessionSearch.SetValue("")
				m.inSessionMatches = nil
				m.matchOccurrences = nil
				m.inSessionMatchIdx = 0
				// Clear highlighting when exiting search
				if m.currentSession != nil {
					result := renderConversation(*m.currentSession, "", nil, -1, m.width, nil)
					m.viewport.SetContent(result.content)
				}
				return m, nil

			case "enter":
				// Enter navigation mode - enables n/p to cycle through matches
				if len(m.matchOccurrences) > 0 {
					m.inSessionNavigationMode = true
					// Re-render to show current match highlighting
					query := m.inSessionSearch.Value()
					result := renderConversation(*m.currentSession, query, m.inSessionMatches, m.inSessionMatchIdx, m.width, m.matchOccurrences)
					m.viewport.SetContent(result.content)
				}
				return m, nil

			case "down", "up":
				// Manual scrolling with arrow keys only. j/k are intentionally
				// NOT bound here: while typing a query they are ordinary search
				// characters and must fall through to the text input below.
				if msg.String() == "down" {
					m.viewport.ScrollDown(1)
				} else {
					m.viewport.ScrollUp(1)
				}
				return m, nil

			default:
				// Everything else goes to text input
				var cmd tea.Cmd
				m.inSessionSearch, cmd = m.inSessionSearch.Update(msg)

				// Re-render viewport with live highlighting and jump to first match on every keystroke
				query := m.inSessionSearch.Value()
				if query != "" && m.currentSession != nil {
					// Find which messages contain matches (for highlighting)
					m.inSessionMatches = findMatches(m.currentSession.Messages, query)
					// Find exact line numbers in rendered content (for scrolling)
					m.matchOccurrences = findMatchesInRenderedContent(*m.currentSession, query, m.width)

					// Jump to first match automatically
					if len(m.matchOccurrences) > 0 {
						m.inSessionMatchIdx = 0
					} else {
						m.inSessionMatchIdx = -1
					}

					// Render with highlighting
					result := renderConversation(*m.currentSession, query, m.inSessionMatches, m.inSessionMatchIdx, m.width, m.matchOccurrences)
					m.viewport.SetContent(result.content)

					// Scroll to first match live (always scroll when typing)
					if len(m.matchOccurrences) > 0 {
						scrollToMatchAlways(&m)
					}
				} else {
					// Clear highlighting if search is empty
					m.inSessionMatches = nil
					m.matchOccurrences = nil
					m.inSessionMatchIdx = 0
					result := renderConversation(*m.currentSession, "", nil, -1, m.width, nil)
					m.viewport.SetContent(result.content)
				}

				return m, cmd
			}
		}
	}

	// Normal detail view navigation
	switch msg.String() {
	case "esc", "q":
		m.mode = listView
		return m, nil

	case "r":
		// Resume session with its provider CLI, or choose another agent when
		// it has none
		if m.currentSession != nil {
			if session.ResumeUnavailableReason(m.currentSession.Session.Provider) != "" {
				return m.openResumeView(), nil
			}
			return m, resumeOriginal(m.currentSession)
		}
		return m, nil

	case "R":
		// Choose an agent to continue the session in
		if m.currentSession != nil {
			return m.openResumeView(), nil
		}
		return m, nil

	case "f":
		// Fork session (resume with new session ID)
		if m.currentSession != nil {
			provider := m.currentSession.Session.Provider
			if !session.SupportsFork(provider) && session.ResumeUnavailableReason(provider) == "" {
				m.err = fmt.Errorf("%s forks from its own UI; resume it and run its fork command", m.currentSession.Session.Provider)
				return m, nil
			}
			return m, launchSession(
				m.currentSession.Session.Provider,
				m.currentSession.resumeID(true),
				m.currentSession.Session.Project,
				m.currentSession.LastCwd,
				m.currentSession.UpdatedAt,
				m.currentSession.Session.Summary,
				true,
			)
		}
		return m, nil

	case "c":
		// Copy resume command to clipboard
		if m.currentSession != nil {
			return m, copyResumeCommand(
				m.currentSession.Session.Provider,
				m.currentSession.resumeID(false),
				m.currentSession.Session.Project,
				m.currentSession.LastCwd,
			)
		}
		return m, nil

	case "y":
		// Copy the session's id
		if m.currentSession != nil {
			return m, copySessionID(m.currentSession.Session.ID)
		}
		return m, nil

	case "o":
		// Open in new terminal window
		if m.currentSession != nil {
			m.err = nil // Clear any previous errors
			return m, openInNewTerminal(
				m.currentSession.Session.Provider,
				m.currentSession.resumeID(false),
				m.currentSession.Session.Project,
				m.currentSession.LastCwd,
				m.currentSession.UpdatedAt,
				m.currentSession.Session.Summary,
			)
		}
		return m, nil

	case "e":
		// Open export dialog with repo-aware default path
		if m.currentSession != nil {
			m.exportSessionID = m.currentSession.Session.ID
			m.exportSessionProject = m.currentSession.Session.Project
			defaultPath := resolveDefaultExportPath(m.currentSession.Session.ID, m.currentSession.Session.Project)
			m.exportInput.SetValue(defaultPath)
			m.exportInput.CursorEnd()
			m.exportInput.Focus()
			m.mode = exportDialogView
		}
		return m, nil

	case "E":
		// Open export dialog with blank path (user types their own)
		if m.currentSession != nil {
			m.exportSessionID = m.currentSession.Session.ID
			m.exportSessionProject = m.currentSession.Session.Project
			m.exportInput.SetValue("")
			m.exportInput.Focus()
			m.mode = exportDialogView
		}
		return m, nil

	case "t":
		m.toggleTools()
		return m, nil

	case "ctrl+f", "/":
		m.inSessionSearchMode = true
		m.inSessionSearch.Focus()
		return m, nil

	case "j", "down":
		m.viewport.ScrollDown(1)
		return m, nil

	case "k", "up":
		m.viewport.ScrollUp(1)
		return m, nil

	case "d":
		m.viewport.HalfPageDown()
		return m, nil

	case "u":
		m.viewport.HalfPageUp()
		return m, nil

	case "g":
		m.viewport.GotoTop()
		return m, nil

	case "G":
		m.viewport.GotoBottom()
		return m, nil
	}

	var cmd tea.Cmd
	m.viewport, cmd = m.viewport.Update(msg)
	return m, cmd
}

// highlightQueryInContent highlights query matches in content, line by line
// Uses currentMatchLine to apply special highlighting to the active match

// highlightLineWithOccurrence highlights all occurrences of query in a single line
// If isCurrent is true, the occurrence at currentOccurrenceIdx gets green+underline, rest get yellow
func highlightLineWithOccurrence(text, query string, isCurrent bool, currentOccurrenceIdx int) string {
	if query == "" {
		return text
	}

	// Highlight ALL occurrences case-insensitively
	lower := strings.ToLower(text)
	lowerQuery := strings.ToLower(query)

	var result strings.Builder
	matchCount := 0

	for {
		before, match, after, lowerAfter, found := cutFold(text, lower, lowerQuery)
		if !found {
			// No more matches, append the rest
			result.WriteString(text)
			break
		}

		// Append text before match
		result.WriteString(before)

		// Choose style: if this is the current line AND this is the current occurrence, use green
		var style lipgloss.Style
		if isCurrent && matchCount == currentOccurrenceIdx {
			style = searchCurrentMatchStyle
		} else {
			style = searchMatchStyle
		}

		// Append highlighted match
		result.WriteString(style.Render(match))

		// Move past this match
		text, lower = after, lowerAfter
		matchCount++
	}

	return result.String()
}

// highlightLineWithStyle highlights all occurrences of query in a single line
// Kept for compatibility - uses first occurrence as current

// highlightQueryWithStyle highlights ALL occurrences of query in text
// All matches get yellow, except if this is the current match message we highlight ALL in green
// TODO: This should be fixed to only highlight the SPECIFIC occurrence, not the whole message

// findMatchesInRenderedContent uses Shannon's approach:
// 1. Render the full conversation to a string
// 2. Split by newlines to get exact line array
// 3. Search through rendered lines for query
// 4. Return info for each occurrence (line + occurrence index on that line)
func findMatchesInRenderedContent(detail sessionDetail, query string, width int) []matchOccurrenceInfo {
	if query == "" {
		return nil
	}

	// Render full content WITHOUT search highlighting first, but with the
	// tool output the query opens
	detail.searching = query
	result := renderConversation(detail, "", nil, -1, width, nil)

	// Split into lines
	lines := strings.Split(result.content, "\n")

	// Find all occurrences (line + occurrence index)
	var matchOccurrences []matchOccurrenceInfo
	queryLower := strings.ToLower(query)

	// Only matches in the messages count, not in the header.
	for lineNum, line := range lines {
		if lineNum < result.headerLines {
			continue
		}

		// Find all occurrences of query on this line
		lineLower := strings.ToLower(line)
		occurrenceIdx := 0
		searchStart := 0

		for {
			idx := strings.Index(lineLower[searchStart:], queryLower)
			if idx == -1 {
				break
			}

			// Found an occurrence
			matchOccurrences = append(matchOccurrences, matchOccurrenceInfo{
				LineNumber:       lineNum,
				OccurrenceOnLine: occurrenceIdx,
			})

			// Move past this occurrence
			searchStart += idx + len(queryLower)
			occurrenceIdx++
		}
	}

	return matchOccurrences
}

// findMatches finds which messages contain the query (for highlighting)
func findMatches(messages []messageItem, query string) []int {
	var matches []int
	lowerQuery := strings.ToLower(query)

	for i, msg := range messages {
		if strings.Contains(strings.ToLower(msg.Content), lowerQuery) {
			matches = append(matches, i)
		}
	}

	return matches
}

// contains checks if slice contains value

// scrollToMatchSmart scrolls viewport intelligently for n/p navigation:
// - If match already visible, don't scroll (preserve context)
// - If need to jump to new page, position match 3 lines down for context
func scrollToMatchSmart(m *Model) {
	if len(m.matchOccurrences) == 0 || m.inSessionMatchIdx < 0 || m.inSessionMatchIdx >= len(m.matchOccurrences) {
		return
	}

	matchLine := m.matchOccurrences[m.inSessionMatchIdx].LineNumber
	currentOffset := m.viewport.YOffset
	viewportHeight := m.viewport.Height

	// Check if match is already visible in the current viewport
	// Visible range is [currentOffset, currentOffset + viewportHeight)
	if matchLine >= currentOffset && matchLine < currentOffset+viewportHeight {
		// Match is already visible - don't scroll, preserve context
		return
	}

	// Match is not visible, need to scroll
	// Position it a few lines down from top (3 lines of context above)
	targetOffset := matchLine - 3
	if targetOffset < 0 {
		targetOffset = 0
	}

	m.viewport.SetYOffset(targetOffset)
}

// scrollToMatchAlways always scrolls to match - used for live search while typing
// Always positions match 3 lines down for context
func scrollToMatchAlways(m *Model) {
	if len(m.matchOccurrences) == 0 || m.inSessionMatchIdx < 0 || m.inSessionMatchIdx >= len(m.matchOccurrences) {
		return
	}

	matchLine := m.matchOccurrences[m.inSessionMatchIdx].LineNumber

	// Always scroll - position 3 lines down for context
	targetOffset := matchLine - 3
	if targetOffset < 0 {
		targetOffset = 0
	}

	m.viewport.SetYOffset(targetOffset)
}

type sessionLaunchedMsg struct {
	success     bool
	message     string
	err         error
	provider    string
	sessionID   string
	projectPath string
	lastCwd     string
	updatedAt   string
	summary     string
	fork        bool
	handoffFrom string // the session's own provider, when provider is another agent
}

// resumeID is the session id the provider CLI resumes or forks for this
// session (see session.ResumeTarget).
func (d *sessionDetail) resumeID(fork bool) string {
	return session.ResumeTarget(d.Session.ID, d.Session.ResumeVia, fork)
}

func launchSession(provider, sessionID, projectPath, lastCwd, updatedAt, summary string, fork bool) tea.Cmd {
	return func() tea.Msg {
		if reason := session.ResumeUnavailableReason(provider); reason != "" {
			return sessionLaunchedMsg{message: reason}
		}
		// We need to exec() to replace the process, but bubbletea makes this tricky
		// Instead, we'll return a special message telling the TUI to quit,
		// then the CLI layer will exec the agent's resume command.
		return sessionLaunchedMsg{
			success:     true,
			message:     session.DisplayResumeCommand(provider, sessionID, projectPath, lastCwd, fork),
			provider:    provider,
			sessionID:   sessionID,
			projectPath: projectPath,
			lastCwd:     lastCwd,
			updatedAt:   updatedAt,
			summary:     summary,
			fork:        fork,
		}
	}
}

func copyResumeCommand(provider, sessionID, projectPath, lastCwd string) tea.Cmd {
	return copyResumeCommandWithContext(provider, sessionID, projectPath, lastCwd, false)
}

func copyResumeCommandWithContext(provider, sessionID, projectPath, lastCwd string, fromFallbackView bool) tea.Cmd {
	return func() tea.Msg {
		if reason := session.ResumeUnavailableReason(provider); reason != "" {
			return sessionLaunchedMsg{message: reason}
		}
		// Core builds the full command: cd prefix, working dir resolution,
		// per-provider configured flags (see session.DisplayResumeCommand).
		cmd := session.DisplayResumeCommand(provider, sessionID, projectPath, lastCwd, false)

		// Use cross-platform clipboard library
		err := clipboard.WriteAll(cmd)
		if err != nil {
			// Fallback: show the command with context-appropriate message
			var message string
			if fromFallbackView {
				message = "NoClipboard: " + cmd
			} else {
				message = "Command: " + cmd
			}
			return sessionLaunchedMsg{
				success: false,
				message: message,
				err:     err,
			}
		}

		return sessionLaunchedMsg{
			success: true,
			message: "Resume command copied to clipboard!",
		}
	}
}

func writeCommandToFile(provider, sessionID, projectPath, lastCwd string) tea.Cmd {
	return func() tea.Msg {
		// Core builds the full command (cd prefix, working dir, per-provider flags)
		cmd := session.DisplayResumeCommand(provider, sessionID, projectPath, lastCwd, false)

		// Write to file
		filePath := "/tmp/ccrider-cmd.sh"
		content := fmt.Sprintf("#!/bin/bash\n%s\n", cmd)
		err := os.WriteFile(filePath, []byte(content), 0755)
		if err != nil {
			return sessionLaunchedMsg{
				success: false,
				message: fmt.Sprintf("Failed to write file: %v", err),
				err:     err,
			}
		}

		return sessionLaunchedMsg{
			success: false, // Don't quit
			message: fmt.Sprintf("Command written to %s", filePath),
		}
	}
}

type terminalSpawnedMsg struct {
	success     bool
	message     string
	err         error
	provider    string
	sessionID   string
	projectPath string
	lastCwd     string
	updatedAt   string
	summary     string
}

func openInNewTerminal(provider, sessionID, projectPath, lastCwd, updatedAt, summary string) tea.Cmd {
	return func() tea.Msg {
		// Load config to get terminal command and resume prompt template
		cfg, err := config.Load()
		if err != nil {
			return terminalSpawnedMsg{
				success: false,
				message: "Failed to load config",
				err:     fmt.Errorf("config load: %w", err),
			}
		}

		// Build the full command that will run in the new terminal. Core renders
		// the resume prompt and quotes it; ResumeCommand drops the prompt for
		// providers that don't accept one (Copilot) and applies the provider's
		// configured flags.
		resumePrompt := session.RenderResumePromptOneLine(cfg.ResumePromptTemplate, projectPath, lastCwd, updatedAt)
		shellCmd := session.ResumeCommand(provider, sessionID, resumePrompt, false, session.ProviderFlags(cfg, provider))

		workDir := session.ResolveWorkingDir(provider, projectPath, lastCwd)

		// Pre-flight check: verify the agent binary is runnable from this directory
		if err := session.ValidateRunnable(provider, workDir); err != nil {
			return terminalSpawnedMsg{
				success: false,
				err:     err,
				message: err.Error(),
			}
		}

		// Create spawner with custom command from config
		spawner := &terminal.Spawner{
			CustomCommand: cfg.TerminalCommand,
		}

		// Spawn new terminal window
		spawnCfg := terminal.SpawnConfig{
			WorkingDir: workDir,
			Command:    shellCmd,
			Message:    "Starting " + session.ResumeBinary(provider) + " (this may take a few seconds)...",
		}

		if err := spawner.Spawn(spawnCfg); err != nil {
			return terminalSpawnedMsg{
				success:     false,
				err:         err,
				provider:    provider,
				sessionID:   sessionID,
				projectPath: projectPath,
				lastCwd:     lastCwd,
				updatedAt:   updatedAt,
				summary:     summary,
			}
		}

		return terminalSpawnedMsg{
			success: true,
		}
	}
}

func (m Model) viewDetail() string {
	if m.currentSession == nil {
		return "No session loaded"
	}

	content := m.viewport.View()

	// Add search box if in search mode
	if m.inSessionSearchMode {
		searchBox := "\n" + m.inSessionSearch.View()
		if len(m.matchOccurrences) > 0 {
			searchBox += fmt.Sprintf(" [%d/%d matches]", m.inSessionMatchIdx+1, len(m.matchOccurrences))
		} else if m.inSessionSearch.Value() != "" {
			searchBox += " [no matches]"
		}
		if m.inSessionNavigationMode {
			searchBox += "\nn/p: next/prev | ↑↓: scroll | esc: exit"
		} else {
			searchBox += "\nEnter: navigate mode | ↑↓: scroll | esc: exit"
		}
		content += searchBox
	} else if m.notice != "" {
		content += "\n" + m.notice
	} else {
		content += "\n" + detailFooter(m.currentSession.Session.Provider, m.viewport.ScrollPercent(), m.width)
	}

	return content
}

// detailFooter is the session view's shortcut line with the scroll position
// at its right end, leaving out the least needed shortcuts until it fits.
func detailFooter(provider string, scrolled float64, width int) string {
	percent := fmt.Sprintf("%3.f%%", scrolled*100)
	items := []string{"e export"}
	if session.ResumeUnavailableReason(provider) == "" {
		items = append(items, "r resume")
		if session.SupportsFork(provider) {
			items = append(items, "f fork")
		}
		items = append(items, "o open", "c copy", "R other agent")
	} else {
		items = append(items, "r continue")
	}
	items = append(items, "y copy ID", "/ search", "esc back")
	room := width - lipgloss.Width(percent) - 1
	for _, drop := range []string{"c copy", "o open", "R other agent", "f fork", "y copy ID", "e export", ""} {
		hints := strings.Join(items, " · ")
		if drop == "" || lipgloss.Width(hints) <= room {
			return hints + strings.Repeat(" ", max(room-lipgloss.Width(hints), 0)+1) + percent
		}
		for i, item := range items {
			if item == drop {
				items = append(items[:i], items[i+1:]...)
				break
			}
		}
	}
	return strings.Join(items, " · ") + " " + percent
}

// refreshDetail renders the open session again at the current width,
// keeping an in-session search's matches and the reading position.
func (m *Model) refreshDetail() {
	if m.currentSession == nil || m.viewport.Height <= 0 {
		return
	}
	scrolled := m.viewport.ScrollPercent()
	query := ""
	if m.inSessionSearchMode {
		query = m.inSessionSearch.Value()
	}
	if query != "" {
		m.matchOccurrences = findMatchesInRenderedContent(*m.currentSession, query, m.width)
		if m.inSessionMatchIdx >= len(m.matchOccurrences) {
			m.inSessionMatchIdx = len(m.matchOccurrences) - 1
		}
	}
	result := renderConversation(*m.currentSession, query, m.inSessionMatches, m.inSessionMatchIdx, m.width, m.matchOccurrences)
	m.viewport.SetContent(result.content)
	if lines := strings.Count(result.content, "\n") + 1; lines > m.viewport.Height {
		m.viewport.SetYOffset(int(scrolled * float64(lines-m.viewport.Height)))
	}
}

// codeBar runs down the side of a code block.
const codeBar = "▏"

// textBlock is a stretch of a message: code from a fenced block, or the text
// around it.
type textBlock struct {
	text   string
	code   bool
	indent int // how far in a code block's fence was, as in a list
}

// splitCodeBlocks splits Markdown text at its fenced code blocks, leaving out
// the fence lines. Code loses its fence's own indent, kept in indent. A fence
// that is never closed runs to the end, as Markdown has it, and an empty
// block is dropped.
func splitCodeBlocks(text string) []textBlock {
	var blocks []textBlock
	var lines []string
	fence, indent := "", 0
	flush := func(code bool) {
		if joined := strings.Join(lines, "\n"); len(lines) > 0 && (!code || strings.TrimSpace(joined) != "") {
			block := textBlock{text: joined, code: code}
			if code {
				block.indent = indent
			}
			blocks = append(blocks, block)
		}
		lines = nil
	}
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		marker := fenceMarker(trimmed)
		switch {
		case fence == "" && marker != "" && (marker[0] == '~' || !strings.Contains(trimmed[len(marker):], "`")):
			flush(false)
			fence, indent = marker, len(line)-len(strings.TrimLeft(line, " "))
		case fence != "" && marker == trimmed && strings.HasPrefix(marker, fence):
			flush(true)
			fence = ""
		case fence != "":
			lead := len(line) - len(strings.TrimLeft(line, " "))
			lines = append(lines, line[min(lead, indent):])
		default:
			lines = append(lines, line)
		}
	}
	flush(fence != "")
	return blocks
}

// fenceMarker returns the run of three or more backticks or tildes that line
// starts with, or "".
func fenceMarker(line string) string {
	if line == "" || (line[0] != '`' && line[0] != '~') {
		return ""
	}
	marker := line[:len(line)-len(strings.TrimLeft(line, line[:1]))]
	if len(marker) < 3 {
		return ""
	}
	return marker
}

// wrapText wraps text at spaces to width cells, then breaks any word still
// longer than a line.
func wrapText(text string, width int) string {
	return wrap.String(wrapWords(text, width), width)
}

// wrapWords wraps text at spaces to width cells, leaving words longer than a
// line whole. It gives the same result as reflow's wordwrap without
// breakpoints, which measures the whole word again at every character: a
// session with a few long words, such as minified JSON, took it 25 seconds.
func wrapWords(text string, width int) string {
	var out, word, space strings.Builder
	lineWidth, wordWidth := 0, 0
	escape := false
	endWord := func() {
		if word.Len() == 0 {
			return
		}
		out.WriteString(space.String())
		out.WriteString(word.String())
		lineWidth += space.Len() + wordWidth
		space.Reset()
		word.Reset()
		wordWidth = 0
	}
	newLine := func() {
		out.WriteByte('\n')
		lineWidth = 0
		space.Reset()
	}
	for _, c := range text {
		switch {
		case c == '\x1b':
			// An ANSI escape sequence, up to its final letter, has no width.
			word.WriteRune(c)
			escape = true
		case escape:
			word.WriteRune(c)
			if (c >= '@' && c <= 'Z') || (c >= 'a' && c <= 'z') {
				escape = false
			}
		case c == '\n':
			if word.Len() == 0 && lineWidth+space.Len() <= width {
				out.WriteString(space.String())
			}
			if word.Len() == 0 {
				space.Reset()
			}
			endWord()
			newLine()
		case unicode.IsSpace(c):
			endWord()
			space.WriteRune(c)
		default:
			word.WriteRune(c)
			wordWidth += runewidth.RuneWidth(c)
			if lineWidth+space.Len()+wordWidth > width && wordWidth < width {
				newLine()
			}
		}
	}
	endWord()
	return out.String()
}
