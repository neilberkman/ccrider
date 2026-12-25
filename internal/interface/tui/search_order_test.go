package tui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/neilberkman/ccrider/internal/core/db"
)

// Ctrl+r lists results newest first and searches again at once; pressing it
// again goes back to best match first.
func TestCtrlRListsNewestFirst(t *testing.T) {
	database, err := db.New(filepath.Join(t.TempDir(), "order.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	now := time.Now().UTC()
	for _, s := range []struct {
		id    string
		age   time.Duration
		texts []string
	}{
		{"older", 10 * 24 * time.Hour, []string{"deploy", "deploy", "deploy"}},
		{"newer", time.Hour, []string{"deploy"}},
		// Messages without the word, so it is rare enough to rank by.
		{"background", 20 * 24 * time.Hour, strings.Split(strings.Repeat("lunch menu,", 30), ",")[:30]},
	} {
		stamp := now.Add(-s.age).Format("2006-01-02 15:04:05.000 -0700 MST")
		res, err := database.Exec(`
			INSERT INTO sessions (session_id, project_path, summary, provider, entrypoint, created_at, updated_at)
			VALUES (?, '/p', ?, 'claude', 'cli', ?, ?)
		`, s.id, s.id, stamp, stamp)
		if err != nil {
			t.Fatal(err)
		}
		rowID, err := res.LastInsertId()
		if err != nil {
			t.Fatal(err)
		}
		for i, text := range s.texts {
			if _, err := database.Exec(`
				INSERT INTO messages (uuid, session_id, type, sender, text_content, timestamp, sequence)
				VALUES (?, ?, 'user', 'user', ?, ?, ?)
			`, fmt.Sprintf("%s-%d", s.id, i), rowID, text, stamp, i+1); err != nil {
				t.Fatal(err)
			}
		}
	}
	model := NewWithContext(context.Background(), database)
	defer model.Close()
	model.mode = searchView
	model.width, model.height = 120, 40
	model.showHeadless = true
	model.searchInput.SetValue("deploy")

	press := func() []string {
		t.Helper()
		updated, cmd := model.updateSearch(tea.KeyMsg{Type: tea.KeyCtrlR})
		model = updated.(Model)
		msgs := runCmd(cmd)
		if len(msgs) != 1 {
			t.Fatalf("ctrl+r produced %d messages, want one pause", len(msgs))
		}
		pause, ok := msgs[0].(searchPauseMsg)
		if !ok || pause.seq != model.searchSeq {
			t.Fatalf("ctrl+r produced %#v, want a pause for the current search %d", msgs[0], model.searchSeq)
		}
		updated, cmd = model.Update(pause)
		model = updated.(Model)
		msgs = runCmd(cmd)
		if len(msgs) != 1 {
			t.Fatalf("search after ctrl+r produced %d messages, want one result", len(msgs))
		}
		updated, _ = model.Update(msgs[0])
		model = updated.(Model)
		var ids []string
		for _, r := range model.searchResults {
			ids = append(ids, r.SessionID)
		}
		return ids
	}

	// Best match first, the older session wins on its three matches.
	updated, cmd := model.Update(searchPauseMsg{seq: model.searchSeq})
	model = updated.(Model)
	for _, msg := range runCmd(cmd) {
		updated, _ = model.Update(msg)
		model = updated.(Model)
	}
	if len(model.searchResults) != 2 || model.searchResults[0].SessionID != "older" {
		t.Fatalf("best match first: results = %#v, want older first", model.searchResults)
	}

	if ids := press(); len(ids) != 2 || ids[0] != "newer" {
		t.Errorf("after ctrl+r: results = %v, want newer first", ids)
	}
	if view := model.viewSearch(); !strings.Contains(view, "Found 2 sessions, newest first") || !strings.Contains(view, "ctrl+r best match first") {
		t.Errorf("after ctrl+r: view = %q, want newest first and the key back", view)
	}
	if ids := press(); len(ids) != 2 || ids[0] != "older" {
		t.Errorf("after ctrl+r twice: results = %v, want older first again", ids)
	}
	if model.searchNewest {
		t.Error("after ctrl+r twice: still newest first")
	}
	if view := model.viewSearch(); strings.Contains(view, "newest first,") || !strings.Contains(view, "ctrl+r newest first") {
		t.Errorf("after ctrl+r twice: view = %q, want best match first and the key to newest", view)
	}
}

// A sort: in the query decides the order over ctrl+r.
func TestQuerySortOverridesCtrlR(t *testing.T) {
	m := newTestModel()
	for _, tc := range []struct {
		query   string
		toggled bool
		want    bool
	}{
		{"deploy", false, false},
		{"deploy", true, true},
		{"deploy sort:recent", false, true},
		{"deploy sort:relevance", true, false},
		{"deploy sort:r", true, false},
	} {
		m.searchInput.SetValue(tc.query)
		m.searchNewest = tc.toggled
		if got := m.searchListsNewest(); got != tc.want {
			t.Errorf("query %q, ctrl+r %v: newest first = %v, want %v", tc.query, tc.toggled, got, tc.want)
		}
	}
}

// Listing only the newest results says so, and finding nothing newest first
// explains that every word must be in one message.
func TestSearchStatusNewestFirst(t *testing.T) {
	m := newTestModel()
	m.mode = searchView
	m.width, m.height = 140, 30
	m.showHeadless = true
	m.searchNewest = true
	for i := range 50 {
		m.searchResults = append(m.searchResults, searchResult{SessionID: fmt.Sprintf("s%d", i), Summary: "Result"})
	}
	m.searchTotal = 120
	if view := m.viewSearch(); !strings.Contains(view, "Found 120 sessions, the newest 50 listed") {
		t.Errorf("view = %q, want the newest 50 listed", view)
	}
	m.searchResults, m.searchTotal = []searchResult{}, 0
	if view := m.viewSearch(); !strings.Contains(view, "every word in one message") || !strings.Contains(view, "ctrl+r best match first") {
		t.Errorf("view = %q, want the newest-first hint and the key back", view)
	}
}

// A sort still being typed (sort:r) shows a hint instead of an error.
func TestSearchUnfinishedSortShowsHint(t *testing.T) {
	database, err := db.New(filepath.Join(t.TempDir(), "sort-hint.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	cmd := performSearch(context.Background(), database, "sort:r parser", true, "", 1)
	msg, ok := cmd().(searchResultsMsg)
	if !ok {
		t.Fatalf("performSearch(sort:r) = %#v, want searchResultsMsg, not an error", cmd())
	}
	if !strings.Contains(msg.note, "sort: needs recent") {
		t.Errorf("note = %q, want the sort hint", msg.note)
	}
}

// The footer keeps ctrl+r while it fits, and still fits narrow windows.
func TestSearchFooterOffersOtherOrder(t *testing.T) {
	if got := searchFooter(200, true, false); !strings.Contains(got, "ctrl+r newest first") {
		t.Errorf("footer = %q, want ctrl+r newest first", got)
	}
	if got := searchFooter(200, false, true); got != "ctrl+r best match first · esc back" {
		t.Errorf("footer with no results = %q, want ctrl+r and esc", got)
	}
	for _, w := range []int{20, 40, 60, 80} {
		if got := searchFooter(w, true, true); len([]rune(got)) > w {
			t.Errorf("width %d: footer %q is wider", w, got)
		}
	}
}
