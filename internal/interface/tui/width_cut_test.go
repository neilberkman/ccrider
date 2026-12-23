package tui

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/charmbracelet/bubbles/textinput"
)

func TestCutsFitWidthAndKeepWholeCharacters(t *testing.T) {
	m := Model{
		width:         30,
		searchInput:   textinput.New(),
		searchResults: []searchResult{{Project: "/home/" + strings.Repeat("é", 40) + "/end"}},
	}
	got := colorCodes.ReplaceAllString(m.viewSearch(), "")
	if want := "  ..." + strings.Repeat("é", 19) + "/end\n"; !utf8.ValidString(got) || !strings.Contains(got, want) {
		t.Errorf("search view = %q, want project line %q", got, want)
	}

	// A terminal narrower than the ellipsis used to panic.
	m.width = 4
	m.viewSearch()

	list := Model{width: 30, syncing: true, syncTotal: 2, syncCurrentFile: strings.Repeat("日", 40)}
	if got := list.viewList(); !utf8.ValidString(got) || !strings.Contains(got, " | 日日...") {
		t.Errorf("list view = %q, want a whole-character cut of the file name", got)
	}
}
