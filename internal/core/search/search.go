package search

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/neilberkman/ccrider/internal/core/db"
)

// SearchResult represents a single search result
type SearchResult struct {
	MessageUUID    string
	SessionID      string
	SessionSummary string
	MessageText    string
	Timestamp      string
	ProjectPath    string
	LastCwd        string
	MessageCount   int
	Sequence       int    // Message sequence number within session
	Provider       string // claude, codex, etc.
	ResumeVia      string // Session to resume in place of this one; empty means itself
}

// SearchFilters defines filtering criteria for search
type SearchFilters struct {
	Query            string // The search query text
	ProjectPath      string // Filter by project path (substring match)
	Provider         string // Filter by provider
	CurrentSessionID string // If set, only search within this session
	ExcludeCurrent   bool   // If true with CurrentSessionID set, exclude that session
	AfterDate        string // Only results after this timestamp (ISO 8601)
	BeforeDate       string // Only results before this timestamp (ISO 8601)
	HideHeadless     bool   // Exclude headless runs (claude -p, Agent SDK, codex exec, Codex sub-agents)
	// Role limits text matches to messages from one side of the
	// conversation: RoleUser or RoleAssistant (aliases are accepted, see
	// NormalizeRole). Empty matches both. A search with no query text lists
	// sessions, not messages, so Role does not apply to it.
	Role string
}

// Roles a search can be limited to.
const (
	// RoleUser matches only prompts the user wrote, leaving out tool output
	// and text the agent's harness injected (see db.UserPromptSQL).
	RoleUser = "user"
	// RoleAssistant matches only the agent's replies.
	RoleAssistant = "assistant"
)

// ErrInvalidRole means a role is neither RoleUser, RoleAssistant nor one of
// their aliases.
var ErrInvalidRole = errors.New("unrecognized role")

// NormalizeRole reads a role or an alias of one: user, me, human for
// RoleUser; assistant, agent, bot, ai for RoleAssistant. Empty stays empty.
func NormalizeRole(role string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "":
		return "", nil
	case "user", "me", "human":
		return RoleUser, nil
	case "assistant", "agent", "bot", "ai":
		return RoleAssistant, nil
	}
	return "", fmt.Errorf("%w %q: use user (or me) or assistant (or agent)", ErrInvalidRole, role)
}

// Searchable reports whether filters describe a search that can run: a query
// of at least two characters, or a date or project filter. A search that
// cannot run returns no results, which callers should present as "keep
// typing" rather than "nothing found".
func (f SearchFilters) Searchable() bool {
	return len(strings.TrimSpace(f.Query)) >= 2 || f.AfterDate != "" || f.BeforeDate != "" || f.ProjectPath != ""
}

// SessionSearchResult represents search results grouped by session
type SessionSearchResult struct {
	SessionID      string
	SessionSummary string
	ProjectPath    string
	LastCwd        string
	UpdatedAt      string
	MessageCount   int
	Matches        []SearchResult
	Score          float64 // Relevance score for ranking
	Provider       string  // claude, codex, etc.
	ResumeVia      string  // Session to resume in place of this one; empty means itself
}

// Default sort order for search results (most recent first)
// Messages with the same timestamp are ordered by id, so the order (and which
// matches the LIMIT keeps) does not depend on the query plan.
const defaultOrderBy = "m.timestamp DESC, m.id DESC"

// hitsOrderBy is defaultOrderBy applied to the matched-message rows
const hitsOrderBy = "hits.timestamp DESC, hits.id DESC"

// Search performs a full-text search using the natural language FTS table
// Results are ordered by timestamp (most recent first)
func Search(database *db.DB, query string) ([]SearchResult, error) {
	return search(context.Background(), database, query, "messages_fts", 1000, false, "")
}

// SearchWithFilters performs filtered search and groups results by session
// This consolidates business logic that was duplicated across TUI and MCP
func SearchWithFilters(database *db.DB, filters SearchFilters) ([]SessionSearchResult, error) {
	return SearchWithFiltersContext(context.Background(), database, filters)
}

// SearchWithFiltersContext is SearchWithFilters, stopping the query when ctx
// is done. The database has one connection, so a caller that abandons a
// search (such as live search as the user types) should cancel it rather
// than leave it running ahead of the next query.
func SearchWithFiltersContext(ctx context.Context, database *db.DB, filters SearchFilters) ([]SessionSearchResult, error) {
	var err error
	if filters.AfterDate, err = normalizeFilterDate(filters.AfterDate); err != nil {
		return nil, fmt.Errorf("after date: %w", err)
	}
	if filters.BeforeDate, err = normalizeFilterDate(filters.BeforeDate); err != nil {
		return nil, fmt.Errorf("before date: %w", err)
	}
	if filters.Role, err = NormalizeRole(filters.Role); err != nil {
		return nil, err
	}
	query := strings.TrimSpace(filters.Query)
	hasFilters := filters.AfterDate != "" || filters.BeforeDate != "" || filters.ProjectPath != ""

	// If no query but has filters, do filter-only search (no FTS)
	if len(query) < 2 && hasFilters {
		return filterOnlySessions(ctx, database, filters)
	}

	// Require minimum 2 characters for text search
	if len(query) < 2 {
		return nil, nil // Empty results for queries too short
	}

	// Perform core search
	results, err := search(ctx, database, query, "messages_fts", 1000, filters.HideHeadless, filters.Role)
	if err != nil {
		return nil, err
	}

	// Apply filters (business logic)
	sessionMap := make(map[string]*SessionSearchResult)
	var sessionOrder []string

	for _, result := range results {
		// Filter by current session
		if filters.CurrentSessionID != "" {
			if filters.ExcludeCurrent && result.SessionID == filters.CurrentSessionID {
				continue
			}
			if !filters.ExcludeCurrent && result.SessionID != filters.CurrentSessionID {
				continue
			}
		}

		// Filter by provider
		if filters.Provider != "" && result.Provider != filters.Provider {
			continue
		}

		// Filter by project path
		if filters.ProjectPath != "" && !strings.Contains(result.ProjectPath, filters.ProjectPath) {
			continue
		}

		// Filter by date range (parse timestamps for proper comparison)
		if filters.AfterDate != "" {
			afterTime, _ := time.Parse(time.RFC3339, filters.AfterDate)
			resultTime := parseDBTimestamp(result.Timestamp)
			if resultTime.Before(afterTime) {
				continue
			}
		}
		if filters.BeforeDate != "" {
			beforeTime, _ := time.Parse(time.RFC3339, filters.BeforeDate)
			resultTime := parseDBTimestamp(result.Timestamp)
			if resultTime.After(beforeTime) {
				continue
			}
		}

		// Group by session
		sessionID := result.SessionID
		session, exists := sessionMap[sessionID]
		if !exists {
			session = &SessionSearchResult{
				SessionID:      sessionID,
				SessionSummary: result.SessionSummary,
				ProjectPath:    result.ProjectPath,
				LastCwd:        result.LastCwd,
				UpdatedAt:      result.Timestamp,
				MessageCount:   result.MessageCount,
				Matches:        []SearchResult{},
				Provider:       result.Provider,
				ResumeVia:      result.ResumeVia,
			}
			sessionMap[sessionID] = session
			sessionOrder = append(sessionOrder, sessionID)
		}

		// Add this match to the session
		session.Matches = append(session.Matches, result)
	}

	// Calculate relevance scores for each session
	now := time.Now()
	for _, session := range sessionMap {
		session.Score = calculateRelevanceScore(query, session, now)
	}

	// Convert map to slice and sort by relevance score (descending)
	var sessionResults []SessionSearchResult
	for _, sessionID := range sessionOrder {
		sessionResults = append(sessionResults, *sessionMap[sessionID])
	}

	sort.Slice(sessionResults, func(i, j int) bool {
		return sessionResults[i].Score > sessionResults[j].Score
	})

	return sessionResults, nil
}

// SearchCode performs a full-text search using the code-optimized FTS table
// This table uses unicode61 tokenizer without stemming to preserve code identifiers
func SearchCode(database *db.DB, query string) ([]SearchResult, error) {
	return search(context.Background(), database, query, "messages_fts_code", 1000, false, "")
}

// search is the internal implementation shared by Search and SearchCode
// role is RoleUser, RoleAssistant or empty for both.
func search(ctx context.Context, database *db.DB, query string, ftsTable string, limit int, hideHeadless bool, role string) ([]SearchResult, error) {
	// Validate query
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, fmt.Errorf("search query cannot be empty")
	}

	// Escape query for FTS5 - wraps each token in quotes to handle special characters
	escapedQuery := escapeFTS5Query(query)

	// Headless sessions are excluded before LIMIT so they cannot take the
	// places of the sessions being searched for.
	args := []interface{}{escapedQuery}
	headlessCondition := ""
	if hideHeadless {
		headless, headlessArgs := db.HeadlessEntrypoint("entrypoint")
		headlessCondition = "AND m.session_id NOT IN (SELECT id FROM sessions WHERE " + headless + ")"
		args = append(args, headlessArgs...)
	}
	// The role is applied before LIMIT too, so the other side's messages
	// cannot take the places of the ones wanted.
	roleCondition := ""
	switch role {
	case RoleUser:
		roleCondition = "AND " + db.UserPromptSQL("m")
	case RoleAssistant:
		roleCondition = "AND m.type = 'assistant'"
	}
	// The snippets' MATCH runs once more, restricted to the kept rows.
	args = append(args, limit, escapedQuery)

	// The newest matches are picked first, and snippets and summaries are
	// computed only for them. snippet() costs far more than finding a match,
	// so computing it before the sort and LIMIT made a common word take
	// seconds: 116k matches of "work" took 13 s against 0.5 s this way. Each
	// session's summary is computed once, not once per matching message.
	sql := fmt.Sprintf(`
		WITH hits AS MATERIALIZED (
			SELECT
				m.id,
				m.uuid,
				m.session_id,
				m.timestamp,
				m.sequence
			FROM %[1]s
			JOIN messages m ON %[1]s.rowid = m.id
			WHERE %[1]s MATCH ? %[2]s %[6]s
			ORDER BY %[3]s
			LIMIT ?
		),
		snippets AS MATERIALIZED (
			SELECT %[1]s.rowid AS id, snippet(%[1]s, -1, '', '', '...', 64) AS snippet
			FROM %[1]s
			WHERE %[1]s MATCH ? AND %[1]s.rowid IN (SELECT id FROM hits)
		),
		summaries AS MATERIALIZED (
			SELECT s.id, %[4]s as summary
			FROM sessions s
			LEFT JOIN session_summaries ss ON s.id = ss.session_id
			WHERE s.id IN (SELECT session_id FROM hits)
		)
		SELECT
			hits.uuid,
			s.session_id,
			summaries.summary,
			COALESCE(snippets.snippet, ''),
			hits.timestamp,
			s.project_path,
			COALESCE(s.cwd, s.project_path),
			s.message_count,
			hits.sequence,
			COALESCE(s.provider, 'claude'),
			COALESCE(s.resume_via, '')
		FROM hits
		JOIN sessions s ON s.id = hits.session_id
		JOIN summaries ON summaries.id = s.id
		LEFT JOIN snippets ON snippets.id = hits.id
		ORDER BY %[5]s
	`, ftsTable, headlessCondition, defaultOrderBy, db.SummaryExpr, hitsOrderBy, roleCondition)

	rows, err := database.QueryContext(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("search query failed: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var results []SearchResult
	for rows.Next() {
		var r SearchResult
		if err := rows.Scan(
			&r.MessageUUID,
			&r.SessionID,
			&r.SessionSummary,
			&r.MessageText,
			&r.Timestamp,
			&r.ProjectPath,
			&r.LastCwd,
			&r.MessageCount,
			&r.Sequence,
			&r.Provider,
			&r.ResumeVia,
		); err != nil {
			return nil, fmt.Errorf("failed to scan result: %w", err)
		}

		results = append(results, r)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating results: %w", err)
	}

	return results, nil
}

// calculateRelevanceScore computes a relevance score for a session based on:
// - Number of matching messages (10 points each)
// - Whether query appears in summary (50 point boost)
// - Recency of the session (0-20 point boost, logarithmic decay)
func calculateRelevanceScore(query string, session *SessionSearchResult, now time.Time) float64 {
	score := 0.0

	// Base score: 10 points per matching message
	score += float64(len(session.Matches)) * 10.0

	// Summary boost: 50 points if query appears in summary
	queryLower := strings.ToLower(query)
	summaryLower := strings.ToLower(session.SessionSummary)
	if strings.Contains(summaryLower, queryLower) {
		score += 50.0
	}

	// Recency boost: 0-20 points based on how recent the session is
	// Uses logarithmic decay: sessions from today get ~20, last week ~10, last month ~5
	updatedAt, err := time.Parse(time.RFC3339, session.UpdatedAt)
	if err == nil {
		ageHours := now.Sub(updatedAt).Hours()
		if ageHours < 1 {
			ageHours = 1 // Avoid log(0)
		}
		// Log scale: recent sessions get higher boost, old ones get minimal
		recencyBoost := 20.0 * math.Exp(-ageHours/168.0) // 168 hours = 1 week decay constant
		score += recencyBoost
	}

	return score
}

// ErrInvalidDate means a filter date is in no form SearchFilters accepts.
// Retrying the search cannot fix it.
var ErrInvalidDate = errors.New("unrecognized date")

// filterDateFormats are the date forms SearchFilters accepts: RFC3339, as
// ParseQuery produces, and the plain ISO 8601 dates MCP callers pass.
var filterDateFormats = []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02"}

// normalizeFilterDate rewrites a filter date in RFC3339, the form the date
// comparisons read. An empty date stays empty; an unreadable one is an error,
// since dropping it would silently widen or empty the results.
func normalizeFilterDate(date string) (string, error) {
	if date == "" {
		return "", nil
	}
	for _, format := range filterDateFormats {
		if t, err := time.Parse(format, date); err == nil {
			return t.Format(time.RFC3339), nil
		}
	}
	return "", fmt.Errorf("%w %q, want YYYY-MM-DD, YYYY-MM-DDTHH:MM:SS (UTC) or RFC3339", ErrInvalidDate, date)
}

// filterOnlySessions returns sessions matching date/project filters without text search
func filterOnlySessions(ctx context.Context, database *db.DB, filters SearchFilters) ([]SessionSearchResult, error) {
	// Build query with optional filters
	query := `
		SELECT
			s.session_id,
			` + db.SummaryExpr + `,
			s.project_path,
			COALESCE(s.cwd, s.project_path),
			s.updated_at,
			s.message_count,
			COALESCE(s.provider, 'claude'),
			COALESCE(s.resume_via, '')
		FROM sessions s
		LEFT JOIN session_summaries ss ON s.id = ss.session_id
		WHERE 1=1
	`
	var args []interface{}

	if filters.ProjectPath != "" {
		query += " AND s.project_path LIKE '%' || ? || '%'"
		args = append(args, filters.ProjectPath)
	}
	if filters.Provider != "" {
		query += " AND COALESCE(s.provider, 'claude') = ?"
		args = append(args, filters.Provider)
	}
	if filters.HideHeadless {
		headless, headlessArgs := db.HeadlessEntrypoint("s.entrypoint")
		query += " AND NOT " + headless
		args = append(args, headlessArgs...)
	}
	// Date filtering done in Go due to timestamp format inconsistencies

	query += " ORDER BY s.updated_at DESC LIMIT 500" // Fetch more, filter in Go

	rows, err := database.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("filter query failed: %w", err)
	}
	defer func() { _ = rows.Close() }()

	// Parse filter dates once
	var afterTime, beforeTime time.Time
	if filters.AfterDate != "" {
		afterTime, _ = time.Parse(time.RFC3339, filters.AfterDate)
	}
	if filters.BeforeDate != "" {
		beforeTime, _ = time.Parse(time.RFC3339, filters.BeforeDate)
	}

	var results []SessionSearchResult
	for rows.Next() {
		var r SessionSearchResult
		if err := rows.Scan(
			&r.SessionID,
			&r.SessionSummary,
			&r.ProjectPath,
			&r.LastCwd,
			&r.UpdatedAt,
			&r.MessageCount,
			&r.Provider,
			&r.ResumeVia,
		); err != nil {
			return nil, fmt.Errorf("failed to scan session: %w", err)
		}

		// Apply date filters in Go
		if filters.AfterDate != "" {
			sessionTime := parseDBTimestamp(r.UpdatedAt)
			if sessionTime.Before(afterTime) {
				continue
			}
		}
		if filters.BeforeDate != "" {
			sessionTime := parseDBTimestamp(r.UpdatedAt)
			if sessionTime.After(beforeTime) {
				continue
			}
		}

		// No matches for filter-only results
		r.Matches = []SearchResult{}
		results = append(results, r)

		// Limit to 100 after filtering
		if len(results) >= 100 {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("filter query failed: %w", err)
	}

	return results, nil
}

// escapeFTS5Query escapes a user query to be safe for FTS5 MATCH.
// It handles all FTS5 special characters and operators by quoting each token.
//
// FTS5 special characters that cause syntax errors include:
// - Operators: AND, OR, NOT, NEAR
// - Punctuation: * ^ + : - ( ) { } " ,
// - Various other chars: . / ? @ # $ % &
//
// The proper escaping approach (used by sqlite-utils/datasette):
// 1. If user explicitly quoted a phrase with "", preserve it as a phrase search
// 2. Otherwise, split into tokens, escape internal quotes, wrap each in quotes
// 3. Preserve trailing * for prefix/wildcard queries (FTS5 feature)
// 4. Join with spaces (implicit AND)
//
// Examples:
//
//	"hello world" -> `"hello" "world"` (matches both words, any order)
//	"hello, world" -> `"hello," "world"` (comma preserved in token)
//	`"exact phrase"` -> `"exact phrase"` (user's phrase preserved)
//	"test-driven" -> `"test-driven"` (hyphen preserved)
//	"foo"bar" -> `"foo""bar"` (embedded quote escaped)
//	"handle*" -> `"handle"*` (wildcard preserved outside quotes)
func escapeFTS5Query(query string) string {
	query = strings.TrimSpace(query)
	if query == "" {
		return query
	}

	// Check if user explicitly wrapped query in quotes for phrase search
	// Preserve their intent for exact phrase matching
	if strings.HasPrefix(query, "\"") && strings.HasSuffix(query, "\"") && len(query) > 2 {
		// User wants phrase search - escape internal quotes and return
		inner := query[1 : len(query)-1]
		escaped := strings.ReplaceAll(inner, "\"", "\"\"")
		return "\"" + escaped + "\""
	}

	// Split on whitespace into tokens
	tokens := strings.Fields(query)
	if len(tokens) == 0 {
		return query
	}

	// Escape each token: replace " with "", wrap in quotes
	// Preserve trailing * for prefix queries (must be outside quotes for FTS5)
	var escaped []string
	for _, token := range tokens {
		// Check for trailing wildcard
		hasWildcard := strings.HasSuffix(token, "*")
		if hasWildcard {
			token = token[:len(token)-1]
		}

		// Escape any embedded double quotes
		token = strings.ReplaceAll(token, "\"", "\"\"")

		// Wrap in double quotes, with wildcard outside if present
		if hasWildcard {
			escaped = append(escaped, "\""+token+"\"*")
		} else {
			escaped = append(escaped, "\""+token+"\"")
		}
	}

	// Join with spaces (FTS5 treats this as implicit AND)
	return strings.Join(escaped, " ")
}

// parseDBTimestamp parses timestamps from the database which may be in various formats
func parseDBTimestamp(ts string) time.Time {
	// Try RFC3339 first (standard)
	if t, err := time.Parse(time.RFC3339, ts); err == nil {
		return t
	}
	// Try Go's default format (what the DB stores: "2006-01-02 15:04:05.999 -0700 MST")
	if t, err := time.Parse("2006-01-02 15:04:05.999999999 -0700 MST", ts); err == nil {
		return t
	}
	// Try without fractional seconds
	if t, err := time.Parse("2006-01-02 15:04:05 -0700 MST", ts); err == nil {
		return t
	}
	// Try with +0000 UTC format
	if t, err := time.Parse("2006-01-02 15:04:05.999 +0000 UTC", ts); err == nil {
		return t
	}
	if t, err := time.Parse("2006-01-02 15:04:05 +0000 UTC", ts); err == nil {
		return t
	}
	// Fallback: return zero time
	return time.Time{}
}
