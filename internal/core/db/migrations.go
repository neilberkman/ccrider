package db

import (
	"database/sql"
	"strings"
)

// migrate runs any needed migrations for existing databases
func (db *DB) migrate() error {
	// Migration 1: Add llm_summary columns to sessions table
	if err := db.migration001AddLLMSummaryColumns(); err != nil {
		return err
	}

	// Migration 2: Create hierarchical summarization tables
	if err := db.migration002CreateSummaryTables(); err != nil {
		return err
	}

	// Migration 3: Add file tracking columns for fast import checks
	if err := db.migration003AddFileTrackingColumns(); err != nil {
		return err
	}

	// Migration 4: Add provider column for multi-agent support (claude, codex, etc.)
	if err := db.migration004AddProviderColumn(); err != nil {
		return err
	}

	// Migration 5: Invalidate Codex sessions so they re-import with response_item parsing
	if err := db.migration005ReimportCodexSessions(); err != nil {
		return err
	}

	// Migration 6: Fix FTS sync triggers for external-content tables and rebuild
	if err := db.migration006FixFTSTriggers(); err != nil {
		return err
	}

	// Migration 7: Record the session to resume in place of a Codex sub-agent
	if err := db.migration007AddResumeViaColumn(); err != nil {
		return err
	}

	// Migration 8: Persist generated anchors, including those not yet in a transcript.
	if err := db.migration008CreateSessionAnchors(); err != nil {
		return err
	}

	// Migration 9: Signal mailbox for cross-session watches.
	if err := db.migration009CreateWatchSignals(); err != nil {
		return err
	}

	// Migration 10: Record how each Claude session was started.
	if err := db.migration010AddEntrypointColumn(); err != nil {
		return err
	}

	// Migration 11: Fingerprints that let sync skip unchanged sources.
	if err := db.migration011CreateSourceFingerprints(); err != nil {
		return err
	}

	// Migration 12: Lease that lets one process at a time sync in the background.
	if err := db.migration012CreateSyncLease(); err != nil {
		return err
	}

	// Migration 13: Where each session file's last parse stopped.
	if err := db.migration013AddSyncStateColumn(); err != nil {
		return err
	}

	return nil
}

// migration009CreateWatchSignals creates the signal mailbox. Channel rows
// record how far pruning has reached so a reader that fell behind retention
// is told so instead of silently missing signals.
// migration011CreateSourceFingerprints records, per source, a digest of the
// inputs it was last imported from completely (see SourceFingerprint).
func (db *DB) migration011CreateSourceFingerprints() error {
	_, err := db.conn.Exec(`
		CREATE TABLE IF NOT EXISTS source_fingerprints (
			provider TEXT NOT NULL,
			path TEXT NOT NULL,
			fingerprint TEXT NOT NULL,
			recorded_at INTEGER NOT NULL,
			PRIMARY KEY (provider, path)
		)
	`)
	return err
}

// migration012CreateSyncLease creates the single-row lease that background
// sync takes (see AcquireSyncLease), with the times of the last complete pass.
func (db *DB) migration012CreateSyncLease() error {
	_, err := db.conn.Exec(`
		CREATE TABLE IF NOT EXISTS sync_lease (
			id INTEGER PRIMARY KEY CHECK (id = 1),
			holder TEXT NOT NULL DEFAULT '',
			expires_at INTEGER NOT NULL DEFAULT 0,
			last_pass_started_at INTEGER NOT NULL DEFAULT 0,
			last_pass_finished_at INTEGER NOT NULL DEFAULT 0
		);
		INSERT OR IGNORE INTO sync_lease (id) VALUES (1);
	`)
	return err
}

func (db *DB) migration009CreateWatchSignals() error {
	_, err := db.conn.Exec(`
		CREATE TABLE IF NOT EXISTS watch_signals (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			channel TEXT NOT NULL,
			idempotency_key TEXT,
			from_session_id TEXT,
			body TEXT NOT NULL,
			body_sha256 TEXT NOT NULL,
			created_at INTEGER NOT NULL,
			UNIQUE (channel, idempotency_key)
		);
		CREATE INDEX IF NOT EXISTS watch_signals_channel ON watch_signals(channel, id);
		CREATE INDEX IF NOT EXISTS watch_signals_created ON watch_signals(created_at);
		CREATE TABLE IF NOT EXISTS watch_signal_channels (
			channel TEXT PRIMARY KEY NOT NULL,
			pruned_through_id INTEGER NOT NULL
		);
	`)
	return err
}

func (db *DB) migration008CreateSessionAnchors() error {
	_, err := db.conn.Exec(`
		CREATE TABLE IF NOT EXISTS session_anchors (
			anchor TEXT PRIMARY KEY NOT NULL,
			label TEXT NOT NULL DEFAULT '',
			session_id TEXT REFERENCES sessions(session_id) ON DELETE SET NULL,
			created_at DATETIME NOT NULL
		);
	`)
	return err
}

// migration001AddLLMSummaryColumns adds basic llm_summary columns to sessions
func (db *DB) migration001AddLLMSummaryColumns() error {
	columns := []struct{ name, ddl string }{
		{"llm_summary", `ALTER TABLE sessions ADD COLUMN llm_summary TEXT`},
		{"llm_summary_at", `ALTER TABLE sessions ADD COLUMN llm_summary_at DATETIME`},
	}

	for _, col := range columns {
		var count int
		err := db.conn.QueryRow(`
			SELECT COUNT(*) FROM pragma_table_info('sessions') WHERE name=?
		`, col.name).Scan(&count)
		if err != nil {
			return err
		}
		if count == 0 {
			if _, err := db.conn.Exec(col.ddl); err != nil {
				return err
			}
		}
	}
	return nil
}

// migration002CreateSummaryTables creates the hierarchical summarization tables
func (db *DB) migration002CreateSummaryTables() error {
	schema := `
	-- Session summaries (progressive summarization)
	CREATE TABLE IF NOT EXISTS session_summaries (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		session_id INTEGER NOT NULL UNIQUE,
		one_line_summary TEXT,           -- Short summary for lists (10-15 words)
		full_summary TEXT,               -- Detailed summary (2-4 paragraphs)
		summary_version INTEGER DEFAULT 1, -- Increment when session extends
		last_message_count INTEGER DEFAULT 0, -- Track if session has new messages
		tokens_approx INTEGER,           -- Token count for context planning
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		FOREIGN KEY (session_id) REFERENCES sessions(id) ON DELETE CASCADE
	);

	CREATE INDEX IF NOT EXISTS idx_session_summaries_session ON session_summaries(session_id);

	-- Summary chunks (for long sessions - progressive chunking)
	CREATE TABLE IF NOT EXISTS summary_chunks (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		session_id INTEGER NOT NULL,
		chunk_index INTEGER NOT NULL,    -- Which chunk (0, 1, 2...)
		message_start INTEGER,           -- Start message sequence
		message_end INTEGER,             -- End message sequence
		summary TEXT,                    -- Summary of this chunk
		tokens_approx INTEGER,           -- Token count
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		FOREIGN KEY (session_id) REFERENCES sessions(id) ON DELETE CASCADE,
		UNIQUE(session_id, chunk_index)
	);

	CREATE INDEX IF NOT EXISTS idx_summary_chunks_session ON summary_chunks(session_id, chunk_index);

	-- Extracted issue IDs for instant lookups
	CREATE TABLE IF NOT EXISTS session_issues (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		session_id INTEGER NOT NULL,
		issue_id TEXT NOT NULL,          -- e.g., "ENA-6530", "PROJ-1234"
		issue_id_lower TEXT NOT NULL,    -- Lowercase for case-insensitive search
		first_mention_seq INTEGER,       -- First message sequence mentioning it
		last_mention_seq INTEGER,        -- Last message sequence mentioning it
		mention_count INTEGER DEFAULT 1, -- How many times mentioned
		FOREIGN KEY (session_id) REFERENCES sessions(id) ON DELETE CASCADE,
		UNIQUE(session_id, issue_id_lower)
	);

	CREATE INDEX IF NOT EXISTS idx_session_issues_lookup ON session_issues(issue_id_lower);
	CREATE INDEX IF NOT EXISTS idx_session_issues_session ON session_issues(session_id);

	-- Extracted file paths for file-based lookups
	CREATE TABLE IF NOT EXISTS session_files (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		session_id INTEGER NOT NULL,
		file_path TEXT NOT NULL,         -- Files mentioned/modified
		file_name TEXT NOT NULL,         -- Just the filename for easier search
		mention_count INTEGER DEFAULT 1, -- How many times mentioned
		first_mention_seq INTEGER,       -- First message sequence
		last_mention_seq INTEGER,        -- Last message sequence
		FOREIGN KEY (session_id) REFERENCES sessions(id) ON DELETE CASCADE,
		UNIQUE(session_id, file_path)
	);

	CREATE INDEX IF NOT EXISTS idx_session_files_path ON session_files(file_path);
	CREATE INDEX IF NOT EXISTS idx_session_files_name ON session_files(file_name);
	CREATE INDEX IF NOT EXISTS idx_session_files_session ON session_files(session_id);
	`

	_, err := db.conn.Exec(schema)
	return err
}

// migration003AddFileTrackingColumns adds inode and device columns for fast change detection
func (db *DB) migration003AddFileTrackingColumns() error {
	columns := []struct{ name, ddl string }{
		{"file_inode", `ALTER TABLE sessions ADD COLUMN file_inode INTEGER`},
		{"file_device", `ALTER TABLE sessions ADD COLUMN file_device INTEGER`},
	}

	for _, col := range columns {
		var count int
		err := db.conn.QueryRow(`
			SELECT COUNT(*) FROM pragma_table_info('sessions') WHERE name=?
		`, col.name).Scan(&count)
		if err != nil {
			return err
		}
		if count == 0 {
			if _, err := db.conn.Exec(col.ddl); err != nil {
				return err
			}
		}
	}
	return nil
}

// migration005ReimportCodexSessions deletes Codex messages and invalidates file
// tracking so the next sync re-parses them with the new response_item parser.
// One-time migration: the parser previously ignored response_item events, causing
// up to 16% message loss and zero-message sessions.
//
// Note: sessions whose source JSONL files have been deleted from disk will lose
// their cached messages. This is acceptable since the DB is a cache over the
// source files — if the files are gone, the source of truth is already lost.
func (db *DB) migration005ReimportCodexSessions() error {
	// Idempotent check: use a marker column to detect if already applied
	var count int
	err := db.conn.QueryRow(`
		SELECT COUNT(*) FROM pragma_table_info('sessions') WHERE name='parser_version'
	`).Scan(&count)
	if err != nil {
		return err
	}
	if count > 0 {
		return nil
	}

	// Run all three statements atomically so a partial failure doesn't leave
	// the migration marker set without completing the data cleanup.
	tx, err := db.conn.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.Exec(`ALTER TABLE sessions ADD COLUMN parser_version INTEGER DEFAULT 1`); err != nil {
		return err
	}

	// Delete all messages and derived data from Codex sessions so they re-import cleanly.
	// Derived tables (summaries, issues, files) are built from messages and would be
	// stale after re-import with the new parser.
	for _, table := range []string{"messages", "session_summaries", "summary_chunks", "session_issues", "session_files"} {
		if _, err := tx.Exec(`
			DELETE FROM ` + table + ` WHERE session_id IN (
				SELECT id FROM sessions WHERE provider = 'codex'
			)
		`); err != nil {
			return err
		}
	}

	// Invalidate file tracking so next sync re-parses these sessions.
	// Clearing file_hash and file_size causes both the mtime+size fast path
	// and the hash check to fail, triggering a natural re-parse.
	if _, err := tx.Exec(`
		UPDATE sessions SET message_count = 0, file_hash = '', file_size = 0
		WHERE provider = 'codex'
	`); err != nil {
		return err
	}

	return tx.Commit()
}

// migration006FixFTSTriggers replaces the FTS sync triggers with the
// external-content-correct form and rebuilds the FTS indexes.
//
// messages_fts/_code are external-content FTS5 tables. The original
// messages_ad/messages_au triggers used a plain DELETE / UPDATE on the FTS
// tables, which does not remove old terms from an external-content index —
// stale terms linger. This was latent (nothing updated message text in place)
// until enumerated providers (Copilot) began re-importing edited message text,
// at which point search would match both the old and new text. The rebuild
// clears any stale terms left behind by the old triggers.
func (db *DB) migration006FixFTSTriggers() error {
	var triggerSQL string
	err := db.conn.QueryRow(`
		SELECT COALESCE(sql, '') FROM sqlite_master
		WHERE type='trigger' AND name='messages_au'
	`).Scan(&triggerSQL)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	// Fresh databases already have the corrected trigger from initSchema.
	if !strings.Contains(triggerSQL, "UPDATE messages_fts") {
		return nil
	}

	stmts := []string{
		`DROP TRIGGER IF EXISTS messages_ad`,
		`DROP TRIGGER IF EXISTS messages_au`,
		`CREATE TRIGGER messages_ad AFTER DELETE ON messages BEGIN
			INSERT INTO messages_fts(messages_fts, rowid, text_content) VALUES ('delete', old.id, old.text_content);
			INSERT INTO messages_fts_code(messages_fts_code, rowid, text_content) VALUES ('delete', old.id, old.text_content);
		END`,
		`CREATE TRIGGER messages_au AFTER UPDATE ON messages BEGIN
			INSERT INTO messages_fts(messages_fts, rowid, text_content) VALUES ('delete', old.id, old.text_content);
			INSERT INTO messages_fts(rowid, text_content) VALUES (new.id, new.text_content);
			INSERT INTO messages_fts_code(messages_fts_code, rowid, text_content) VALUES ('delete', old.id, old.text_content);
			INSERT INTO messages_fts_code(rowid, text_content) VALUES (new.id, new.text_content);
		END`,
		`INSERT INTO messages_fts(messages_fts) VALUES('rebuild')`,
		`INSERT INTO messages_fts_code(messages_fts_code) VALUES('rebuild')`,
	}
	for _, stmt := range stmts {
		if _, err := db.conn.Exec(stmt); err != nil {
			return err
		}
	}
	return nil
}

// migration007AddResumeViaColumn adds resume_via, NULL on existing rows. The
// importer writes it on every import ("" when the session resumes itself), so
// NULL means not yet recorded; sync backfills NULL rows of sources that can
// read it cheaply (see importer.Source.ResumeViaFn) without re-parsing them.
func (db *DB) migration007AddResumeViaColumn() error {
	var count int
	err := db.conn.QueryRow(`
		SELECT COUNT(*) FROM pragma_table_info('sessions') WHERE name='resume_via'
	`).Scan(&count)
	if err != nil {
		return err
	}
	if count > 0 {
		return nil
	}

	_, err = db.conn.Exec(`ALTER TABLE sessions ADD COLUMN resume_via TEXT`)
	return err
}

// migration010AddEntrypointColumn adds entrypoint, NULL on existing rows. The
// importer writes it on every import, so NULL means not yet recorded; sync
// backfills NULL rows of sources that can read it cheaply (see
// importer.Source.EntrypointFn) without re-parsing them.
func (db *DB) migration010AddEntrypointColumn() error {
	var count int
	err := db.conn.QueryRow(`
		SELECT COUNT(*) FROM pragma_table_info('sessions') WHERE name='entrypoint'
	`).Scan(&count)
	if err != nil {
		return err
	}
	if count > 0 {
		return nil
	}

	_, err = db.conn.Exec(`ALTER TABLE sessions ADD COLUMN entrypoint TEXT`)
	return err
}

// migration013AddSyncStateColumn adds sync_state, NULL on existing rows. A
// parser that can continue a file from where it stopped (see
// ccsessions.ParsedSession.SyncState) has its state stored here, so the next
// sync of a file that only grew reads what was appended instead of the whole
// file. NULL means the file is parsed whole the next time it changes, which
// records the state; nothing is re-imported to fill it in.
func (db *DB) migration013AddSyncStateColumn() error {
	var count int
	err := db.conn.QueryRow(`
		SELECT COUNT(*) FROM pragma_table_info('sessions') WHERE name='sync_state'
	`).Scan(&count)
	if err != nil {
		return err
	}
	if count > 0 {
		return nil
	}

	_, err = db.conn.Exec(`ALTER TABLE sessions ADD COLUMN sync_state TEXT`)
	return err
}

func (db *DB) migration004AddProviderColumn() error {
	var count int
	err := db.conn.QueryRow(`
		SELECT COUNT(*) FROM pragma_table_info('sessions') WHERE name='provider'
	`).Scan(&count)
	if err != nil {
		return err
	}
	if count == 0 {
		if _, err := db.conn.Exec(`ALTER TABLE sessions ADD COLUMN provider TEXT DEFAULT 'claude'`); err != nil {
			return err
		}
	}
	return nil
}
