package db

import (
	"path/filepath"
	"testing"
	"time"
)

func TestCountHeadlessSince(t *testing.T) {
	database, err := New(filepath.Join(t.TempDir(), "since.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	now := time.Now().UTC().Truncate(time.Second)
	for _, s := range []struct {
		id, entrypoint, project, provider string
		age                               time.Duration
	}{
		{"new-run", "sdk-cli", "/a", "claude", time.Hour},
		{"same-time", "exec", "/b", "codex", 2 * time.Hour},
		{"old-run", "subagent", "/a", "codex", 50 * time.Hour},
		{"person", "cli", "/a", "claude", time.Hour},
	} {
		if _, err := database.Exec(`INSERT INTO sessions (session_id, project_path, provider, entrypoint, updated_at) VALUES (?, ?, ?, ?, ?)`,
			s.id, s.project, s.provider, s.entrypoint, now.Add(-s.age)); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name  string
		opts  ListSessionsOptions
		since time.Time
		want  int
	}{
		{"all", ListSessionsOptions{}, time.Time{}, 3},
		{"since, in another time zone", ListSessionsOptions{}, now.Add(-2 * time.Hour).In(time.FixedZone("x", -8*3600)), 2},
		{"project", ListSessionsOptions{ProjectPath: "/a"}, time.Time{}, 2},
		{"provider", ListSessionsOptions{Provider: "codex"}, now.Add(-3 * time.Hour), 1},
	} {
		if got, err := database.CountHeadlessSince(tc.opts, tc.since); err != nil || got != tc.want {
			t.Errorf("%s: got %d, %v; want %d", tc.name, got, err, tc.want)
		}
	}
}
