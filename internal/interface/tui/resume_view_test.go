package tui

import (
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/neilberkman/ccrider/internal/core/session"
)

func press(t *testing.T, m Model, key string) (Model, tea.Cmd) {
	t.Helper()
	msg := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)}
	switch key {
	case "enter":
		msg = tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		msg = tea.KeyMsg{Type: tea.KeyEsc}
	case "up":
		msg = tea.KeyMsg{Type: tea.KeyUp}
	case "down":
		msg = tea.KeyMsg{Type: tea.KeyDown}
	}
	next, cmd := m.Update(msg)
	return next.(Model), cmd
}

// openPicker presses r on a session from the given provider.
func openPicker(t *testing.T, provider string) Model {
	t.Helper()
	m := newTestModel()
	m.width, m.height = 100, 40
	m.mode = detailView
	m.currentSession = &sessionDetail{
		Session:   sessionItem{ID: "original", Provider: provider, Project: "/project", Summary: "Fix the build", ResumeVia: "root"},
		LastCwd:   "/worktree",
		UpdatedAt: "2026-12-29 10:00:00",
	}
	m, cmd := press(t, m, "r")
	if cmd != nil || m.mode != resumeView {
		t.Fatalf("r started something before a choice was made: mode %v", m.mode)
	}
	return m
}

// moveTo moves the cursor down to the given agent.
func moveTo(t *testing.T, m Model, provider string) Model {
	t.Helper()
	for range m.resumeChoices {
		if m.resumeChoices[m.resumeIdx].provider == provider {
			return m
		}
		m, _ = press(t, m, "down")
	}
	t.Fatalf("could not reach %s", provider)
	return m
}

func TestResumeEnterResumesOriginal(t *testing.T) {
	for _, provider := range []string{"", session.ProviderClaude, session.ProviderCodex, session.ProviderCopilot, session.ProviderRovo} {
		m, cmd := press(t, openPicker(t, provider), "enter")
		if cmd == nil {
			t.Fatalf("%q: enter did nothing", provider)
		}
		next, _ := m.Update(cmd())
		m = next.(Model)
		if m.LaunchProvider != provider || m.LaunchHandoffFrom != "" || m.LaunchSessionID != "root" {
			t.Errorf("%q: launched provider %q, handoff from %q, session %q", provider, m.LaunchProvider, m.LaunchHandoffFrom, m.LaunchSessionID)
		}
	}
}

func TestResumeHandsOffToAnotherAgent(t *testing.T) {
	m := moveTo(t, openPicker(t, session.ProviderCodex), session.ProviderClaude)
	m, cmd := press(t, m, "enter")
	if cmd == nil {
		t.Fatal("enter did nothing")
	}
	next, _ := m.Update(cmd())
	m = next.(Model)
	if m.LaunchProvider != session.ProviderClaude || m.LaunchHandoffFrom != session.ProviderCodex {
		t.Errorf("launched %q from %q, want claude from codex", m.LaunchProvider, m.LaunchHandoffFrom)
	}
	// The other agent reads the session picked, not the one the original CLI
	// would have to resume in its place.
	if m.LaunchSessionID != "original" || m.LaunchProjectPath != "/project" || m.LaunchLastCwd != "/worktree" {
		t.Errorf("launched session %q in %q, %q", m.LaunchSessionID, m.LaunchProjectPath, m.LaunchLastCwd)
	}
}

// A Claude session can be stored with no provider, which must still read as a
// handoff once another agent is picked.
func TestResumeHandoffFromUnlabeledSession(t *testing.T) {
	m := moveTo(t, openPicker(t, ""), session.ProviderCodex)
	m, cmd := press(t, m, "enter")
	next, _ := m.Update(cmd())
	if from := next.(Model).LaunchHandoffFrom; from != session.ProviderClaude {
		t.Errorf("handoff from %q, want claude", from)
	}
}

func TestResumeViewSaysOnlyTheOriginalIsAResume(t *testing.T) {
	view := strings.Join(strings.Fields(openPicker(t, session.ProviderCodex).View()), " ")
	for _, want := range []string{"Fix the build", "Codex CLI resume", "Claude Code new session", "Only Codex CLI can truly resume this session"} {
		if !strings.Contains(view, want) {
			t.Errorf("view lacks %q:\n%s", want, view)
		}
	}
}

// The desktop apps have no resume command, but their sessions can still go to
// another agent.
func TestResumeUnavailableOriginalOffersOtherAgents(t *testing.T) {
	m := openPicker(t, session.ProviderAntigravityIDE)
	if got := m.resumeChoices[m.resumeIdx].provider; got != session.ProviderClaude {
		t.Errorf("cursor starts on %q, want the first agent that can take it", got)
	}
	if view := m.View(); !strings.Contains(view, "reopen this conversation in Antigravity IDE") {
		t.Errorf("view does not say why the original is unavailable:\n%s", view)
	}
}

func TestResumeCursorSkipsUnavailableAgents(t *testing.T) {
	m := openPicker(t, session.ProviderClaude)
	seen := map[string]bool{}
	for range len(m.resumeChoices) * 2 {
		seen[m.resumeChoices[m.resumeIdx].provider] = true
		m, _ = press(t, m, "down")
	}
	if seen[session.ProviderRovo] {
		t.Error("cursor stopped on Rovo CLI, which cannot take a session")
	}
	if !seen[session.ProviderAmp] {
		t.Error("cursor never got past Rovo CLI to Amp")
	}
	for range len(m.resumeChoices) * 2 {
		m, _ = press(t, m, "up")
	}
	if m.resumeIdx != 0 {
		t.Errorf("cursor at %d after moving to the top", m.resumeIdx)
	}
}

func TestResumeEscReturnsToSession(t *testing.T) {
	m, cmd := press(t, openPicker(t, session.ProviderClaude), "esc")
	if m.mode != detailView || cmd != nil || m.LaunchSessionID != "" {
		t.Errorf("esc left mode %v", m.mode)
	}
}

func TestResumeViewFitsNarrowTerminal(t *testing.T) {
	t.Setenv("PATH", filepath.Join(t.TempDir(), "empty"))
	for _, provider := range []string{session.ProviderClaude, session.ProviderAntigravityIDE} {
		m := openPicker(t, provider)
		m.width = 50
		for _, line := range strings.Split(m.View(), "\n") {
			if lipgloss.Width(line) > m.width {
				t.Errorf("%s: line is %d wide: %q", provider, lipgloss.Width(line), line)
			}
		}
	}
}
