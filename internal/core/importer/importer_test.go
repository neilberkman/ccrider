package importer

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/neilberkman/ccrider/internal/core/config"
	"github.com/neilberkman/ccrider/internal/core/db"
	"github.com/neilberkman/ccrider/internal/core/search"
	"github.com/neilberkman/ccrider/internal/core/session"
	"github.com/neilberkman/ccrider/pkg/antigravitysessions"
	"github.com/neilberkman/ccrider/pkg/ccsessions"
	"github.com/neilberkman/ccrider/pkg/codexsessions"
	"github.com/neilberkman/ccrider/pkg/pisessions"
)

func TestProgressReporterFinishReportsImportedCount(t *testing.T) {
	var output bytes.Buffer
	progress := NewProgressReporter(&output, 5, false)
	progress.Update("first", "")
	progress.Update("second", "")
	progress.Finish()

	if got := output.String(); !strings.Contains(got, "Completed: Imported 2 sessions") {
		t.Fatalf("progress output = %q, want imported count", got)
	}
}

func TestPrepareSourceOptionalEnumerateErrorSkips(t *testing.T) {
	boom := errors.New("schema changed")
	imp := New(nil)

	prepared, err := imp.PrepareSource(context.Background(), Source{
		Path:     "/tmp/opencode.db",
		Provider: "opencode",
		Optional: true,
		EnumerateFn: func() ([]*ccsessions.ParsedSession, error) {
			return nil, boom
		},
	}, false)
	if err != nil {
		t.Fatalf("PrepareSource() error = %v, want nil", err)
	}
	if prepared.Provider != "opencode" {
		t.Fatalf("Provider = %q, want opencode", prepared.Provider)
	}
	if !errors.Is(prepared.Warning, boom) {
		t.Fatalf("Warning = %v, want %v", prepared.Warning, boom)
	}
	if prepared.Total != 0 {
		t.Fatalf("Total = %d, want 0", prepared.Total)
	}
	if result, err := prepared.Run(context.Background(), nil); err != nil || result.Skipped != 0 {
		t.Fatalf("Run() = (%+v, %v), want no skipped sessions", result, err)
	}
}

func TestPrepareSourceEnumerateErrorFatalByDefault(t *testing.T) {
	boom := errors.New("schema changed")
	imp := New(nil)

	_, err := imp.PrepareSource(context.Background(), Source{
		Path:     "/tmp/copilot",
		Provider: "copilot",
		EnumerateFn: func() ([]*ccsessions.ParsedSession, error) {
			return nil, boom
		},
	}, false)
	if !errors.Is(err, boom) {
		t.Fatalf("PrepareSource() error = %v, want %v", err, boom)
	}
}

func TestPrepareSourceDoesNotSwallowCancellationForOptionalSource(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	imp := New(nil)

	_, err := imp.PrepareSource(ctx, Source{
		Path:     "/tmp/opencode.db",
		Provider: "opencode",
		Optional: true,
		EnumerateFn: func() ([]*ccsessions.ParsedSession, error) {
			cancel()
			return nil, errors.New("enumeration interrupted")
		},
	}, false)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("PrepareSource() error = %v, want context cancellation", err)
	}
}

func TestPrepareSourceOptionalRemoteErrorSkips(t *testing.T) {
	boom := errors.New("Amp is offline")
	imp := New(nil)
	prepared, err := imp.PrepareSource(context.Background(), Source{
		Path:     "authenticated Amp account",
		Provider: "amp",
		Optional: true,
		Remote: &RemoteSource{
			List: func(context.Context) ([]RemoteSessionRef, error) { return nil, boom },
		},
	}, false)
	if err != nil {
		t.Fatalf("PrepareSource() error = %v, want nil", err)
	}
	if !errors.Is(prepared.Warning, boom) {
		t.Fatalf("Warning = %v, want %v", prepared.Warning, boom)
	}
	if result, err := prepared.Run(context.Background(), nil); err != nil || result.Skipped != 0 {
		t.Fatalf("Run() = (%+v, %v), want no skipped sessions", result, err)
	}
}

func TestDefaultSourcesIncludesAmpWhenCLIExists(t *testing.T) {
	home := t.TempDir()
	binDir := t.TempDir()
	t.Setenv("HOME", home)
	clearProviderDirEnv(t)
	t.Setenv("PATH", binDir)
	if err := os.WriteFile(filepath.Join(binDir, "amp"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := config.Save(&config.Config{AmpEnabled: true}); err != nil {
		t.Fatal(err)
	}
	for _, source := range DefaultSources(false) {
		if source.Provider == ampProvider {
			t.Fatal("background sync included Amp")
		}
	}
	for _, source := range DefaultSources(true) {
		if source.Provider == "amp" {
			if source.Remote == nil || source.Remote.List == nil || source.Remote.Fetch == nil {
				t.Fatal("Amp source must use remote list/fetch import")
			}
			if !source.Optional {
				t.Fatal("Amp source must be optional when offline or unauthenticated")
			}
			return
		}
	}
	t.Fatal("DefaultSources() did not include Amp")
}

func TestDefaultSourcesOmitsAmpUntilEnabled(t *testing.T) {
	binDir := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	clearProviderDirEnv(t)
	t.Setenv("PATH", binDir)
	if err := os.WriteFile(filepath.Join(binDir, "amp"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, source := range DefaultSources(true) {
		if source.Provider == ampProvider {
			t.Fatal("sync included Amp without opt-in")
		}
	}
}

func TestSyncSourcesRunsLocalsFirstAndBudgetsEachRemote(t *testing.T) {
	remoteTimeout := time.Second
	sources := []Source{
		{Provider: "remote-one", Remote: &RemoteSource{}},
		{Provider: "local"},
		{Provider: "remote-two", Remote: &RemoteSource{}},
	}
	var order []string
	var remoteDeadlines []time.Time

	err := SyncSources(context.Background(), sources, remoteTimeout, func(ctx context.Context, src Source) error {
		order = append(order, src.Provider)
		deadline, hasDeadline := ctx.Deadline()
		if src.Remote == nil {
			if hasDeadline {
				t.Fatalf("local source received remote deadline %v", deadline)
			}
			return nil
		}
		if !hasDeadline {
			t.Fatalf("remote source %s has no deadline", src.Provider)
		}
		if remaining := time.Until(deadline); remaining <= 0 || remaining > remoteTimeout {
			t.Fatalf("remote source %s deadline has remaining budget %v, want (0, %v]", src.Provider, remaining, remoteTimeout)
		}
		remoteDeadlines = append(remoteDeadlines, deadline)
		if src.Provider == "remote-one" {
			time.Sleep(10 * time.Millisecond)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"local", "remote-one", "remote-two"}; !reflect.DeepEqual(order, want) {
		t.Fatalf("source order = %v, want %v", order, want)
	}
	if len(remoteDeadlines) != 2 || !remoteDeadlines[1].After(remoteDeadlines[0]) {
		t.Fatalf("remote deadlines = %v, want a fresh budget for each remote source", remoteDeadlines)
	}
}

func TestSyncSourcesZeroDisablesRemoteTimeout(t *testing.T) {
	err := SyncSources(context.Background(), []Source{{Provider: "remote", Remote: &RemoteSource{}}}, 0, func(ctx context.Context, _ Source) error {
		if deadline, ok := ctx.Deadline(); ok {
			t.Fatalf("zero timeout added remote deadline %v", deadline)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestSyncSourcesOptionalRemoteListDeadlineWarnsAndContinues(t *testing.T) {
	imp := New(nil)
	continued := false
	var warning error
	sources := []Source{
		{
			Provider: "optional",
			Optional: true,
			Remote: &RemoteSource{List: func(ctx context.Context) ([]RemoteSessionRef, error) {
				<-ctx.Done()
				return nil, ctx.Err()
			}},
		},
		{
			Provider: "later",
			Remote: &RemoteSource{List: func(context.Context) ([]RemoteSessionRef, error) {
				continued = true
				return nil, nil
			}},
		},
	}

	err := SyncSources(context.Background(), sources, 10*time.Millisecond, func(ctx context.Context, src Source) error {
		prepared, err := imp.PrepareSource(ctx, src, false)
		if err != nil {
			return err
		}
		if prepared.Warning != nil {
			warning = prepared.Warning
		}
		return nil
	})
	if err != nil {
		t.Fatalf("SyncSources() error = %v, want degraded optional timeout", err)
	}
	if !errors.Is(warning, context.DeadlineExceeded) {
		t.Fatalf("warning = %v, want optional source deadline", warning)
	}
	if !continued {
		t.Fatal("later remote source did not run after optional list timeout")
	}
}

func TestSyncSourcesPropagatesParentDeadlineDuringOptionalRemoteList(t *testing.T) {
	imp := New(nil)
	continued := false
	sources := []Source{
		{
			Provider: "optional",
			Optional: true,
			Remote: &RemoteSource{List: func(ctx context.Context) ([]RemoteSessionRef, error) {
				<-ctx.Done()
				return nil, ctx.Err()
			}},
		},
		{
			Provider: "later",
			Remote: &RemoteSource{List: func(context.Context) ([]RemoteSessionRef, error) {
				continued = true
				return nil, nil
			}},
		},
	}
	parent, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()

	err := SyncSources(parent, sources, time.Second, func(ctx context.Context, src Source) error {
		_, err := imp.PrepareSource(ctx, src, false)
		return err
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("SyncSources() error = %v, want parent deadline", err)
	}
	if continued {
		t.Fatal("later remote source ran after parent deadline")
	}
}

func TestSyncSourcesChecksCancellationBeforeStartingNextSource(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var visited []string
	err := SyncSources(ctx, []Source{{Provider: "first"}, {Provider: "second"}}, DefaultRemoteSyncTimeout, func(_ context.Context, src Source) error {
		visited = append(visited, src.Provider)
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("SyncSources() error = %v, want context cancellation", err)
	}
	if want := []string{"first"}; !reflect.DeepEqual(visited, want) {
		t.Fatalf("visited sources = %v, want %v", visited, want)
	}
}

type unitProgress struct{ current int }

func (p *unitProgress) Update(string, string) { p.current++ }
func (p *unitProgress) Skip()                 { p.current++ }
func (*unitProgress) Finish()                 {}

type cancelOnUpdateProgress struct{ cancel context.CancelFunc }

func (p *cancelOnUpdateProgress) Update(string, string) { p.cancel() }
func (*cancelOnUpdateProgress) Skip()                   {}
func (*cancelOnUpdateProgress) Finish()                 {}

func TestPreparedRemoteProgressIncludesFailures(t *testing.T) {
	database, err := db.New(filepath.Join(t.TempDir(), "progress.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	stamp := time.Now().UTC()
	source := Source{Provider: ampProvider, Remote: &RemoteSource{
		List: func(context.Context) ([]RemoteSessionRef, error) {
			return []RemoteSessionRef{{ImportID: "ok", Revision: "1"}, {ImportID: "bad", Revision: "1"}}, nil
		},
		Fetch: func(_ context.Context, ref RemoteSessionRef) (*ccsessions.ParsedSession, error) {
			if ref.ImportID == "bad" {
				return nil, errors.New("export failed")
			}
			return &ccsessions.ParsedSession{SessionID: ref.ImportID, ProjectPath: "/tmp", FileMtime: stamp, Messages: []ccsessions.ParsedMessage{{UUID: "one", Type: "user", Sender: "human", TextContent: "hello", Timestamp: stamp}}}, nil
		},
	}}
	prepared, err := New(database).PrepareSource(context.Background(), source, false)
	if err != nil {
		t.Fatal(err)
	}
	progress := &unitProgress{}
	result, err := prepared.Run(context.Background(), progress)
	if err != nil {
		t.Fatal(err)
	}
	if result.Imported != 1 || len(result.Failures) != 1 || progress.current != 2 {
		t.Fatalf("result = %+v, progress = %d; want one import, one failure, 2/2", result, progress.current)
	}
}

func TestPreparedRemoteUsesCallerControlledLifetime(t *testing.T) {
	database, err := db.New(filepath.Join(t.TempDir(), "caller-lifetime.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()

	assertNoDeadline := func(ctx context.Context) {
		t.Helper()
		if deadline, ok := ctx.Deadline(); ok {
			t.Fatalf("remote context has internal deadline %v; want caller-controlled lifetime", deadline)
		}
	}
	stamp := time.Now().UTC()
	source := Source{Provider: ampProvider, Remote: &RemoteSource{
		List: func(ctx context.Context) ([]RemoteSessionRef, error) {
			assertNoDeadline(ctx)
			return []RemoteSessionRef{{ImportID: "one", Revision: "1"}}, nil
		},
		Fetch: func(ctx context.Context, ref RemoteSessionRef) (*ccsessions.ParsedSession, error) {
			assertNoDeadline(ctx)
			return &ccsessions.ParsedSession{
				SessionID: ref.ImportID, ProjectPath: "/tmp", FileMtime: stamp,
				Messages: []ccsessions.ParsedMessage{{
					UUID: "caller-lifetime-message", Type: "user", Sender: "human", TextContent: "hello", Timestamp: stamp,
				}},
			}, nil
		},
	}}

	prepared, err := New(database).PrepareSource(context.Background(), source, false)
	if err != nil {
		t.Fatal(err)
	}
	result, err := prepared.Run(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.Imported != 1 {
		t.Fatalf("result = %+v, want one import", result)
	}
}

func TestPreparedOptionalRemoteTimeoutKeepsPartialImport(t *testing.T) {
	database, err := db.New(filepath.Join(t.TempDir(), "partial-timeout.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()

	stamp := time.Now().UTC()
	source := Source{Provider: ampProvider, Optional: true, Remote: &RemoteSource{
		List: func(context.Context) ([]RemoteSessionRef, error) {
			return []RemoteSessionRef{
				{ImportID: "imported", Revision: "1"},
				{ImportID: "timed-out", Revision: "1"},
				{ImportID: "not-attempted", Revision: "1"},
			}, nil
		},
		Fetch: func(ctx context.Context, ref RemoteSessionRef) (*ccsessions.ParsedSession, error) {
			if ref.ImportID == "timed-out" {
				<-ctx.Done()
				return nil, ctx.Err()
			}
			return &ccsessions.ParsedSession{
				SessionID:   ref.ImportID,
				ProjectPath: "/tmp",
				FileMtime:   stamp,
				Messages: []ccsessions.ParsedMessage{{
					UUID: "partial-timeout-message", Type: "user", Sender: "human", TextContent: "hello", Timestamp: stamp,
				}},
			}, nil
		},
	}}

	prepared, err := New(database).PrepareSource(context.Background(), source, false)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	progress := &unitProgress{}
	result, err := prepared.Run(ctx, progress)
	if err != nil {
		t.Fatalf("Run() error = %v, want optional timeout to degrade", err)
	}
	if result.Imported != 1 || !reflect.DeepEqual(result.Deferred, []string{"timed-out", "not-attempted"}) || len(result.Failures) != 0 || progress.current != 3 {
		t.Fatalf("result = %+v, progress = %d; want partial import, two deferred, 3/3", result, progress.current)
	}
	var imported int
	if err := database.QueryRow(`SELECT COUNT(*) FROM sessions WHERE session_id = 'imported'`).Scan(&imported); err != nil {
		t.Fatal(err)
	}
	if imported != 1 {
		t.Fatalf("committed imported sessions = %d, want 1", imported)
	}
}

func TestImportRemoteChildDeadlineIsPerSessionFailure(t *testing.T) {
	database, err := db.New(filepath.Join(t.TempDir(), "child-timeout.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()

	refs := []RemoteSessionRef{{ImportID: "timed-out", Revision: "1"}, {ImportID: "next", Revision: "1"}}
	stamp := time.Now().UTC()
	fetch := func(_ context.Context, ref RemoteSessionRef) (*ccsessions.ParsedSession, error) {
		if ref.ImportID == "timed-out" {
			return nil, fmt.Errorf("command timeout: %w", context.DeadlineExceeded)
		}
		return &ccsessions.ParsedSession{
			SessionID: ref.ImportID, ProjectPath: "/tmp", FileMtime: stamp,
			Messages: []ccsessions.ParsedMessage{{
				UUID: "after-child-timeout", Type: "user", Sender: "human", TextContent: "hello", Timestamp: stamp,
			}},
		}, nil
	}

	result, err := New(database).ImportRemote(context.Background(), refs, fetch, nil, false, ampProvider)
	if err != nil {
		t.Fatal(err)
	}
	if result.Imported != 1 || len(result.Deferred) != 0 || len(result.Failures) != 1 {
		t.Fatalf("result = %+v, want one import and one per-session failure", result)
	}
	if result.Failures[0].ID != "timed-out" || !errors.Is(result.Failures[0].Err, context.DeadlineExceeded) {
		t.Fatalf("failure = %+v, want timed-out deadline", result.Failures[0])
	}
}

func TestImportRemoteDoesNotCommitFetchCompletedAfterCallerDeadline(t *testing.T) {
	database, err := db.New(filepath.Join(t.TempDir(), "late-success.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()

	ctx, cancel := context.WithCancel(context.Background())
	stamp := time.Now().UTC()
	refs := []RemoteSessionRef{{ImportID: "late", Revision: "1"}}
	fetch := func(_ context.Context, ref RemoteSessionRef) (*ccsessions.ParsedSession, error) {
		cancel()
		return &ccsessions.ParsedSession{
			SessionID: ref.ImportID, ProjectPath: "/tmp", FileMtime: stamp,
			Messages: []ccsessions.ParsedMessage{{
				UUID: "late-success", Type: "user", Sender: "human", TextContent: "hello", Timestamp: stamp,
			}},
		}, nil
	}

	result, err := New(database).ImportRemote(ctx, refs, fetch, nil, false, ampProvider)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("ImportRemote() error = %v, want cancellation", err)
	}
	if result.Imported != 0 || !reflect.DeepEqual(result.Deferred, []string{"late"}) || len(result.Failures) != 0 {
		t.Fatalf("result = %+v, want late session deferred", result)
	}
	var count int
	if err := database.QueryRow(`SELECT COUNT(*) FROM sessions WHERE session_id = 'late'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("late session count = %d, want 0", count)
	}
}

func TestImportRemoteCancellationDefersChangedAndSkipsUnchangedSessions(t *testing.T) {
	database, err := db.New(filepath.Join(t.TempDir(), "remote-cancel.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()

	ctx, cancel := context.WithCancel(context.Background())
	stamp := time.Now().UTC()
	imp := New(database)
	unchanged := []RemoteSessionRef{{ImportID: "unchanged", Revision: "1"}}
	if _, err := imp.ImportRemote(context.Background(), unchanged, func(_ context.Context, ref RemoteSessionRef) (*ccsessions.ParsedSession, error) {
		return &ccsessions.ParsedSession{
			SessionID: ref.ImportID, ProjectPath: "/tmp", FileMtime: stamp,
			Messages: []ccsessions.ParsedMessage{{
				UUID: "unchanged-message", Type: "user", Sender: "human", TextContent: "hello", Timestamp: stamp,
			}},
		}, nil
	}, nil, false, ampProvider); err != nil {
		t.Fatal(err)
	}

	refs := []RemoteSessionRef{{ImportID: "imported", Revision: "1"}, {ImportID: "cancel", Revision: "1"}, {ImportID: "unchanged", Revision: "1"}, {ImportID: "untouched", Revision: "1"}}
	fetch := func(_ context.Context, ref RemoteSessionRef) (*ccsessions.ParsedSession, error) {
		if ref.ImportID == "cancel" {
			cancel()
			return nil, context.Canceled
		}
		return &ccsessions.ParsedSession{
			SessionID: ref.ImportID, ProjectPath: "/tmp", FileMtime: stamp,
			Messages: []ccsessions.ParsedMessage{{
				UUID: "remote-cancel-message", Type: "user", Sender: "human", TextContent: "hello", Timestamp: stamp,
			}},
		}, nil
	}
	progress := &unitProgress{}
	result, err := imp.ImportRemote(ctx, refs, fetch, progress, false, ampProvider)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("ImportRemote() error = %v, want context cancellation", err)
	}
	if result.Imported != 1 || result.Skipped != 1 || !reflect.DeepEqual(result.Deferred, []string{"cancel", "untouched"}) || len(result.Failures) != 0 || progress.current != 4 {
		t.Fatalf("result = %+v, progress = %d; want changed sessions deferred and unchanged session skipped", result, progress.current)
	}
}

func TestImportRemoteInterruptionKeepsInvalidRefsAsFailures(t *testing.T) {
	database, err := db.New(filepath.Join(t.TempDir(), "invalid-interrupted-refs.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	refs := []RemoteSessionRef{
		{ImportID: "", Revision: "1"},
		{ImportID: "missing-revision", Revision: ""},
		{ImportID: "retryable", Revision: "1"},
	}
	progress := &unitProgress{}
	result, err := New(database).ImportRemote(ctx, refs, func(context.Context, RemoteSessionRef) (*ccsessions.ParsedSession, error) {
		t.Fatal("fetch called after interruption")
		return nil, nil
	}, progress, false, ampProvider)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("ImportRemote() error = %v, want context cancellation", err)
	}
	if !reflect.DeepEqual(result.Deferred, []string{"retryable"}) || len(result.Failures) != 2 || progress.current != 3 {
		t.Fatalf("result = %+v, progress = %d; want invalid failures and one retryable deferral", result, progress.current)
	}
	if result.Failures[0].ID != "" || result.Failures[1].ID != "missing-revision" {
		t.Fatalf("failures = %+v, want invalid refs classified by ID", result.Failures)
	}
}

func TestImportRemoteCancellationAfterFinalCommitStillSucceeds(t *testing.T) {
	database, err := db.New(filepath.Join(t.TempDir(), "final-commit-cancel.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()

	ctx, cancel := context.WithCancel(context.Background())
	stamp := time.Now().UTC()
	refs := []RemoteSessionRef{{ImportID: "final", Revision: "1"}}
	fetch := func(_ context.Context, ref RemoteSessionRef) (*ccsessions.ParsedSession, error) {
		return &ccsessions.ParsedSession{
			SessionID: ref.ImportID, ProjectPath: "/tmp", FileMtime: stamp,
			Messages: []ccsessions.ParsedMessage{{
				UUID: "final-message", Type: "user", Sender: "human", TextContent: "hello", Timestamp: stamp,
			}},
		}, nil
	}

	result, err := New(database).ImportRemote(ctx, refs, fetch, &cancelOnUpdateProgress{cancel: cancel}, false, ampProvider)
	if err != nil {
		t.Fatalf("ImportRemote() error = %v, want successful completed import", err)
	}
	if result.Imported != 1 || len(result.Deferred) != 0 || len(result.Failures) != 0 {
		t.Fatalf("result = %+v, want final session committed without deferral", result)
	}
}

func TestSyncAllReportsPerSessionFailures(t *testing.T) {
	database, err := db.New(filepath.Join(t.TempDir(), "best-effort.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "bad.jsonl"), []byte("bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	source := Source{
		Path:     dir,
		Provider: "claude",
		ParseFn: func(string) (*ccsessions.ParsedSession, error) {
			return nil, errors.New("unsupported schema version")
		},
	}
	err = New(database).SyncAll(context.Background(), []Source{source}, false)
	if err == nil || !strings.Contains(err.Error(), "unsupported schema version") {
		t.Fatalf("SyncAll() error = %v, want structured session failure", err)
	}
}

func TestSyncAllReportsOptionalPreparationWarningsAndContinues(t *testing.T) {
	database, err := db.New(filepath.Join(t.TempDir(), "optional-warning.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()

	listErr := errors.New("Amp authentication failed")
	continued := false
	sources := []Source{
		{
			Provider: ampProvider,
			Optional: true,
			Remote: &RemoteSource{
				List: func(context.Context) ([]RemoteSessionRef, error) { return nil, listErr },
			},
		},
		{
			Provider: "later",
			Remote: &RemoteSource{
				List: func(context.Context) ([]RemoteSessionRef, error) {
					continued = true
					return nil, nil
				},
			},
		},
	}

	err = New(database).SyncAll(context.Background(), sources, false)
	if !continued {
		t.Fatal("SyncAll() stopped after optional preparation warning")
	}
	if !errors.Is(err, listErr) || !strings.Contains(err.Error(), "amp sync skipped") {
		t.Fatalf("SyncAll() error = %v, want provider-qualified optional warning", err)
	}
}

func TestSyncAllReportsDeferredRemoteSessions(t *testing.T) {
	database, err := db.New(filepath.Join(t.TempDir(), "deferred-sync.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()

	source := Source{Provider: ampProvider, Optional: true, Remote: &RemoteSource{
		List: func(context.Context) ([]RemoteSessionRef, error) {
			return []RemoteSessionRef{{ImportID: "blocked", Revision: "1"}, {ImportID: "pending", Revision: "1"}}, nil
		},
		Fetch: func(ctx context.Context, _ RemoteSessionRef) (*ccsessions.ParsedSession, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()

	err = New(database).SyncAll(ctx, []Source{source}, false)
	if err == nil || !strings.Contains(err.Error(), "2 sessions deferred (blocked, pending)") {
		t.Fatalf("SyncAll() error = %v, want deferred session signal", err)
	}
}

func TestSyncAllReportsCallerDeadlineDuringRemoteList(t *testing.T) {
	database, err := db.New(filepath.Join(t.TempDir(), "list-deadline-sync.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()

	source := Source{Provider: ampProvider, Optional: true, Remote: &RemoteSource{
		List: func(ctx context.Context) ([]RemoteSessionRef, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()

	err = New(database).SyncAll(ctx, []Source{source}, false)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("SyncAll() error = %v, want caller deadline", err)
	}
}

func TestSyncAllPreservesDeferredDetailsWhenNextPreparationFails(t *testing.T) {
	database, err := db.New(filepath.Join(t.TempDir(), "joined-sync-errors.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()

	deferredSource := Source{Provider: ampProvider, Optional: true, Remote: &RemoteSource{
		List: func(context.Context) ([]RemoteSessionRef, error) {
			return []RemoteSessionRef{{ImportID: "pending", Revision: "1"}}, nil
		},
		Fetch: func(ctx context.Context, _ RemoteSessionRef) (*ccsessions.ParsedSession, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}}
	nextSource := Source{Provider: "next", Path: t.TempDir()}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()

	err = New(database).SyncAll(ctx, []Source{deferredSource, nextSource}, false)
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "1 sessions deferred (pending)") {
		t.Fatalf("SyncAll() error = %v, want deferred details joined with caller deadline", err)
	}
}

func TestDefaultSourcesIncludesEachAntigravityStoreThatExists(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	clearProviderDirEnv(t)
	// CLI and desktop stores exist; the IDE store does not.
	for _, dir := range []string{"antigravity-cli", "antigravity"} {
		if err := os.MkdirAll(filepath.Join(home, ".gemini", dir, "brain"), 0755); err != nil {
			t.Fatal(err)
		}
	}

	paths := map[string]string{}
	for _, source := range DefaultSources(false) {
		if !strings.HasPrefix(source.Provider, "antigravity") {
			continue
		}
		if source.EnumerateFn == nil {
			t.Fatalf("%s source must enumerate canonical transcripts", source.Provider)
		}
		paths[source.Provider] = source.Path
	}
	want := map[string]string{
		"antigravity":         filepath.Join(home, ".gemini", "antigravity-cli"),
		"antigravity-desktop": filepath.Join(home, ".gemini", "antigravity"),
	}
	if !reflect.DeepEqual(paths, want) {
		t.Fatalf("Antigravity sources = %v, want %v", paths, want)
	}
}

// Every provider id the importer stores must be registered in the session
// provider table, or its sessions fall back to Claude's resume command.
func TestAntigravityRootProvidersAreRegistered(t *testing.T) {
	registered := session.ProviderNames()
	for _, root := range antigravitysessions.DefaultRoots() {
		if !slices.Contains(registered, root.Provider) {
			t.Errorf("provider %q is not in the session provider table", root.Provider)
		}
	}
}

func TestImportSession(t *testing.T) {
	// Setup test database
	tmpfile, err := os.CreateTemp("", "test-*.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = os.Remove(tmpfile.Name())
	}()
	_ = tmpfile.Close()

	database, err := db.New(tmpfile.Name())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = database.Close()
	}()

	imp := New(database)

	// Parse test session
	session, err := ccsessions.ParseFile("../../../pkg/ccsessions/testdata/sample.jsonl")
	if err != nil {
		t.Fatal(err)
	}

	inode, device, _ := getFileIdentity(session.FilePath)
	hash, err := computeFileHash(session.FilePath)
	if err != nil {
		t.Fatal(err)
	}

	err = imp.ImportSession(session, false, inode, device, hash, "claude")
	if err != nil {
		t.Fatalf("ImportSession() error = %v", err)
	}

	// Verify it was imported
	var count int
	err = database.QueryRow("SELECT COUNT(*) FROM sessions").Scan(&count)
	if err != nil {
		t.Fatal(err)
	}

	if count != 1 {
		t.Errorf("Expected 1 session, got %d", count)
	}

	// Verify messages imported
	err = database.QueryRow("SELECT COUNT(*) FROM messages").Scan(&count)
	if err != nil {
		t.Fatal(err)
	}

	if count != 2 { // 2 messages in sample.jsonl
		t.Errorf("Expected 2 messages, got %d", count)
	}
}

func TestImportSession_ResumedSession(t *testing.T) {
	// Setup test database
	tmpfile, err := os.CreateTemp("", "test-*.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = os.Remove(tmpfile.Name())
	}()
	_ = tmpfile.Close()

	database, err := db.New(tmpfile.Name())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = database.Close()
	}()

	imp := New(database)

	// Import first session
	session1, err := ccsessions.ParseFile("../../../pkg/ccsessions/testdata/sample.jsonl")
	if err != nil {
		t.Fatal(err)
	}

	inode, device, _ := getFileIdentity(session1.FilePath)
	hash, err := computeFileHash(session1.FilePath)
	if err != nil {
		t.Fatal(err)
	}

	err = imp.ImportSession(session1, false, inode, device, hash, "claude")
	if err != nil {
		t.Fatalf("ImportSession() error = %v", err)
	}

	err = imp.ImportSession(session1, false, inode, device, hash, "claude")
	if err != nil {
		t.Fatalf("ImportSession() second import error = %v", err)
	}

	// Should still have only 1 session
	var sessionCount int
	err = database.QueryRow("SELECT COUNT(*) FROM sessions").Scan(&sessionCount)
	if err != nil {
		t.Fatal(err)
	}

	if sessionCount != 1 {
		t.Errorf("Expected 1 session after duplicate import, got %d", sessionCount)
	}

	// Should still have only 2 messages (duplicates ignored)
	var messageCount int
	err = database.QueryRow("SELECT COUNT(*) FROM messages").Scan(&messageCount)
	if err != nil {
		t.Fatal(err)
	}

	if messageCount != 2 {
		t.Errorf("Expected 2 messages after duplicate import, got %d", messageCount)
	}
}

func TestImportSession_AgentSession(t *testing.T) {
	// Setup test database
	tmpfile, err := os.CreateTemp("", "test-*.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = os.Remove(tmpfile.Name())
	}()
	_ = tmpfile.Close()

	database, err := db.New(tmpfile.Name())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = database.Close()
	}()

	imp := New(database)

	// Parse and import agent session
	session, err := ccsessions.ParseFile("../../../pkg/ccsessions/testdata/agent-session.jsonl")
	if err != nil {
		t.Fatal(err)
	}

	inode, device, _ := getFileIdentity(session.FilePath)
	hash, err := computeFileHash(session.FilePath)
	if err != nil {
		t.Fatal(err)
	}

	err = imp.ImportSession(session, false, inode, device, hash, "claude")
	if err != nil {
		t.Fatalf("ImportSession() error = %v", err)
	}

	// Verify session was imported with correct sessionId (not filename)
	var sessionID string
	err = database.QueryRow("SELECT session_id FROM sessions").Scan(&sessionID)
	if err != nil {
		t.Fatal(err)
	}

	if sessionID != "agent-session" {
		t.Errorf("Expected session_id 'agent-session' (filename), got %s", sessionID)
	}
}

func TestImportSession_CodexSession(t *testing.T) {
	tmpfile, err := os.CreateTemp("", "test-*.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Remove(tmpfile.Name()) }()
	_ = tmpfile.Close()

	database, err := db.New(tmpfile.Name())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()

	imp := New(database)

	session, err := codexsessions.ParseFile("../../../pkg/codexsessions/testdata/sample.jsonl")
	if err != nil {
		t.Fatal(err)
	}

	inode, device, _ := getFileIdentity(session.FilePath)
	hash, err := computeFileHash(session.FilePath)
	if err != nil {
		t.Fatal(err)
	}

	err = imp.ImportSession(session, false, inode, device, hash, "codex")
	if err != nil {
		t.Fatalf("ImportSession() error = %v", err)
	}

	// Verify provider is stored correctly
	var provider string
	err = database.QueryRow("SELECT provider FROM sessions").Scan(&provider)
	if err != nil {
		t.Fatal(err)
	}
	if provider != "codex" {
		t.Errorf("Expected provider 'codex', got %q", provider)
	}

	// Verify messages were imported
	var msgCount int
	err = database.QueryRow("SELECT COUNT(*) FROM messages").Scan(&msgCount)
	if err != nil {
		t.Fatal(err)
	}
	if msgCount != 4 {
		t.Errorf("Expected 4 messages, got %d", msgCount)
	}

	// Verify idempotent re-import
	err = imp.ImportSession(session, false, inode, device, hash, "codex")
	if err != nil {
		t.Fatalf("ImportSession() re-import error = %v", err)
	}

	var sessionCount int
	err = database.QueryRow("SELECT COUNT(*) FROM sessions").Scan(&sessionCount)
	if err != nil {
		t.Fatal(err)
	}
	if sessionCount != 1 {
		t.Errorf("Expected 1 session after re-import, got %d", sessionCount)
	}
}

func TestDefaultSourcesIncludesPiWhenSessionDirExists(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	clearProviderDirEnv(t)
	piDir := filepath.Join(home, ".pi", "agent", "sessions")
	if err := os.MkdirAll(piDir, 0755); err != nil {
		t.Fatal(err)
	}

	var found bool
	for _, src := range DefaultSources(false) {
		if src.Provider == pisessions.Provider {
			found = true
			if src.Path != piDir {
				t.Fatalf("Pi source path = %q, want %q", src.Path, piDir)
			}
			if src.ParseFn == nil {
				t.Fatal("Pi source ParseFn is nil")
			}
		}
	}
	if !found {
		t.Fatal("DefaultSources() did not include Pi source")
	}
}

func TestDefaultSourcesOmitsPiWhenSessionDirMissing(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	clearProviderDirEnv(t)

	for _, src := range DefaultSources(false) {
		if src.Provider == pisessions.Provider {
			t.Fatalf("DefaultSources() included Pi source without session dir: %#v", src)
		}
	}
}

func TestImportDirectory_PiSessionSearchable(t *testing.T) {
	tmpfile, err := os.CreateTemp("", "test-pi-*.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Remove(tmpfile.Name()) }()
	_ = tmpfile.Close()

	database, err := db.New(tmpfile.Name())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()

	imp := New(database)
	result, err := imp.ImportDirectory(context.Background(), "../../../pkg/pisessions/testdata", nil, false, false, pisessions.ParseFile, pisessions.Provider)
	if err != nil {
		t.Fatalf("ImportDirectory() error = %v", err)
	}
	if result.Skipped != 0 || result.Imported != 3 || len(result.Failures) != 0 {
		t.Fatalf("ImportDirectory() result = %+v, want 3 imported", result)
	}

	var provider, projectPath, version string
	if err := database.QueryRow(`SELECT provider, project_path FROM sessions WHERE session_id = ?`, "basic").Scan(&provider, &projectPath); err != nil {
		t.Fatal(err)
	}
	if provider != pisessions.Provider {
		t.Fatalf("provider = %q, want %q", provider, pisessions.Provider)
	}
	if projectPath != "/tmp/pi-demo" {
		t.Fatalf("project_path = %q, want /tmp/pi-demo", projectPath)
	}
	if err := database.QueryRow(`
		SELECT COALESCE(m.version, '')
		FROM messages m
		JOIN sessions s ON s.id = m.session_id
		WHERE s.session_id = ? AND m.sender = 'assistant'
		ORDER BY m.sequence
		LIMIT 1
	`, "basic").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != "openai-codex/gpt-5.5" {
		t.Fatalf("version = %q, want openai-codex/gpt-5.5", version)
	}

	results, err := search.SearchWithFilters(database, search.SearchFilters{Query: "frobnicator", Provider: pisessions.Provider})
	if err != nil {
		t.Fatalf("Pi provider search failed: %v", err)
	}
	if len(results) != 1 || results[0].Provider != pisessions.Provider {
		t.Fatalf("Pi provider search returned %#v", results)
	}

	codexResults, err := search.SearchWithFilters(database, search.SearchFilters{Query: "frobnicator", Provider: "codex"})
	if err != nil {
		t.Fatalf("Codex provider search failed: %v", err)
	}
	if len(codexResults) != 0 {
		t.Fatalf("Codex provider search returned Pi results: %#v", codexResults)
	}

	result, err = imp.ImportDirectory(context.Background(), "../../../pkg/pisessions/testdata", nil, false, false, pisessions.ParseFile, pisessions.Provider)
	if err != nil {
		t.Fatalf("ImportDirectory() second run error = %v", err)
	}
	if result.Skipped != 3 || result.Imported != 0 || len(result.Failures) != 0 {
		t.Fatalf("ImportDirectory() second result = %+v, want 3 skipped", result)
	}
}

func TestImportSession_ProviderStoredForClaude(t *testing.T) {
	tmpfile, err := os.CreateTemp("", "test-*.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Remove(tmpfile.Name()) }()
	_ = tmpfile.Close()

	database, err := db.New(tmpfile.Name())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()

	imp := New(database)

	session, err := ccsessions.ParseFile("../../../pkg/ccsessions/testdata/sample.jsonl")
	if err != nil {
		t.Fatal(err)
	}

	inode, device, _ := getFileIdentity(session.FilePath)
	hash, err := computeFileHash(session.FilePath)
	if err != nil {
		t.Fatal(err)
	}

	err = imp.ImportSession(session, false, inode, device, hash, "claude")
	if err != nil {
		t.Fatal(err)
	}

	var provider string
	err = database.QueryRow("SELECT provider FROM sessions").Scan(&provider)
	if err != nil {
		t.Fatal(err)
	}
	if provider != "claude" {
		t.Errorf("Expected provider 'claude', got %q", provider)
	}
}

// TestImportEnumeratedRefreshesEditedText verifies that when an enumerated
// provider (e.g. Copilot) rewrites a message's text in place — same UUID, new
// content — a re-sync updates both the stored text and the FTS index, rather
// than discarding the new text at the ON CONFLICT(uuid) clause.
func TestImportEnumeratedRefreshesEditedText(t *testing.T) {
	tmpfile, err := os.CreateTemp("", "test-edit-*.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Remove(tmpfile.Name()) }()
	_ = tmpfile.Close()

	database, err := db.New(tmpfile.Name())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()

	imp := New(database)

	makeSession := func(text string, mtime time.Time) *ccsessions.ParsedSession {
		return &ccsessions.ParsedSession{
			SessionID: "copilot-session",
			Summary:   "edit test",
			FilePath:  "/tmp/copilot/copilot-session.copilot",
			FileMtime: mtime,
			Messages: []ccsessions.ParsedMessage{{
				UUID:        "msg-stable-uuid",
				Type:        "assistant",
				Sender:      "assistant",
				TextContent: text,
				Timestamp:   mtime,
				Sequence:    1,
			}},
		}
	}

	// Initial import.
	t0 := time.Date(2026, 6, 3, 10, 0, 0, 0, time.UTC)
	if _, err := imp.ImportEnumerated(context.Background(), []*ccsessions.ParsedSession{makeSession("aardvark original", t0)}, nil, false, "copilot"); err != nil {
		t.Fatalf("initial import: %v", err)
	}

	textContent := func() string {
		var got string
		if err := database.QueryRow(`SELECT text_content FROM messages WHERE uuid = ?`, "msg-stable-uuid").Scan(&got); err != nil {
			t.Fatalf("query text: %v", err)
		}
		return got
	}
	ftsMatches := func(term string) int {
		var n int
		if err := database.QueryRow(`SELECT count(*) FROM messages_fts WHERE messages_fts MATCH ?`, term).Scan(&n); err != nil {
			t.Fatalf("query fts %q: %v", term, err)
		}
		return n
	}

	if got := textContent(); got != "aardvark original" {
		t.Fatalf("after initial import text = %q", got)
	}
	if ftsMatches("aardvark") != 1 || ftsMatches("beluga") != 0 {
		t.Fatalf("initial FTS state wrong: aardvark=%d beluga=%d", ftsMatches("aardvark"), ftsMatches("beluga"))
	}

	// Re-import the same UUID with rewritten text and a newer mtime (so the
	// session's change-detection hash differs and the import actually runs).
	t1 := t0.Add(time.Hour)
	if _, err := imp.ImportEnumerated(context.Background(), []*ccsessions.ParsedSession{makeSession("beluga rewritten", t1)}, nil, false, "copilot"); err != nil {
		t.Fatalf("re-import: %v", err)
	}

	if got := textContent(); got != "beluga rewritten" {
		t.Errorf("after re-import text = %q, want %q (edit was discarded)", got, "beluga rewritten")
	}
	if ftsMatches("beluga") != 1 {
		t.Errorf("FTS does not match new text 'beluga' after edit")
	}
	if ftsMatches("aardvark") != 0 {
		t.Errorf("FTS still matches stale text 'aardvark' after edit")
	}
}

func TestEnumeratedSessionHash(t *testing.T) {
	mk := func(mtime time.Time, msgs ...ccsessions.ParsedMessage) *ccsessions.ParsedSession {
		return &ccsessions.ParsedSession{SessionID: "s", FilePath: "/x/s.copilot", FileMtime: mtime, Messages: msgs}
	}
	m := func(uuid, text string) ccsessions.ParsedMessage {
		return ccsessions.ParsedMessage{UUID: uuid, TextContent: text}
	}
	t0 := time.Unix(1000, 0)
	t1 := time.Unix(2000, 0)

	base := enumeratedSessionHash("s", mk(t0, m("a", "hello"), m("b", "world")))

	// Same content, different mtime -> same hash (mtime is no longer an input).
	if h := enumeratedSessionHash("s", mk(t1, m("a", "hello"), m("b", "world"))); h != base {
		t.Errorf("hash changed on mtime-only change: %s vs %s", h, base)
	}
	// Edited text with a different length -> different hash.
	if h := enumeratedSessionHash("s", mk(t0, m("a", "hello!"), m("b", "world"))); h == base {
		t.Error("hash unchanged after a text edit")
	}
	// Same-length in-place edit ("world" -> "WORLD") -> different hash.
	if h := enumeratedSessionHash("s", mk(t0, m("a", "hello"), m("b", "WORLD"))); h == base {
		t.Error("hash unchanged after a same-length text edit")
	}
	// Added message -> different hash.
	if h := enumeratedSessionHash("s", mk(t0, m("a", "hello"), m("b", "world"), m("c", "!"))); h == base {
		t.Error("hash unchanged after adding a message")
	}
	// Changed UUID -> different hash.
	if h := enumeratedSessionHash("s", mk(t0, m("a", "hello"), m("z", "world"))); h == base {
		t.Error("hash unchanged after a uuid change")
	}
}

func TestImportEnumeratedUsesExplicitImportID(t *testing.T) {
	tmpfile, err := os.CreateTemp("", "test-antigravity-*.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Remove(tmpfile.Name()) }()
	_ = tmpfile.Close()

	database, err := db.New(tmpfile.Name())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()

	stamp := time.Date(2026, 7, 10, 20, 0, 0, 0, time.UTC)
	makeSession := func(id, project, text string) *ccsessions.ParsedSession {
		return &ccsessions.ParsedSession{
			SessionID:   id,
			ImportID:    id,
			ProjectPath: project,
			Summary:     text,
			FilePath:    "/tmp/antigravity/transcript.jsonl",
			FileMtime:   stamp,
			Messages: []ccsessions.ParsedMessage{{
				UUID:        ccsessions.DeterministicUUID("antigravity:" + id + ":0"),
				Type:        "user",
				Sender:      "human",
				TextContent: text,
				Timestamp:   stamp,
				Sequence:    1,
				CWD:         project,
			}},
		}
	}

	imp := New(database)
	sessions := []*ccsessions.ParsedSession{
		makeSession("first-conversation", "/tmp/project-one", "first prompt"),
		makeSession("second-conversation", "/tmp/project-two", "second prompt"),
	}
	if _, err := imp.ImportEnumerated(context.Background(), sessions, nil, false, "antigravity"); err != nil {
		t.Fatal(err)
	}

	rows, err := database.Query(`SELECT session_id, project_path FROM sessions ORDER BY session_id`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var got []string
	for rows.Next() {
		var id, project string
		if err := rows.Scan(&id, &project); err != nil {
			t.Fatal(err)
		}
		got = append(got, id+":"+project)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	want := []string{"first-conversation:/tmp/project-one", "second-conversation:/tmp/project-two"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("imported sessions = %v, want %v", got, want)
	}
}

// countingProgress records how many units each import reported, so tests can
// assert the bar advances for skipped files and not just imported ones.
type countingProgress struct {
	updates int
	skips   int
}

func (c *countingProgress) Update(string, string) { c.updates++ }
func (c *countingProgress) Skip()                 { c.skips++ }
func (c *countingProgress) Finish()               {}

// A file whose content is unchanged but whose mtime drifted (an in-place
// rewrite, a restore, a cloud-drive resync) must re-arm the cheap stat check
// after the hash proves it unchanged. Otherwise every later sync re-reads and
// re-hashes the whole file forever — brutal for multi-hundred-MB transcripts.
func TestImportDirectory_HashMatchRefreshesStat(t *testing.T) {
	tmpfile, err := os.CreateTemp("", "test-rearm-*.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Remove(tmpfile.Name()) }()
	_ = tmpfile.Close()

	database, err := db.New(tmpfile.Name())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()

	srcData, err := os.ReadFile("../../../pkg/ccsessions/testdata/sample.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	sessionFile := filepath.Join(dir, "sample.jsonl")
	if err := os.WriteFile(sessionFile, srcData, 0o600); err != nil {
		t.Fatal(err)
	}

	imp := New(database)
	if _, err := imp.ImportDirectory(context.Background(), dir, nil, false, true, ccsessions.ParseFile, "claude"); err != nil {
		t.Fatalf("ImportDirectory() error = %v", err)
	}

	// Touch the file without changing a byte of content.
	drifted := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(sessionFile, drifted, drifted); err != nil {
		t.Fatal(err)
	}

	progress := &countingProgress{}
	result, err := imp.ImportDirectory(context.Background(), dir, progress, false, true, ccsessions.ParseFile, "claude")
	if err != nil {
		t.Fatalf("ImportDirectory() second run error = %v", err)
	}
	if result.Skipped != 1 {
		t.Fatalf("second run skipped = %d, want 1 (content unchanged)", result.Skipped)
	}
	if progress.skips != 1 || progress.updates != 0 {
		t.Fatalf("second run progress = %d skips / %d updates, want 1/0", progress.skips, progress.updates)
	}

	var storedMtime time.Time
	if err := database.QueryRow(`SELECT file_mtime FROM sessions WHERE session_id = ?`, "sample").Scan(&storedMtime); err != nil {
		t.Fatal(err)
	}
	if diff := storedMtime.Sub(drifted); diff > time.Second || diff < -time.Second {
		t.Fatalf("stored file_mtime = %v, want ~%v (fast path never re-arms)", storedMtime, drifted)
	}
}

func TestImportRemoteFetchesOnlyNewOrChangedSessions(t *testing.T) {
	database, err := db.New(filepath.Join(t.TempDir(), "remote.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()

	imp := New(database)
	stamp := time.Date(2026, 7, 22, 12, 0, 0, 0, time.UTC)
	text := "first version"
	includeRemovedMessage := true
	fetches := 0
	failFetch := false
	fetch := func(_ context.Context, ref RemoteSessionRef) (*ccsessions.ParsedSession, error) {
		fetches++
		if failFetch || ref.ImportID == "T-bad" {
			return nil, errors.New("temporary export failure")
		}
		messages := []ccsessions.ParsedMessage{{
			UUID:        ccsessions.DeterministicUUID("amp:" + ref.ImportID + ":1"),
			Type:        "user",
			Sender:      "human",
			TextContent: text,
			Timestamp:   stamp,
			Sequence:    1,
			CWD:         "/tmp/project",
		}}
		if includeRemovedMessage {
			messages = append(messages, ccsessions.ParsedMessage{
				UUID:        ccsessions.DeterministicUUID("amp:" + ref.ImportID + ":removed"),
				Type:        "assistant",
				Sender:      "assistant",
				TextContent: "obsolete narwhal answer",
				Timestamp:   stamp.Add(time.Second),
				Sequence:    2,
				CWD:         "/tmp/project",
			})
		}
		return &ccsessions.ParsedSession{
			SessionID:   ref.ImportID,
			ImportID:    "wrong-export-id",
			ProjectPath: "/tmp/project",
			Summary:     "Amp thread",
			FilePath:    "amp://threads/" + ref.ImportID,
			FileMtime:   stamp,
			Messages:    messages,
		}, nil
	}

	refs := []RemoteSessionRef{
		{ImportID: "T-one", Revision: "revision-1"},
		{ImportID: "T-bad", Revision: "revision-1"},
	}
	result, err := imp.ImportRemote(context.Background(), refs, fetch, nil, false, "amp")
	if err != nil {
		t.Fatalf("initial ImportRemote() error = %v", err)
	}
	if result.Skipped != 0 || result.Imported != 1 || len(result.Failures) != 1 || fetches != 2 {
		t.Fatalf("initial ImportRemote() = %+v, fetches %d; want one import and one failure", result, fetches)
	}

	var provider, hash, storedText string
	if err := database.QueryRow(`SELECT provider, file_hash FROM sessions WHERE session_id = ?`, "T-one").Scan(&provider, &hash); err != nil {
		t.Fatal(err)
	}
	currentUUID := ccsessions.DeterministicUUID("amp:T-one:1")
	if err := database.QueryRow(`SELECT text_content FROM messages WHERE uuid = ?`, currentUUID).Scan(&storedText); err != nil {
		t.Fatal(err)
	}
	if provider != "amp" || hash != "revision-1" || storedText != "first version" {
		t.Fatalf("initial stored values = %q/%q/%q", provider, hash, storedText)
	}
	var badCount int
	if err := database.QueryRow(`SELECT COUNT(*) FROM sessions WHERE session_id = ?`, "T-bad").Scan(&badCount); err != nil {
		t.Fatal(err)
	}
	if badCount != 0 {
		t.Fatal("failed remote export created a partial session")
	}
	var obsoleteMatches int
	if err := database.QueryRow(`SELECT COUNT(*) FROM messages_fts WHERE messages_fts MATCH 'narwhal'`).Scan(&obsoleteMatches); err != nil {
		t.Fatal(err)
	}
	if obsoleteMatches != 1 {
		t.Fatalf("initial obsolete FTS matches = %d, want 1", obsoleteMatches)
	}
	var sessionDBID int64
	if err := database.QueryRow(`SELECT id FROM sessions WHERE session_id = ?`, "T-one").Scan(&sessionDBID); err != nil {
		t.Fatal(err)
	}
	derivedFixtures := []struct {
		query string
		args  []any
	}{
		{`INSERT INTO session_summaries (session_id, one_line_summary) VALUES (?, ?)`, []any{sessionDBID, "stale summary"}},
		{`INSERT INTO summary_chunks (session_id, chunk_index, summary) VALUES (?, ?, ?)`, []any{sessionDBID, 0, "stale chunk"}},
		{`INSERT INTO session_issues (session_id, issue_id, issue_id_lower) VALUES (?, ?, ?)`, []any{sessionDBID, "OLD-1", "old-1"}},
		{`INSERT INTO session_files (session_id, file_path, file_name) VALUES (?, ?, ?)`, []any{sessionDBID, "old/file.go", "file.go"}},
		{`UPDATE sessions SET llm_summary = ?, llm_summary_at = CURRENT_TIMESTAMP WHERE id = ?`, []any{"stale legacy summary", sessionDBID}},
	}
	for _, fixture := range derivedFixtures {
		if _, err := database.Exec(fixture.query, fixture.args...); err != nil {
			t.Fatal(err)
		}
	}

	// The unchanged reference is skipped before Fetch is called.
	result, err = imp.ImportRemote(context.Background(), refs[:1], fetch, nil, false, "amp")
	if err != nil {
		t.Fatal(err)
	}
	if result.Skipped != 1 || fetches != 2 {
		t.Fatalf("unchanged ImportRemote() = %+v, fetches %d; want 1 skipped", result, fetches)
	}

	// A new revision fetches again and updates stable message UUIDs in place.
	text = "second version"
	includeRemovedMessage = false
	refs[0].Revision = "revision-2"
	if _, err := imp.ImportRemote(context.Background(), refs[:1], fetch, nil, false, "amp"); err != nil {
		t.Fatal(err)
	}
	if fetches != 3 {
		t.Fatalf("changed ImportRemote() fetches = %d, want 3", fetches)
	}
	if err := database.QueryRow(`SELECT file_hash FROM sessions WHERE session_id = ?`, "T-one").Scan(&hash); err != nil {
		t.Fatal(err)
	}
	if err := database.QueryRow(`SELECT text_content FROM messages WHERE uuid = ?`, currentUUID).Scan(&storedText); err != nil {
		t.Fatal(err)
	}
	if hash != "revision-2" || storedText != "second version" {
		t.Fatalf("changed stored values = %q/%q", hash, storedText)
	}
	var storedMessageCount, actualMessageCount int
	if err := database.QueryRow(`SELECT message_count FROM sessions WHERE session_id = ?`, "T-one").Scan(&storedMessageCount); err != nil {
		t.Fatal(err)
	}
	if err := database.QueryRow(`SELECT COUNT(*) FROM messages`).Scan(&actualMessageCount); err != nil {
		t.Fatal(err)
	}
	if storedMessageCount != 1 || actualMessageCount != 1 {
		t.Fatalf("message counts = stored %d, actual %d; want 1, 1", storedMessageCount, actualMessageCount)
	}
	if err := database.QueryRow(`SELECT COUNT(*) FROM messages_fts WHERE messages_fts MATCH 'narwhal'`).Scan(&obsoleteMatches); err != nil {
		t.Fatal(err)
	}
	if obsoleteMatches != 0 {
		t.Fatalf("removed remote message remains in FTS: %d matches", obsoleteMatches)
	}
	for _, table := range []string{"session_summaries", "summary_chunks", "session_issues", "session_files"} {
		var count int
		if err := database.QueryRow(`SELECT COUNT(*) FROM `+table+` WHERE session_id = ?`, sessionDBID).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("replaced transcript retained %d rows in %s", count, table)
		}
	}
	var legacySummary sql.NullString
	var legacySummaryAt sql.NullTime
	if err := database.QueryRow(`SELECT llm_summary, llm_summary_at FROM sessions WHERE id = ?`, sessionDBID).Scan(&legacySummary, &legacySummaryAt); err != nil {
		t.Fatal(err)
	}
	if legacySummary.Valid || legacySummaryAt.Valid {
		t.Fatalf("replaced transcript retained legacy summary: %v/%v", legacySummary, legacySummaryAt)
	}

	// A later fetch failure leaves the previously imported revision intact.
	failFetch = true
	refs[0].Revision = "revision-3"
	if _, err := imp.ImportRemote(context.Background(), refs[:1], fetch, nil, false, "amp"); err != nil {
		t.Fatal(err)
	}
	if err := database.QueryRow(`SELECT file_hash FROM sessions WHERE session_id = ?`, "T-one").Scan(&hash); err != nil {
		t.Fatal(err)
	}
	if hash != "revision-2" {
		t.Fatalf("failed fetch replaced cached revision with %q", hash)
	}

	// Force sync fetches an unchanged reference.
	failFetch = false
	refs[0].Revision = "revision-2"
	beforeForce := fetches
	if _, err := imp.ImportRemote(context.Background(), refs[:1], fetch, nil, true, "amp"); err != nil {
		t.Fatal(err)
	}
	if fetches != beforeForce+1 {
		t.Fatalf("forced ImportRemote() fetches = %d, want %d", fetches, beforeForce+1)
	}
}

func TestImportRemoteDoesNotDeriveProjectFromSyntheticPath(t *testing.T) {
	database, err := db.New(filepath.Join(t.TempDir(), "remote-project.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()

	stamp := time.Date(2026, 7, 22, 12, 0, 0, 0, time.UTC)
	imp := New(database)
	refs := []RemoteSessionRef{{ImportID: "T-no-tree", Revision: "revision-1"}}
	fetch := func(_ context.Context, ref RemoteSessionRef) (*ccsessions.ParsedSession, error) {
		return &ccsessions.ParsedSession{
			SessionID: ref.ImportID,
			ImportID:  ref.ImportID,
			FilePath:  "amp://threads/" + ref.ImportID,
			FileMtime: stamp,
			Messages: []ccsessions.ParsedMessage{{
				UUID:        ccsessions.DeterministicUUID("amp:" + ref.ImportID + ":1"),
				Type:        "user",
				Sender:      "human",
				TextContent: "No local tree metadata",
				Timestamp:   stamp,
				Sequence:    1,
			}},
		}, nil
	}
	if _, err := imp.ImportRemote(context.Background(), refs, fetch, nil, false, "amp"); err != nil {
		t.Fatal(err)
	}

	var projectPath string
	if err := database.QueryRow(`SELECT project_path FROM sessions WHERE session_id = ?`, "T-no-tree").Scan(&projectPath); err != nil {
		t.Fatal(err)
	}
	if projectPath != "" {
		t.Fatalf("project_path = %q, want empty path for remote session without local tree", projectPath)
	}
}

func TestDefaultSourcesIncludesClaudeOnlyWhenProjectsDirExists(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	clearProviderDirEnv(t)

	for _, src := range DefaultSources(false) {
		if src.Provider == "claude" {
			t.Fatal("DefaultSources() included Claude with no ~/.claude/projects; sync would fail for non-Claude users")
		}
	}

	claudeDir := filepath.Join(home, ".claude", "projects")
	if err := os.MkdirAll(claudeDir, 0755); err != nil {
		t.Fatal(err)
	}
	for _, src := range DefaultSources(false) {
		if src.Provider == "claude" {
			if src.Path != claudeDir {
				t.Fatalf("Claude source path = %q, want %q", src.Path, claudeDir)
			}
			return
		}
	}
	t.Fatal("DefaultSources() did not include Claude when ~/.claude/projects exists")
}

func TestImportSession_CodexSubAgentResumesThroughRoot(t *testing.T) {
	t.Setenv("HOME", t.TempDir()) // no user config flags in the resume command
	clearProviderDirEnv(t)
	database, err := db.New(filepath.Join(t.TempDir(), "subagent.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()

	parsed, err := codexsessions.ParseFile("../../../pkg/codexsessions/testdata/subagent_v2.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	if err := New(database).ImportSession(parsed, false, 0, 0, "hash", "codex"); err != nil {
		t.Fatalf("ImportSession() error = %v", err)
	}

	const root = "0199a000-0000-7000-8000-000000000001"
	info, _, err := database.GetSessionLaunchInfo("subagent_v2")
	if err != nil {
		t.Fatal(err)
	}
	if info.ResumeVia != root {
		t.Errorf("GetSessionLaunchInfo ResumeVia = %q, want %q", info.ResumeVia, root)
	}
	detail, err := database.GetSessionDetail("subagent_v2")
	if err != nil {
		t.Fatal(err)
	}
	if detail.ResumeVia != root {
		t.Errorf("GetSessionDetail ResumeVia = %q, want %q", detail.ResumeVia, root)
	}
	sessions, err := database.ListSessions(db.ListSessionsOptions{Provider: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 || sessions[0].ResumeVia != root {
		t.Errorf("ListSessions = %+v, want one session with ResumeVia %q", sessions, root)
	}
	results, err := search.SearchWithFilters(database, search.SearchFilters{Query: "dependency pins"})
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || results[0].ResumeVia != root {
		t.Errorf("search results = %+v, want one session with ResumeVia %q", results, root)
	}
	if got, want := session.DisplayResumeCommandFor(database, "subagent_v2"), "cd '/home/testuser/myproject' && codex resume '"+root+"'"; got != want {
		t.Errorf("DisplayResumeCommandFor = %q, want %q", got, want)
	}
}

func TestBackfillResumeVia(t *testing.T) {
	database, err := db.New(filepath.Join(t.TempDir(), "backfill.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()

	const root = "0199a000-0000-7000-8000-000000000001"
	dir := filepath.Join(t.TempDir(), "sessions", "2026", "10", "05")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	fixture, err := os.ReadFile("../../../pkg/codexsessions/testdata/subagent_v2.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "child.jsonl"), fixture, 0o600); err != nil {
		t.Fatal(err)
	}
	sample, err := os.ReadFile("../../../pkg/codexsessions/testdata/sample.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plain.jsonl"), sample, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`
		INSERT INTO sessions (session_id, project_path, provider, resume_via) VALUES
			('child', '/p', 'codex', NULL),
			('plain', '/p', 'codex', NULL),
			('gone', '/p', 'codex', NULL),
			('recorded', '/p', 'codex', 'kept'),
			('other-provider', '/p', 'claude', NULL)
	`); err != nil {
		t.Fatal(err)
	}

	src := Source{Path: filepath.Dir(filepath.Dir(filepath.Dir(dir))), Provider: "codex", ResumeViaFn: codexsessions.ReadResumeVia}
	if err := New(database).BackfillResumeVia(context.Background(), src); err != nil {
		t.Fatalf("BackfillResumeVia() error = %v", err)
	}

	want := map[string]sql.NullString{
		"child":          {String: root, Valid: true},
		"plain":          {String: "", Valid: true},
		"gone":           {String: "", Valid: true},
		"recorded":       {String: "kept", Valid: true},
		"other-provider": {},
	}
	for id, w := range want {
		var got sql.NullString
		if err := database.QueryRow(`SELECT resume_via FROM sessions WHERE session_id = ?`, id).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != w {
			t.Errorf("%s resume_via = %+v, want %+v", id, got, w)
		}
	}

	// With nothing left to record, the source directory is not read: a
	// missing path would fail the walk.
	src.Path = filepath.Join(t.TempDir(), "missing")
	if err := New(database).BackfillResumeVia(context.Background(), src); err != nil {
		t.Fatalf("BackfillResumeVia() with nothing pending error = %v", err)
	}
}

// writeClaudeFixtures copies ccsessions fixtures into a fresh directory as
// <name>.jsonl and returns the directory.
func writeClaudeFixtures(t *testing.T, fixtures map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, fixture := range fixtures {
		data, err := os.ReadFile("../../../pkg/ccsessions/testdata/" + fixture)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name+".jsonl"), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func entrypointOf(t *testing.T, database *db.DB, sessionID string) sql.NullString {
	t.Helper()
	var got sql.NullString
	if err := database.QueryRow(`SELECT entrypoint FROM sessions WHERE session_id = ?`, sessionID).Scan(&got); err != nil {
		t.Fatalf("entrypoint of %s: %v", sessionID, err)
	}
	return got
}

func TestImportRecordsEntrypoint(t *testing.T) {
	database, err := db.New(filepath.Join(t.TempDir(), "entrypoint.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	dir := writeClaudeFixtures(t, map[string]string{
		"headless":    "headless-session.jsonl",
		"unannounced": "no-summary.jsonl",
	})

	if _, err := New(database).ImportDirectory(context.Background(), dir, nil, false, true, ccsessions.ParseFile, "claude"); err != nil {
		t.Fatalf("ImportDirectory() error = %v", err)
	}

	want := map[string]sql.NullString{
		"headless":    {String: "sdk-cli", Valid: true},
		"unannounced": {String: "", Valid: true},
	}
	for id, w := range want {
		if got := entrypointOf(t, database, id); got != w {
			t.Errorf("%s entrypoint = %+v, want %+v", id, got, w)
		}
	}
}

func TestBackfillEntrypoint(t *testing.T) {
	database, err := db.New(filepath.Join(t.TempDir(), "backfill.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	dir := writeClaudeFixtures(t, map[string]string{
		"headless":    "headless-session.jsonl",
		"unannounced": "no-summary.jsonl",
	})
	// Listed by the walk but unopenable: its target has been deleted.
	if err := os.Symlink(filepath.Join(dir, "deleted-target.jsonl"), filepath.Join(dir, "dangling.jsonl")); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`
		INSERT INTO sessions (session_id, project_path, provider, entrypoint) VALUES
			('headless', '/p', 'claude', NULL),
			('unannounced', '/p', 'claude', NULL),
			('dangling', '/p', 'claude', NULL),
			('gone', '/p', 'claude', NULL),
			('recorded', '/p', 'claude', 'cli'),
			('other-provider', '/p', 'codex', NULL)
	`); err != nil {
		t.Fatal(err)
	}

	src := Source{Path: dir, Provider: "claude", SkipSubagents: true, EntrypointFn: ccsessions.ReadEntrypoint}
	if err := New(database).BackfillEntrypoint(context.Background(), src); err != nil {
		t.Fatalf("BackfillEntrypoint() error = %v", err)
	}

	want := map[string]sql.NullString{
		"headless":       {String: "sdk-cli", Valid: true},
		"unannounced":    {String: "", Valid: true},
		"dangling":       {String: "", Valid: true},
		"gone":           {String: "", Valid: true},
		"recorded":       {String: "cli", Valid: true},
		"other-provider": {},
	}
	for id, w := range want {
		if got := entrypointOf(t, database, id); got != w {
			t.Errorf("%s entrypoint = %+v, want %+v", id, got, w)
		}
	}

	// With nothing left to record, the source directory is not read: a
	// missing path would fail the walk.
	src.Path = filepath.Join(t.TempDir(), "missing")
	if err := New(database).BackfillEntrypoint(context.Background(), src); err != nil {
		t.Fatalf("BackfillEntrypoint() with nothing pending error = %v", err)
	}
}

// A ccrider started before its parser read Codex entrypoints keeps running
// that code until it exits, and records "" for every Codex rollout it
// imports, even after a newer ccrider has recorded entrypoints in the same
// database. Every Codex rollout names its source, so backfill reads a ""
// row's file again while the file exists.
func TestBackfillEntrypointRereadsBlankRowsOfAlwaysRecordedSource(t *testing.T) {
	database, err := db.New(filepath.Join(t.TempDir(), "backfill.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	dir := t.TempDir()
	for name, fixture := range map[string]string{"stale": "subagent_v2.jsonl", "unread": "sample.jsonl"} {
		data, err := os.ReadFile("../../../pkg/codexsessions/testdata/" + fixture)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name+".jsonl"), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := database.Exec(`
		INSERT INTO sessions (session_id, project_path, provider, entrypoint) VALUES
			('stale', '/p', 'codex', ''),
			('unread', '/p', 'codex', NULL),
			('gone', '/p', 'codex', ''),
			('recorded', '/p', 'codex', 'exec'),
			('other-provider', '/p', 'claude', '')
	`); err != nil {
		t.Fatal(err)
	}
	backfill := func(src Source) {
		t.Helper()
		if err := New(database).BackfillEntrypoint(context.Background(), src); err != nil {
			t.Fatalf("BackfillEntrypoint() error = %v", err)
		}
	}

	src := Source{Path: dir, Provider: "codex", EntrypointFn: codexsessions.ReadEntrypoint}
	backfill(src)
	if got := entrypointOf(t, database, "stale"); got != (sql.NullString{String: "", Valid: true}) {
		t.Errorf("without EntrypointAlwaysRecorded, stale entrypoint = %+v, want \"\" left alone", got)
	}

	src.EntrypointAlwaysRecorded = true
	backfill(src)
	want := map[string]sql.NullString{
		"stale":          {String: "subagent", Valid: true},
		"unread":         {String: "cli", Valid: true},
		"gone":           {String: "", Valid: true},
		"recorded":       {String: "exec", Valid: true},
		"other-provider": {String: "", Valid: true},
	}
	for id, w := range want {
		if got := entrypointOf(t, database, id); got != w {
			t.Errorf("%s entrypoint = %+v, want %+v", id, got, w)
		}
	}
}

func TestSyncBackfillsEntrypointOfUnchangedSessions(t *testing.T) {
	database, err := db.New(filepath.Join(t.TempDir(), "sync.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	dir := writeClaudeFixtures(t, map[string]string{"headless": "headless-session.jsonl"})
	src := Source{Path: dir, ParseFn: ccsessions.ParseFile, Provider: "claude", SkipSubagents: true, EntrypointFn: ccsessions.ReadEntrypoint}
	imp := New(database)

	sync := func() {
		t.Helper()
		prepared, err := imp.PrepareSource(context.Background(), src, false)
		if err != nil {
			t.Fatalf("PrepareSource() error = %v", err)
		}
		if _, err := prepared.Run(context.Background(), nil); err != nil {
			t.Fatalf("Run() error = %v", err)
		}
	}
	sync()
	// Simulate a session imported before entrypoint was recorded. Its file
	// is unchanged, so the next sync skips re-importing it.
	if _, err := database.Exec(`UPDATE sessions SET entrypoint = NULL WHERE session_id = 'headless'`); err != nil {
		t.Fatal(err)
	}
	sync()

	if got := entrypointOf(t, database, "headless"); got != (sql.NullString{String: "sdk-cli", Valid: true}) {
		t.Errorf("entrypoint after sync = %+v, want sdk-cli", got)
	}
}

func TestDefaultSourcesClaudeReadsEntrypoint(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	clearProviderDirEnv(t)
	if err := os.MkdirAll(filepath.Join(home, ".claude", "projects"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, src := range DefaultSources(false) {
		if src.Provider == "claude" {
			if src.EntrypointFn == nil {
				t.Fatal("claude source has no EntrypointFn, so sync cannot backfill entrypoints")
			}
			return
		}
	}
	t.Fatal("DefaultSources() has no claude source")
}

func TestDefaultSourcesCodexReadsEntrypoint(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.MkdirAll(filepath.Join(home, ".codex", "sessions"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, src := range DefaultSources(false) {
		if src.Provider == "codex" {
			if src.EntrypointFn == nil {
				t.Fatal("codex source has no EntrypointFn, so sync cannot backfill entrypoints")
			}
			if !src.EntrypointAlwaysRecorded {
				t.Fatal("codex source lacks EntrypointAlwaysRecorded, so rows an older ccrider left blank are never read again")
			}
			return
		}
	}
	t.Fatal("DefaultSources() has no codex source")
}

func TestPrepareSourceSkipsUnchangedFingerprint(t *testing.T) {
	database, err := db.New(filepath.Join(t.TempDir(), "fingerprint.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	imp := New(database)

	session := &ccsessions.ParsedSession{
		SessionID: "conversation-1",
		ImportID:  "conversation-1",
		Summary:   "fingerprint test",
		FileMtime: time.Now(),
		Messages: []ccsessions.ParsedMessage{{
			UUID: "conversation-1-msg", Type: "user", Sender: "human",
			TextContent: "hello", Timestamp: time.Now(), Sequence: 1,
		}},
	}
	fingerprint, fingerprintErr := "v1", error(nil)
	enumerations := 0
	src := Source{
		Path:     "/data/antigravity",
		Provider: "antigravity",
		EnumerateFn: func() ([]*ccsessions.ParsedSession, error) {
			enumerations++
			return []*ccsessions.ParsedSession{session}, nil
		},
		FingerprintFn: func() (string, error) { return fingerprint, fingerprintErr },
	}
	sync := func(ctx context.Context, force bool) (PreparedSource, error) {
		t.Helper()
		prepared, err := imp.PrepareSource(context.Background(), src, force)
		if err != nil {
			t.Fatalf("PrepareSource() error = %v", err)
		}
		_, err = prepared.Run(ctx, nil)
		return prepared, err
	}
	recorded := func() string {
		t.Helper()
		fp, err := database.SourceFingerprint(src.Provider, src.Path)
		if err != nil {
			t.Fatal(err)
		}
		return fp
	}

	if p, err := sync(context.Background(), false); err != nil || p.Unchanged || enumerations != 1 || recorded() != "v1" {
		t.Fatalf("first sync: unchanged=%v err=%v enumerations=%d recorded=%q, want an import that records v1", p.Unchanged, err, enumerations, recorded())
	}
	if p, _ := sync(context.Background(), false); !p.Unchanged || p.Total != 0 || enumerations != 1 {
		t.Fatalf("unchanged sync: unchanged=%v total=%d enumerations=%d, want a skip without enumerating", p.Unchanged, p.Total, enumerations)
	}
	if p, _ := sync(context.Background(), true); p.Unchanged || enumerations != 2 {
		t.Fatalf("forced sync: unchanged=%v enumerations=%d, want it to enumerate", p.Unchanged, enumerations)
	}

	fingerprint = "v2"
	if p, _ := sync(context.Background(), false); p.Unchanged || enumerations != 3 || recorded() != "v2" {
		t.Fatalf("changed sync: unchanged=%v enumerations=%d recorded=%q, want an import that records v2", p.Unchanged, enumerations, recorded())
	}

	// Without a fingerprint the source is read as usual and nothing is recorded.
	fingerprintErr = errors.New("stat failed")
	if p, _ := sync(context.Background(), false); p.Unchanged || enumerations != 4 || recorded() != "v2" {
		t.Fatalf("fingerprint error: unchanged=%v enumerations=%d recorded=%q, want an import that leaves v2", p.Unchanged, enumerations, recorded())
	}

	// An interrupted import does not vouch for the new fingerprint.
	fingerprint, fingerprintErr = "v3", nil
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := sync(cancelled, false); err == nil || recorded() != "v2" {
		t.Fatalf("interrupted sync: err=%v recorded=%q, want an error that leaves v2", err, recorded())
	}
}

func TestDefaultSourcesFingerprintAntigravity(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	clearProviderDirEnv(t)
	if err := os.MkdirAll(filepath.Join(home, ".gemini", "antigravity-cli", "brain"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, src := range DefaultSources(false) {
		if src.Provider == "antigravity" {
			if src.FingerprintFn == nil {
				t.Fatal("antigravity source has no FingerprintFn, so every sync parses every conversation")
			}
			return
		}
	}
	t.Fatal("DefaultSources() has no antigravity source")
}

// An incremental sync of a grown file stores every new message and leaves
// rows from earlier releases alone, even rows today's parser would skip (an
// earlier release indexed array-form tool output). The positional skip this
// replaced counted only messages the current parser keeps, so the count fell
// out of line with the stored rows and new messages landed inside the
// "already stored" window and were never stored.
func TestImportDirectory_IncrementalSyncAfterParserChange(t *testing.T) {
	database, err := db.New(filepath.Join(t.TempDir(), "incremental.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()

	line := func(uuid, typ, content string) string {
		return fmt.Sprintf(`{"type":%q,"uuid":%q,"sessionId":"grow","timestamp":"2026-01-01T00:00:00Z","message":{"role":%q,"content":%s}}`+"\n",
			typ, uuid, typ, content)
	}
	head := line("u1", "user", `"first prompt"`) +
		line("a1", "assistant", `[{"type":"text","text":"calling a tool"},{"type":"tool_use","id":"t1","name":"mcp__x__y","input":{}}]`) +
		line("r1", "user", `[{"type":"tool_result","tool_use_id":"t1","content":[{"type":"text","text":"legacy tool output"}]}]`) +
		line("a2", "assistant", `[{"type":"text","text":"first answer"}]`)
	tail := line("u2", "user", `"second prompt"`) +
		line("a3", "assistant", `[{"type":"text","text":"second answer"}]`)

	dir := t.TempDir()
	path := filepath.Join(dir, "grow.jsonl")
	if err := os.WriteFile(path, []byte(head), 0o600); err != nil {
		t.Fatal(err)
	}
	imp := New(database)
	if _, err := imp.ImportDirectory(context.Background(), dir, nil, false, true, ccsessions.ParseFile, "claude"); err != nil {
		t.Fatalf("first ImportDirectory() error = %v", err)
	}

	// Store r1 the way an earlier release did.
	var sessionDBID int64
	if err := database.QueryRow(`SELECT id FROM sessions WHERE session_id = 'grow'`).Scan(&sessionDBID); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`
		INSERT INTO messages (uuid, session_id, type, sender, content, text_content, sequence)
		VALUES ('r1', ?, 'user', 'human', '{}', 'legacy tool output', 3)`, sessionDBID); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`UPDATE sessions SET message_count = 4 WHERE id = ?`, sessionDBID); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte(head+tail), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := imp.ImportDirectory(context.Background(), dir, nil, false, true, ccsessions.ParseFile, "claude"); err != nil {
		t.Fatalf("second ImportDirectory() error = %v", err)
	}

	rows, err := database.Query(`SELECT uuid, text_content FROM messages WHERE session_id = ? ORDER BY sequence`, sessionDBID)
	if err != nil {
		t.Fatal(err)
	}
	stored := make(map[string]string)
	for rows.Next() {
		var uuid, text string
		if err := rows.Scan(&uuid, &text); err != nil {
			t.Fatal(err)
		}
		stored[uuid] = text
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	for _, uuid := range []string{"u1", "a1", "r1", "a2", "u2", "a3"} {
		if _, ok := stored[uuid]; !ok {
			t.Errorf("message %s not stored; stored = %v", uuid, stored)
		}
	}
	if got := stored["r1"]; got != "legacy tool output" {
		t.Errorf("earlier row r1 text = %q, want it left as stored", got)
	}

	var count int
	if err := database.QueryRow(`SELECT message_count FROM sessions WHERE id = ?`, sessionDBID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 6 {
		t.Errorf("message_count = %d, want 6 (every stored row)", count)
	}
}

// When two session files share message uuids (a resumed copy of a session),
// an incremental sync of either leaves the shared rows where they are stored
// and still counts them, so message_count doesn't fall below an earlier value.
func TestImportDirectory_IncrementalSyncSharedUUIDs(t *testing.T) {
	database, err := db.New(filepath.Join(t.TempDir(), "shared.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()

	line := func(session, uuid, typ, text string) string {
		return fmt.Sprintf(`{"type":%q,"uuid":%q,"sessionId":%q,"timestamp":"2026-01-01T00:00:00Z","message":{"role":%q,"content":[{"type":"text","text":%q}]}}`+"\n",
			typ, uuid, session, typ, text)
	}
	dir := t.TempDir()
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name+".jsonl"), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	sync := func() {
		t.Helper()
		if _, err := New(database).ImportDirectory(context.Background(), dir, nil, false, true, ccsessions.ParseFile, "claude"); err != nil {
			t.Fatalf("ImportDirectory() error = %v", err)
		}
	}
	count := func(session string) int {
		t.Helper()
		var n int
		if err := database.QueryRow(`SELECT message_count FROM sessions WHERE session_id = ?`, session).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	owner := func(uuid string) string {
		t.Helper()
		var s string
		if err := database.QueryRow(`SELECT s.session_id FROM messages m JOIN sessions s ON s.id = m.session_id WHERE m.uuid = ?`, uuid).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}

	shared := line("A", "u1", "user", "question") + line("A", "a1", "assistant", "answer")
	write("A", shared)
	sync()
	// B is a resumed copy: it repeats A's messages, then continues. Importing
	// it as a new session moves the shared rows to B.
	write("B", shared+line("B", "u2", "user", "follow-up"))
	sync()
	before := count("A")

	write("A", shared+line("A", "a3", "assistant", "more"))
	sync()

	if got := count("A"); got < before || got != 3 {
		t.Errorf("A message_count = %d, want 3 (and not below %d)", got, before)
	}
	for _, uuid := range []string{"u1", "a1"} {
		if got := owner(uuid); got != "B" {
			t.Errorf("shared row %s moved to %s; an incremental sync must leave it under B", uuid, got)
		}
	}
	if got := owner("a3"); got != "A" {
		t.Errorf("new message a3 stored under %s, want A", got)
	}
}

// A Claude file that grew is continued from where its last parse stopped:
// the whole-file parser is not called again, the new messages are stored
// with the sequence numbers a whole parse gives them, and what only a whole
// parse knows (the project path) is left alone. A rewritten file is parsed
// whole again.
func TestImportDirectory_GrownFileIsContinued(t *testing.T) {
	database, err := db.New(filepath.Join(t.TempDir(), "tail.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()

	line := func(uuid, typ, cwd, ts, content string) string {
		return fmt.Sprintf(`{"type":%q,"uuid":%q,"sessionId":"grow","cwd":%q,"timestamp":%q,"message":{"role":%q,"content":%s}}`+"\n",
			typ, uuid, cwd, ts, typ, content)
	}
	head := line("u1", "user", "/proj/start", "2026-01-01T00:00:00Z", `"first prompt"`) +
		line("a1", "assistant", "/proj/start", "2026-01-01T00:00:01Z", `[{"type":"text","text":"working"},{"type":"tool_use","id":"t1","name":"Agent","input":{}}]`)
	tail := line("r1", "user", "/proj/start", "2026-01-01T00:00:02Z", `[{"type":"tool_result","tool_use_id":"t1","content":"subagent report"}]`) +
		line("u2", "user", "/proj/later", "2026-01-01T00:05:00Z", `"second prompt"`)

	dir := t.TempDir()
	path := filepath.Join(dir, "grow.jsonl")
	write := func(data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	wholeParses := 0
	parse := func(p string) (*ccsessions.ParsedSession, error) {
		wholeParses++
		return ccsessions.ParseFile(p)
	}
	sync := func() {
		t.Helper()
		result, err := New(database).importDirectory(context.Background(), []string{dir}, nil, false, true, parse, ccsessions.ParseFileTail, "claude")
		if err != nil || len(result.Failures) > 0 {
			t.Fatalf("importDirectory() error = %v, failures = %v", err, result.Failures)
		}
	}
	type row struct {
		Text     string
		Sequence int
	}
	stored := func() map[string]row {
		t.Helper()
		rows, err := database.Query(`SELECT m.uuid, m.text_content, m.sequence FROM messages m JOIN sessions s ON s.id = m.session_id WHERE s.session_id = 'grow'`)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = rows.Close() }()
		out := make(map[string]row)
		for rows.Next() {
			var uuid string
			var r row
			if err := rows.Scan(&uuid, &r.Text, &r.Sequence); err != nil {
				t.Fatal(err)
			}
			r.Text = strings.TrimSpace(r.Text)
			out[uuid] = r
		}
		return out
	}
	session := func() (projectPath, cwd, hash, state string, count int) {
		t.Helper()
		if err := database.QueryRow(`SELECT project_path, cwd, COALESCE(file_hash, ''), COALESCE(sync_state, ''), message_count FROM sessions WHERE session_id = 'grow'`).
			Scan(&projectPath, &cwd, &hash, &state, &count); err != nil {
			t.Fatal(err)
		}
		return
	}

	write(head)
	sync()
	if _, _, hash, state, _ := session(); wholeParses != 1 || state == "" || hash == "" {
		t.Fatalf("first sync: whole parses = %d, sync_state = %q, file_hash = %q; want one parse that records both", wholeParses, state, hash)
	}

	write(head + tail)
	sync()
	if wholeParses != 1 {
		t.Errorf("grown file: whole parses = %d, want it continued without one", wholeParses)
	}
	want := map[string]row{
		"u1": {"first prompt", 1},
		"a1": {"working", 2},
		"r1": {"subagent report", 3}, // its Agent call is before the continuation point
		"u2": {"second prompt", 4},
	}
	if got := stored(); !reflect.DeepEqual(got, want) {
		t.Errorf("stored messages = %v, want %v", got, want)
	}
	projectPath, cwd, hash, _, count := session()
	if projectPath != "/proj/start" || cwd != "/proj/later" || hash != "" || count != 4 {
		t.Errorf("session: project_path = %q, cwd = %q, file_hash = %q, message_count = %d; want /proj/start, /proj/later, no hash, 4", projectPath, cwd, hash, count)
	}

	// Untouched content with a new mtime is continued too, and finds nothing.
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(path, later, later); err != nil {
		t.Fatal(err)
	}
	sync()
	if wholeParses != 1 || len(stored()) != 4 {
		t.Errorf("touched file: whole parses = %d, messages = %d, want 1 and 4", wholeParses, len(stored()))
	}

	// A rewritten file can't be continued and is parsed whole.
	write(line("u9", "user", "/proj/start", "2026-01-02T00:00:00Z", `"rewritten prompt, longer than the first one was"`) + head + tail)
	sync()
	if wholeParses != 2 {
		t.Errorf("rewritten file: whole parses = %d, want 2", wholeParses)
	}
	if got := stored(); got["u9"].Text == "" || len(got) != 5 {
		t.Errorf("rewritten file: stored = %v, want the new message added and the rest kept", got)
	}
}

// A source with one file per session reads every session until a complete
// import records its parser version, and from then on only the sessions
// whose file changed.
func TestPrepareSourceEnumeratesOnlyChangedSessions(t *testing.T) {
	database, err := db.New(filepath.Join(t.TempDir(), "changed.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	imp := New(database)

	mtime := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	newSession := func(id, text string, size int64, mtime time.Time) *ccsessions.ParsedSession {
		return &ccsessions.ParsedSession{
			SessionID: id, ImportID: id, FileSize: size, FileMtime: mtime,
			Messages: []ccsessions.ParsedMessage{{
				UUID: id + "-" + text, Type: "user", Sender: "human",
				TextContent: text, Timestamp: mtime, Sequence: 1,
			}},
		}
	}
	files := map[string]*ccsessions.ParsedSession{
		"a": newSession("a", "one", 10, mtime),
		"b": newSession("b", "two", 20, mtime),
	}
	fingerprint := "f1"
	all, changedCalls := 0, 0
	var parsed []string
	src := Source{
		Path:          "/data/antigravity",
		Provider:      "antigravity",
		ParserVersion: "1",
		EnumerateFn: func() ([]*ccsessions.ParsedSession, error) {
			all++
			return []*ccsessions.ParsedSession{files["a"], files["b"]}, nil
		},
		EnumerateChangedFn: func(unchanged func(string, int64, time.Time) bool) ([]*ccsessions.ParsedSession, error) {
			changedCalls++
			parsed = nil
			var out []*ccsessions.ParsedSession
			for _, id := range []string{"a", "b"} {
				if s := files[id]; !unchanged(id, s.FileSize, s.FileMtime) {
					parsed = append(parsed, id)
					out = append(out, s)
				}
			}
			return out, nil
		},
		FingerprintFn: func() (string, error) { return fingerprint, nil },
	}
	sync := func() {
		t.Helper()
		prepared, err := imp.PrepareSource(context.Background(), src, false)
		if err != nil {
			t.Fatalf("PrepareSource() error = %v", err)
		}
		if result, err := prepared.Run(context.Background(), nil); err != nil || len(result.Failures) > 0 {
			t.Fatalf("Run() error = %v, failures = %v", err, result.Failures)
		}
	}
	messages := func() int {
		t.Helper()
		var n int
		if err := database.QueryRow(`SELECT COUNT(*) FROM messages`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// Nothing vouches for the stored sessions yet: every session is read.
	sync()
	if all != 1 || changedCalls != 0 || messages() != 2 {
		t.Fatalf("first sync: all = %d, changed-only = %d, messages = %d; want 1, 0, 2", all, changedCalls, messages())
	}

	// One file grows: only it is read.
	files["b"] = newSession("b", "two more", 25, mtime.Add(time.Minute))
	fingerprint = "f2"
	sync()
	if all != 1 || changedCalls != 1 || !reflect.DeepEqual(parsed, []string{"b"}) || messages() != 3 {
		t.Fatalf("changed sync: all = %d, changed-only = %d, parsed = %v, messages = %d; want 1, 1, [b], 3", all, changedCalls, parsed, messages())
	}

	// A file whose stat moved without new messages is read once more, then
	// its recorded stat catches up and it is skipped.
	files["a"] = newSession("a", "one", 12, mtime.Add(2*time.Minute))
	fingerprint = "f3"
	sync()
	if !reflect.DeepEqual(parsed, []string{"a"}) {
		t.Fatalf("stat-only change: parsed = %v, want [a]", parsed)
	}
	fingerprint = "f4"
	sync()
	if len(parsed) != 0 {
		t.Fatalf("after stat refresh: parsed = %v, want none", parsed)
	}

	// A new parser version reads everything again.
	src.ParserVersion = "2"
	fingerprint = "f5"
	sync()
	if all != 2 {
		t.Fatalf("new parser version: all = %d, want 2", all)
	}
}

// A provider's directories are read as one source. A session in more than
// one is imported from its newest file, and a sync that follows imports
// nothing: the stored copy doesn't switch between the files on every pass,
// reading both in full each time.
func TestSourceWithSeveralDirectories(t *testing.T) {
	database, err := db.New(filepath.Join(t.TempDir(), "dirs.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()

	line := func(uuid, text string) string {
		return fmt.Sprintf(`{"type":"user","uuid":%q,"sessionId":"shared","cwd":"/proj","timestamp":"2026-01-01T00:00:00Z","message":{"role":"user","content":%q}}`+"\n", uuid, text)
	}
	write := func(path, data string, mtime time.Time) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	primary, extra := t.TempDir(), t.TempDir()
	// "shared" is in both: an older copy in the primary directory and a
	// newer, longer one in the extra directory.
	write(filepath.Join(primary, "p", "shared.jsonl"), line("s1", "older copy"), base)
	newer := filepath.Join(extra, "p", "shared.jsonl")
	write(newer, line("s1", "older copy")+line("s2", "newer copy"), base.Add(time.Hour))
	write(filepath.Join(primary, "p", "only-primary.jsonl"), line("p1", "primary session"), base)
	write(filepath.Join(extra, "p", "only-extra.jsonl"), line("e1", "extra session"), base)

	imp := New(database)
	src := Source{
		Path:       primary,
		ExtraPaths: []string{extra, filepath.Join(t.TempDir(), "gone")},
		ParseFn:    ccsessions.ParseFile,
		Provider:   "claude",
	}
	sync := func() ImportResult {
		t.Helper()
		prepared, err := imp.PrepareSource(context.Background(), src, false)
		if err != nil {
			t.Fatalf("PrepareSource() error = %v", err)
		}
		if prepared.Total != 3 {
			t.Fatalf("Total = %d, want 3 (each session once)", prepared.Total)
		}
		result, err := prepared.Run(context.Background(), nil)
		if err != nil || len(result.Failures) != 0 {
			t.Fatalf("Run() error = %v, failures = %v", err, result.Failures)
		}
		return result
	}

	if first := sync(); first.Imported != 3 {
		t.Fatalf("first sync imported %d, want 3", first.Imported)
	}
	var fileSize int64
	var count int
	if err := database.QueryRow(`SELECT file_size, message_count FROM sessions WHERE session_id = 'shared'`).Scan(&fileSize, &count); err != nil {
		t.Fatal(err)
	}
	newerInfo, err := os.Stat(newer)
	if err != nil {
		t.Fatal(err)
	}
	if fileSize != newerInfo.Size() || count != 2 {
		t.Errorf("shared session stored with size %d and %d messages, want the newer copy's %d and 2", fileSize, count, newerInfo.Size())
	}

	if second := sync(); second.Imported != 0 || second.Skipped != 3 {
		t.Errorf("second sync = %+v, want nothing imported and 3 skipped", second)
	}
}

func TestDefaultSourcesReadConfiguredDirectories(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	clearProviderDirEnv(t)
	t.Setenv("USERPROFILE", home)
	claudeConfig := filepath.Join(t.TempDir(), "claude")
	codexHome := filepath.Join(t.TempDir(), "codex")
	piSessions := filepath.Join(t.TempDir(), "pi-sessions")
	for _, dir := range []string{
		filepath.Join(home, ".claude", "projects"),
		filepath.Join(claudeConfig, "projects"),
		filepath.Join(codexHome, "sessions"),
		piSessions,
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("CLAUDE_CONFIG_DIR", claudeConfig)
	t.Setenv("CODEX_HOME", codexHome)
	t.Setenv("PI_CODING_AGENT_DIR", "")
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", piSessions)

	got := make(map[string][]string)
	for _, src := range DefaultSources(false) {
		if src.ParseFn != nil {
			got[src.Provider] = src.dirs()
		}
	}
	want := map[string][]string{
		"claude":            {filepath.Join(home, ".claude", "projects"), filepath.Join(claudeConfig, "projects")},
		"codex":             {filepath.Join(codexHome, "sessions")},
		pisessions.Provider: {piSessions},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("file sources read %q, want %q", got, want)
	}
}

// clearProviderDirEnv unsets the variables that move a provider's session
// directory, so a test that fakes HOME sees only what it creates, not the
// configuration of whoever runs it.
func clearProviderDirEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{"CLAUDE_CONFIG_DIR", "CODEX_HOME", "PI_CODING_AGENT_DIR", "PI_CODING_AGENT_SESSION_DIR"} {
		t.Setenv(name, "")
	}
}
