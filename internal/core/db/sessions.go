package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrSessionNotFound is returned when a session ID does not exist in the database
var ErrSessionNotFound = errors.New("session not found")

// ResolveSessionID maps user-supplied input to a canonical session_id.
// An exact match always wins. Otherwise the input is treated as a bare
// UUID and resolved by suffix match, so sessions whose primary key is a file
// name ending in the UUID — Codex rollout-<timestamp>-<uuid>, Pi
// <timestamp>_<uuid> — can be addressed by UUID alone. That is the form
// agents see in summaries and in claude session IDs, and the TUI copies.
// Returns
// ErrSessionNotFound when nothing matches, and an error naming the
// candidates when more than one session shares the suffix.
func (db *DB) ResolveSessionID(input string) (string, error) {
	return db.ResolveSessionIDContext(context.Background(), input)
}

// ResolveSessionIDContext is ResolveSessionID bounded by ctx.
func (db *DB) ResolveSessionIDContext(ctx context.Context, input string) (string, error) {
	var id string
	err := db.conn.QueryRowContext(ctx, `SELECT session_id FROM sessions WHERE session_id = ?`, input).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}

	rows, err := db.conn.QueryContext(ctx, `
		SELECT session_id FROM sessions
		WHERE substr(session_id, -(length(?) + 1)) IN ('-' || ?, '_' || ?)
		LIMIT 5
	`, input, input, input)
	if err != nil {
		return "", err
	}
	defer func() { _ = rows.Close() }()

	var matches []string
	for rows.Next() {
		if err := rows.Scan(&id); err != nil {
			return "", err
		}
		matches = append(matches, id)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}

	switch len(matches) {
	case 0:
		return "", fmt.Errorf("%w: %s", ErrSessionNotFound, input)
	case 1:
		return matches[0], nil
	default:
		return "", fmt.Errorf("ambiguous session id %s: matches %s", input, strings.Join(matches, ", "))
	}
}

// SessionProvider returns the provider of a canonical session id.
func (db *DB) SessionProvider(ctx context.Context, sessionID string) (string, error) {
	var provider string
	err := db.conn.QueryRowContext(ctx, `SELECT COALESCE(provider, 'claude') FROM sessions WHERE session_id = ?`, sessionID).Scan(&provider)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("%w: %s", ErrSessionNotFound, sessionID)
	}
	return provider, err
}

// Session represents a session returned from ListSessions
type Session struct {
	SessionID    string
	Summary      string
	ProjectPath  string
	LastCwd      string // Last working directory from messages
	MessageCount int
	UpdatedAt    time.Time
	CreatedAt    time.Time
	Provider     string // claude, codex, etc.
	ResumeVia    string // Session to resume in place of this one; empty means itself
}

// HeadlessEntrypoint returns an SQL condition, with its arguments, that is
// true when the entrypoint in column records a session started
// programmatically rather than by a person: Claude Code's `claude -p`
// ("sdk-cli") and SDKs ("sdk-ts", "sdk-py"), and Codex's `codex exec`
// ("exec") and sub-agents ("subagent"). It is never NULL, so NOT negates it.
func HeadlessEntrypoint(column string) (string, []any) {
	ep := "COALESCE(" + column + ", '')"
	return "(" + ep + " LIKE ? OR " + ep + " IN (?, ?))", []any{"sdk-%", "exec", "subagent"}
}

// SummaryExpr computes a session's display summary with fallbacks: the LLM
// one-line summary, then the stored llm_summary, then — when the recorded
// summary is a placeholder — the first prompt the user wrote (see
// UserPromptSQL) that makes a usable title, or the first assistant message
// when the session has no such prompt. It requires
// `sessions s LEFT JOIN session_summaries ss` aliases in the enclosing query.
var SummaryExpr = `COALESCE(
	NULLIF(ss.one_line_summary, ''),
	NULLIF(s.llm_summary, ''),
	CASE
		WHEN s.summary LIKE '<user%prompt%>' OR s.summary = '<user_prompt>' OR TRIM(COALESCE(s.summary, '')) = ''
		THEN COALESCE(
			(SELECT
				CASE
					WHEN text_content LIKE '<%'
					THEN LTRIM(SUBSTR(text_content, INSTR(text_content, '>') + 1), char(10) || char(13) || char(9) || ' ')
					ELSE text_content
				END
			 FROM messages
			 WHERE session_id = s.id
			   AND ` + UserPromptSQL("messages") + `
			   -- Prompts that make poor titles: an image placeholder, and a
			   -- record of a slash command the user ran
			   AND text_content NOT LIKE '[Image %'
			   AND text_content NOT LIKE '<command-name>%'
			   AND text_content NOT LIKE '<command-message>%'
			   AND LENGTH(LTRIM(
			     CASE
			       WHEN text_content LIKE '<%'
			       THEN LTRIM(SUBSTR(text_content, INSTR(text_content, '>') + 1), char(10) || char(13) || char(9) || ' ')
			       ELSE text_content
			     END,
			     char(10) || char(13) || char(9) || ' '
			   )) > 0
			 ORDER BY sequence ASC
			 LIMIT 1),
			-- A session with no user message (an agent run that only
			-- reported back) is titled with its first assistant message.
			(SELECT text_content
			 FROM messages
			 WHERE session_id = s.id
			   AND type = 'assistant'
			   AND LENGTH(TRIM(text_content, char(10) || char(13) || char(9) || ' ')) > 0
			 ORDER BY sequence ASC
			 LIMIT 1),
			''
		)
		ELSE s.summary
	END,
	''
)`

// ListSessionsOptions narrows the sessions ListSessions returns. Zero
// values apply no filter.
type ListSessionsOptions struct {
	ProjectPath  string // substring of the session's project path
	Provider     string // exact provider name, e.g. "claude" or "codex"
	HideHeadless bool   // exclude headless runs (claude -p, Agent SDK, codex exec, Codex sub-agents)
}

// ListSessions returns all sessions, optionally filtered by project path,
// provider and whether they were started by a person (see
// ListSessionsOptions). Sessions with no meaningful content (warmup-only,
// etc) are excluded.
func (db *DB) ListSessions(opts ListSessionsOptions) ([]Session, error) {
	where, args := listSessionsFilter(opts)
	query := `
		SELECT
			s.session_id,
			` + SummaryExpr + ` as summary,
			s.project_path,
			COALESCE(
				(SELECT cwd FROM messages
				 WHERE session_id = s.id
				   AND cwd IS NOT NULL
				   AND cwd != ''
				 ORDER BY sequence DESC
				 LIMIT 1),
				s.cwd,
				s.project_path
			) as last_cwd,
			(SELECT COUNT(*) FROM messages WHERE session_id = s.id) as actual_message_count,
			s.updated_at,
			s.created_at,
			COALESCE(s.provider, 'claude') as provider,
			COALESCE(s.resume_via, '') as resume_via
		FROM sessions s
		LEFT JOIN session_summaries ss ON s.id = ss.session_id
		WHERE ` + where + `
		ORDER BY s.updated_at DESC
		LIMIT 1000
	`

	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var sessions []Session
	for rows.Next() {
		var s Session
		err := rows.Scan(
			&s.SessionID,
			&s.Summary,
			&s.ProjectPath,
			&s.LastCwd,
			&s.MessageCount,
			&s.UpdatedAt,
			&s.CreatedAt,
			&s.Provider,
			&s.ResumeVia,
		)
		if err != nil {
			return nil, err
		}
		sessions = append(sessions, s)
	}

	return sessions, rows.Err()
}

// listSessionsFilter returns the WHERE clause, and its arguments, that picks
// the sessions ListSessions returns for opts.
func listSessionsFilter(opts ListSessionsOptions) (string, []interface{}) {
	where := `(SELECT COUNT(*) FROM messages WHERE session_id = s.id) > 0
		  -- Exclude sessions with no meaningful content
		  AND NOT (
			  -- Has bad/empty summary
			  (s.summary LIKE '<user%prompt%>' OR s.summary = '<user_prompt>' OR TRIM(s.summary) = '')
			  -- AND no meaningful user messages
			  AND NOT EXISTS (
				  SELECT 1 FROM messages
				  WHERE session_id = s.id
					AND type = 'user'
					AND TRIM(text_content) != ''
					AND text_content NOT LIKE 'This session is being continued%'
					AND text_content NOT LIKE 'Resuming session from%'
					AND text_content NOT LIKE '[Image %'
					AND text_content NOT LIKE '%Request interrupted by user%'
					AND text_content NOT LIKE 'Warmup'
					AND text_content NOT LIKE 'Base directory for this skill:%'
			  )
		  )`

	args := []interface{}{}
	if opts.ProjectPath != "" {
		where += " AND s.project_path LIKE ?"
		args = append(args, "%"+opts.ProjectPath+"%")
	}
	if opts.Provider != "" {
		where += " AND COALESCE(s.provider, 'claude') = ?"
		args = append(args, opts.Provider)
	}
	if opts.HideHeadless {
		headless, headlessArgs := HeadlessEntrypoint("s.entrypoint")
		where += " AND NOT " + headless
		args = append(args, headlessArgs...)
	}
	return where, args
}

// CountHeadlessSessions counts the headless sessions ListSessions hides for
// opts: those that pass every other filter, so the count matches what
// showing headless sessions would add.
func (db *DB) CountHeadlessSessions(opts ListSessionsOptions) (int, error) {
	opts.HideHeadless = false
	where, args := listSessionsFilter(opts)
	headless, headlessArgs := HeadlessEntrypoint("s.entrypoint")
	var count int
	err := db.QueryRow(`SELECT COUNT(*) FROM sessions s WHERE `+where+` AND `+headless,
		append(args, headlessArgs...)...).Scan(&count)
	return count, err
}

// CountHeadlessSince counts the headless sessions in opts' project and provider
// last active at since or later; a zero since counts them all. Unlike
// CountHeadlessSessions it doesn't look at what each session holds, which takes
// seconds over tens of thousands of them, so it can include empty ones.
func (db *DB) CountHeadlessSince(opts ListSessionsOptions, since time.Time) (int, error) {
	headless, args := HeadlessEntrypoint("entrypoint")
	query := `SELECT COUNT(*) FROM sessions WHERE ` + headless
	if opts.ProjectPath != "" {
		query += " AND project_path LIKE ?"
		args = append(args, "%"+opts.ProjectPath+"%")
	}
	if opts.Provider != "" {
		query += " AND COALESCE(provider, 'claude') = ?"
		args = append(args, opts.Provider)
	}
	if !since.IsZero() {
		query += " AND substr(updated_at, 1, 19) >= ?"
		args = append(args, since.UTC().Format("2006-01-02 15:04:05"))
	}
	var count int
	err := db.QueryRow(query, args...).Scan(&count)
	return count, err
}

// GetSessionLaunchInfo returns the minimal info needed to launch/resume a session
func (db *DB) GetSessionLaunchInfo(sessionID string) (*Session, string, error) {
	sessionID, err := db.ResolveSessionID(sessionID)
	if err != nil {
		return nil, "", err
	}

	query := `
		SELECT
			s.session_id,
			COALESCE(s.summary, ''),
			s.project_path,
			(SELECT COUNT(*) FROM messages WHERE session_id = s.id) as actual_message_count,
			s.updated_at,
			s.created_at,
			COALESCE(
				(SELECT cwd FROM messages
				 WHERE session_id = s.id
				   AND cwd IS NOT NULL
				   AND cwd != ''
				   AND cwd != '/'
				 ORDER BY sequence DESC LIMIT 1),
				s.project_path
			) as last_cwd,
			COALESCE(s.provider, 'claude') as provider,
			COALESCE(s.resume_via, '') as resume_via
		FROM sessions s
		WHERE s.session_id = ?
	`

	var session Session
	var lastCwd string
	err = db.QueryRow(query, sessionID).Scan(
		&session.SessionID,
		&session.Summary,
		&session.ProjectPath,
		&session.MessageCount,
		&session.UpdatedAt,
		&session.CreatedAt,
		&lastCwd,
		&session.Provider,
		&session.ResumeVia,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", fmt.Errorf("%w: %s", ErrSessionNotFound, sessionID)
	}
	if err != nil {
		return nil, "", err
	}

	return &session, lastCwd, nil
}

// GetSessionDetail returns full details for a single session
func (db *DB) GetSessionDetail(sessionID string) (*SessionDetail, error) {
	sessionID, err := db.ResolveSessionID(sessionID)
	if err != nil {
		return nil, err
	}

	// First get the session metadata. The summary falls back as in the
	// session list, so a session has the same title in both.
	query := `
		SELECT
			s.session_id,
			COALESCE(` + SummaryExpr + `, ''),
			s.project_path,
			(SELECT COUNT(*) FROM messages WHERE session_id = s.id) as message_count,
			COALESCE(
				(SELECT cwd FROM messages
				 WHERE session_id = s.id
				   AND cwd IS NOT NULL
				   AND cwd != ''
				   AND cwd != '/'
				 ORDER BY sequence DESC LIMIT 1),
				s.project_path
			) as last_cwd,
			s.updated_at,
			COALESCE(s.provider, 'claude') as provider,
			COALESCE(s.resume_via, '') as resume_via
		FROM sessions s
		LEFT JOIN session_summaries ss ON s.id = ss.session_id
		WHERE s.session_id = ?
	`

	var detail SessionDetail
	err = db.QueryRow(query, sessionID).Scan(
		&detail.SessionID,
		&detail.Summary,
		&detail.ProjectPath,
		&detail.MessageCount,
		&detail.LastCwd,
		&detail.UpdatedAt,
		&detail.Provider,
		&detail.ResumeVia,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %s", ErrSessionNotFound, sessionID)
	}
	if err != nil {
		return nil, err
	}

	// Get all messages for this session
	messagesQuery := `
		SELECT
			m.type,
			m.sender,
			m.text_content,
			m.timestamp,
			m.type = 'user' AND NOT COALESCE(` + UserPromptSQL("m") + `, 1),
			m.type = 'user' AND ` + ToolOutputSQL("m") + `
		FROM messages m
		WHERE m.session_id = (SELECT id FROM sessions WHERE session_id = ?)
		ORDER BY m.sequence ASC
	`

	rows, err := db.Query(messagesQuery, sessionID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var msg SessionMessage
		err := rows.Scan(&msg.Type, &msg.Sender, &msg.Content, &msg.Timestamp, &msg.Injected, &msg.ToolOutput)
		if err != nil {
			return nil, err
		}
		detail.Messages = append(detail.Messages, msg)
	}

	return &detail, rows.Err()
}

// SessionsForProjectPath returns sessions whose project_path exactly matches
// projectPath, most recently updated first. Used by liveness matching to pair
// a running agent process (identified only by its working directory) with the
// session it most plausibly hosts; timestamp comparison happens in Go so the
// stored datetime text format never leaks into query semantics.
func (db *DB) SessionsForProjectPath(projectPath string, limit int) ([]Session, error) {
	if limit <= 0 {
		limit = 5
	}
	query := `
		SELECT
			s.session_id,
			` + SummaryExpr + ` as summary,
			s.project_path,
			(SELECT COUNT(*) FROM messages WHERE session_id = s.id) as message_count,
			s.updated_at,
			s.created_at,
			COALESCE(s.provider, 'claude') as provider,
			COALESCE(s.resume_via, '') as resume_via
		FROM sessions s
		LEFT JOIN session_summaries ss ON s.id = ss.session_id
		WHERE s.project_path = ?
		ORDER BY s.updated_at DESC
		LIMIT ?
	`
	rows, err := db.Query(query, projectPath, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var sessions []Session
	for rows.Next() {
		var s Session
		if err := rows.Scan(&s.SessionID, &s.Summary, &s.ProjectPath, &s.MessageCount, &s.UpdatedAt, &s.CreatedAt, &s.Provider, &s.ResumeVia); err != nil {
			return nil, err
		}
		sessions = append(sessions, s)
	}
	return sessions, rows.Err()
}

// GetSessionOverview returns one session with its display summary (same
// fallback chain as ListSessions). Lighter than GetSessionDetail — no
// messages are loaded — and unlike GetSessionLaunchInfo it resolves the
// display summary, so callers presenting the session get a usable title.
func (db *DB) GetSessionOverview(sessionID string) (*Session, error) {
	sessionID, err := db.ResolveSessionID(sessionID)
	if err != nil {
		return nil, err
	}
	query := `
		SELECT
			s.session_id,
			` + SummaryExpr + ` as summary,
			s.project_path,
			(SELECT COUNT(*) FROM messages WHERE session_id = s.id) as message_count,
			s.updated_at,
			s.created_at,
			COALESCE(s.provider, 'claude') as provider,
			COALESCE(s.resume_via, '') as resume_via
		FROM sessions s
		LEFT JOIN session_summaries ss ON s.id = ss.session_id
		WHERE s.session_id = ?
	`
	var s Session
	err = db.QueryRow(query, sessionID).Scan(&s.SessionID, &s.Summary, &s.ProjectPath, &s.MessageCount, &s.UpdatedAt, &s.CreatedAt, &s.Provider, &s.ResumeVia)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %s", ErrSessionNotFound, sessionID)
	}
	if err != nil {
		return nil, err
	}
	return &s, nil
}

// SessionDetail represents full session information including messages
type SessionDetail struct {
	SessionID    string
	Summary      string
	ProjectPath  string
	MessageCount int
	LastCwd      string // Last working directory from messages
	UpdatedAt    time.Time
	Messages     []SessionMessage
	Provider     string // claude, codex, etc.
	ResumeVia    string // Session to resume in place of this one; empty means itself
}

// SessionMessage represents a single message in a session
type SessionMessage struct {
	Type      string
	Sender    string
	Content   string
	Timestamp time.Time
	Sequence  int
	// Injected marks a user-role message the user did not write: a tool's
	// output or text the agent's harness added. Set by GetSessionDetail.
	Injected bool
	// ToolOutput marks an Injected message that holds a tool's output.
	ToolOutput bool
}

// RecoveryContext contains information needed to start a recovery session
// when the original session file is missing
type RecoveryContext struct {
	SessionID    string
	Summary      string
	ProjectPath  string
	LastCwd      string
	MessageCount int
	UpdatedAt    time.Time
	FirstMsgs    []SessionMessage // First N messages for context
	LastMsgs     []SessionMessage // Last N messages for context
}

// GetRecoveryContext retrieves context from an old session for recovery mode.
// This is used when the session file is missing but we have data in CCRider's database.
func (db *DB) GetRecoveryContext(sessionID string, contextMsgs int) (*RecoveryContext, error) {
	if contextMsgs <= 0 {
		contextMsgs = 5
	}

	sessionID, err := db.ResolveSessionID(sessionID)
	if err != nil {
		return nil, err
	}

	// Get session metadata
	session, lastCwd, err := db.GetSessionLaunchInfo(sessionID)
	if err != nil {
		return nil, err
	}

	ctx := &RecoveryContext{
		SessionID:    session.SessionID,
		Summary:      session.Summary,
		ProjectPath:  session.ProjectPath,
		LastCwd:      lastCwd,
		MessageCount: session.MessageCount,
		UpdatedAt:    session.UpdatedAt,
	}

	// Get first N messages
	firstQuery := `
		SELECT type, sender, text_content, timestamp, sequence
		FROM messages
		WHERE session_id = (SELECT id FROM sessions WHERE session_id = ?)
		ORDER BY sequence ASC
		LIMIT ?
	`
	rows, err := db.Query(firstQuery, sessionID, contextMsgs)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var msg SessionMessage
		if err := rows.Scan(&msg.Type, &msg.Sender, &msg.Content, &msg.Timestamp, &msg.Sequence); err != nil {
			return nil, err
		}
		ctx.FirstMsgs = append(ctx.FirstMsgs, msg)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Get last N messages (different from first)
	lastQuery := `
		SELECT type, sender, text_content, timestamp, sequence
		FROM messages
		WHERE session_id = (SELECT id FROM sessions WHERE session_id = ?)
		ORDER BY sequence DESC
		LIMIT ?
	`
	rows2, err := db.Query(lastQuery, sessionID, contextMsgs)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows2.Close() }()

	var lastMsgs []SessionMessage
	for rows2.Next() {
		var msg SessionMessage
		if err := rows2.Scan(&msg.Type, &msg.Sender, &msg.Content, &msg.Timestamp, &msg.Sequence); err != nil {
			return nil, err
		}
		lastMsgs = append(lastMsgs, msg)
	}
	if err := rows2.Err(); err != nil {
		return nil, err
	}

	// Reverse to get chronological order
	for i, j := 0, len(lastMsgs)-1; i < j; i, j = i+1, j-1 {
		lastMsgs[i], lastMsgs[j] = lastMsgs[j], lastMsgs[i]
	}
	ctx.LastMsgs = lastMsgs

	return ctx, nil
}

// CountMessagesOutside counts a session's messages before sequence from and
// after sequence to.
func (db *DB) CountMessagesOutside(sessionID string, from, to int) (before, after int, err error) {
	err = db.QueryRow(`
		SELECT COALESCE(SUM(sequence < ?), 0), COALESCE(SUM(sequence > ?), 0) FROM messages
		WHERE session_id = (SELECT id FROM sessions WHERE session_id = ?)
	`, from, to, sessionID).Scan(&before, &after)
	return before, after, err
}

// GetSessionMessagesOptions specifies filtering options for GetSessionMessages
type GetSessionMessagesOptions struct {
	LastN          int // Return last N messages (tail mode)
	AroundSequence int // Return messages around this sequence number
	ContextSize    int // Messages before and after AroundSequence, not sequence numbers (default 10)
}

// GetSessionMessages returns messages from a session with optional filtering
//   - LastN > 0: returns last N messages
//   - AroundSequence > 0: returns the message at that sequence with ContextSize
//     messages before it and after it. Sequence numbers have gaps, since entries
//     without text are not stored.
//   - Neither: returns all messages
func (db *DB) GetSessionMessages(sessionID string, opts GetSessionMessagesOptions) ([]SessionMessage, int, error) {
	sessionID, err := db.ResolveSessionID(sessionID)
	if err != nil {
		return nil, 0, err
	}

	// First get total message count
	var totalCount int
	err = db.QueryRow(`
		SELECT COUNT(*) FROM messages
		WHERE session_id = (SELECT id FROM sessions WHERE session_id = ?)
	`, sessionID).Scan(&totalCount)
	if err != nil {
		return nil, 0, err
	}

	// Build query based on options
	var query string
	var args []interface{}

	if opts.LastN > 0 {
		// Tail mode: get last N messages
		query = `
			SELECT type, sender, text_content, timestamp, sequence
			FROM messages
			WHERE session_id = (SELECT id FROM sessions WHERE session_id = ?)
			ORDER BY sequence DESC
			LIMIT ?
		`
		args = []interface{}{sessionID, opts.LastN}
	} else if opts.AroundSequence > 0 {
		// Context mode: get messages around a sequence number
		contextSize := opts.ContextSize
		if contextSize <= 0 {
			contextSize = 10
		}
		query = `
			SELECT type, sender, text_content, timestamp, sequence FROM (
				SELECT * FROM (
					SELECT id, type, sender, text_content, timestamp, sequence FROM messages
					WHERE session_id = (SELECT id FROM sessions WHERE session_id = ?) AND sequence < ?
					ORDER BY sequence DESC, id DESC LIMIT ?
				)
				UNION ALL
				SELECT * FROM (
					SELECT id, type, sender, text_content, timestamp, sequence FROM messages
					WHERE session_id = (SELECT id FROM sessions WHERE session_id = ?) AND sequence = ?
				)
				UNION ALL
				SELECT * FROM (
					SELECT id, type, sender, text_content, timestamp, sequence FROM messages
					WHERE session_id = (SELECT id FROM sessions WHERE session_id = ?) AND sequence > ?
					ORDER BY sequence ASC, id ASC LIMIT ?
				)
			)
			ORDER BY sequence ASC, id ASC
		`
		args = []interface{}{
			sessionID, opts.AroundSequence, contextSize,
			sessionID, opts.AroundSequence,
			sessionID, opts.AroundSequence, contextSize,
		}
	} else {
		// All messages
		query = `
			SELECT type, sender, text_content, timestamp, sequence
			FROM messages
			WHERE session_id = (SELECT id FROM sessions WHERE session_id = ?)
			ORDER BY sequence ASC
		`
		args = []interface{}{sessionID}
	}

	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()

	var messages []SessionMessage
	for rows.Next() {
		var msg SessionMessage
		err := rows.Scan(&msg.Type, &msg.Sender, &msg.Content, &msg.Timestamp, &msg.Sequence)
		if err != nil {
			return nil, 0, err
		}
		messages = append(messages, msg)
	}

	// For LastN, we selected DESC so reverse to get chronological order
	if opts.LastN > 0 {
		for i, j := 0, len(messages)-1; i < j; i, j = i+1, j-1 {
			messages[i], messages[j] = messages[j], messages[i]
		}
	}

	return messages, totalCount, rows.Err()
}
