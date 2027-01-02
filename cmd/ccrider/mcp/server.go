package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	"github.com/neilberkman/ccrider/internal/core/config"
	"github.com/neilberkman/ccrider/internal/core/db"
	"github.com/neilberkman/ccrider/internal/core/importer"
	"github.com/neilberkman/ccrider/internal/core/liveness"
	"github.com/neilberkman/ccrider/internal/core/search"
	"github.com/neilberkman/ccrider/internal/core/session"
)

// SearchSessionsArgs defines arguments for the search_sessions tool
type SearchSessionsArgs struct {
	Query            string `json:"query" jsonschema:"description=Search term to match against message content,required"`
	Limit            int    `json:"limit,omitempty" jsonschema:"description=Max number of sessions to return (default: 10)"`
	Project          string `json:"project,omitempty" jsonschema:"description=Filter by project path"`
	Provider         string `json:"provider,omitempty" jsonschema:"description=Filter by provider"`
	CurrentSessionID string `json:"current_session_id,omitempty" jsonschema:"description=Current session ID to search within (searches only this session)"`
	ExcludeCurrent   bool   `json:"exclude_current,omitempty" jsonschema:"description=Exclude current session from results (searches only other sessions)"`
	AfterDate        string `json:"after_date,omitempty" jsonschema:"description=Only sessions updated after this date: YYYY-MM-DD, YYYY-MM-DDTHH:MM:SS (UTC) or RFC3339"`
	BeforeDate       string `json:"before_date,omitempty" jsonschema:"description=Only sessions updated before this date: YYYY-MM-DD, YYYY-MM-DDTHH:MM:SS (UTC) or RFC3339"`
	AnchorPhrase     string `json:"anchor_phrase,omitempty" jsonschema:"description=Exact phrase that must exist in the session (used to find current session - pick a unique phrase you just said/saw)"`
	ExactMatch       bool   `json:"exact_match,omitempty" jsonschema:"description=If true, query is treated as an exact phrase (auto-quoted for you)"`
	Role             string `json:"role,omitempty" jsonschema:"description=Only match messages from this role: user (the user's own prompts) or assistant (the agent's replies)"`
	IncludeHeadless  bool   `json:"include_headless,omitempty" jsonschema:"description=Also search automated sessions: claude -p, Agent SDK and codex exec runs, and Codex sub-agents"`
	Sort             string `json:"sort,omitempty" jsonschema:"description=relevance (default) or recent: newest first, with every word in one message"`
}

// ListRecentSessionsArgs defines arguments for the list_recent_sessions tool
type ListRecentSessionsArgs struct {
	Limit           int    `json:"limit,omitempty" jsonschema:"description=Max sessions to return (default: 20)"`
	IncludeHeadless bool   `json:"include_headless,omitempty" jsonschema:"description=Also list automated sessions: claude -p, Agent SDK and codex exec runs, and Codex sub-agents"`
	Project         string `json:"project,omitempty" jsonschema:"description=Filter by project path"`
	Provider        string `json:"provider,omitempty" jsonschema:"description=Filter by provider"`
}

// GetSessionMessagesArgs defines arguments for the get_session_messages tool
type GetSessionMessagesArgs struct {
	SessionID      string `json:"session_id" jsonschema:"description=Session ID to retrieve messages from. Full provider IDs (e.g. codex rollout-<timestamp>-<uuid>) and bare UUIDs both work; a bare UUID is resolved against full IDs that end with it,required"`
	LastN          int    `json:"last_n,omitempty" jsonschema:"description=Return last N messages (tail mode)"`
	AroundSequence int    `json:"around_sequence,omitempty" jsonschema:"description=Return messages around this sequence number (from search results)"`
	ContextSize    int    `json:"context_size,omitempty" jsonschema:"description=Messages before/after around_sequence (default: 10)"`
}

// MaxResponseTokens is the hard limit on estimated tokens per MCP tool response.
// Claude Code hard-rejects responses >25k tokens and warns at >10k.
// We target 9k tokens to stay comfortably under the warning threshold.
// Token estimate: len(jsonBytes) / 4  (conservative for mixed JSON/English)
const MaxResponseTokens = 9000

const (
	// maxSummaryRunes caps session summaries in search_sessions and
	// list_recent_sessions so a huge pasted first message cannot blow the
	// response budget for a single row.
	maxSummaryRunes = 500
	// maxOpenSummaryRunes is a tighter per-session cap for list_open_sessions,
	// which can return dozens of live processes in one response.
	maxOpenSummaryRunes = 200
	// maxCompactSummaryRunes is the fallback summary cap when list_open_sessions
	// still exceeds the response budget after applying maxOpenSummaryRunes.
	maxCompactSummaryRunes = 80
)

// maxResponseBytes returns the byte budget corresponding to MaxResponseTokens.
func maxResponseBytes() int { return MaxResponseTokens * 4 }

// SessionMatch represents a session search result
type SessionMatch struct {
	SessionID     string         `json:"session_id"`
	Summary       string         `json:"summary"`
	Project       string         `json:"project"`
	UpdatedAt     string         `json:"updated_at"`
	Provider      string         `json:"provider"`
	ResumeCommand string         `json:"resume_command"`
	MatchCount    int            `json:"match_count"`
	Matches       []MatchSnippet `json:"matches"`
	// Live is present (true) when a running agent process is attached to
	// this session right now. Absent means unknown or not live — resuming a
	// live session opens it in a second window.
	Live    bool   `json:"live,omitempty"`
	LiveTTY string `json:"live_tty,omitempty"`
}

// MatchSnippet represents a message match within a session
type MatchSnippet struct {
	MessageType string `json:"message_type"`
	Snippet     string `json:"snippet"`
	Sequence    int    `json:"sequence"`
}

// MessageDetail represents a single message in a session
type MessageDetail struct {
	Type      string `json:"type"`
	Content   string `json:"content"`
	Timestamp string `json:"timestamp"`
	Sequence  int    `json:"sequence"`
}

// SessionSummary represents a session in the list view
type SessionSummary struct {
	SessionID     string `json:"session_id"`
	Summary       string `json:"summary"`
	Project       string `json:"project"`
	UpdatedAt     string `json:"updated_at"`
	Provider      string `json:"provider"`
	ResumeCommand string `json:"resume_command"`
	MessageCount  int    `json:"message_count"`
	Live          bool   `json:"live,omitempty"`
	LiveTTY       string `json:"live_tty,omitempty"`
}

// SessionMessagesResponse represents the response from get_session_messages
type SessionMessagesResponse struct {
	Stale            string          `json:"stale_warning,omitempty"` // Set when the data may be out of date
	SessionID        string          `json:"session_id"`
	ResumeCommand    string          `json:"resume_command"`
	Live             bool            `json:"live,omitempty"`
	LiveTTY          string          `json:"live_tty,omitempty"`
	TotalCount       int             `json:"total_count"`
	ReturnedFrom     int             `json:"returned_from"`   // First sequence in response
	ReturnedTo       int             `json:"returned_to"`     // Last sequence in response
	MessagesBefore   int             `json:"messages_before"` // Messages in the session before the first returned
	MessagesAfter    int             `json:"messages_after"`  // Messages in the session after the last returned
	Messages         []MessageDetail `json:"messages"`
	Truncated        bool            `json:"truncated,omitempty"`         // True if response was truncated
	TruncatedMessage string          `json:"truncated_message,omitempty"` // Explanation when truncated
}

// toSessionMatch converts a core search result to the MCP payload shape.
// resume_command is pre-built (cd prefix included) so consuming agents never
// stitch a bare resume command from project + session_id themselves. cfg
// supplies the per-provider configured flags, selected per session since one
// response can mix providers.
func toSessionMatch(cs search.SessionSearchResult, cfg *config.Config) SessionMatch {
	return SessionMatch{
		SessionID:     cs.SessionID,
		Summary:       session.DisplaySummary(cs.SessionSummary, maxSummaryRunes),
		Project:       cs.ProjectPath,
		UpdatedAt:     cs.UpdatedAt,
		Provider:      cs.Provider,
		ResumeCommand: session.ResumeCommandIn(cs.ProjectPath, cs.Provider, session.ResumeTarget(cs.SessionID, cs.ResumeVia, false), "", false, session.ProviderFlags(cfg, cs.Provider)),
		Matches:       []MatchSnippet{},
	}
}

// toSessionSummary converts a core session to the MCP payload shape, including
// the pre-built resume_command (see toSessionMatch).
func toSessionSummary(cs db.Session, cfg *config.Config) SessionSummary {
	return SessionSummary{
		SessionID:     cs.SessionID,
		Summary:       session.DisplaySummary(cs.Summary, maxSummaryRunes),
		Project:       cs.ProjectPath,
		UpdatedAt:     cs.UpdatedAt.Format("2006-01-02 15:04:05"),
		Provider:      cs.Provider,
		ResumeCommand: session.ResumeCommandIn(cs.ProjectPath, cs.Provider, session.ResumeTarget(cs.SessionID, cs.ResumeVia, false), "", false, session.ProviderFlags(cfg, cs.Provider)),
		MessageCount:  cs.MessageCount,
	}
}

// providerFilterDescription renders the provider-filter parameter description
// from the core provider registry, so the advertised values can never drift
// from the providers ccrider actually imports.
func providerFilterDescription() string {
	names := session.ProviderNames()
	quoted := make([]string, len(names))
	for i, n := range names {
		quoted[i] = fmt.Sprintf("%q", n)
	}
	return fmt.Sprintf("Filter by provider (e.g. %s, or %s)",
		strings.Join(quoted[:len(quoted)-1], ", "), quoted[len(quoted)-1])
}

// StartServer starts the MCP server. version is reported to clients as
// serverInfo.version.
func StartServer(dbPath, version string) error {
	// Open database
	database, err := db.New(dbPath)
	if err != nil {
		return fmt.Errorf("failed to open database: %w", err)
	}
	defer func() {
		if closeErr := database.Close(); closeErr != nil {
			log.Printf("Error closing database: %v", closeErr)
		}
	}()

	// Sync in the background from the start, so tools find recent data and
	// the client's initialize request is answered without waiting for it.
	// The deferred stop runs before the database closes.
	syncer := newServerSyncer(database)
	stopSync := syncer.Start(context.Background())
	defer stopSync()

	// Create MCP server
	s := server.NewMCPServer(
		"CCRider",
		version,
	)

	// One liveness cache per server: a request that annotates results and a
	// list_open_sessions call moments later share one process scan.
	liveCache := &liveness.Cache{}

	// Register search_sessions tool
	searchTool := mcp.NewTool("search_sessions",
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithOpenWorldHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(true),
		mcp.WithDescription("Search coding agent sessions for a query string across all message content. Can search current session only, exclude current session, or search all sessions. Supports date, project, and provider filtering.\n\nResults are ranked by relevance. Any of the query's words can match, so describe what you are looking for in several words: the distinctive ones count most, and common English words such as the or what are ignored. A \"quoted phrase\" must match as written. Among sessions that match about equally well, recent ones rank first. sort: \"recent\" instead lists sessions with every word in one message, newest first.\n\nAutomated sessions (claude -p, Agent SDK and codex exec runs, Codex sub-agents) are left out; hidden_note says when some match. Set include_headless to search them too.\n\nTO FIND EARLIER CONTEXT IN YOUR CURRENT SESSION (disappeared due to context compaction): Use anchor_phrase with a unique phrase you just said or saw - this identifies your session. Then query searches only within that session. Every search syncs all sessions first, so even messages from moments ago are searchable; a stale_warning in the result means the sync did not finish in time."),
		mcp.WithString("query",
			mcp.Required(),
			mcp.Description("Words or \"quoted phrases\" to find in message content")),
		mcp.WithNumber("limit",
			mcp.Description("Max number of sessions to return (default: 10)")),
		mcp.WithString("project",
			mcp.Description("Filter by project path")),
		mcp.WithString("current_session_id",
			mcp.Description("Current session ID - if provided, searches ONLY within this session (useful for finding earlier parts of current conversation)")),
		mcp.WithBoolean("exclude_current",
			mcp.Description("If true, excludes current session from results (searches only other sessions). Requires current_session_id to be set.")),
		mcp.WithString("after_date",
			mcp.Description("Only sessions updated after this date: YYYY-MM-DD, YYYY-MM-DDTHH:MM:SS (UTC) or RFC3339, e.g. '2025-01-01' or '2025-01-08T10:00:00Z'")),
		mcp.WithString("before_date",
			mcp.Description("Only sessions updated before this date: YYYY-MM-DD, YYYY-MM-DDTHH:MM:SS (UTC) or RFC3339")),
		mcp.WithBoolean("include_headless",
			mcp.Description("If true, also searches automated sessions: claude -p, Agent SDK and codex exec runs, and Codex sub-agents. They are left out by default. Use it to find what a worker or sub-agent did.")),
		mcp.WithString("anchor_phrase",
			mcp.Description("Exact phrase that must exist in the session. Use this to find your current session: pick a unique phrase you just said or saw, and the search will only return sessions containing that phrase. Combined with recency, this reliably identifies the current conversation.")),
		mcp.WithBoolean("exact_match",
			mcp.Description("If true, treats the query as an exact phrase match (auto-quoted). Use this instead of trying to add quotes yourself.")),
		mcp.WithString("provider",
			mcp.Description(providerFilterDescription())),
		mcp.WithString("role",
			mcp.Description("Only match messages from one side of the conversation: \"user\" for the user's own prompts (tool output and text the agent's harness inserted, such as task notifications, are left out) or \"assistant\" for the agent's replies. Omit to search both. Use \"user\" to find what the user asked for.")),
		mcp.WithString("sort",
			mcp.Description("\"relevance\" (the default) ranks the best matches first. \"recent\" lists sessions with a message holding every word, newest first.")),
	)
	s.AddTool(searchTool, makeSearchSessionsHandler(database, liveCache, syncer))

	// Register list_recent_sessions tool
	listTool := mcp.NewTool("list_recent_sessions",
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithOpenWorldHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(true),
		mcp.WithDescription("Get recent coding agent sessions, optionally filtered by project or provider. Automated sessions (claude -p, Agent SDK and codex exec runs, Codex sub-agents) are left out; hidden_note says how many are as recent as the sessions listed. Set include_headless to list them too."),
		mcp.WithNumber("limit",
			mcp.Description("Max sessions to return (default: 20)")),
		mcp.WithString("project",
			mcp.Description("Filter by project path")),
		mcp.WithString("provider",
			mcp.Description(providerFilterDescription())),
		mcp.WithBoolean("include_headless",
			mcp.Description("If true, also lists automated sessions: claude -p, Agent SDK and codex exec runs, and Codex sub-agents. They are left out by default.")),
	)
	s.AddTool(listTool, makeListRecentSessionsHandler(database, liveCache, syncer))

	// Register get_session_messages tool
	messagesTool := mcp.NewTool("get_session_messages",
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithOpenWorldHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(true),
		mcp.WithDescription("Get messages from a coding agent session. Use last_n for tail (e.g., 'where were we'), around_sequence for context around a search match, or neither for full transcript. The session is read from disk on every call, so the result is current. messages_before and messages_after say how many messages the session has outside the ones returned; sequence numbers have gaps, so use those counts, not the numbers, to tell whether there is more."),
		mcp.WithString("session_id",
			mcp.Required(),
			mcp.Description("Session ID to retrieve messages from. Full provider IDs (e.g. codex rollout-<timestamp>-<uuid>) and bare UUIDs both work; a bare UUID is resolved against full IDs that end with it")),
		mcp.WithNumber("last_n",
			mcp.Description("Return last N messages (tail mode, for 'where were we' or 'refresh memory')")),
		mcp.WithNumber("around_sequence",
			mcp.Description("Return messages around this sequence number (use with search results that include sequence)")),
		mcp.WithNumber("context_size",
			mcp.Description("How many messages before and after around_sequence (default: 10)")),
	)
	s.AddTool(messagesTool, makeGetSessionMessagesHandler(database, liveCache, syncer))

	// Register list_open_sessions tool
	openTool := mcp.NewTool("list_open_sessions",
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithOpenWorldHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(false),
		mcp.WithDescription("List coding agent sessions that currently have a live process attached, grouped by project and annotated with idle time. Use this to see what's open right now, find stale sessions, or check whether a session is already open before suggesting its resume_command."),
	)
	s.AddTool(openTool, makeListOpenSessionsHandler(database, liveCache, syncer))

	registerSessionAnchorTools(s, database, syncer)
	registerWatchTools(s, database)

	return server.ServeStdio(s, server.WithWorkerPoolSize(stdioWorkers))
}

// coerceStringNumbers converts string-encoded numbers to float64 in an arguments map.
// LLMs sometimes send numbers as strings (e.g. "3913" instead of 3913), which causes
// json.Unmarshal to fail on int fields. This pre-processes the map to fix that.
func coerceStringNumbers(args map[string]interface{}) {
	for k, v := range args {
		if s, ok := v.(string); ok {
			if n, err := strconv.ParseFloat(s, 64); err == nil {
				args[k] = n
			}
		}
	}
}

const (
	// backgroundSyncInterval is how often the servers sharing the database
	// sync between them; the lease keeps it to one pass per interval however
	// many servers run.
	backgroundSyncInterval = 30 * time.Second
	// toolSyncWait is how long a tool waits for its sync before it serves
	// what is already imported, with a warning. It stays under the shortest
	// known client tool timeout (Copilot CLI's 30 s).
	toolSyncWait = 20 * time.Second
)

// newServerSyncer returns the background syncer the server's tools share.
func newServerSyncer(database *db.DB) *importer.Syncer {
	return importer.NewSyncer(database, func() []importer.Source {
		return importer.DefaultSources(false)
	}, importer.SyncerOptions{
		Interval: backgroundSyncInterval,
		Logf: func(format string, args ...any) {
			fmt.Fprintf(os.Stderr, "WARN: "+format+"\n", args...)
		},
	})
}

// refreshBeforeRead syncs every source and waits for it, so a tool reads
// everything written before it was called: only a pass that started after the
// call counts, though concurrent calls share one. When that takes longer than
// toolSyncWait it returns a warning for the tool to pass on, and the pass keeps
// running in the background; otherwise it returns "".
func refreshBeforeRead(ctx context.Context, syncer *importer.Syncer) string {
	return refreshWithin(ctx, syncer, toolSyncWait)
}

func refreshWithin(ctx context.Context, syncer *importer.Syncer, wait time.Duration) string {
	now := time.Now()
	if syncer.Refresh(ctx, now, wait) || ctx.Err() != nil {
		return ""
	}
	fmt.Fprintf(os.Stderr, "WARN: session sync still running; serving data imported so far\n")
	age := "No sync has finished yet"
	if last := syncer.LastPass(); !last.IsZero() {
		age = fmt.Sprintf("The last complete sync started %s ago", time.Since(last).Round(time.Second))
	}
	return "MAY BE OUT OF DATE: the sync for this call is still running, so recent messages or sessions may be missing. " + age + ". Call again for current data."
}

// refreshSession brings the session a tool is about to read up to date from
// its own file. A session that isn't stored yet, or has no file of its own,
// takes a full sync. It returns a warning as refreshBeforeRead does.
func refreshSession(ctx context.Context, database *db.DB, syncer *importer.Syncer, sessionID string) string {
	if id, err := database.ResolveSessionID(sessionID); err == nil {
		if provider, err := database.SessionProvider(ctx, id); err == nil {
			syncCtx, cancel := context.WithTimeout(ctx, toolSyncWait)
			synced, err := syncer.SyncSession(syncCtx, id, provider)
			cancel()
			if synced {
				return ""
			}
			if err != nil {
				fmt.Fprintf(os.Stderr, "WARN: sync session %s: %v\n", id, err)
			}
		}
	}
	return refreshBeforeRead(ctx, syncer)
}

// liveIndex returns the live-session index for annotating results, or nil
// when the scan fails — an absent live field means unknown, never "not live".
func liveIndex(ctx context.Context, cache *liveness.Cache, database *db.DB) map[string]liveness.LiveSession {
	live, err := cache.Snapshot(ctx, database)
	if err != nil {
		fmt.Fprintf(os.Stderr, "WARN: liveness scan failed; omitting live annotations: %v\n", err)
		return nil
	}
	return liveness.BySessionID(live)
}

func makeSearchSessionsHandler(database *db.DB, liveCache *liveness.Cache, syncer *importer.Syncer) func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		stale := refreshBeforeRead(ctx, syncer)

		var args SearchSessionsArgs
		if m, ok := request.Params.Arguments.(map[string]interface{}); ok {
			coerceStringNumbers(m)
		}
		argsBytes, _ := json.Marshal(request.Params.Arguments)
		if err := json.Unmarshal(argsBytes, &args); err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("invalid arguments: %v", err)), nil
		}

		// Set defaults (interface concern - pagination)
		limit := args.Limit
		if limit <= 0 {
			limit = 10
		}

		// Handle exact_match: wrap query in quotes for phrase search
		query := args.Query
		if args.ExactMatch && query != "" && !strings.HasPrefix(query, "\"") {
			query = "\"" + query + "\""
		}

		// Handle anchor_phrase: find sessions containing anchor, then filter
		// Uses retry logic because Claude Code may not have flushed to disk yet
		var anchorSessionIDs map[string]bool
		if args.AnchorPhrase != "" {
			// Search for anchor phrase (always exact match)
			anchorQuery := "\"" + args.AnchorPhrase + "\""

			// Default to last hour if no date filters - most likely to hit current session
			afterDate := args.AfterDate
			if afterDate == "" && args.BeforeDate == "" {
				afterDate = time.Now().Add(-1 * time.Hour).Format(time.RFC3339)
			}

			anchorFilters := search.SearchFilters{
				Query:       anchorQuery,
				ProjectPath: args.Project,
				AfterDate:   afterDate,
				BeforeDate:  args.BeforeDate,
			}

			// Retry up to 5 times with delays - Claude Code may not have flushed yet
			var anchorResults []search.SessionSearchResult
			var lastErr error
			for attempt := 0; attempt < 5; attempt++ {
				if attempt > 0 {
					// Wait before retry, re-sync to pick up any new writes
					timer := time.NewTimer(1 * time.Second)
					select {
					case <-ctx.Done():
						timer.Stop()
						return nil, ctx.Err()
					case <-timer.C:
					}
					// Wait for a pass that started after the wait, so
					// writes flushed during it are imported.
					syncer.Refresh(ctx, time.Now(), toolSyncWait)
				}
				anchorResults, lastErr = search.SearchWithFilters(database, anchorFilters)
				if errors.Is(lastErr, search.ErrInvalidDate) {
					break // A retry can't make the date readable
				}
				if lastErr != nil {
					continue
				}
				if len(anchorResults) > 0 {
					break // Found it!
				}
			}

			if lastErr != nil {
				return mcp.NewToolResultError(fmt.Sprintf("anchor search failed: %v", lastErr)), nil
			}
			if len(anchorResults) == 0 {
				// No sessions contain anchor phrase after retries
				resultJSON, _ := json.Marshal(map[string]interface{}{
					"sessions": []SessionMatch{},
					"note":     "No sessions found containing anchor phrase after 5 attempts (~5s): " + args.AnchorPhrase + ". The phrase may not have been written to disk yet.",
				})
				return mcp.NewToolResultText(string(resultJSON)), nil
			}
			// Build set of session IDs that contain anchor
			anchorSessionIDs = make(map[string]bool)
			for _, s := range anchorResults {
				anchorSessionIDs[s.SessionID] = true
			}
		}

		// Convert MCP args to core filters
		coreFilters := search.SearchFilters{
			Query:       query,
			ProjectPath: args.Project,
			Provider:    args.Provider,
			// A search inside one session, or for the caller's own, must find
			// it even when it is automated.
			HideHeadless:     !args.IncludeHeadless && args.AnchorPhrase == "" && (args.CurrentSessionID == "" || args.ExcludeCurrent),
			CurrentSessionID: args.CurrentSessionID,
			ExcludeCurrent:   args.ExcludeCurrent,
			AfterDate:        args.AfterDate,
			BeforeDate:       args.BeforeDate,
			Role:             args.Role,
			Sort:             args.Sort,
		}

		// Call core search with filters (business logic in core)
		coreResults, err := search.SearchWithFilters(database, coreFilters)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("search failed: %v", err)), nil
		}

		// Convert core types to MCP types (interface concern - presentation).
		// Config loaded once per request, per-provider flags applied per
		// session by the converter. Config errors fall back to no flags.
		cfg, _ := config.Load()
		var results []SessionMatch
		for _, coreSession := range coreResults {
			// If anchor_phrase was used, filter to only sessions that contained it
			if anchorSessionIDs != nil && !anchorSessionIDs[coreSession.SessionID] {
				continue
			}

			result := toSessionMatch(coreSession, cfg)
			result.MatchCount = len(coreSession.Matches)

			// Return the matches that carry snippets (interface concern)
			matchLimit := search.SnippetsPerSession
			if len(coreSession.Matches) > matchLimit {
				coreSession.Matches = coreSession.Matches[:matchLimit]
			}

			for _, match := range coreSession.Matches {
				result.Matches = append(result.Matches, MatchSnippet{
					MessageType: "message",
					Snippet:     match.MessageText,
					Sequence:    match.Sequence,
				})
			}

			results = append(results, result)

			// Apply pagination limit (interface concern)
			if len(results) >= limit {
				break
			}
		}

		if len(results) > 0 {
			liveByID := liveIndex(ctx, liveCache, database)
			for i := range results {
				if l, ok := liveByID[results[i].SessionID]; ok {
					results[i].Live = true
					results[i].LiveTTY = l.TTY
				}
			}
		}

		// Trim to fit token budget
		results, _ = trimSearchResultsToFit(results)

		response := sessionsResponse(results, stale)
		if coreFilters.HideHeadless {
			if note := hiddenNote(ctx, database, coreFilters); note != "" {
				response["hidden_note"] = note
			}
		}

		// Return results as JSON (interface concern - protocol)
		resultJSON, err := json.Marshal(response)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("failed to marshal results: %v", err)), nil
		}

		return mcp.NewToolResultText(string(resultJSON)), nil
	}
}

func makeListRecentSessionsHandler(database *db.DB, liveCache *liveness.Cache, syncer *importer.Syncer) func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		stale := refreshBeforeRead(ctx, syncer)

		var args ListRecentSessionsArgs
		if m, ok := request.Params.Arguments.(map[string]interface{}); ok {
			coerceStringNumbers(m)
		}
		argsBytes, _ := json.Marshal(request.Params.Arguments)
		if err := json.Unmarshal(argsBytes, &args); err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("invalid arguments: %v", err)), nil
		}

		// Set defaults
		limit := args.Limit
		if limit <= 0 {
			limit = 20
		}

		// Use core function to get sessions
		opts := db.ListSessionsOptions{ProjectPath: args.Project, Provider: args.Provider, HideHeadless: !args.IncludeHeadless}
		coreSessions, err := database.ListSessions(opts)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("query failed: %v", err)), nil
		}

		// Apply limit (interface concern - pagination)
		if len(coreSessions) > limit {
			coreSessions = coreSessions[:limit]
		}

		// Convert core types to MCP types (interface concern - presentation).
		// Config loaded once per request; converter selects per-provider flags.
		cfg, _ := config.Load()
		var sessions []SessionSummary
		for _, cs := range coreSessions {
			sessions = append(sessions, toSessionSummary(cs, cfg))
		}

		if len(sessions) > 0 {
			liveByID := liveIndex(ctx, liveCache, database)
			for i := range sessions {
				if l, ok := liveByID[sessions[i].SessionID]; ok {
					sessions[i].Live = true
					sessions[i].LiveTTY = l.TTY
				}
			}
		}

		// Trim to fit token budget
		sessions, _ = trimSessionSummariesToFit(sessions)

		response := sessionsResponse(sessions, stale)
		if opts.HideHeadless {
			// Those at least as recent as the sessions listed.
			var since time.Time
			if len(sessions) > 0 {
				since = coreSessions[len(sessions)-1].UpdatedAt
			}
			n, err := database.CountHeadlessSince(opts, since)
			if err != nil {
				fmt.Fprintf(os.Stderr, "WARN: count hidden sessions: %v\n", err)
			}
			if n > 0 {
				noun, verb, scope := "sessions", "are", ""
				if n == 1 {
					noun, verb = "session", "is"
				}
				if !since.IsZero() {
					scope = ", counting only those as recent as these"
				}
				response["hidden_note"] = fmt.Sprintf("%d automated %s %s not listed%s. Set include_headless to list them.", n, noun, verb, scope)
			}
		}

		// Return results as JSON
		resultJSON, err := json.Marshal(response)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("failed to marshal results: %v", err)), nil
		}

		return mcp.NewToolResultText(string(resultJSON)), nil
	}
}

func makeGetSessionMessagesHandler(database *db.DB, liveCache *liveness.Cache, syncer *importer.Syncer) func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var args GetSessionMessagesArgs
		if m, ok := request.Params.Arguments.(map[string]interface{}); ok {
			coerceStringNumbers(m)
		}
		argsBytes, _ := json.Marshal(request.Params.Arguments)
		if err := json.Unmarshal(argsBytes, &args); err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("invalid arguments: %v", err)), nil
		}

		stale := refreshSession(ctx, database, syncer, args.SessionID)

		// Resolve to the canonical session id (core handles bare-UUID
		// suffix matching). Unknown ids are an explicit error, never an
		// empty-but-success-shaped response.
		sessionID, err := database.ResolveSessionID(args.SessionID)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("failed to get messages: %v", err)), nil
		}

		// Convert to core options
		opts := db.GetSessionMessagesOptions{
			LastN:          args.LastN,
			AroundSequence: args.AroundSequence,
			ContextSize:    args.ContextSize,
		}

		// Call core function
		messages, totalCount, err := database.GetSessionMessages(sessionID, opts)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("failed to get messages: %v", err)), nil
		}

		// Pre-baked resume command. Core decides the fallback when launch info
		// can't be loaded (see session.DisplayResumeCommandFor).
		resumeCmd := session.DisplayResumeCommandFor(database, sessionID)

		// Convert to MCP format
		var mcpMessages []MessageDetail
		for _, msg := range messages {
			mcpMessages = append(mcpMessages, MessageDetail{
				Type:      msg.Type,
				Content:   msg.Content,
				Timestamp: msg.Timestamp.Format("2006-01-02 15:04:05"),
				Sequence:  msg.Sequence,
			})
		}

		// Trim to fit token budget, measured against actual serialized JSON
		originalCount := len(mcpMessages)
		mcpMessages, truncated := trimMessagesToFit(mcpMessages, sessionID, totalCount, args.LastN > 0, aroundTarget(args))

		var returnedFrom, returnedTo int
		if len(mcpMessages) > 0 {
			returnedFrom = mcpMessages[0].Sequence
			returnedTo = mcpMessages[len(mcpMessages)-1].Sequence
		}

		before, after, err := database.CountMessagesOutside(sessionID, returnedFrom, returnedTo)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("failed to count messages: %v", err)), nil
		}
		if len(mcpMessages) == 0 {
			before, after = 0, totalCount
		}

		response := SessionMessagesResponse{
			Stale: stale, MessagesBefore: before, MessagesAfter: after,
			SessionID:     sessionID,
			ResumeCommand: resumeCmd,
			TotalCount:    totalCount,
			ReturnedFrom:  returnedFrom,
			ReturnedTo:    returnedTo,
			Messages:      mcpMessages,
		}
		if l, ok := liveIndex(ctx, liveCache, database)[sessionID]; ok {
			response.Live = true
			response.LiveTTY = l.TTY
		}

		if truncated {
			response.Truncated = true
			response.TruncatedMessage = fmt.Sprintf("Response truncated to ~%d tokens (%d of %d messages). Use last_n or around_sequence for targeted retrieval.", estimateTokens(mustMarshal(response)), len(mcpMessages), originalCount)
		}

		resultJSON, err := json.Marshal(response)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("failed to marshal results: %v", err)), nil
		}

		return mcp.NewToolResultText(string(resultJSON)), nil
	}
}

// OpenSession is one live agent process in the list_open_sessions response.
type OpenSession struct {
	Provider    string `json:"provider"`
	SessionID   string `json:"session_id,omitempty"`
	Summary     string `json:"summary,omitempty"`
	TTY         string `json:"tty,omitempty"`
	PID         int32  `json:"pid"`
	Match       string `json:"match"` // declared | argv | cwd | none
	IdleSeconds int64  `json:"idle_seconds"`
}

// OpenSessionGroup buckets open sessions by project path.
type OpenSessionGroup struct {
	Project  string        `json:"project"`
	Sessions []OpenSession `json:"sessions"`
}

// OpenSessionsResponse represents the response from list_open_sessions.
type OpenSessionsResponse struct {
	Stale            string             `json:"stale_warning,omitempty"` // Set when the data may be out of date
	Groups           []OpenSessionGroup `json:"groups"`
	TotalSessions    int                `json:"total_sessions,omitempty"`
	Truncated        bool               `json:"truncated,omitempty"`
	TruncatedMessage string             `json:"truncated_message,omitempty"`
}

func makeListOpenSessionsHandler(database *db.DB, liveCache *liveness.Cache, syncer *importer.Syncer) func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		// Idle times come from the latest transcripts.
		stale := refreshBeforeRead(ctx, syncer)

		live, err := liveCache.Snapshot(ctx, database)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("process scan failed: %v", err)), nil
		}

		now := time.Now()
		var groups []OpenSessionGroup
		for _, g := range liveness.GroupByProject(live) {
			group := OpenSessionGroup{Project: g.ProjectPath}
			for _, l := range g.Sessions {
				group.Sessions = append(group.Sessions, OpenSession{
					Provider:    l.Provider,
					SessionID:   l.SessionID,
					Summary:     session.DisplaySummary(l.Summary, maxOpenSummaryRunes),
					TTY:         l.TTY,
					PID:         l.PID,
					Match:       l.Match,
					IdleSeconds: int64(l.IdleFor(now).Seconds()),
				})
			}
			groups = append(groups, group)
		}

		resp := formatOpenSessionsResponse(groups)
		resp.Stale = stale
		resultJSON, err := json.Marshal(resp)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("failed to marshal results: %v", err)), nil
		}
		return mcp.NewToolResultText(string(resultJSON)), nil
	}
}

func countOpenSessions(groups []OpenSessionGroup) int {
	total := 0
	for _, g := range groups {
		total += len(g.Sessions)
	}
	return total
}

func cloneOpenSessionGroups(groups []OpenSessionGroup) []OpenSessionGroup {
	if groups == nil {
		return nil
	}
	out := make([]OpenSessionGroup, len(groups))
	for i, g := range groups {
		sessions := make([]OpenSession, len(g.Sessions))
		copy(sessions, g.Sessions)
		out[i] = OpenSessionGroup{Project: g.Project, Sessions: sessions}
	}
	return out
}

func dropMostIdleSession(groups []OpenSessionGroup) []OpenSessionGroup {
	worstG, worstS := -1, -1
	var worstIdle int64 = -1
	for gi, g := range groups {
		for si, s := range g.Sessions {
			if worstG == -1 || s.IdleSeconds >= worstIdle {
				worstG, worstS, worstIdle = gi, si, s.IdleSeconds
			}
		}
	}
	if worstG == -1 {
		return groups
	}
	g := &groups[worstG]
	g.Sessions = append(g.Sessions[:worstS], g.Sessions[worstS+1:]...)
	if len(g.Sessions) == 0 {
		groups = append(groups[:worstG], groups[worstG+1:]...)
	}
	return groups
}

// formatOpenSessionsResponse enforces MaxResponseTokens on list_open_sessions.
// Recently active sessions are prioritized throughout:
//  1. If over budget, summaries are tightened starting with the most-idle
//     sessions so active sessions keep fuller summaries.
//  2. If still over budget, the most-idle sessions are dropped first.
func formatOpenSessionsResponse(groups []OpenSessionGroup) OpenSessionsResponse {
	budget := maxResponseBytes()
	work := cloneOpenSessionGroups(groups)
	totalSessions := countOpenSessions(work)

	resp := OpenSessionsResponse{Groups: work}
	if len(mustMarshal(resp)) <= budget {
		return resp
	}

	type sessionRef struct {
		g, s int
		idle int64
	}
	var refs []sessionRef
	for gi, g := range work {
		for si, s := range g.Sessions {
			refs = append(refs, sessionRef{g: gi, s: si, idle: s.IdleSeconds})
		}
	}
	sort.SliceStable(refs, func(i, j int) bool {
		return refs[i].idle > refs[j].idle
	})

	for _, ref := range refs {
		s := &work[ref.g].Sessions[ref.s]
		compacted := session.DisplaySummary(s.Summary, maxCompactSummaryRunes)
		if compacted == s.Summary {
			continue
		}
		s.Summary = compacted
		if len(mustMarshal(OpenSessionsResponse{Groups: work})) <= budget {
			return OpenSessionsResponse{Groups: work}
		}
	}

	for {
		kept := countOpenSessions(work)
		resp = OpenSessionsResponse{
			Groups:           work,
			TotalSessions:    totalSessions,
			Truncated:        true,
			TruncatedMessage: fmt.Sprintf("Response truncated to fit token budget (%d of %d open sessions shown; most-idle sessions omitted).", kept, totalSessions),
		}
		if len(mustMarshal(resp)) <= budget || kept == 0 {
			return resp
		}
		work = dropMostIdleSession(work)
	}
}

// estimateTokens returns a conservative token estimate for a JSON byte slice.
// Claude tokenizes at ~4 bytes/token for English; JSON structure inflates slightly.
func estimateTokens(b []byte) int {
	return len(b) / 4
}

func mustMarshal(v interface{}) []byte {
	b, _ := json.Marshal(v)
	return b
}

// trimMessagesToFit removes messages until the full serialized
// SessionMessagesResponse fits within MaxResponseTokens.
// When tailMode is true (last_n request), only trims from the front to
// preserve the most recent messages the caller asked for.
func trimMessagesToFit(msgs []MessageDetail, sessionID string, totalCount int, tailMode bool, around int) ([]MessageDetail, bool) {
	budget := maxResponseBytes()
	truncated := false

	for len(msgs) > 2 {
		resp := SessionMessagesResponse{
			SessionID:  sessionID,
			TotalCount: totalCount,
			Messages:   msgs,
		}
		if len(msgs) > 0 {
			resp.ReturnedFrom = msgs[0].Sequence
			resp.ReturnedTo = msgs[len(msgs)-1].Sequence
		}
		if len(mustMarshal(resp)) <= budget {
			break
		}
		truncated = true
		if tailMode {
			msgs = msgs[1:]
		} else if around > 0 {
			// Keep the message asked about and those nearest it.
			at := sort.Search(len(msgs), func(i int) bool { return msgs[i].Sequence >= around })
			if at > len(msgs)-1-at {
				msgs = msgs[1:]
			} else {
				msgs = msgs[:len(msgs)-1]
			}
		} else {
			frontSize := len(msgs[0].Content)
			backSize := len(msgs[len(msgs)-1].Content)
			if frontSize >= backSize {
				msgs = msgs[1:]
			} else {
				msgs = msgs[:len(msgs)-1]
			}
		}
	}

	// Final safety check: if even the minimum set exceeds budget, return empty
	resp := SessionMessagesResponse{SessionID: sessionID, TotalCount: totalCount, Messages: msgs}
	if len(mustMarshal(resp)) > budget {
		return nil, true
	}
	return msgs, truncated
}

// aroundTarget is the sequence a call asks for context around, or 0 when it
// asks for the tail or the whole session.
func aroundTarget(args GetSessionMessagesArgs) int {
	if args.LastN > 0 {
		return 0
	}
	return args.AroundSequence
}

// hiddenNote says how many automated sessions a search left out, or "" when
// none match.
func hiddenNote(ctx context.Context, database *db.DB, filters search.SearchFilters) string {
	n, more, err := search.CountHeadlessMatches(ctx, database, filters)
	if err != nil {
		fmt.Fprintf(os.Stderr, "WARN: count hidden sessions: %v\n", err)
		return ""
	}
	count := strconv.Itoa(n)
	switch {
	case n == 0:
		return ""
	case more:
		count = "At least " + count
	}
	noun, verb := "sessions", "match"
	if n == 1 {
		noun, verb = "session", "matches"
	}
	return fmt.Sprintf("%s automated %s also %s and %s not listed. Set include_headless to search them.",
		count, noun, verb, map[bool]string{true: "is", false: "are"}[n == 1])
}

// sessionsResponse is the response of the tools that list sessions, with a
// warning when the data may be out of date.
func sessionsResponse(sessions any, stale string) map[string]any {
	response := map[string]any{"sessions": sessions}
	if stale != "" {
		response["stale_warning"] = stale
	}
	return response
}

// trimSearchResultsToFit removes the last session result until the serialized
// response fits within MaxResponseTokens.
func trimSearchResultsToFit(results []SessionMatch) ([]SessionMatch, bool) {
	budget := maxResponseBytes()
	truncated := false
	for len(results) > 0 {
		if len(mustMarshal(map[string]interface{}{"sessions": results})) <= budget {
			break
		}
		truncated = true
		results = results[:len(results)-1]
	}
	return results, truncated
}

// trimSessionSummariesToFit removes the last session until the serialized
// response fits within MaxResponseTokens.
func trimSessionSummariesToFit(sessions []SessionSummary) ([]SessionSummary, bool) {
	budget := maxResponseBytes()
	truncated := false
	for len(sessions) > 0 {
		if len(mustMarshal(map[string]interface{}{"sessions": sessions})) <= budget {
			break
		}
		truncated = true
		sessions = sessions[:len(sessions)-1]
	}
	return sessions, truncated
}
