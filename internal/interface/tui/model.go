package tui

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/list"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/neilberkman/ccrider/internal/core/db"
)

type viewMode int

const (
	listView viewMode = iota
	detailView
	searchView
	helpView
	terminalFallbackView
	exportDialogView
	resumeView
)

type Model struct {
	db          *db.DB
	syncManager *syncManager
	mode        viewMode
	list        list.Model
	viewport    viewport.Model
	width       int
	height      int
	err         error

	// Current session data
	sessions       []sessionItem
	currentSession *sessionDetail

	// Project filter state
	projectFilterEnabled bool
	// showHeadless lists sessions started programmatically (`claude -p`),
	// which are hidden by default.
	showHeadless     bool
	hiddenHeadless   int // headless sessions the last load left out
	currentDirectory string

	// Search state
	searchInput       textinput.Model
	searchResults     []searchResult
	searchTotal       int // sessions the search found; searchResults holds the first of them
	searchSelectedIdx int
	searchViewOffset  int                // First visible result index (for scrolling)
	searchSeq         uint64             // Sequence number to discard stale search results
	searchCancel      context.CancelFunc // Stops the running search, if any
	searchPending     bool               // A search for the current query is running
	searchNote        string             // Replaces "No results found" for the current results
	searchNewest      bool               // ctrl+r: newest first rather than best match first

	// In-session search state
	inSessionSearch         textinput.Model
	inSessionSearchMode     bool
	inSessionNavigationMode bool                  // true after Enter - enables n/p navigation
	inSessionMatches        []int                 // message indices that match
	inSessionMatchIdx       int                   // current match index
	matchOccurrences        []matchOccurrenceInfo // line number + occurrence index for each match (for scrolling and highlighting)

	// Launch state (for exec after quit)
	LaunchProvider    string
	LaunchSessionID   string
	LaunchProjectPath string
	LaunchLastCwd     string
	LaunchUpdatedAt   string
	LaunchSummary     string
	LaunchFork        bool
	// LaunchHandoffFrom is the provider the session came from when
	// LaunchProvider is a different agent taking it over, else empty.
	LaunchHandoffFrom string

	// Agents the open session can continue in, and the selected one
	resumeChoices []resumeChoice
	resumeIdx     int

	// Terminal fallback state (when can't spawn terminal)
	fallbackProvider    string
	fallbackSessionID   string
	fallbackProjectPath string
	fallbackLastCwd     string
	fallbackUpdatedAt   string
	fallbackSummary     string

	// Export dialog state
	exportInput          textinput.Model
	exportSessionID      string
	exportSessionProject string

	// Status message (non-error feedback like export success)
	statusMsg string

	// notice is a one-line confirmation, such as a copied session id, shown
	// in place of the current view's key hints until the next key press.
	notice string

	// Loading state
	initialLoad bool // True until first sessionsLoadedMsg arrives

	// Sync progress state
	syncing                bool
	syncCurrentFile        string
	syncProvider           string
	syncTotal              int
	syncCurrent            int
	savedCursorIndex       int // Preserve cursor position during sync
	savedSessionID         string
	sessionsLoadGeneration uint64
}

type sessionItem struct {
	ID                string
	Summary           string
	Project           string // Where session started (project_path)
	LastCwd           string // Last working directory
	MessageCount      int
	UpdatedAt         string
	CreatedAt         string
	MatchesCurrentDir bool   // True if session last cwd matches current working directory
	Provider          string // claude, codex, etc.
	ResumeVia         string // Session to resume in place of this one; empty means itself
	Live              bool   // True if a running agent process is attached
}

type sessionDetail struct {
	Session   sessionItem
	Messages  []messageItem
	LastCwd   string // Last working directory from messages
	UpdatedAt string // When session was last active

	showTools bool   // t: show tool output whole
	searching string // the in-session query; tool output holding it shows whole
}

type messageItem struct {
	Type      string
	Content   string
	Timestamp string
	Injected  bool // a user-role message the user did not write
	// ToolOutput marks a tool's output, cut to its first lines unless Open.
	ToolOutput bool
	Open       bool
}

type searchResult struct {
	SessionID string
	Provider  string
	Summary   string
	Project   string
	UpdatedAt string
	Matches   []matchInfo // the first few, shown under the session
	// MatchCount is how many of the session's messages matched, Matches
	// included.
	MatchCount int
}

type matchInfo struct {
	MessageType string
	Snippet     string
	Sequence    int
}

type matchOccurrenceInfo struct {
	LineNumber       int // Line number in rendered content
	OccurrenceOnLine int // Which occurrence on this line (0-indexed)
}

func New(database *db.DB) Model {
	return NewWithContext(context.Background(), database)
}

// NewWithContext creates a model whose background syncs stop when ctx does.
func NewWithContext(ctx context.Context, database *db.DB) Model {
	if ctx == nil {
		ctx = context.Background()
	}
	ti := textinput.New()
	ti.Placeholder = "Search messages..."
	ti.Focus()
	ti.CharLimit = 200
	ti.Width = 50

	inSessionTi := textinput.New()
	inSessionTi.Placeholder = "Search in session..."
	inSessionTi.CharLimit = 200
	inSessionTi.Width = 50

	exportTi := textinput.New()
	exportTi.Placeholder = "path/to/export.md"
	exportTi.CharLimit = 500
	exportTi.Width = 60

	// Create empty list initially (will be populated when sessions load)
	emptyList := list.New([]list.Item{}, list.NewDefaultDelegate(), 0, 0)
	emptyList.Title = "Coding Agent Sessions"

	// Get current working directory for filtering
	currentDir, _ := os.Getwd()

	return Model{
		db:                     database,
		syncManager:            newSyncManager(ctx),
		mode:                   listView,
		list:                   emptyList,
		searchInput:            ti,
		inSessionSearch:        inSessionTi,
		exportInput:            exportTi,
		projectFilterEnabled:   false, // Disabled by default
		currentDirectory:       currentDir,
		initialLoad:            true, // True until first sessionsLoadedMsg
		syncing:                true, // Start with syncing=true
		sessionsLoadGeneration: 1,
	}
}

func (m *Model) applySessions(sessions []sessionItem, restoreSelection bool) {
	m.sessions = sessions
	m.list = createSessionList(sessions, m.width, m.height)
	if !restoreSelection {
		return
	}
	for index, session := range sessions {
		if session.ID == m.savedSessionID {
			m.list.Select(index)
			return
		}
	}
	if m.savedCursorIndex >= 0 && m.savedCursorIndex < len(sessions) {
		m.list.Select(m.savedCursorIndex)
	}
}

func (m Model) Init() tea.Cmd {
	// Log startup with version info
	f, _ := os.OpenFile("/tmp/ccrider-debug.log", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if f != nil {
		_, _ = fmt.Fprintf(f, "\n========== CCRIDER STARTUP v1.0-DEBUG ==========\n")
		_, _ = fmt.Fprintf(f, "Time: %s\n", time.Now().Format(time.RFC3339))
		_, _ = fmt.Fprintf(f, "Working directory: %s\n", m.currentDirectory)
		_, _ = fmt.Fprintf(f, "==============================================\n\n")
		_ = f.Close()
	}

	return tea.Batch(
		loadSessions(m.db, m.projectFilterEnabled, m.showHeadless, m.currentDirectory, m.sessionsLoadGeneration, false),
		syncSessions(m.syncManager, m.db),
	)
}

// Close cancels and joins any active sync before its database is closed.
func (m Model) Close() {
	m.cancelSearch()
	if m.syncManager != nil {
		m.syncManager.close()
	}
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height

		// Update list dimensions if it's been created
		if m.list.Paginator.TotalPages > 0 {
			m.list.SetSize(m.width, m.height-1)
		}

		// Update viewport dimensions if it's been created, and reflow the
		// open session to the new width.
		if m.viewport.Height > 0 {
			m.viewport.Width = m.width
			m.viewport.Height = m.height - detailChromeLines
			m.refreshDetail()
		}

		return m, nil

	case tea.MouseMsg:
		// Handle mouse wheel scrolling
		if msg.Action == tea.MouseActionPress && (msg.Button == tea.MouseButtonWheelDown || msg.Button == tea.MouseButtonWheelUp) {
			switch m.mode {
			case searchView:
				return handleSearchMouseWheel(m, msg.Button == tea.MouseButtonWheelDown), nil
			case listView:
				// Pass mouse events to the list
				var cmd tea.Cmd
				m.list, cmd = m.list.Update(msg)
				return m, cmd
			case detailView:
				// Pass mouse events to the viewport
				var cmd tea.Cmd
				m.viewport, cmd = m.viewport.Update(msg)
				return m, cmd
			}
		}

	case tea.KeyMsg:
		m.notice = ""

		// If showing a status message, esc clears it
		if m.statusMsg != "" {
			if msg.String() == "esc" {
				m.statusMsg = ""
				return m, nil
			}
			if msg.String() == "q" {
				return m, tea.Quit
			}
		}

		// If showing an error, esc clears it and goes back to previous view
		if m.err != nil {
			if msg.String() == "esc" {
				m.err = nil
				// Go back to the view we were in before the error
				// If we're in terminalFallbackView, go back to where we came from
				if m.mode == terminalFallbackView {
					if m.currentSession != nil {
						m.mode = detailView
					} else {
						m.mode = listView
					}
				}
				return m, nil
			}
			if msg.String() == "q" {
				return m, tea.Quit
			}
		}

		switch msg.String() {
		case "ctrl+c":
			return m, tea.Quit

		case "q":
			// Only intercept 'q' when NOT in a text input mode
			if m.mode == searchView {
				// In search view, let 'q' be typed into search input
				// Don't intercept it here
			} else if m.mode == exportDialogView {
				// In export dialog, let 'q' be typed into path input
				// Don't intercept it here
			} else if m.mode == detailView && m.inSessionSearchMode {
				// In detail view search mode, let 'q' be typed into search input
				// Don't intercept it here
			} else {
				// Normal 'q' handling for non-input modes
				if m.mode == listView {
					return m, tea.Quit
				}
				// In other views, go back to list
				m.mode = listView
				return m, nil
			}

		case "?":
			if m.mode != exportDialogView && m.mode != searchView && (m.mode != detailView || !m.inSessionSearchMode) {
				m.mode = helpView
				return m, nil
			}
		}

		// Mode-specific key handling
		switch m.mode {
		case listView:
			return m.updateList(msg)
		case detailView:
			return m.updateDetail(msg)
		case searchView:
			return m.updateSearch(msg)
		case helpView:
			return m.updateHelp(msg)
		case terminalFallbackView:
			return m.updateTerminalFallback(msg)
		case exportDialogView:
			return m.updateExportDialog(msg)
		case resumeView:
			return m.updateResume(msg)
		}

	case syncProgressMsg:
		// Update sync progress
		m.syncing = true // Set syncing flag so progress bar shows
		m.syncCurrent = msg.current
		m.syncTotal = msg.total
		m.syncProvider = msg.provider
		m.syncCurrentFile = msg.sessionName
		// Chain another command to keep waiting for progress via channel
		return m, syncSubscribe(msg.ch)

	case sessionsLoadedMsg:
		if msg.generation != m.sessionsLoadGeneration {
			return m, nil
		}
		m.initialLoad = false
		m.hiddenHeadless = msg.hiddenHeadless
		m.applySessions(msg.sessions, msg.restoreSelection)
		return m, nil

	case sessionsLoadFailedMsg:
		if msg.generation != m.sessionsLoadGeneration {
			return m, nil
		}
		m.err = msg.err
		return m, nil

	case syncFinishedMsg:
		m.sessionsLoadGeneration++
		m.syncing = false
		if len(msg.warnings) > 0 {
			m.statusMsg = "Sync completed with warnings:\n\n- " + strings.Join(msg.warnings, "\n- ")
		}
		return m, loadSessions(m.db, m.projectFilterEnabled, m.showHeadless, m.currentDirectory, m.sessionsLoadGeneration, true)

	case sessionDetailLoadedMsg:
		m.currentSession = &msg.detail
		m.viewport = createViewport(msg.detail, m.width, m.height)
		m.mode = detailView
		return m, nil

	case sessionLaunchInfoMsg:
		// Got session info for quick launch (from list view 'o' key)
		return m, openInNewTerminal(
			msg.provider,
			msg.sessionID,
			msg.projectPath,
			msg.lastCwd,
			msg.updatedAt,
			msg.summary,
		)

	case searchPauseMsg:
		if msg.seq != m.searchSeq {
			return m, nil
		}
		ctx, cancel := context.WithCancel(context.Background())
		m.searchCancel = cancel
		m.searchPending = true
		return m, performSearch(ctx, m.db, m.searchInput.Value(), m.showHeadless, m.searchSort(), m.searchSeq)

	case searchResultsMsg:
		// Only accept results if sequence matches current search (discard stale results)
		if msg.seq == m.searchSeq {
			m.searchResults = msg.results
			m.searchTotal = max(msg.total, len(msg.results))
			m.searchNote = msg.note
			m.searchPending = false
		}
		return m, nil

	case sessionIDCopiedMsg:
		if msg.err != nil {
			m.statusMsg = "Cannot copy to clipboard in this environment.\n\nSession ID:\n\n" + msg.id
			return m, nil
		}
		m.notice = "Copied session ID " + msg.id
		return m, nil

	case sessionLaunchedMsg:
		if msg.success {
			// Store launch info for CLI to exec after quit
			m.LaunchProvider = msg.provider
			m.LaunchSessionID = msg.sessionID
			m.LaunchProjectPath = msg.projectPath
			m.LaunchLastCwd = msg.lastCwd
			m.LaunchUpdatedAt = msg.updatedAt
			m.LaunchSummary = msg.summary
			m.LaunchFork = msg.fork
			m.LaunchHandoffFrom = msg.handoffFrom
			return m, tea.Quit
		} else {
			// Show message (could be error or info like "written to file")
			if msg.message != "" {
				// Check if this is an info message (starts with "Command written")
				if strings.HasPrefix(msg.message, "Command written") {
					m.err = fmt.Errorf("success: %s", msg.message)
				} else {
					m.err = fmt.Errorf("%s", msg.message)
				}
			} else {
				m.err = msg.err
			}
			return m, nil
		}

	case terminalSpawnedMsg:
		// Show feedback only on failure
		// On success, just clear error and keep TUI usable
		if !msg.success {
			// Check if this is the "can't spawn terminal" error
			if msg.err != nil && strings.Contains(msg.err.Error(), "could not detect supported terminal") {
				// Switch to fallback view with options
				m.mode = terminalFallbackView
				m.fallbackProvider = msg.provider
				m.fallbackSessionID = msg.sessionID
				m.fallbackProjectPath = msg.projectPath
				m.fallbackLastCwd = msg.lastCwd
				m.fallbackUpdatedAt = msg.updatedAt
				m.fallbackSummary = msg.summary
				m.err = nil
			} else {
				m.err = fmt.Errorf("failed to open session: %v", msg.err)
			}
		} else {
			m.err = nil // Clear any previous errors
		}
		// TUI stays open - user can continue browsing and launching more sessions
		return m, nil

	case exportCompletedMsg:
		if msg.success {
			m.statusMsg = fmt.Sprintf("Exported session to %s", msg.filePath)
		} else {
			m.err = fmt.Errorf("export failed: %v", msg.err)
		}
		return m, nil

	case errMsg:
		m.err = msg.err
		m.searchPending = false
		return m, nil
	}

	return m, nil
}

func (m Model) View() string {
	// Status messages (non-error feedback)
	if m.statusMsg != "" {
		return m.statusMsg + "\n\nPress esc to go back"
	}

	if m.err != nil {
		errMsg := m.err.Error()

		// Handle "NoClipboard:" prefix (from fallback view)
		if strings.HasPrefix(errMsg, "NoClipboard: ") {
			cmd := strings.TrimPrefix(errMsg, "NoClipboard: ")
			return "Cannot copy to clipboard in this environment.\n\nCommand:\n\n" + cmd + "\n\nPress esc to go back"
		}

		// Handle "Command:" prefix (from direct 'c' key press)
		if strings.HasPrefix(errMsg, "Command: ") {
			cmd := strings.TrimPrefix(errMsg, "Command: ")
			return cmd + "\n\nPress esc to go back"
		}

		return "Error: " + errMsg + "\n\nPress esc to go back | q to quit"
	}

	switch m.mode {
	case listView:
		return m.viewList()
	case detailView:
		return m.viewDetail()
	case searchView:
		return m.viewSearch()
	case helpView:
		return m.viewHelp()
	case terminalFallbackView:
		return m.viewTerminalFallback()
	case exportDialogView:
		return m.viewExportDialog()
	case resumeView:
		return m.viewResume()
	}

	return ""
}
