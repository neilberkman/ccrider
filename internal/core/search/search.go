package search

import (
	"context"
	"encoding/json"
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
	// Rank is the match's bm25 score when sorted by relevance: lower is more
	// relevant. It is 0 when sorted by recency.
	Rank float64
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
	// Sort orders the sessions: SortRelevance (the default) or SortRecent
	// (see NormalizeSort).
	Sort string
}

// Orders a search's sessions can be in.
const (
	// SortRelevance ranks sessions by how well their messages match. Any of
	// the query's words can match, so they can be spread over several
	// messages, and messages with more of them, and rarer ones, rank first.
	// Recency settles sessions that match about as well as each other.
	SortRelevance = "relevance"
	// SortRecent lists the sessions with a message holding every word,
	// newest first.
	SortRecent = "recent"
)

// ErrInvalidSort means a sort is neither SortRelevance, SortRecent nor one of
// their aliases.
var ErrInvalidSort = errors.New("unrecognized sort")

// NormalizeSort reads a sort or an alias of one: relevance or best for
// SortRelevance; recent, newest or date for SortRecent. Empty means
// SortRelevance.
func NormalizeSort(order string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(order)) {
	case "", "relevance", "best":
		return SortRelevance, nil
	case "recent", "newest", "date":
		return SortRecent, nil
	}
	return "", fmt.Errorf("%w %q: use relevance or recent", ErrInvalidSort, order)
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
	return search(context.Background(), database, matchQuery{text: query, table: "messages_fts", limit: searchMatchLimit, sort: SortRecent})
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
	if filters.Sort, err = NormalizeSort(filters.Sort); err != nil {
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
	results, err := search(ctx, database, newMatchQuery(query, filters))
	if err != nil {
		return nil, err
	}

	// Apply filters (business logic)
	sessionMap := make(map[string]*SessionSearchResult)
	var sessionOrder []string

	for _, result := range results {
		// The query narrows dates by day; this keeps exactly the asked range.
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

	now := timeNow()
	for _, session := range sessionMap {
		session.UpdatedAt = newestMatch(session.Matches)
		if filters.Sort == SortRecent {
			session.Score = float64(parseDBTimestamp(session.UpdatedAt).Unix())
		} else {
			session.Score = relevanceScore(session, now)
		}
	}

	// An approval check goes after the conversations it could be a copy of.
	var checks map[string]bool
	if filters.Sort == SortRelevance && !filters.HideHeadless && len(sessionOrder) > 0 {
		if checks, err = approvalChecks(ctx, database, sessionOrder); err != nil {
			return nil, fmt.Errorf("find approval checks: %w", err)
		}
	}

	var sessionResults []SessionSearchResult
	for _, sessionID := range sessionOrder {
		sessionResults = append(sessionResults, *sessionMap[sessionID])
	}

	sort.SliceStable(sessionResults, func(i, j int) bool {
		if a, b := checks[sessionResults[i].SessionID], checks[sessionResults[j].SessionID]; a != b {
			return b
		}
		return sessionResults[i].Score > sessionResults[j].Score
	})

	return sessionResults, nil
}

// SearchCode performs a full-text search using the code-optimized FTS table
// This table uses unicode61 tokenizer without stemming to preserve code identifiers
func SearchCode(database *db.DB, query string) ([]SearchResult, error) {
	return search(context.Background(), database, matchQuery{text: query, table: "messages_fts_code", limit: searchMatchLimit, sort: SortRecent})
}

// SnippetsPerSession is how many of a session's matches, its best or newest
// first, carry a snippet. The rest carry an empty MessageText and count
// towards the session's matches.
const SnippetsPerSession = 3

// searchMatchLimit is the most matching messages a search reads. Results
// are grouped by session after it, so it bounds the sessions too.
const searchMatchLimit = 1000

// matchQuery is what search looks for and in which order.
type matchQuery struct {
	text           string
	table          string // messages_fts or messages_fts_code
	limit          int
	sort           string // SortRelevance or SortRecent
	hideHeadless   bool
	role           string // RoleUser, RoleAssistant or empty for both
	provider       string
	project        string // substring of the session's project path
	currentSession string
	excludeCurrent bool
	after, before  string // RFC3339
}

// newMatchQuery is the message search that SearchWithFilters runs for filters,
// whose dates, role and sort are already normalized.
func newMatchQuery(query string, filters SearchFilters) matchQuery {
	return matchQuery{
		text:           query,
		table:          "messages_fts",
		limit:          searchMatchLimit,
		sort:           filters.Sort,
		hideHeadless:   filters.HideHeadless,
		role:           filters.Role,
		provider:       filters.Provider,
		project:        filters.ProjectPath,
		currentSession: filters.CurrentSessionID,
		excludeCurrent: filters.ExcludeCurrent,
		after:          filters.AfterDate,
		before:         filters.BeforeDate,
	}
}

// match is the FTS5 expression for the query's text in its sort's matching.
func (q matchQuery) match() string {
	if q.sort == SortRelevance {
		return relevanceMatch(q.text)
	}
	return escapeFTS5Query(q.text)
}

// filterSQL returns the join and the conditions, each starting with AND, that
// apply the query's filters to the messages aliased m, and their arguments.
func (q matchQuery) filterSQL() (join, conditions string, args []interface{}) {
	if q.hideHeadless {
		headless, headlessArgs := db.HeadlessEntrypoint("entrypoint")
		conditions += " AND m.session_id NOT IN (SELECT id FROM sessions WHERE " + headless + ")"
		args = append(args, headlessArgs...)
	}
	switch q.role {
	case RoleUser:
		conditions += " AND " + db.UserPromptSQL("m")
	case RoleAssistant:
		conditions += " AND m.type = 'assistant'"
	}
	if q.provider != "" || q.project != "" || q.currentSession != "" {
		join = "JOIN sessions fs ON fs.id = m.session_id"
	}
	if q.provider != "" {
		conditions += " AND COALESCE(fs.provider, 'claude') = ?"
		args = append(args, q.provider)
	}
	if q.project != "" {
		conditions += " AND instr(fs.project_path, ?) > 0"
		args = append(args, q.project)
	}
	if q.currentSession != "" {
		if q.excludeCurrent {
			conditions += " AND fs.session_id != ?"
		} else {
			conditions += " AND fs.session_id = ?"
		}
		args = append(args, q.currentSession)
	}
	// Timestamps are stored in more than one text form, all starting with the
	// date, so the query narrows by day, a day wider than asked to allow for
	// time zones; SearchWithFilters keeps exactly the asked range.
	if day := filterDay(q.after, -1); day != "" {
		conditions += " AND substr(m.timestamp, 1, 10) >= ?"
		args = append(args, day)
	}
	if day := filterDay(q.before, 1); day != "" {
		conditions += " AND substr(m.timestamp, 1, 10) <= ?"
		args = append(args, day)
	}
	return join, conditions, args
}

// maxHeadlessMatches is the most matching messages CountHeadlessMatches reads.
const maxHeadlessMatches = 1000

// CountHeadlessMatches counts the headless sessions that match filters, which
// a search with HideHeadless leaves out. It stops after maxHeadlessMatches
// matching messages; more then reports that there may be further sessions.
// Date filters apply by day.
func CountHeadlessMatches(ctx context.Context, database *db.DB, filters SearchFilters) (sessions int, more bool, err error) {
	if filters.AfterDate, err = normalizeFilterDate(filters.AfterDate); err != nil {
		return 0, false, err
	}
	if filters.BeforeDate, err = normalizeFilterDate(filters.BeforeDate); err != nil {
		return 0, false, err
	}
	if filters.Role, err = NormalizeRole(filters.Role); err != nil {
		return 0, false, err
	}
	if filters.Sort, err = NormalizeSort(filters.Sort); err != nil {
		return 0, false, err
	}
	text := strings.TrimSpace(filters.Query)
	if len(text) < 2 {
		return 0, false, nil
	}
	q := newMatchQuery(text, filters)
	q.hideHeadless = false
	join, conditions, filterArgs := q.filterSQL()
	headless, headlessArgs := db.HeadlessEntrypoint("entrypoint")
	args := append([]interface{}{q.match()}, filterArgs...)
	args = append(append(args, headlessArgs...), maxHeadlessMatches)
	var messages int
	err = database.QueryRowContext(ctx, `
		SELECT COUNT(DISTINCT session_id), COUNT(*) FROM (
			SELECT m.session_id FROM messages_fts JOIN messages m ON messages_fts.rowid = m.id `+join+`
			WHERE messages_fts MATCH ? `+conditions+`
			  AND m.session_id IN (SELECT id FROM sessions WHERE `+headless+`)
			LIMIT ?
		)
	`, args...).Scan(&sessions, &messages)
	return sessions, messages == maxHeadlessMatches, err
}

// approvalChecks returns which of the sessions are Codex checking whether an
// action is safe to approve. Each holds a copy of the conversation that asked,
// so it matches whatever that conversation does.
func approvalChecks(ctx context.Context, database *db.DB, sessionIDs []string) (map[string]bool, error) {
	ids, err := json.Marshal(sessionIDs)
	if err != nil {
		return nil, err
	}
	rows, err := database.QueryContext(ctx, `
		SELECT s.session_id FROM sessions s
		WHERE s.session_id IN (SELECT value FROM json_each(?))
		  AND s.provider = 'codex' AND s.entrypoint = 'subagent'
		  AND EXISTS (
			SELECT 1 FROM messages m WHERE m.session_id = s.id AND m.type = 'user'
			  AND m.text_content LIKE 'The following is the Codex agent history %'
		  )
	`, string(ids))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	checks := make(map[string]bool)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		checks[id] = true
	}
	return checks, rows.Err()
}

// search returns the messages matching q, best match first when sorted by
// relevance and newest first when sorted by recency. Every filter is applied
// before the limit, so matches in other sessions, projects or dates cannot
// take the places of the ones wanted.
func search(ctx context.Context, database *db.DB, q matchQuery) ([]SearchResult, error) {
	q.text = strings.TrimSpace(q.text)
	if q.text == "" {
		return nil, fmt.Errorf("search query cannot be empty")
	}
	relevance := q.sort == SortRelevance

	match := q.match()

	join, conditions, filterArgs := q.filterSQL()
	args := append([]interface{}{match}, filterArgs...)
	// The snippets' MATCH runs once more, restricted to the kept rows.
	args = append(args, q.limit, match)

	rank, order, hitsOrder := "0.0", defaultOrderBy, hitsOrderBy
	if relevance {
		rank, order, hitsOrder = "bm25("+q.table+")", "rank, m.id DESC", "hits.rank, hits.id DESC"
	}

	// The best (or newest) matches are picked first, and snippets and
	// summaries are computed only for them. snippet() costs far more than
	// finding a match, so computing it before the sort and LIMIT made a
	// common word take seconds: 116k matches of "work" took 13 s against
	// 0.5 s this way. Only each session's first SnippetsPerSession matches
	// get a snippet, since no interface shows more, and each session's
	// summary is computed once, not once per matching message.
	sql := fmt.Sprintf(`
		WITH hits AS MATERIALIZED (
			SELECT
				m.id,
				m.uuid,
				m.session_id,
				m.timestamp,
				m.sequence,
				%[7]s AS rank
			FROM %[1]s
			JOIN messages m ON %[1]s.rowid = m.id
			%[6]s
			WHERE %[1]s MATCH ? %[2]s
			ORDER BY %[3]s
			LIMIT ?
		),
		shown AS MATERIALIZED (
			SELECT id FROM (
				SELECT hits.id, ROW_NUMBER() OVER (PARTITION BY hits.session_id ORDER BY %[5]s) AS n
				FROM hits
			) WHERE n <= %[8]d
		),
		snippets AS MATERIALIZED (
			SELECT %[1]s.rowid AS id, snippet(%[1]s, -1, '', '', '...', 64) AS snippet
			FROM %[1]s
			WHERE %[1]s MATCH ? AND %[1]s.rowid IN (SELECT id FROM shown)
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
			COALESCE(s.resume_via, ''),
			hits.rank
		FROM hits
		JOIN sessions s ON s.id = hits.session_id
		JOIN summaries ON summaries.id = s.id
		LEFT JOIN snippets ON snippets.id = hits.id
		ORDER BY %[5]s
	`, q.table, conditions, order, db.SummaryExpr, hitsOrder, join, rank, SnippetsPerSession)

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
			&r.Rank,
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

// filterDay is the date part of an RFC3339 filter date moved by days, or ""
// when there is no date.
func filterDay(date string, days int) string {
	t, err := time.Parse(time.RFC3339, date)
	if err != nil {
		return ""
	}
	return t.UTC().AddDate(0, 0, days).Format("2006-01-02")
}

// Relevance ranking: a session's best matches decide its score, and recency
// settles sessions that match about as well as each other.
var (
	// matchWeights weigh a session's best, second and third matches. One
	// strong match counts most and more of them help, but a long session
	// cannot win on how many weak matches it has.
	matchWeights = []float64{1, 0.5, 0.25}
	// recencyHalfLife is the age at which recency counts half as much as for
	// a session active now; recencyFloor is the share of a match's score an
	// old session always keeps, so a strong old match still beats a weak new
	// one.
	recencyHalfLife = 30 * 24 * time.Hour
	recencyFloor    = 0.3
)

// timeNow is when recency is measured from.
var timeNow = time.Now

// relevanceScore scores a session from its matches' bm25 ranks and its most
// recent match.
func relevanceScore(session *SessionSearchResult, now time.Time) float64 {
	scores := make([]float64, 0, len(session.Matches))
	for _, m := range session.Matches {
		scores = append(scores, -m.Rank)
	}
	sort.Sort(sort.Reverse(sort.Float64Slice(scores)))
	score := 0.0
	for i, w := range matchWeights {
		if i < len(scores) {
			score += w * scores[i]
		}
	}
	age := now.Sub(parseDBTimestamp(session.UpdatedAt))
	if age < 0 {
		age = 0
	}
	return score * (recencyFloor + (1-recencyFloor)*math.Exp2(-age.Hours()/recencyHalfLife.Hours()))
}

// newestMatch is the timestamp of a session's most recent match.
func newestMatch(matches []SearchResult) string {
	newest, newestTime := "", time.Time{}
	for _, m := range matches {
		if t := parseDBTimestamp(m.Timestamp); newest == "" || t.After(newestTime) {
			newest, newestTime = m.Timestamp, t
		}
	}
	return newest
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

// fillerWords are English words too common to rank by. bm25 gives them
// almost no weight, and matching them makes a search read most of the index:
// in a large history "the" is in four messages of every five. A relevance
// search leaves them out unless the query has nothing else.
var fillerWords = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`a about also an and any are as at be been being but by can could
		did do does for from had has have he her his how i if in into is it its just me my no not of on
		or our she should so such than that the their them then there these they this to too us was we
		were what when where which who whom why will with would you your`) {
		fillerWords[w] = true
	}
}

// relevanceMatch is the FTS5 query for a relevance search: each word and
// quoted phrase, any of which may match. A whole quoted query stays one
// phrase, and a trailing * keeps a prefix search, as in escapeFTS5Query.
func relevanceMatch(query string) string {
	query = strings.TrimSpace(query)
	if strings.HasPrefix(query, "\"") && strings.HasSuffix(query, "\"") && len(query) > 2 && strings.Count(query, "\"") == 2 {
		return escapeFTS5Query(query)
	}
	var all, kept []string
	for _, term := range searchTerms(query) {
		all = append(all, term.fts)
		if term.phrase || !fillerWords[strings.ToLower(strings.Trim(term.text, ".,;:!?()[]{}'`"))] {
			kept = append(kept, term.fts)
		}
	}
	if len(kept) == 0 {
		return strings.Join(all, " ")
	}
	return strings.Join(kept, " OR ")
}

type searchTerm struct {
	text   string // as written, without quotes or a trailing *
	fts    string // FTS5 form
	phrase bool
}

// searchTerms splits a query into words and "quoted phrases".
func searchTerms(query string) []searchTerm {
	var terms []searchTerm
	for rest := query; ; {
		rest = strings.TrimLeft(rest, " \t\n")
		if rest == "" {
			return terms
		}
		if rest[0] == '"' {
			if end := strings.IndexByte(rest[1:], '"'); end > 0 {
				text := rest[1 : end+1]
				terms = append(terms, searchTerm{text: text, fts: "\"" + text + "\"", phrase: true})
				rest = rest[end+2:]
				continue
			}
		}
		word := rest
		if i := strings.IndexAny(rest, " \t\n"); i >= 0 {
			word, rest = rest[:i], rest[i:]
		} else {
			rest = ""
		}
		prefix := strings.HasSuffix(word, "*") && len(word) > 1
		text := strings.TrimSuffix(word, "*")
		fts := "\"" + strings.ReplaceAll(text, "\"", "\"\"") + "\""
		if prefix {
			fts += "*"
		}
		terms = append(terms, searchTerm{text: text, fts: fts})
	}
}

// HighlightTerms are the words and quoted phrases a relevance search for
// query matches, for showing where they are in results: common English words
// are left out unless the query has nothing else, as in relevanceMatch, and
// a prefix search's * is dropped.
func HighlightTerms(query string) []string {
	var all, kept []string
	for _, term := range searchTerms(query) {
		if term.text == "" {
			continue
		}
		all = append(all, term.text)
		if term.phrase || !fillerWords[strings.ToLower(strings.Trim(term.text, ".,;:!?()[]{}'`"))] {
			kept = append(kept, term.text)
		}
	}
	if len(kept) == 0 {
		return all
	}
	return kept
}
