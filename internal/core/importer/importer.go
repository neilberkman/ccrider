package importer

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/neilberkman/ccrider/internal/core/db"
	"github.com/neilberkman/ccrider/pkg/ccsessions"
	"github.com/zeebo/blake3"
)

type ImportFailure struct {
	ID  string
	Err error
}

type ImportResult struct {
	Imported int
	Skipped  int
	Deferred []string
	Failures []ImportFailure
}

func (r *ImportResult) addFailure(id string, err error) {
	r.Failures = append(r.Failures, ImportFailure{ID: id, Err: err})
}

// ParseFunc parses a session JSONL file and returns a ParsedSession.
// Different providers (Claude, Codex) supply different implementations.
type ParseFunc func(string) (*ccsessions.ParsedSession, error)

// ParseTailFunc parses what a session file gained since the parse that
// returned state (a ParsedSession.SyncState). ok is false when the file
// can't be continued from state and must be parsed whole.
type ParseTailFunc func(path, state string) (session *ccsessions.ParsedSession, ok bool, err error)

// Importer handles importing sessions into the database
type Importer struct {
	db *db.DB
}

// New creates a new importer
func New(database *db.DB) *Importer {
	return &Importer{db: database}
}

// ImportSession imports a single parsed session.
// skipStored: leave alone every message whose uuid is already in the database
// and insert only the rest. Incremental syncs of a grown file set it. When
// false, every message the parser returns with text is upserted, refreshing
// its stored text (forced re-sync, enumerated providers that edit messages in
// place). Either way, a stored row the parser now returns without text (tool
// output an earlier release indexed) is left as it is: no import deletes or
// blanks a stored message, since its source file may no longer exist.
// fileHash: pre-computed BLAKE3 hash from ImportDirectory (avoids double-hashing)
// provider: identifies the agent (e.g. "claude", "codex")
func (i *Importer) ImportSession(session *ccsessions.ParsedSession, skipStored bool, fileInode, fileDevice uint64, fileHash string, provider string) error {
	return i.importSession(session, skipStored, fileInode, fileDevice, fileHash, provider, false)
}

// importSession writes one parsed session. replaceMessages atomically replaces
// the stored transcript for authoritative snapshots, removing messages
// that disappeared upstream and their FTS entries.
func (i *Importer) importSession(session *ccsessions.ParsedSession, skipStored bool, fileInode, fileDevice uint64, fileHash string, provider string, replaceMessages bool) error {
	hash := fileHash

	fileSessionID := sessionImportID(session)

	// Begin transaction
	tx, err := i.db.Begin()
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	// Extract project path from FIRST message CWD (where session was initiated)
	// This is the directory where `claude` was launched, NOT where user was last working
	projectPath := session.ProjectPath
	if projectPath == "" {
		projectPath = extractProjectInitiationPath(session.Messages)
	}
	if projectPath == "" {
		// Fallback to decoding from directory name for file-based providers.
		// Remote sources use synthetic paths and must supply a real local path.
		if !replaceMessages {
			projectPath = extractProjectPath(session.FilePath)
		}
	}

	// Extract last CWD (where user was last working) for resume prompt
	lastCwd := extractLastCwd(session.Messages)

	// Compute timestamps from messages
	// Use first message for createdAt, max timestamp across ALL messages for updatedAt
	// (don't assume messages are chronologically ordered — some may have zero timestamps)
	// Normalize to UTC so the DB is consistent regardless of local timezone
	var createdAt, updatedAt time.Time
	for _, msg := range session.Messages {
		// Only real conversation turns count toward created/updated time.
		// Non-message events (pr-link, file-history-snapshot, queue-operation,
		// summary, system) carry timestamps but aren't "activity" — counting
		// them floats stale sessions to the top of last-active sorts (e.g. a
		// PR-link annotation stamped days after the last actual message).
		if msg.Type != "user" && msg.Type != "assistant" {
			continue
		}
		if msg.Timestamp.IsZero() {
			continue
		}
		if createdAt.IsZero() {
			createdAt = msg.Timestamp
		}
		if msg.Timestamp.After(updatedAt) {
			updatedAt = msg.Timestamp
		}
	}
	if createdAt.IsZero() {
		createdAt = session.FileMtime
	}
	if updatedAt.IsZero() {
		updatedAt = session.FileMtime
	}

	// Upsert session — hash-changed means file-changed, so overwrite unconditionally
	_, err = tx.Exec(`
		INSERT INTO sessions (
			session_id, project_path, summary, leaf_uuid, cwd,
			created_at, updated_at, message_count, file_hash,
			file_size, file_mtime, file_inode, file_device, provider, resume_via,
			entrypoint, sync_state
		) VALUES (?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_id) DO UPDATE SET
			project_path = excluded.project_path,
			summary = excluded.summary,
			leaf_uuid = excluded.leaf_uuid,
			cwd = excluded.cwd,
			updated_at = excluded.updated_at,
			file_hash = excluded.file_hash,
			file_size = excluded.file_size,
			file_mtime = excluded.file_mtime,
			file_inode = excluded.file_inode,
			file_device = excluded.file_device,
			provider = excluded.provider,
			resume_via = excluded.resume_via,
			entrypoint = excluded.entrypoint,
			sync_state = excluded.sync_state
	`,
		fileSessionID,
		projectPath,
		session.Summary,
		session.LeafUUID,
		lastCwd,
		createdAt,
		updatedAt,
		hash,
		session.FileSize,
		session.FileMtime,
		fileInode,
		fileDevice,
		provider,
		session.ResumeVia,
		session.Entrypoint,
		nullIfEmpty(session.SyncState),
	)
	if err != nil {
		return fmt.Errorf("failed to upsert session: %w", err)
	}

	// Get the session DB ID (either newly inserted or existing)
	var sessionDBID int64
	err = tx.QueryRow("SELECT id FROM sessions WHERE session_id = ?", fileSessionID).Scan(&sessionDBID)
	if err != nil {
		return fmt.Errorf("failed to get session ID: %w", err)
	}
	if replaceMessages {
		// Invalidate transcript-derived data in the same transaction so a
		// failed replacement restores both the old messages and their caches.
		for _, table := range []string{"messages", "session_summaries", "summary_chunks", "session_issues", "session_files"} {
			if _, err := tx.Exec(`DELETE FROM `+table+` WHERE session_id = ?`, sessionDBID); err != nil {
				return fmt.Errorf("failed to invalidate %s for replaced session: %w", table, err)
			}
		}
		if _, err := tx.Exec(`UPDATE sessions SET llm_summary = NULL, llm_summary_at = NULL WHERE id = ?`, sessionDBID); err != nil {
			return fmt.Errorf("failed to invalidate legacy summary for replaced session: %w", err)
		}
		skipStored = false
	}

	messagesInserted, parsedCount, err := insertMessages(tx, sessionDBID, session.Messages, skipStored)
	if err != nil {
		return err
	}

	// message_count is the larger of the file's messages with text and the
	// rows stored for the session. Each can exceed the other: stored rows
	// include messages an earlier release kept that today's parser skips, and
	// the file can hold messages stored under another session that shares
	// their uuids (incremental syncs skip those rather than move them).
	// Counting only one side could drop the count below one recorded earlier,
	// and summaries compare against it to decide whether a session has grown.
	// A replaced transcript has exactly its parsed rows, so its count
	// can still fall when messages disappear upstream.
	_, err = tx.Exec(`
		UPDATE sessions SET message_count = MAX(?, (SELECT COUNT(*) FROM messages WHERE session_id = ?))
		WHERE id = ?
	`, parsedCount, sessionDBID, sessionDBID)
	if err != nil {
		return fmt.Errorf("failed to update message count: %w", err)
	}

	// Record import
	_, err = tx.Exec(`
		INSERT INTO import_log (file_path, file_hash, sessions_imported, messages_imported, status)
		VALUES (?, ?, 1, ?, 'success')
	`, session.FilePath, hash, messagesInserted)
	if err != nil {
		return fmt.Errorf("failed to record import: %w", err)
	}

	// Commit transaction
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("failed to commit: %w", err)
	}

	return nil
}

// insertMessages stores a session's messages that carry text. With
// skipStored, a message whose uuid is already in the database is left alone;
// without it every message is upserted. It returns how many rows were
// written and how many of messages carry text, stored or not.
func insertMessages(tx *sql.Tx, sessionDBID int64, messages []ccsessions.ParsedMessage, skipStored bool) (messagesInserted, parsedCount int, _ error) {
	// Stored messages are recognised by uuid, never by position. A position
	// count breaks whenever the parser's idea of which entries carry text
	// changes between releases: the count no longer lines up with the file,
	// and new messages in a growing session fall inside the "already have"
	// window and are never stored. Matching by uuid also never touches a row
	// that is already stored, which matters because for many users the
	// database holds sessions whose source files no longer exist.
	var storedStmt *sql.Stmt
	if skipStored {
		var err error
		storedStmt, err = tx.Prepare(`SELECT EXISTS(SELECT 1 FROM messages WHERE uuid = ?)`)
		if err != nil {
			return 0, 0, fmt.Errorf("failed to prepare stored-message lookup: %w", err)
		}
		defer func() { _ = storedStmt.Close() }()
	}

	for _, msg := range messages {
		// Skip messages with no indexable text (tool calls, tool output)
		trimmed := strings.TrimSpace(msg.TextContent)
		if trimmed == "" {
			continue
		}
		parsedCount++

		if storedStmt != nil {
			var stored bool
			if err := storedStmt.QueryRow(msg.UUID).Scan(&stored); err != nil {
				return 0, 0, fmt.Errorf("failed to look up message %s: %w", msg.UUID, err)
			}
			if stored {
				continue
			}
		}

		result, err := tx.Exec(`
			INSERT INTO messages (
				uuid, session_id, parent_uuid, type, sender,
				content, text_content, timestamp, sequence,
				is_sidechain, cwd, git_branch, version
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(uuid) DO UPDATE SET
				session_id = excluded.session_id,
				parent_uuid = excluded.parent_uuid,
				type = excluded.type,
				sender = excluded.sender,
				content = excluded.content,
				text_content = excluded.text_content,
				timestamp = excluded.timestamp,
				sequence = excluded.sequence,
				is_sidechain = excluded.is_sidechain,
				cwd = excluded.cwd,
				git_branch = excluded.git_branch,
				version = excluded.version
		`,
			msg.UUID,
			sessionDBID,
			msg.ParentUUID,
			msg.Type,
			msg.Sender,
			string(msg.Content),
			msg.TextContent,
			msg.Timestamp,
			msg.Sequence,
			msg.IsSidechain,
			msg.CWD,
			msg.GitBranch,
			msg.Version,
		)
		if err != nil {
			return 0, 0, fmt.Errorf("failed to insert message %s: %w", msg.UUID, err)
		}

		// Check if the message was actually inserted
		rowsAffected, err := result.RowsAffected()
		if err == nil && rowsAffected > 0 {
			messagesInserted++
		}
	}

	return messagesInserted, parsedCount, nil
}

// nullIfEmpty stores an empty string as NULL.
func nullIfEmpty(value string) any {
	if value == "" {
		return nil
	}
	return value
}

// appendSession stores what a tail parse found in a session file that grew
// since its last import: the new messages, the file's new stat and the
// parser's new state. It leaves alone what only a whole-file parse knows (the
// project path, the creation time, the first summary).
func (i *Importer) appendSession(sessionID string, tail *ccsessions.ParsedSession) error {
	tx, err := i.db.Begin()
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	var sessionDBID int64
	if err := tx.QueryRow(`SELECT id FROM sessions WHERE session_id = ?`, sessionID).Scan(&sessionDBID); err != nil {
		return fmt.Errorf("failed to get session ID: %w", err)
	}

	messagesInserted, _, err := insertMessages(tx, sessionDBID, tail.Messages, true)
	if err != nil {
		return err
	}

	// The last activity is the newest user or assistant message, as in a
	// whole-file import. A tail without one leaves updated_at as it is.
	var updatedAt time.Time
	for _, msg := range tail.Messages {
		if msg.Type != "user" && msg.Type != "assistant" {
			continue
		}
		if msg.Timestamp.After(updatedAt) {
			updatedAt = msg.Timestamp
		}
	}

	// file_hash is the hash of the whole file, which a tail parse does not
	// read. It is cleared rather than left naming older content; the next
	// whole-file parse records it again.
	if _, err := tx.Exec(`
		UPDATE sessions SET
			file_size = ?, file_mtime = ?, file_hash = '', sync_state = ?,
			message_count = MAX(COALESCE(message_count, 0), (SELECT COUNT(*) FROM messages WHERE session_id = ?))
		WHERE id = ?
	`, tail.FileSize, tail.FileMtime, nullIfEmpty(tail.SyncState), sessionDBID, sessionDBID); err != nil {
		return fmt.Errorf("failed to update session: %w", err)
	}
	if !updatedAt.IsZero() {
		if _, err := tx.Exec(`UPDATE sessions SET updated_at = ? WHERE id = ?`, updatedAt.UTC(), sessionDBID); err != nil {
			return fmt.Errorf("failed to update session activity: %w", err)
		}
	}
	if cwd := extractLastCwd(tail.Messages); cwd != "" {
		if _, err := tx.Exec(`UPDATE sessions SET cwd = ? WHERE id = ?`, cwd, sessionDBID); err != nil {
			return fmt.Errorf("failed to update session cwd: %w", err)
		}
	}
	if tail.Summary != "" {
		if _, err := tx.Exec(`UPDATE sessions SET summary = ?, leaf_uuid = ? WHERE id = ?`, tail.Summary, tail.LeafUUID, sessionDBID); err != nil {
			return fmt.Errorf("failed to update session summary: %w", err)
		}
	}

	if messagesInserted > 0 {
		if _, err := tx.Exec(`
			INSERT INTO import_log (file_path, file_hash, sessions_imported, messages_imported, status)
			VALUES (?, '', 1, ?, 'success')
		`, tail.FilePath, messagesInserted); err != nil {
			return fmt.Errorf("failed to record import: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("failed to commit: %w", err)
	}
	return nil
}

// parseStoredTime reads a file_mtime value back from the database, in either
// layout the driver has written it.
func parseStoredTime(value string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		t, _ = time.Parse("2006-01-02 15:04:05.999999999 -0700 MST", value)
	}
	return t
}

// sameFileStat reports whether a file's current size and modification time
// are the ones recorded at its last import: the size is equal and the times
// are within a second (a stored time can lose precision).
func sameFileStat(storedSize int64, storedMtime time.Time, size int64, mtime time.Time) bool {
	if storedMtime.IsZero() || storedSize != size {
		return false
	}
	diff := mtime.Sub(storedMtime)
	if diff < 0 {
		diff = -diff
	}
	return diff < time.Second
}

// fileStat is a session file's size and modification time as recorded at its
// last import.
type fileStat struct {
	size  int64
	mtime time.Time
}

// sessionFileStats returns the recorded file stat of every session of
// provider, keyed by the session's import id.
func (i *Importer) sessionFileStats(provider string) (map[string]fileStat, error) {
	rows, err := i.db.Query(`
		SELECT session_id, COALESCE(file_size, 0), COALESCE(file_mtime, '')
		FROM sessions WHERE provider = ?
	`, provider)
	if err != nil {
		return nil, fmt.Errorf("failed to load session file stats: %w", err)
	}
	defer func() { _ = rows.Close() }()
	stats := make(map[string]fileStat)
	for rows.Next() {
		var sid, mtime string
		var size int64
		if err := rows.Scan(&sid, &size, &mtime); err != nil {
			return nil, fmt.Errorf("failed to scan session file stats: %w", err)
		}
		stats[sid] = fileStat{size: size, mtime: parseStoredTime(mtime)}
	}
	return stats, rows.Err()
}

// ImportDirectory imports all sessions from a directory tree
// If force is true, re-imports all sessions regardless of mtime
// If skipSubagents is true, skips files in subagents/ directories and agent-* files
// parseFn controls how each JSONL file is parsed (e.g. ccsessions.ParseFile or codexsessions.ParseFile)
// provider identifies the agent for DB storage (e.g. "claude", "codex")
// Returns structured per-file outcomes and any fatal setup or cancellation error.
func (i *Importer) ImportDirectory(ctx context.Context, dirPath string, progress ProgressCallback, force bool, skipSubagents bool, parseFn ParseFunc, provider string) (ImportResult, error) {
	return i.importDirectory(ctx, []string{dirPath}, progress, force, skipSubagents, parseFn, nil, provider)
}

// importDirectory is ImportDirectory with an optional parseTailFn. When it
// is set, a file that grew since its last import is continued from where
// that parse stopped instead of being hashed and parsed from its first byte,
// so syncing a session that is still being written costs what was appended
// rather than the size of its transcript. dirs are read as one source (see
// sourceFiles).
func (i *Importer) importDirectory(ctx context.Context, dirs []string, progress ProgressCallback, force bool, skipSubagents bool, parseFn ParseFunc, parseTailFn ParseTailFunc, provider string) (ImportResult, error) {
	files, err := sourceFiles(dirs, skipSubagents, provider)
	if err != nil {
		return ImportResult{}, fmt.Errorf("failed to walk directory: %w", err)
	}
	return i.importFiles(ctx, files, "", progress, force, parseFn, parseTailFn, provider)
}

// importFiles imports the session files listed by sourceFiles, as
// importDirectory describes. When every file belongs to one session,
// onlySession names it, so only its stored record is loaded.
func (i *Importer) importFiles(ctx context.Context, files []string, onlySession string, progress ProgressCallback, force bool, parseFn ParseFunc, parseTailFn ParseTailFunc, provider string) (ImportResult, error) {
	result := ImportResult{}

	// Pre-load all session metadata for fast lookups (avoids N queries)
	type sessionMeta struct {
		mtime     time.Time
		size      int64
		hash      string
		syncState string
	}
	sessionMetadata := make(map[string]sessionMeta)

	rows, err := i.db.Query(`
		SELECT session_id, COALESCE(file_mtime, ''), file_size, COALESCE(file_hash, ''), COALESCE(sync_state, '')
		FROM sessions
		WHERE ? = '' OR session_id = ?
	`, onlySession, onlySession)
	if err != nil {
		return result, fmt.Errorf("failed to load session metadata: %w", err)
	}

	for rows.Next() {
		var sid string
		var mtimeStr string
		var size sql.NullInt64
		var hash, syncState string
		if err := rows.Scan(&sid, &mtimeStr, &size, &hash, &syncState); err != nil {
			_ = rows.Close()
			return result, fmt.Errorf("failed to scan session metadata: %w", err)
		}

		mtime := parseStoredTime(mtimeStr)

		sessionMetadata[sid] = sessionMeta{
			mtime:     mtime,
			size:      size.Int64,
			hash:      hash,
			syncState: syncState,
		}
	}
	_ = rows.Close()

	// Files that need no import still count as progress — a routine sync skips
	// nearly everything, so a bar fed only by imports looks frozen.
	advance := func() {
		if progress != nil {
			progress.Skip()
		}
	}

	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		sessionID := sessionFileID(file, provider)

		metadata, exists := sessionMetadata[sessionID]
		var statInfo os.FileInfo

		if exists && !force {
			// Fast path: mtime + size check (works on local disk, may miss on cloud drives)
			fileInfo, err := os.Stat(file)
			if err != nil {
				if os.IsNotExist(err) {
					result.Skipped++
					advance()
					continue
				}
				result.addFailure(sessionID, fmt.Errorf("stat file: %w", err))
				advance()
				continue
			}
			statInfo = fileInfo

			if sameFileStat(metadata.size, metadata.mtime, fileInfo.Size(), fileInfo.ModTime()) {
				result.Skipped++
				advance()
				continue
			}
		}

		// A file that only grew is continued from where its last parse
		// stopped. When it can't be (no recorded state, or the file was
		// rewritten), it takes the whole-file path below.
		if parseTailFn != nil && exists && !force && metadata.syncState != "" {
			tail, ok, err := parseTailFn(file, metadata.syncState)
			if err == nil && ok {
				if err := i.appendSession(sessionID, tail); err != nil {
					result.addFailure(sessionID, err)
					advance()
					continue
				}
				result.Imported++
				if progress != nil {
					firstMsg := ""
					if len(tail.Messages) > 0 {
						firstMsg = tail.Messages[0].TextContent
						if len(firstMsg) > 100 {
							firstMsg = firstMsg[:97] + "..."
						}
					}
					progress.Update(tail.Summary, firstMsg)
				}
				continue
			}
		}

		// BLAKE3 hash check — catches unchanged files even when mtime drifts (cloud drives)
		currentHash, err := computeFileHash(file)
		if err != nil {
			if os.IsNotExist(err) {
				result.Skipped++
				advance()
				continue
			}
			result.addFailure(sessionID, fmt.Errorf("hash file: %w", err))
			advance()
			continue
		}

		if exists && !force && metadata.hash == currentHash {
			// Content is unchanged, so only the recorded stat drifted (a rewrite
			// that preserved bytes, a restore, a cloud-drive resync). Record the
			// current stat so the cheap fast path re-arms — otherwise this file is
			// re-read in full on every sync forever, which is what turns a routine
			// sync of a few large transcripts into a multi-second read storm.
			if statInfo != nil {
				if _, err := i.db.Exec(
					`UPDATE sessions SET file_mtime = ?, file_size = ? WHERE session_id = ?`,
					statInfo.ModTime(), statInfo.Size(), sessionID,
				); err != nil {
					result.addFailure(sessionID, fmt.Errorf("refresh file metadata: %w", err))
					advance()
					continue
				}
			}
			result.Skipped++
			advance()
			continue
		}

		session, err := parseFn(file)
		if err != nil {
			result.addFailure(sessionID, fmt.Errorf("parse file: %w", err))
			advance()
			continue
		}

		fileInode, fileDevice, _ := getFileIdentity(file)

		if err := i.ImportSession(session, exists && !force, fileInode, fileDevice, currentHash, provider); err != nil {
			result.addFailure(sessionID, err)
			advance()
			continue
		}
		result.Imported++

		if progress != nil {
			firstMsg := ""
			if len(session.Messages) > 0 {
				firstMsg = session.Messages[0].TextContent
				if len(firstMsg) > 100 {
					firstMsg = firstMsg[:97] + "..."
				}
			}
			progress.Update(session.Summary, firstMsg)
		}
	}

	return result, nil
}

// ImportEnumerated imports a slice of already-parsed sessions from a
// database-backed provider (e.g. Copilot) that has no per-session files to walk.
//
// Incremental sync uses a synthetic content hash (derived from the session's
// last-updated time and message count) in place of a file hash: unchanged
// sessions are skipped. Returns structured per-session outcomes.
func (i *Importer) ImportEnumerated(ctx context.Context, sessions []*ccsessions.ParsedSession, progress ProgressCallback, force bool, provider string) (ImportResult, error) {
	return i.importEnumerated(ctx, sessions, progress, force, provider, false)
}

// importEnumerated is ImportEnumerated. refreshStat is set for a source that
// skips sessions by their file's stat (Source.EnumerateChangedFn): a session
// whose messages are unchanged then has its recorded stat brought up to
// date. Other sources don't record a per-session file (OpenCode stamps every
// session with its one database's mtime), so their stat is left alone.
func (i *Importer) importEnumerated(ctx context.Context, sessions []*ccsessions.ParsedSession, progress ProgressCallback, force bool, provider string, refreshStat bool) (ImportResult, error) {
	result := ImportResult{}
	// Pre-load existing session hashes and file stats for fast skip checks.
	existingHash := make(map[string]string)
	existingStat := make(map[string]fileStat)

	rows, err := i.db.Query(`SELECT session_id, COALESCE(file_hash, ''), COALESCE(file_size, 0), COALESCE(file_mtime, '') FROM sessions`)
	if err != nil {
		return result, fmt.Errorf("failed to load session metadata: %w", err)
	}
	for rows.Next() {
		var sid, hash, mtime string
		var size int64
		if err := rows.Scan(&sid, &hash, &size, &mtime); err != nil {
			_ = rows.Close()
			return result, fmt.Errorf("failed to scan session metadata: %w", err)
		}
		existingHash[sid] = hash
		existingStat[sid] = fileStat{size: size, mtime: parseStoredTime(mtime)}
	}
	_ = rows.Close()

	for _, session := range sessions {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		sessionID := sessionImportID(session)

		hash := enumeratedSessionHash(sessionID, session)

		if !force && existingHash[sessionID] == hash {
			// The messages are the same but the file's stat may have moved (a
			// step still in progress was appended). Record the current stat so
			// a source that skips sessions by stat stops reading this one.
			if stat := existingStat[sessionID]; refreshStat && !session.FileMtime.IsZero() && !sameFileStat(stat.size, stat.mtime, session.FileSize, session.FileMtime) {
				if _, err := i.db.Exec(
					`UPDATE sessions SET file_mtime = ?, file_size = ? WHERE session_id = ?`,
					session.FileMtime, session.FileSize, sessionID,
				); err != nil {
					result.addFailure(sessionID, fmt.Errorf("refresh file metadata: %w", err))
					if progress != nil {
						progress.Skip()
					}
					continue
				}
			}
			result.Skipped++
			if progress != nil {
				progress.Skip()
			}
			continue
		}

		// Most providers upsert by stable UUID. A complete snapshot may
		// also lose messages, so replace its transcript atomically.
		if err := i.importSession(session, false, 0, 0, hash, provider, session.Snapshot); err != nil {
			result.addFailure(sessionID, err)
			if progress != nil {
				progress.Skip()
			}
			continue
		}
		result.Imported++

		if progress != nil {
			firstMsg := ""
			if len(session.Messages) > 0 {
				firstMsg = session.Messages[0].TextContent
				if len(firstMsg) > 100 {
					firstMsg = firstMsg[:97] + "..."
				}
			}
			progress.Update(session.Summary, firstMsg)
		}
	}

	return result, nil
}

// ImportRemote imports remote sessions using a cheap reference list and an
// on-demand fetch function. The opaque reference revision is stored in the
// existing file_hash column so unchanged remote sessions never need a full
// export on subsequent syncs.
func (i *Importer) ImportRemote(ctx context.Context, refs []RemoteSessionRef, fetch func(context.Context, RemoteSessionRef) (*ccsessions.ParsedSession, error), progress ProgressCallback, force bool, provider string) (ImportResult, error) {
	result := ImportResult{}
	existingHash := make(map[string]string)
	rows, err := i.db.Query(`SELECT session_id, COALESCE(file_hash, '') FROM sessions`)
	if err != nil {
		return result, fmt.Errorf("failed to load remote session metadata: %w", err)
	}
	for rows.Next() {
		var sessionID, hash string
		if err := rows.Scan(&sessionID, &hash); err != nil {
			_ = rows.Close()
			return result, fmt.Errorf("failed to scan remote session metadata: %w", err)
		}
		existingHash[sessionID] = hash
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return result, fmt.Errorf("failed to read remote session metadata: %w", err)
	}
	_ = rows.Close()
	deferIfInterrupted := func(index int) error {
		if err := ctx.Err(); err != nil {
			for _, pending := range refs[index:] {
				id := strings.TrimSpace(pending.ImportID)
				revision := strings.TrimSpace(pending.Revision)
				if id == "" || revision == "" {
					result.addFailure(id, errors.New("missing id or revision"))
				} else if !force && existingHash[id] == revision {
					result.Skipped++
				} else {
					result.Deferred = append(result.Deferred, id)
				}
				if progress != nil {
					progress.Skip()
				}
			}
			return err
		}
		return nil
	}

	for index, ref := range refs {
		if err := deferIfInterrupted(index); err != nil {
			return result, err
		}
		ref.ImportID = strings.TrimSpace(ref.ImportID)
		ref.Revision = strings.TrimSpace(ref.Revision)
		if ref.ImportID == "" || ref.Revision == "" {
			result.addFailure(ref.ImportID, errors.New("missing id or revision"))
			if progress != nil {
				progress.Skip()
			}
			continue
		}
		if !force && existingHash[ref.ImportID] == ref.Revision {
			result.Skipped++
			if progress != nil {
				progress.Skip()
			}
			continue
		}

		session, err := fetch(ctx, ref)
		if interruptErr := deferIfInterrupted(index); interruptErr != nil {
			return result, interruptErr
		}
		if err != nil {
			result.addFailure(ref.ImportID, err)
			if progress != nil {
				progress.Skip()
			}
			continue
		}
		if session == nil {
			result.addFailure(ref.ImportID, errors.New("empty session"))
			if progress != nil {
				progress.Skip()
			}
			continue
		}

		if exportedID := strings.TrimSpace(session.SessionID); exportedID != "" && exportedID != ref.ImportID {
			result.addFailure(ref.ImportID, fmt.Errorf("export contained session id %s", exportedID))
			if progress != nil {
				progress.Skip()
			}
			continue
		}
		// The listed id is the stable source of truth for the database key.
		session.ImportID = ref.ImportID
		if session.SessionID == "" {
			session.SessionID = ref.ImportID
		}
		if err := i.importSession(session, false, 0, 0, ref.Revision, provider, true); err != nil {
			result.addFailure(ref.ImportID, err)
			if progress != nil {
				progress.Skip()
			}
			continue
		}
		existingHash[ref.ImportID] = ref.Revision
		result.Imported++

		if progress != nil {
			firstMsg := ""
			if len(session.Messages) > 0 {
				firstMsg = session.Messages[0].TextContent
				if len(firstMsg) > 100 {
					firstMsg = firstMsg[:97] + "..."
				}
			}
			progress.Update(session.Summary, firstMsg)
		}
	}

	return result, nil
}

// sessionImportID returns the stable database key for a parsed session.
// File-based providers retain the historical filename key so resumed-session
// chains do not collapse; providers with a shared log filename supply ImportID.
func sessionImportID(session *ccsessions.ParsedSession) string {
	if id := strings.TrimSpace(session.ImportID); id != "" {
		return id
	}
	fileSessionID := filepath.Base(session.FilePath)
	if strings.HasSuffix(fileSessionID, ".jsonl.zst") {
		fileSessionID = strings.TrimSuffix(fileSessionID, ".zst")
	}
	return strings.TrimSuffix(fileSessionID, filepath.Ext(fileSessionID))
}

// enumeratedSessionHash produces a change-detection hash for an enumerated
// session from its message content rather than the file mtime. Hashing each
// message's UUID and full text detects any add, remove, reorder, or in-place
// edit (including a same-length rewrite), so it doesn't depend on the source
// bumping a timestamp and won't churn if an unrelated mtime changes.
func enumeratedSessionHash(sessionID string, session *ccsessions.ParsedSession) string {
	h := blake3.New()
	_, _ = fmt.Fprintf(h, "%s|%d", sessionID, len(session.Messages))
	// A snapshot's metadata can change independently of its conversation.
	if session.Snapshot {
		_, _ = fmt.Fprintf(h, "|%d:%s|%d:%s", len(session.ProjectPath), session.ProjectPath, len(session.Summary), session.Summary)
	}
	for _, m := range session.Messages {
		if session.Snapshot {
			_, _ = fmt.Fprintf(h, "|%s:%s", m.Type, m.Timestamp.UTC().Format(time.RFC3339Nano))
		}
		// Length-frame each field so message/text boundaries are unambiguous.
		_, _ = fmt.Fprintf(h, "|%s:%d:", m.UUID, len(m.TextContent))
		_, _ = io.WriteString(h, m.TextContent)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func computeFileHash(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() {
		_ = file.Close()
	}()

	h := blake3.New()
	if _, err := io.Copy(h, file); err != nil {
		return "", err
	}

	return hex.EncodeToString(h.Sum(nil)), nil
}

// extractProjectInitiationPath finds the FIRST non-empty CWD from messages
// This is where `claude` was launched and where the session file is stored
func extractProjectInitiationPath(messages []ccsessions.ParsedMessage) string {
	// Iterate forwards to find first CWD (where session initiated)
	for i := 0; i < len(messages); i++ {
		if messages[i].CWD != "" {
			return messages[i].CWD
		}
	}
	return ""
}

// extractLastCwd finds the LAST non-empty CWD from messages
// This is where the user was last working (for resume prompt)
func extractLastCwd(messages []ccsessions.ParsedMessage) string {
	// Iterate backwards to find most recent CWD
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].CWD != "" {
			return messages[i].CWD
		}
	}
	return ""
}

func extractProjectPath(filePath string) string {
	// LEGACY: Extract from ~/.claude/projects/-Users-neil-xuku-invoice/session.jsonl
	// This is buggy for paths with dashes/underscores, use extractProjectPathFromMessages instead
	dir := filepath.Dir(filePath)
	base := filepath.Base(dir)

	// Decode the project path
	if len(base) > 0 && base[0] == '-' {
		// Remove leading dash and replace remaining dashes with slashes
		decoded := base[1:]
		// Replace "-" with "/" to reconstruct the path
		decoded = strings.ReplaceAll(decoded, "-", "/")
		return "/" + decoded
	}

	return dir
}
