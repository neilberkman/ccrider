package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
)

// Only what the user wrote is headed User: a background task's news shows its
// summary and report, and other text the harness adds is headed System.
func TestConversationTellsInjectedMessagesApart(t *testing.T) {
	const at = "2026-12-20T09:00:00Z"
	notification := "<task-notification>\n<task-id>b1</task-id>\n<status>completed</status>\n" +
		"<summary>Background command \"Amend the commit with the tightened tests and run the third review\" completed (exit code 0)</summary>\n</task-notification>"
	detail := sessionDetail{
		Session: sessionItem{ID: "s1", Summary: "Alert rules"},
		Messages: []messageItem{
			{Type: "assistant", Content: "Review is running.\n\n", Timestamp: at},
			{Type: "user", Content: notification, Timestamp: at, Injected: true},
			{Type: "user", Content: "<task-notification>\n<summary>Agent \"Review\" finished</summary>\n<result>No defects.</result>\n</task-notification>", Timestamp: at, Injected: true},
			{Type: "user", Content: "<system-reminder>Be brief.</system-reminder>", Timestamp: at, Injected: true},
			{Type: "user", Content: "Another Claude session sent a message:\n<cross-session-message from=\"uds:/tmp/1.sock\" from-name=\"demo-7a\" from-mode=\"bypass\">\nDemo released.\n</cross-session-message>\n\nThis came from another Claude session.", Timestamp: at, Injected: true},
			{Type: "user", Content: "merge it", Timestamp: at},
		},
	}
	for _, width := range []int{120, 80, 40} {
		lines := plainLines(renderConversation(detail, "", nil, -1, width, nil).content)
		all := strings.Join(lines, "\n")
		users := 0
		for i, line := range lines {
			if lipgloss.Width(line) > width {
				t.Errorf("width %d: line %q is too wide", width, line)
			}
			if strings.HasPrefix(line, "User ") {
				users++
				if lines[i+1] != "  merge it" {
					t.Errorf("width %d: User heads %q", width, lines[i+1])
				}
			}
			if i > 0 && strings.TrimSpace(line) == "" && strings.TrimSpace(lines[i-1]) == "" && i < len(lines)-1 {
				t.Errorf("width %d: two blank lines in a row at %d:\n%s", width, i, all)
			}
		}
		if users != 1 {
			t.Errorf("width %d: %d messages headed User, want 1:\n%s", width, users, all)
		}
		if strings.Contains(all, "task-id") || strings.Contains(all, "<summary>") || strings.Contains(all, "This came from") {
			t.Errorf("width %d: shows the notification's markup:\n%s", width, all)
		}
		for _, want := range []string{"completed", "\n  No defects.\n", "\nSystem ", "\nMessage from demo-7a ", "\n  Demo released.\n"} {
			if !strings.Contains(all, want) {
				t.Errorf("width %d: lacks %q:\n%s", width, want, all)
			}
		}
	}
}
