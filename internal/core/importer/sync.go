package importer

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/neilberkman/ccrider/internal/core/config"
	"github.com/neilberkman/ccrider/pkg/antigravitysessions"
	"github.com/neilberkman/ccrider/pkg/ccsessions"
	"github.com/neilberkman/ccrider/pkg/codexsessions"
	"github.com/neilberkman/ccrider/pkg/copilotsessions"
	"github.com/neilberkman/ccrider/pkg/opencodesessions"
	"github.com/neilberkman/ccrider/pkg/pisessions"
	"github.com/neilberkman/ccrider/pkg/rovosessions"
)

// DefaultRemoteSyncTimeout is the standard total budget for one remote source.
// Interfaces may override it when their protocol has a different lifetime.
const DefaultRemoteSyncTimeout = 10 * time.Minute

// EnumerateFunc returns all parsed sessions for a database/event-log-backed
// provider (e.g. Copilot, OpenCode) that does not store one JSONL file per
// session in a flat, walkable directory.
type EnumerateFunc func() ([]*ccsessions.ParsedSession, error)

// RemoteSessionRef identifies a remotely stored session and the opaque
// revision token used to detect whether it must be fetched again.
type RemoteSessionRef struct {
	ImportID string
	Revision string
}

// RemoteSource lists lightweight remote references and fetches one full
// session on demand. This avoids downloading every remote transcript before
// the importer can determine which ones are unchanged. Implementations must
// honor caller cancellation and independently bound each blocking external
// operation; the importer does not impose an account-wide timeout.
type RemoteSource struct {
	List  func(context.Context) ([]RemoteSessionRef, error)
	Fetch func(context.Context, RemoteSessionRef) (*ccsessions.ParsedSession, error)
}

// Source describes a session source to import.
//
// File-based providers (Claude, Codex) set Path + ParseFn and are imported by
// walking a directory of JSONL files. Enumerated providers set EnumerateFn
// instead, which yields all sessions in one call. Cloud-backed providers set
// Remote, allowing the importer to fetch only new or changed sessions.
type Source struct {
	Path string
	// ExtraPaths lists further directories a file source reads along with
	// Path, such as a provider's configured session directory beside its
	// default one. A session found in more than one is imported from its most
	// recently modified file.
	ExtraPaths []string
	ParseFn    ParseFunc
	// ParseTailFn, for a file source whose parser records a SyncState,
	// parses only what a file gained since its last import.
	ParseTailFn   ParseTailFunc
	EnumerateFn   EnumerateFunc
	Remote        *RemoteSource
	Provider      string
	SkipSubagents bool
	Optional      bool
	// ResumeViaFn reads a session file's ParsedSession.ResumeVia without
	// parsing the transcript. File sources that record ResumeVia set it so
	// sync can backfill rows imported before the field existed.
	ResumeViaFn func(path string) (string, error)
	// EntrypointFn reads a session file's ParsedSession.Entrypoint without
	// parsing the transcript. File sources that record Entrypoint set it so
	// sync can backfill rows imported before the field existed.
	EntrypointFn func(ctx context.Context, path string) (string, error)
	// EntrypointAlwaysRecorded says every session file of this source names
	// its entrypoint. A "" entrypoint on a row whose file still exists then
	// means a parser that did not read it imported the row, e.g. an older
	// ccrider still running beside a newer one, so backfill reads it again.
	EntrypointAlwaysRecorded bool
	// EnumerateChangedFn is EnumerateFn for a provider that keeps one file
	// per session and can leave out the sessions whose file has not changed.
	// unchanged is given a session's import id and its file's current size
	// and modification time, and reports whether that is the file already
	// imported. Sync uses it in place of EnumerateFn once every session has
	// been imported by a parser of ParserVersion.
	EnumerateChangedFn func(unchanged func(importID string, size int64, mtime time.Time) bool) ([]*ccsessions.ParsedSession, error)
	// ParserVersion changes whenever the provider's parser can return
	// something different for the same files. Required with
	// EnumerateChangedFn: sessions imported by another version are all read
	// again.
	ParserVersion string
	// FingerprintFn returns a cheap digest of everything EnumerateFn reads.
	// When it matches the digest recorded after the source's last complete
	// import, an unforced sync skips the source without enumerating it.
	FingerprintFn func() (string, error)
}

// DefaultSources returns the standard import sources. Local optional providers
// are included when their data exists. Rovo and Amp require explicit opt-in.
// Background sync excludes remote sources even when enabled in config.toml.
func DefaultSources(allowRemote bool) []Source {
	home, err := os.UserHomeDir()
	if err != nil {
		return []Source{}
	}

	var sources []Source

	// Each file-based provider is gated on its directories like every other
	// provider, so a machine that only runs OpenCode or Codex can still sync.
	// The default directory is listed first, so a configured directory that
	// leads to the same place keeps the path its sessions were imported from.
	if dirs := ccsessions.ProjectDirs(); len(dirs) > 0 {
		sources = append(sources, Source{
			Path:          dirs[0],
			ExtraPaths:    dirs[1:],
			ParseFn:       ccsessions.ParseFile,
			ParseTailFn:   ccsessions.ParseFileTail,
			Provider:      "claude",
			SkipSubagents: true,
			EntrypointFn:  ccsessions.ReadEntrypoint,
		})
	}

	if dirs := codexsessions.SessionDirs(); len(dirs) > 0 {
		sources = append(sources, Source{
			Path:          dirs[0],
			ExtraPaths:    dirs[1:],
			ParseFn:       codexsessions.ParseFile,
			Provider:      "codex",
			SkipSubagents: false,
			ResumeViaFn:   codexsessions.ReadResumeVia,
			EntrypointFn:  codexsessions.ReadEntrypoint,
			// Every rollout's session_meta names its source.
			EntrypointAlwaysRecorded: true,
		})
	}

	copilotStateDir := copilotsessions.DefaultStateDir()
	if copilotStateDir != "" {
		if _, err := os.Stat(copilotStateDir); err == nil {
			sources = append(sources, Source{
				Path:     copilotStateDir,
				Provider: "copilot",
				EnumerateFn: func() ([]*ccsessions.ParsedSession, error) {
					return copilotsessions.ParseAll(copilotStateDir)
				},
			})
		}
	}

	for _, dbPath := range opencodesessions.DefaultDBPaths() {
		path := dbPath
		sources = append(sources, Source{
			Path:     path,
			Provider: opencodesessions.Provider,
			Optional: true,
			EnumerateFn: func() ([]*ccsessions.ParsedSession, error) {
				return opencodesessions.ParseAll(path)
			},
		})
	}

	if dirs := pisessions.SessionDirs(); len(dirs) > 0 {
		sources = append(sources, Source{
			Path:          dirs[0],
			ExtraPaths:    dirs[1:],
			ParseFn:       pisessions.ParseFile,
			Provider:      pisessions.Provider,
			SkipSubagents: false,
		})
	}

	for _, antigravityRoot := range antigravitysessions.DefaultRoots() {
		if _, err := os.Stat(filepath.Join(antigravityRoot.Path, "brain")); err == nil {
			root := antigravityRoot
			sources = append(sources, Source{
				Path:     root.Path,
				Provider: root.Provider,
				EnumerateFn: func() ([]*ccsessions.ParsedSession, error) {
					return antigravitysessions.ParseAll(root.Path)
				},
				EnumerateChangedFn: func(unchanged func(string, int64, time.Time) bool) ([]*ccsessions.ParsedSession, error) {
					return antigravitysessions.ParseChanged(root.Path, unchanged)
				},
				ParserVersion: antigravitysessions.ParserVersion,
				FingerprintFn: func() (string, error) {
					return antigravitysessions.Fingerprint(root.Path)
				},
			})
		}
	}

	// Read the current opt-ins on each pass, including in long-running MCP servers.
	cfg, err := config.Load()
	if err != nil {
		return sources
	}
	if cfg.RovoEnabled {
		dir := filepath.Join(home, ".rovo", "sessions")
		if info, err := os.Lstat(dir); err == nil && info.IsDir() {
			sources = append(sources, Source{
				Path:     dir,
				Provider: rovosessions.Provider,
				Optional: true,
				EnumerateFn: func() ([]*ccsessions.ParsedSession, error) {
					return rovosessions.ParseAll(dir)
				},
			})
		}
	}

	if allowRemote && cfg.AmpEnabled {
		if _, err := exec.LookPath("amp"); err != nil {
			return sources
		}
		client := newAmpClient()
		sources = append(sources, Source{
			Path:     "authenticated Amp account",
			Provider: ampProvider,
			Optional: true,
			Remote: &RemoteSource{
				List: func(ctx context.Context) ([]RemoteSessionRef, error) {
					return client.listThreads(ctx)
				},
				Fetch: func(ctx context.Context, ref RemoteSessionRef) (*ccsessions.ParsedSession, error) {
					return client.exportThread(ctx, ref.ImportID)
				},
			},
		})
	}

	return sources
}

// PreparedSource bundles a source's total unit-of-work count with the action
// that imports it. Computing the count and choosing the import strategy
// (walk a directory vs enumerate sessions) is business logic shared by every
// interface, so it lives here rather than being re-derived in the CLI and TUI.
type PreparedSource struct {
	Provider string
	Path     string
	// ExtraPaths are the source's further directories (see Source.ExtraPaths).
	ExtraPaths []string
	Total      int
	Warning    error
	// Unchanged reports that the source's fingerprint matches its last
	// complete import, so there is nothing to import and Total is 0.
	Unchanged bool
	run       func(context.Context, ProgressCallback) (ImportResult, error)
}

// Run imports the prepared source, reporting per-unit outcomes.
func (p PreparedSource) Run(ctx context.Context, progress ProgressCallback) (ImportResult, error) {
	return p.run(ctx, progress)
}

// PrepareSource resolves a Source into its work count and import action.
// PrepareSource lists what src has to import. force re-imports every session
// whether or not it changed, and reads a fingerprinted source even when its
// fingerprint matches.
func (i *Importer) PrepareSource(ctx context.Context, src Source, force bool) (PreparedSource, error) {
	if err := ctx.Err(); err != nil {
		return PreparedSource{}, err
	}
	if src.Remote != nil {
		// Remote clients bound each network command. The caller (normally
		// SyncSources) controls the source-wide lifetime.
		refs, err := src.Remote.List(ctx)
		if err != nil {
			// A source-wide deadline is an expected degraded outcome for an
			// optional remote provider. Parent cancellation is still propagated
			// by SyncSources after the callback returns.
			if src.Optional && errors.Is(err, context.DeadlineExceeded) {
				return skippedPreparedSource(src, err), nil
			}
			if ctxErr := ctx.Err(); ctxErr != nil {
				return PreparedSource{}, ctxErr
			}
			if src.Optional {
				return skippedPreparedSource(src, err), nil
			}
			return PreparedSource{}, err
		}
		return PreparedSource{
			Provider: src.Provider,
			Path:     src.Path,
			Total:    len(refs),
			run: func(ctx context.Context, progress ProgressCallback) (ImportResult, error) {
				result, err := i.ImportRemote(ctx, refs, src.Remote.Fetch, progress, force, src.Provider)
				if src.Optional && errors.Is(err, context.DeadlineExceeded) {
					return result, nil
				}
				return result, err
			},
		}, nil
	}

	if src.EnumerateFn != nil {
		// The fingerprint is taken before enumerating, so a change made while
		// enumerating shows up as a mismatch on the next sync.
		fingerprint := i.sourceFingerprint(src)
		if fingerprint != "" && !force {
			recorded, err := i.db.SourceFingerprint(src.Provider, src.Path)
			if err != nil {
				return PreparedSource{}, fmt.Errorf("read %s fingerprint: %w", src.Provider, err)
			}
			if recorded == fingerprint {
				return unchangedPreparedSource(src), nil
			}
		}
		// A source with one file per session reads only the files that
		// changed, once a complete import by this parser version vouches for
		// what is stored.
		changedOnly := false
		if src.EnumerateChangedFn != nil && src.ParserVersion != "" && !force {
			recorded, err := i.db.SourceFingerprint(src.Provider, parserVersionKey(src.Path))
			if err != nil {
				return PreparedSource{}, fmt.Errorf("read %s parser version: %w", src.Provider, err)
			}
			changedOnly = recorded == src.ParserVersion
		}
		var sessions []*ccsessions.ParsedSession
		var err error
		if changedOnly {
			var stats map[string]fileStat
			stats, err = i.sessionFileStats(src.Provider)
			if err != nil {
				return PreparedSource{}, err
			}
			sessions, err = src.EnumerateChangedFn(func(importID string, size int64, mtime time.Time) bool {
				stat, ok := stats[importID]
				return ok && sameFileStat(stat.size, stat.mtime, size, mtime)
			})
		} else {
			sessions, err = src.EnumerateFn()
		}
		if err != nil {
			if ctx.Err() != nil {
				return PreparedSource{}, ctx.Err()
			}
			if src.Optional {
				return skippedPreparedSource(src, err), nil
			}
			return PreparedSource{}, err
		}
		return PreparedSource{
			Provider: src.Provider,
			Path:     src.Path,
			Total:    len(sessions),
			run: func(ctx context.Context, progress ProgressCallback) (ImportResult, error) {
				if err := ctx.Err(); err != nil {
					return ImportResult{}, err
				}
				result, err := i.importEnumerated(ctx, sessions, progress, force, src.Provider, src.EnumerateChangedFn != nil)
				// Only a complete import vouches for the fingerprint: a failed
				// or deferred session must be read again next time.
				complete := err == nil && len(result.Failures) == 0 && len(result.Deferred) == 0
				if complete && fingerprint != "" {
					if err := i.db.SetSourceFingerprint(src.Provider, src.Path, fingerprint); err != nil {
						return result, fmt.Errorf("record %s fingerprint: %w", src.Provider, err)
					}
				}
				// A complete import of every session (not a changed-only
				// one, which already rests on this record) vouches that
				// what is stored came from this parser version.
				if complete && !changedOnly && src.EnumerateChangedFn != nil && src.ParserVersion != "" {
					if err := i.db.SetSourceFingerprint(src.Provider, parserVersionKey(src.Path), src.ParserVersion); err != nil {
						return result, fmt.Errorf("record %s parser version: %w", src.Provider, err)
					}
				}
				return result, err
			},
		}, nil
	}

	files, err := sourceFiles(src.dirs(), src.SkipSubagents, src.Provider)
	if err != nil {
		if ctx.Err() != nil {
			return PreparedSource{}, ctx.Err()
		}
		if src.Optional {
			return skippedPreparedSource(src, err), nil
		}
		return PreparedSource{}, err
	}
	return PreparedSource{
		Provider:   src.Provider,
		Path:       src.Path,
		ExtraPaths: src.ExtraPaths,
		Total:      len(files),
		run: func(ctx context.Context, progress ProgressCallback) (ImportResult, error) {
			if err := ctx.Err(); err != nil {
				return ImportResult{}, err
			}
			result, err := i.importFiles(ctx, files, "", progress, force, src.ParseFn, src.ParseTailFn, src.Provider)
			if err != nil {
				return result, err
			}
			if src.ResumeViaFn != nil {
				if err := i.BackfillResumeVia(ctx, src); err != nil {
					return result, err
				}
			}
			if src.EntrypointFn != nil {
				if err := i.BackfillEntrypoint(ctx, src); err != nil {
					return result, err
				}
			}
			return result, nil
		},
	}, nil
}

// parserVersionKey is the source_fingerprints path under which the parser
// version of a source's last complete import of every session is recorded,
// next to the source's own fingerprint.
func parserVersionKey(path string) string {
	return path + "#parser-version"
}

func skippedPreparedSource(src Source, warning error) PreparedSource {
	return PreparedSource{
		Provider: src.Provider,
		Path:     src.Path,
		Warning:  warning,
		run: func(context.Context, ProgressCallback) (ImportResult, error) {
			return ImportResult{}, nil
		},
	}
}

func unchangedPreparedSource(src Source) PreparedSource {
	return PreparedSource{
		Provider:  src.Provider,
		Path:      src.Path,
		Unchanged: true,
		run: func(context.Context, ProgressCallback) (ImportResult, error) {
			return ImportResult{}, nil
		},
	}
}

// sourceFingerprint returns src's current fingerprint, or "" when it has none
// or it cannot be computed; either way the source is enumerated as usual.
func (i *Importer) sourceFingerprint(src Source) string {
	if src.FingerprintFn == nil {
		return ""
	}
	fingerprint, err := src.FingerprintFn()
	if err != nil {
		return ""
	}
	return fingerprint
}

// SyncSources runs local sources first, then gives each remote source its own
// total budget. A zero timeout disables the remote budget. The callback owns
// source preparation, import, and interface-specific reporting.
func SyncSources(ctx context.Context, sources []Source, remoteTimeout time.Duration, syncSource func(context.Context, Source) error) error {
	if remoteTimeout < 0 {
		return errors.New("remote sync timeout must not be negative")
	}
	for _, remote := range []bool{false, true} {
		for _, src := range sources {
			if (src.Remote != nil) != remote {
				continue
			}
			if err := ctx.Err(); err != nil {
				return err
			}

			sourceCtx := ctx
			cancel := func() {}
			if remote && remoteTimeout > 0 {
				sourceCtx, cancel = context.WithTimeout(ctx, remoteTimeout)
			}
			err := syncSource(sourceCtx, src)
			cancel()
			if err != nil {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
		}
	}
	return nil
}

// CountJSONLFiles counts plain JSONL files using the importer's exclusions.
func CountJSONLFiles(dirPath string, skipSubagents bool) (int, error) {
	files, err := sessionFiles(dirPath, skipSubagents, "")
	return len(files), err
}

// SyncAll imports all supplied sources for background consumers and aggregates
// individual failures for the interface to report. Sources are read at the
// same time: most of a routine sync is listing files and checking whether
// they changed, and the database takes one source's writes at a time. A
// source that fails does not stop the others; only the end of ctx does.
// Callers that can serve cached data should treat the returned error as a
// degraded refresh, not a failed query.
func (i *Importer) SyncAll(ctx context.Context, sources []Source, force bool) error {
	failures := make([]error, len(sources))
	var wg sync.WaitGroup
	for n, src := range sources {
		wg.Add(1)
		go func() {
			defer wg.Done()
			failures[n] = i.syncSource(ctx, src, force)
		}()
	}
	wg.Wait()
	err := errors.Join(failures...)
	if ctxErr := ctx.Err(); ctxErr != nil && !errors.Is(err, ctxErr) {
		err = errors.Join(err, ctxErr)
	}
	return err
}

func (i *Importer) syncSource(ctx context.Context, src Source, force bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	prepared, err := i.PrepareSource(ctx, src, force)
	if err != nil {
		return fmt.Errorf("%s sync failed: %w", src.Provider, err)
	}
	if prepared.Warning != nil {
		return fmt.Errorf("%s sync skipped: %w", prepared.Provider, prepared.Warning)
	}
	result, runErr := prepared.Run(ctx, nil)
	var failures []error
	for _, failure := range result.Failures {
		failures = append(failures, fmt.Errorf("%s %s: %w", src.Provider, failure.ID, failure.Err))
	}
	if len(result.Deferred) > 0 {
		failures = append(failures, fmt.Errorf("%s sync incomplete: %d sessions deferred (%s)", src.Provider, len(result.Deferred), summarizeIDs(result.Deferred, 5)))
	}
	if runErr != nil {
		failures = append(failures, fmt.Errorf("%s sync failed: %w", src.Provider, runErr))
	}
	return errors.Join(failures...)
}

// SyncSession imports one stored session's file, without looking at any other
// session, so a read of that session is current at little cost. It reports
// false when the session has no file of its own to read (an enumerated or
// remote provider, or a file that is gone); only a sync of its source, if
// anything, can then refresh it.
func (i *Importer) SyncSession(ctx context.Context, sources []Source, sessionID, provider string) (bool, error) {
	for _, src := range sources {
		if src.Provider != provider || src.ParseFn == nil {
			continue
		}
		file, err := src.sessionFile(sessionID)
		if err != nil {
			return false, err
		}
		if file == "" {
			return false, nil
		}
		result, err := i.importFiles(ctx, []string{file}, sessionID, nil, false, src.ParseFn, src.ParseTailFn, provider)
		if err != nil {
			return false, err
		}
		if len(result.Failures) > 0 {
			return false, result.Failures[0].Err
		}
		return true, nil
	}
	return false, nil
}

func summarizeIDs(ids []string, limit int) string {
	if len(ids) <= limit {
		return strings.Join(ids, ", ")
	}
	return fmt.Sprintf("%s, and %d more", strings.Join(ids[:limit], ", "), len(ids)-limit)
}

// BackfillResumeVia records resume_via for src's sessions imported before the
// column existed (NULL rows), reading each file through src.ResumeViaFn
// instead of re-importing it. With no NULL rows it does not touch the
// filesystem. A row whose file is gone is recorded as "" so it is not looked
// up again; a file that fails to read stays NULL and is reported after the
// rest are recorded. Progress commits per batch, so a cancelled run resumes
// where it stopped on the next sync.
func (i *Importer) BackfillResumeVia(ctx context.Context, src Source) error {
	return i.backfillColumn(ctx, src, "resume_via", src.ResumeViaFn, false)
}

// BackfillEntrypoint records entrypoint for src's sessions imported before
// the column existed (NULL rows), reading each file through src.EntrypointFn
// instead of re-importing it. It follows the same rules as BackfillResumeVia.
// When src.EntrypointAlwaysRecorded, it also reads again the "" rows whose
// file still exists, and leaves "" rows whose file is gone untouched.
func (i *Importer) BackfillEntrypoint(ctx context.Context, src Source) error {
	return i.backfillColumn(ctx, src, "entrypoint", func(path string) (string, error) {
		return src.EntrypointFn(ctx, path)
	}, src.EntrypointAlwaysRecorded)
}

// backfillColumn fills the sessions column named column, for src's rows where
// it is NULL, with read(path) of each session's file. With rereadBlank it also
// fills rows where it is "" and the session's file exists. column is always a
// constant from this package, never user input.
func (i *Importer) backfillColumn(ctx context.Context, src Source, column string, read func(path string) (string, error), rereadBlank bool) error {
	condition := column + ` IS NULL`
	if rereadBlank {
		condition = `(` + column + ` IS NULL OR ` + column + ` = '')`
	}
	rows, err := i.db.Query(`SELECT session_id, `+column+` IS NULL FROM sessions WHERE provider = ? AND `+condition, src.Provider)
	if err != nil {
		return fmt.Errorf("load sessions missing %s: %w", column, err)
	}
	// pending maps each session to whether its column is NULL (never read).
	pending := make(map[string]bool)
	for rows.Next() {
		var id string
		var unread bool
		if err := rows.Scan(&id, &unread); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan session missing %s: %w", column, err)
		}
		pending[id] = unread
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("load sessions missing %s: %w", column, err)
	}
	if len(pending) == 0 {
		return nil
	}

	paths := make(map[string]string, len(pending))
	files, err := sourceFiles(src.dirs(), src.SkipSubagents, src.Provider)
	for _, path := range files {
		id := sessionFileID(path, src.Provider)
		if _, ok := pending[id]; ok {
			paths[id] = path
		}
	}
	if err != nil {
		return fmt.Errorf("walk %s: %w", strings.Join(src.dirs(), ", "), err)
	}
	// A "" row whose file is gone was recorded that way on purpose.
	for id, unread := range pending {
		if _, found := paths[id]; !found && !unread {
			delete(pending, id)
		}
	}

	const batchSize = 500
	ids := make([]string, 0, len(pending))
	for id := range pending {
		ids = append(ids, id)
	}
	var readErrs []error
	for start := 0; start < len(ids); start += batchSize {
		end := min(start+batchSize, len(ids))
		if err := i.backfillColumnBatch(ctx, column, read, ids[start:end], paths, &readErrs); err != nil {
			return err
		}
	}
	return errors.Join(readErrs...)
}

func (i *Importer) backfillColumnBatch(ctx context.Context, column string, read func(path string) (string, error), ids []string, paths map[string]string, readErrs *[]error) error {
	tx, err := i.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			// Keep the rows already read; the next sync picks up the rest.
			if commitErr := tx.Commit(); commitErr != nil {
				return commitErr
			}
			return err
		}
		value := ""
		if path, ok := paths[id]; ok {
			if value, err = read(path); errors.Is(err, fs.ErrNotExist) {
				value = "" // listed but unopenable, e.g. a dangling symlink
			} else if err != nil {
				*readErrs = append(*readErrs, fmt.Errorf("read %s for %s: %w", column, id, err))
				continue
			}
		}
		if _, err := tx.Exec(`UPDATE sessions SET `+column+` = ? WHERE session_id = ?`, value, id); err != nil {
			return fmt.Errorf("record %s for %s: %w", column, id, err)
		}
	}
	return tx.Commit()
}
