package tui

import (
	"github.com/atotto/clipboard"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/neilberkman/ccrider/internal/core/session"
)

// writeClipboard puts text on the system clipboard. Tests replace it.
var writeClipboard = clipboard.WriteAll

// sessionIDCopiedMsg reports the result of copying a session's id.
type sessionIDCopiedMsg struct {
	id  string
	err error
}

// copySessionID puts the id a person uses to refer to the session (see
// session.CopyID) on the clipboard.
func copySessionID(sessionID string) tea.Cmd {
	id := session.CopyID(sessionID)
	return func() tea.Msg {
		return sessionIDCopiedMsg{id: id, err: writeClipboard(id)}
	}
}
