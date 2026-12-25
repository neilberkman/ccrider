package tui

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/mattn/go-runewidth"
	coresearch "github.com/neilberkman/ccrider/internal/core/search"
	coresession "github.com/neilberkman/ccrider/internal/core/session"
)

func (m Model) updateSearch(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd

	switch msg.String() {
	case "esc":
		m.cancelSearch()
		m.searchPending = false
		m.mode = listView
		m.searchInput.SetValue("")
		m.searchResults = nil
		m.searchSelectedIdx = 0
		m.searchViewOffset = 0
		return m, nil

	case "enter":
		// Open selected session
		// While a search runs, the results on hand belong to an earlier query.
		if !m.searchPending && len(m.searchResults) > 0 && m.searchSelectedIdx < len(m.searchResults) {
			sessionID := m.searchResults[m.searchSelectedIdx].SessionID
			return m, loadSessionDetail(m.db, sessionID)
		}
		return m, nil

	case "ctrl+r":
		// Switch between best match first and newest first, and search again
		// right away: the query hasn't changed, so there is no typing to wait
		// for.
		m.searchNewest = !m.searchNewest
		m.searchSelectedIdx = 0
		m.searchViewOffset = 0
		m.searchSeq++
		m.cancelSearch()
		seq := m.searchSeq
		return m, func() tea.Msg { return searchPauseMsg{seq: seq} }

	case "ctrl+y":
		// Copy the selected session's id. Letters go to the query, so this is
		// a control key; the search input leaves ctrl+y unbound.
		if !m.searchPending && len(m.searchResults) > 0 && m.searchSelectedIdx < len(m.searchResults) {
			return m, copySessionID(m.searchResults[m.searchSelectedIdx].SessionID)
		}
		return m, nil

	// Navigation: Use Ctrl+j/n or arrow keys (allow j/k/q to be typed in search)
	// Note: Ctrl+k is left for textinput to handle (kills rest of line)
	case "ctrl+j", "ctrl+n", "down":
		if len(m.searchResults) > 0 {
			m.searchSelectedIdx++
			if m.searchSelectedIdx >= len(m.searchResults) {
				m.searchSelectedIdx = len(m.searchResults) - 1
			}
			return adjustSearchViewport(m), nil
		}
		return m, nil

	case "ctrl+p", "up":
		if len(m.searchResults) > 0 {
			m.searchSelectedIdx--
			if m.searchSelectedIdx < 0 {
				m.searchSelectedIdx = 0
			}
			return adjustSearchViewport(m), nil
		}
		return m, nil
	}

	// Update text input (all other keys including j/k/q go here)
	m.searchInput, cmd = m.searchInput.Update(msg)

	// Live search once typing pauses. The database runs one query at a time,
	// so a search per keystroke would queue every prefix ahead of the query
	// the user wants.
	m.searchSelectedIdx = 0
	m.searchViewOffset = 0 // Reset scroll on new search
	m.searchSeq++          // Increment sequence to invalidate in-flight searches
	m.cancelSearch()       // Free the database for the search this keystroke leads to
	seq := m.searchSeq
	return m, tea.Batch(cmd, tea.Tick(searchTypingPause, func(time.Time) tea.Msg {
		return searchPauseMsg{seq: seq}
	}))
}

// cancelSearch stops the running search, if any. Its command then reports
// nothing, and the database connection is free for the next query.
func (m *Model) cancelSearch() {
	if m.searchCancel != nil {
		m.searchCancel()
		m.searchCancel = nil
	}
}

// searchSort is the order ctrl+r has chosen, for a query with no sort: of
// its own.
func (m Model) searchSort() string {
	if m.searchNewest {
		return coresearch.SortRecent
	}
	return coresearch.SortRelevance
}

// searchListsNewest reports whether the results are newest first: a sort: in
// the query decides, and ctrl+r otherwise.
func (m Model) searchListsNewest() bool {
	order := coresearch.ParseQuery(m.searchInput.Value()).Sort
	if order == "" {
		return m.searchNewest
	}
	order, err := coresearch.NormalizeSort(order)
	return err == nil && order == coresearch.SortRecent
}

// searchChromeLines is how many lines search keeps around the results: the
// query, the status line and the blank line under it, and a blank line and
// the shortcut line below them.
const searchChromeLines = 5

// searchWidth is the width search lays results out at.
func (m Model) searchWidth() int {
	if m.width <= 0 {
		return 80
	}
	return m.width
}

// searchRowHeight is how many lines a result takes: its two row lines and a
// line per snippet.
func searchRowHeight(r searchResult) int { return 2 + len(r.Matches) }

// searchWindowEnd is the end of the results that fit on screen from start,
// with a blank line between results. At least one result always shows.
func (m Model) searchWindowEnd(start int) int {
	budget := max(m.height-searchChromeLines, 3)
	end, used := start, 0
	for end < len(m.searchResults) {
		h := searchRowHeight(m.searchResults[end])
		if end > start {
			h++
		}
		if end > start && used+h > budget {
			break
		}
		used += h
		end++
	}
	return end
}

func (m Model) viewSearch() string {
	var b strings.Builder
	width := m.searchWidth()

	b.WriteString(searchHeaderStyle.Render("Search: "))
	b.WriteString(m.searchInput.View())
	b.WriteString("\n")

	start, end := m.searchViewOffset, m.searchViewOffset
	newest := m.searchListsNewest()
	var status string
	switch {
	case m.searchPending:
		// Results for an earlier query would be misleading while this one runs.
		status = "Searching…"
	case m.searchResults == nil:
		status = "Type to search (minimum 2 characters): words or \"quoted phrases\"\n" +
			"Filters: role:me · role:agent · project:path · after:3h · after:yesterday · before:2024-11-01 · sort:recent"
	case len(m.searchResults) == 0:
		switch {
		case m.searchNote != "":
			status = m.searchNote
		case newest:
			status = "No results found. Newest first lists only sessions with every word in one message: ctrl+r for best match first."
		case m.showHeadless:
			status = "No results found"
		default:
			status = "No results found. Headless sessions are hidden: press esc, then 'a' to show them."
		}
	default:
		end = m.searchWindowEnd(start)
		n := len(m.searchResults)
		total := max(m.searchTotal, n)
		status = fmt.Sprintf("Found %d %s", total, map[bool]string{true: "session", false: "sessions"}[total == 1])
		switch {
		case total > n && newest:
			status += fmt.Sprintf(", the newest %d listed", n)
		case total > n:
			status += fmt.Sprintf(", the best %d listed", n)
		case newest:
			status += ", newest first"
		}
		if !m.showHeadless {
			status += " (headless hidden)"
		}
		if start > 0 || end < n {
			status += fmt.Sprintf(" · showing %d–%d", start+1, end)
		}
	}
	for i, line := range strings.Split(status, "\n") {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString(searchMetaStyle.Render(runewidth.Truncate(line, width, "…")))
	}
	b.WriteString("\n\n")

	now := time.Now()
	terms := coresearch.HighlightTerms(coresearch.ParseQuery(m.searchInput.Value()).Query)
	indent := strings.Repeat(" ", rowIndent(width))
	for i := start; i < end; i++ {
		result := m.searchResults[i]
		title := coresession.DisplaySummary(result.Summary, 500)
		if title == "" && len(result.Matches) > 0 {
			title = coresession.DisplayLine(result.Matches[0].Snippet, 200)
		}
		if title == "" {
			title = "[No summary]"
		}
		// A filter-only search (a date or project, no words) lists sessions
		// without matching text, so it shows no match count.
		tail := ""
		if len(result.Matches) > 0 {
			count := max(result.MatchCount, len(result.Matches))
			tail = fmt.Sprintf("%d %s", count, map[bool]string{true: "match", false: "matches"}[count == 1])
		}
		first, second := renderRow(rowFields{
			title:    title,
			provider: result.Provider,
			age:      compactAge(result.UpdatedAt, now),
			path:     result.Project,
			tail:     tail,
		}, width, i == m.searchSelectedIdx)
		b.WriteString(first + "\n" + second + "\n")
		// Each snippet on one line, cut to fit before highlighting, so the
		// cut never lands inside a highlight's escape codes.
		for _, match := range result.Matches {
			line := runewidth.Truncate(coresession.DisplayLine(match.Snippet, 400), max(width-len(indent), 10), "…")
			b.WriteString(indent + highlightTerms(line, terms) + "\n")
		}
		if i < end-1 {
			b.WriteString("\n")
		}
	}

	b.WriteString("\n")
	if m.notice != "" {
		b.WriteString(m.notice)
	} else {
		b.WriteString(searchFooter(width, len(m.searchResults) > 0, newest))
	}
	return b.String()
}

// searchFooter is search's shortcut line, leaving out the least needed
// shortcuts until it fits width cells. newest is whether the results are
// newest first, so ctrl+r offers the other order.
func searchFooter(width int, hasResults, newest bool) string {
	order := "ctrl+r newest first"
	if newest {
		order = "ctrl+r best match first"
	}
	choices := [][]string{{order, "esc back"}, {"esc back"}}
	if hasResults {
		choices = [][]string{
			{"↑↓ move", "enter open", order, "ctrl+y copy ID", "esc back"},
			{"↑↓ move", "enter open", order, "esc back"},
			{"enter open", order, "esc back"},
			{"enter open", "esc back"},
		}
	}
	for _, items := range choices {
		if footer := strings.Join(items, " · "); runewidth.StringWidth(footer) <= width {
			return footer
		}
	}
	return runewidth.Truncate("enter open · esc back", width, "…")
}

// highlightTerms marks every occurrence of any of terms in text, ignoring
// case.
func highlightTerms(text string, terms []string) string {
	lowerTerms := make([]string, 0, len(terms))
	for _, t := range terms {
		if t = strings.ToLower(t); t != "" {
			lowerTerms = append(lowerTerms, t)
		}
	}
	if len(lowerTerms) == 0 {
		return text
	}
	var b strings.Builder
	lower := strings.ToLower(text)
	for {
		found := false
		var before, match, after, lowerAfter string
		for _, t := range lowerTerms {
			bf, mt, af, la, ok := cutFold(text, lower, t)
			if ok && (!found || len(bf) < len(before) || (len(bf) == len(before) && len(mt) > len(match))) {
				found, before, match, after, lowerAfter = true, bf, mt, af, la
			}
		}
		if !found || match == "" {
			b.WriteString(text)
			return b.String()
		}
		b.WriteString(before + searchMatchStyle.Render(match))
		text, lower = after, lowerAfter
	}
}

// cutFold is strings.Cut ignoring case. lower is strings.ToLower(text): it has
// as many characters as text but not always as many bytes, so count characters.
func cutFold(text, lower, lowerQuery string) (before, match, after, lowerAfter string, found bool) {
	lowerBefore, lowerAfter, found := strings.Cut(lower, lowerQuery)
	if !found {
		return text, "", "", "", false
	}
	start := runeOffset(text, utf8.RuneCountInString(lowerBefore))
	end := start + runeOffset(text[start:], utf8.RuneCountInString(lowerQuery))
	return text[:start], text[start:end], text[end:], lowerAfter, true
}

// runeOffset returns the byte offset of the n-th character of s, or len(s).
func runeOffset(s string, n int) int {
	for i := range s {
		if n == 0 {
			return i
		}
		n--
	}
	return len(s)
}
