package importer

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/neilberkman/ccrider/internal/core/config"
	"github.com/neilberkman/ccrider/internal/core/db"
)

func TestRovoSnapshotSync(t *testing.T) {
	const id = "08d49ef2-7d64-431f-be89-5e0f334c781a"
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	root := filepath.Join(home, ".rovo", "sessions")
	dir := filepath.Join(root, id)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name, data string) {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		// Preserve mtimes so same-size edits cannot be detected by stat.
		stamp := time.Unix(1760000000, 0)
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	source := func() Source {
		for _, src := range DefaultSources(true) {
			if src.Provider == "rovo" {
				return src
			}
		}
		return Source{}
	}
	if source().Provider != "" {
		t.Fatal("Rovo discovery requires explicit opt-in")
	}
	if err := config.Save(&config.Config{RovoEnabled: true}); err != nil {
		t.Fatal(err)
	}
	src := source()
	if src.Path != root || src.EnumerateFn == nil {
		t.Fatalf("missing Rovo source: %+v", src)
	}
	database, err := db.New(filepath.Join(home, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	imp := New(database)
	sync := func(imported, skipped int) {
		t.Helper()
		prepared, err := imp.PrepareSource(t.Context(), src, false)
		if err != nil {
			t.Fatal(err)
		}
		result, err := prepared.Run(t.Context(), nil)
		if err != nil || len(result.Failures) > 0 || result.Imported != imported || result.Skipped != skipped {
			t.Fatalf("sync: %+v, %v", result, err)
		}
	}
	matches := func(term string, want int) {
		t.Helper()
		var n int
		if err := database.QueryRow(`SELECT count(*) FROM messages_fts WHERE messages_fts MATCH ?`, term).Scan(&n); err != nil || n != want {
			t.Fatalf("search %q: got %d, want %d, %v", term, n, want, err)
		}
	}
	const request = `{"id":"` + id + `","prompts":["garden"],"message_history":[{"kind":"request","parts":[{"part_kind":"user-prompt","content":"injected"},{"part_kind":"user-prompt","content":"garden"}]}`
	const response = `,{"kind":"response","parts":[{"part_kind":"text","content":"%s"}]}]}`
	const meta = `{"workspace_path":%q,"title":"%s"}`
	write("metadata.json", fmt.Sprintf(meta, home, "first"))
	write("session_context.json", request+fmt.Sprintf(response, "violets"))
	sync(1, 0)
	sync(0, 1)
	matches("garden", 1)
	matches("violets", 1)
	matches("injected", 0)
	write("metadata.json", fmt.Sprintf(meta, home, "other"))
	sync(1, 0)
	write("session_context.json", request+fmt.Sprintf(response, "orchids"))
	sync(1, 0)
	matches("violets", 0)
	matches("orchids", 1)
	write("session_context.json", request)
	sync(0, 0)
	matches("orchids", 1)
	write("session_context.json", request+`]}`)
	sync(1, 0)
	matches("orchids", 0)
	matches("garden", 1)
	var title string
	var count int
	if err := database.QueryRow(`SELECT summary, message_count FROM sessions WHERE session_id=? AND provider='rovo'`, "rovo-"+id).Scan(&title, &count); err != nil || title != "other" || count != 1 {
		t.Fatalf("session: title=%q count=%d err=%v", title, count, err)
	}
}
