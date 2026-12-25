package tui

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/charmbracelet/bubbles/textinput"
	"github.com/mattn/go-runewidth"
)

func TestCutsFitWidthAndKeepWholeCharacters(t *testing.T) {
	m := Model{
		width:         30,
		searchInput:   textinput.New(),
		searchResults: []searchResult{{Project: "/home/" + strings.Repeat("é", 40) + "/end"}},
	}
	got := colorCodes.ReplaceAllString(m.viewSearch(), "")
	if !utf8.ValidString(got) || !strings.Contains(got, "/end") {
		t.Errorf("search view = %q, want the project's last folder in whole characters", got)
	}
	for _, line := range strings.Split(got, "\n") {
		if runewidth.StringWidth(line) > 30 {
			t.Errorf("search line %q is wider than 30", line)
		}
	}

	// A terminal narrower than the ellipsis used to panic.
	m.width = 4
	m.viewSearch()

	list := Model{width: 30, syncing: true, syncTotal: 2, syncCurrentFile: strings.Repeat("日", 40)}
	if got := list.viewList(); !utf8.ValidString(got) || !strings.Contains(got, " | 日日...") {
		t.Errorf("list view = %q, want a whole-character cut of the file name", got)
	}
}
