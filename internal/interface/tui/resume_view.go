package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/neilberkman/ccrider/internal/core/session"
)

// resumeChoice is one agent the open session can continue in.
type resumeChoice struct {
	provider string
	product  string
	original bool // the agent the session came from, which resumes it
	onPath   bool
	// unavailable says why this agent can't be chosen, or is empty.
	unavailable string
}

// openResumeView lists the agents the open session can continue in, with the
// one that resumes it first.
func (m Model) openResumeView() Model {
	source := m.currentSession.Session.Provider
	if source == "" {
		source = session.ProviderClaude
	}
	m.resumeChoices = []resumeChoice{{
		provider:    source,
		product:     session.ProductName(source),
		original:    true,
		onPath:      true, // a missing binary is reported at launch, with advice
		unavailable: session.ResumeUnavailableReason(source),
	}}
	for _, target := range session.HandoffTargets(source) {
		m.resumeChoices = append(m.resumeChoices, resumeChoice{
			provider:    target.Provider,
			product:     target.Product,
			onPath:      target.OnPath,
			unavailable: target.Unavailable,
		})
	}
	m.resumeIdx = 0
	if m.resumeChoices[0].unavailable != "" {
		m.moveResumeCursor(1)
	}
	m.mode = resumeView
	return m
}

// moveResumeCursor moves to the next agent that can be chosen in the given
// direction, staying put when there is none.
func (m *Model) moveResumeCursor(step int) {
	for i := m.resumeIdx + step; i >= 0 && i < len(m.resumeChoices); i += step {
		if m.resumeChoices[i].unavailable == "" {
			m.resumeIdx = i
			return
		}
	}
}

func (m Model) updateResume(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.mode = detailView
	case "up", "k":
		m.moveResumeCursor(-1)
	case "down", "j":
		m.moveResumeCursor(1)
	case "enter":
		choice := m.resumeChoices[m.resumeIdx]
		if choice.unavailable != "" {
			return m, nil
		}
		current := m.currentSession
		if choice.original {
			return m, resumeOriginal(current)
		}
		return m, handOffSession(m.resumeChoices[0].provider, choice.provider, current)
	}
	return m, nil
}

// resumeOriginal resumes the session in the agent it came from.
func resumeOriginal(current *sessionDetail) tea.Cmd {
	return launchSession(
		current.Session.Provider,
		current.resumeID(false),
		current.Session.Project,
		current.LastCwd,
		current.UpdatedAt,
		current.Session.Summary,
		false,
	)
}

// handOffSession quits the TUI so the CLI layer can start the target agent on
// the source agent's session.
func handOffSession(source, target string, current *sessionDetail) tea.Cmd {
	return func() tea.Msg {
		return sessionLaunchedMsg{
			success:     true,
			provider:    target,
			handoffFrom: source,
			sessionID:   current.Session.ID,
			projectPath: current.Session.Project,
			lastCwd:     current.LastCwd,
			updatedAt:   current.UpdatedAt,
			summary:     current.Session.Summary,
		}
	}
}

func (m Model) viewResume() string {
	if m.currentSession == nil || len(m.resumeChoices) == 0 {
		return "No session loaded"
	}
	width := m.width
	if width <= 0 {
		width = 80
	}
	original := m.resumeChoices[0]

	var b strings.Builder
	b.WriteString(titleStyle.Render("Continue session in") + "\n")
	b.WriteString(wrapText(session.DisplaySummary(m.currentSession.Session.Summary, 80), width) + "\n\n")

	nameWidth := 0
	for _, choice := range m.resumeChoices {
		nameWidth = max(nameWidth, len(choice.product))
	}
	for i, choice := range m.resumeChoices {
		does := "new session"
		switch {
		case choice.unavailable != "":
			does = "unavailable"
		case choice.original:
			does = "resume"
		case !choice.onPath:
			does = "new session (not on PATH)"
		}
		row := fmt.Sprintf("%-*s  %s", nameWidth, choice.product, does)
		switch {
		case i == m.resumeIdx:
			b.WriteString(listSelectedStyle.Render("> "+row) + "\n")
		case choice.unavailable != "":
			b.WriteString(listMetaStyle.Render("  "+row) + "\n")
		default:
			b.WriteString("  " + row + "\n")
		}
	}

	warning := fmt.Sprintf("Only %s can truly resume this session.", original.product)
	if original.unavailable != "" {
		warning = original.unavailable + "."
	}
	warning += " Any other agent starts a new session, with a prompt telling it where to read this conversation." +
		" It won't have the original's context, tool state or permissions."
	b.WriteString("\n" + systemStyle.Render("Note") + "\n" + wrapText(warning, width) + "\n")
	for _, choice := range m.resumeChoices[1:] {
		if choice.unavailable != "" {
			b.WriteString("\n" + listMetaStyle.Render(wrapText(choice.unavailable+".", width)) + "\n")
		}
	}
	b.WriteString("\n" + "↑/↓ choose · enter start · esc back")
	return b.String()
}
