package tui

// adjustSearchViewport scrolls search so the selected result is on screen,
// measuring results by the lines they take (see searchWindowEnd).
func adjustSearchViewport(m Model) Model {
	if m.searchSelectedIdx < m.searchViewOffset {
		m.searchViewOffset = m.searchSelectedIdx
	}
	for m.searchViewOffset < m.searchSelectedIdx && m.searchSelectedIdx >= m.searchWindowEnd(m.searchViewOffset) {
		m.searchViewOffset++
	}
	return m
}

// handleSearchMouseWheel moves the selection one result with the mouse
// wheel and keeps it on screen.
func handleSearchMouseWheel(m Model, wheelDown bool) Model {
	if len(m.searchResults) == 0 {
		return m
	}
	if wheelDown {
		m.searchSelectedIdx = min(m.searchSelectedIdx+1, len(m.searchResults)-1)
	} else {
		m.searchSelectedIdx = max(m.searchSelectedIdx-1, 0)
	}
	return adjustSearchViewport(m)
}
