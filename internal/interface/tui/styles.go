package tui

import "github.com/charmbracelet/lipgloss"

// Global styles used across views.
// AdaptiveColor picks the right value based on the terminal background.
var (
	// List view styles
	titleStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.AdaptiveColor{Light: "127", Dark: "205"})

	// The selected session's gutter marker and summary.
	listSelectedStyle = lipgloss.NewStyle().
				Foreground(lipgloss.AdaptiveColor{Light: "90", Dark: "170"}).
				Bold(true)

	listProviderStyle = lipgloss.NewStyle().
				Foreground(lipgloss.AdaptiveColor{Light: "61", Dark: "146"})

	// Folder, message count and age.
	listMetaStyle = lipgloss.NewStyle().
			Foreground(lipgloss.AdaptiveColor{Light: "243", Dark: "246"})

	// Green means only that a session is running.
	listLiveStyle = lipgloss.NewStyle().
			Foreground(lipgloss.AdaptiveColor{Light: "28", Dark: "10"}).
			Bold(true)

	// Detail view styles
	userStyle = lipgloss.NewStyle().
			Foreground(lipgloss.AdaptiveColor{Light: "30", Dark: "14"}).
			Bold(true)

	assistantStyle = lipgloss.NewStyle().
			Foreground(lipgloss.AdaptiveColor{Light: "28", Dark: "10"}).
			Bold(true)

	systemStyle = lipgloss.NewStyle().
			Foreground(lipgloss.AdaptiveColor{Light: "130", Dark: "11"}).
			Bold(true)

	timestampStyle = lipgloss.NewStyle().
			Foreground(lipgloss.AdaptiveColor{Light: "243", Dark: "246"}) // Lighter gray that works better in dark terminals

	// Search view styles
	searchHeaderStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(lipgloss.AdaptiveColor{Light: "127", Dark: "205"})

	searchMatchStyle = lipgloss.NewStyle().
				Foreground(lipgloss.AdaptiveColor{Light: "130", Dark: "226"}). // Bright yellow text for all matches
				Bold(true)

	searchCurrentMatchStyle = lipgloss.NewStyle().
				Foreground(lipgloss.AdaptiveColor{Light: "22", Dark: "46"}). // Bright green text for current match
				Bold(true).
				Underline(true)

	searchMetaStyle = lipgloss.NewStyle().
			Foreground(lipgloss.AdaptiveColor{Light: "243", Dark: "246"}) // Lighter gray for dark terminals

	searchSelectedStyle = lipgloss.NewStyle().
				Foreground(lipgloss.AdaptiveColor{Light: "90", Dark: "170"}).
				Bold(true)

	// Help view styles.
	// Body uses the terminal's DEFAULT foreground (no explicit color) so it
	// always contrasts with the background on any theme — a hardcoded gray
	// can wash out on dark, light, or low-contrast color schemes alike.
	helpStyle = lipgloss.NewStyle()

	// Title and section headings get a bold accent for hierarchy. The accent
	// is adaptive (light/dark) and bold, so it reads on any background.
	helpTitleStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.AdaptiveColor{Light: "127", Dark: "205"})

	helpHeadingStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(lipgloss.AdaptiveColor{Light: "30", Dark: "14"})
)
