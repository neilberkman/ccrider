package tui

import (
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// stubClipboard replaces the clipboard for one test and returns what was
// written to it.
func stubClipboard(t *testing.T, err error) *[]string {
	t.Helper()
	var written []string
	orig := writeClipboard
	writeClipboard = func(text string) error {
		written = append(written, text)
		return err
	}
	t.Cleanup(func() { writeClipboard = orig })
	return &written
}

// copyMsg runs a key's command and returns the copy result it produced.
func copyMsg(t *testing.T, cmd tea.Cmd) sessionIDCopiedMsg {
	t.Helper()
	if cmd == nil {
		t.Fatal("key produced no command, want a copy")
	}
	msg, ok := cmd().(sessionIDCopiedMsg)
	if !ok {
		t.Fatalf("key produced %T, want sessionIDCopiedMsg", msg)
	}
	return msg
}

const (
	codexRollout = "rollout-2026-12-03T07-37-48-01a23c8d-fe97-7413-b4a4-82f5212e9d05"
	codexUUID    = "01a23c8d-fe97-7413-b4a4-82f5212e9d05"
	claudeUUID   = "f8453df5-0038-40dd-9f30-50c37fafd06c"
)

func TestCopySessionIDFromSearchResults(t *testing.T) {
	written := stubClipboard(t, nil)
	m := newTestModel()
	m.mode = searchView
	m.width, m.height = 100, 40
	m.searchInput.SetValue("deploy")
	m.searchResults = []searchResult{{SessionID: claudeUUID}, {SessionID: codexRollout}}
	m.searchSelectedIdx = 1

	result, cmd := m.updateSearch(tea.KeyMsg{Type: tea.KeyCtrlY})
	m = result.(Model)
	msg := copyMsg(t, cmd)
	if len(*written) != 1 || (*written)[0] != codexUUID {
		t.Fatalf("clipboard got %q, want [%q]", *written, codexUUID)
	}
	if got := m.searchInput.Value(); got != "deploy" {
		t.Errorf("search query = %q after ctrl+y, want it unchanged", got)
	}

	updated, _ := m.Update(msg)
	m = updated.(Model)
	if !strings.Contains(m.View(), "Copied session ID "+codexUUID) {
		t.Errorf("search view doesn't confirm the copy:\n%s", m.View())
	}
}

// While a search runs, the results on screen belong to an earlier query, so
// nothing is copied (as Enter opens nothing).
func TestCopySessionIDIgnoredWhileSearchRuns(t *testing.T) {
	written := stubClipboard(t, nil)
	m := newTestModel()
	m.mode = searchView
	m.searchResults = []searchResult{{SessionID: claudeUUID}}
	m.searchPending = true

	if _, cmd := m.updateSearch(tea.KeyMsg{Type: tea.KeyCtrlY}); cmd != nil {
		cmd()
	}
	if len(*written) != 0 {
		t.Errorf("clipboard got %q while a search ran, want nothing", *written)
	}
}

func TestCopySessionIDFromDetail(t *testing.T) {
	written := stubClipboard(t, nil)
	m := newTestModel()
	m.mode = detailView
	m.width, m.height = 100, 30
	detail := sessionDetail{Session: sessionItem{ID: codexRollout, Provider: "codex"}}
	m.currentSession = &detail
	m.viewport = createViewport(detail, m.width, m.height)

	_, cmd := m.updateDetail(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	msg := copyMsg(t, cmd)
	if len(*written) != 1 || (*written)[0] != codexUUID {
		t.Fatalf("clipboard got %q, want [%q]", *written, codexUUID)
	}

	updated, _ := m.Update(msg)
	m = updated.(Model)
	if !strings.Contains(m.View(), "Copied session ID "+codexUUID) {
		t.Errorf("detail view doesn't confirm the copy:\n%s", m.View())
	}
}

func TestCopySessionIDFromList(t *testing.T) {
	written := stubClipboard(t, nil)
	m := newTestModel()
	sessions := []sessionItem{{ID: claudeUUID, Summary: "Fix auth bug"}}
	m.sessions = sessions
	m.width = 120
	m.list = createSessionList(sessions, 120, 24)

	_, cmd := m.updateList(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	msg := copyMsg(t, cmd)
	if len(*written) != 1 || (*written)[0] != claudeUUID {
		t.Fatalf("clipboard got %q, want [%q]", *written, claudeUUID)
	}

	updated, _ := m.Update(msg)
	m = updated.(Model)
	if !strings.Contains(m.View(), "Copied session ID "+claudeUUID) {
		t.Errorf("list view doesn't confirm the copy:\n%s", m.View())
	}

	// The confirmation lasts until the next key press.
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m = updated.(Model)
	if strings.Contains(m.View(), "Copied session ID") {
		t.Error("confirmation still shown after a key press")
	}
	if !strings.Contains(m.View(), "y copy ID") {
		t.Errorf("key hints not restored after a key press:\n%s", m.View())
	}
}

// Without a usable clipboard the id is shown so it can be copied by hand.
func TestCopySessionIDWithoutClipboardShowsID(t *testing.T) {
	stubClipboard(t, errors.New("no clipboard utilities available"))
	m := newTestModel()
	sessions := []sessionItem{{ID: codexRollout}}
	m.sessions = sessions
	m.list = createSessionList(sessions, 80, 24)

	_, cmd := m.updateList(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	updated, _ := m.Update(copyMsg(t, cmd))
	m = updated.(Model)
	view := m.View()
	if !strings.Contains(view, codexUUID) || !strings.Contains(view, "Cannot copy to clipboard") {
		t.Errorf("view without a clipboard = %q, want the id and the reason", view)
	}
}
