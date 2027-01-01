package search

import (
	"context"
	"strings"
	"testing"
)

func setEntrypoint(t *testing.T, exec func(string, ...interface{}) error, id, entrypoint string) {
	t.Helper()
	if err := exec(`UPDATE sessions SET entrypoint = ? WHERE session_id = ?`, entrypoint, id); err != nil {
		t.Fatal(err)
	}
}

// Codex's approval checks copy the conversation that asked, so they rank after
// it however well they match; other sub-agents rank on their matches.
func TestApprovalChecksRankLast(t *testing.T) {
	check := "The following is the Codex agent history whose request action you are assessing. zebra zebra parser"
	database := relevanceDB(t,
		testSession{id: "check", provider: "codex", project: "/p", messages: []testMessage{{check, day}, {"zebra parser zebra", day}, {"zebra parser", day}}},
		testSession{id: "worker", provider: "codex", project: "/p", messages: []testMessage{{"zebra parser zebra parser", day}, {"zebra parser", day}}},
		testSession{id: "conversation", project: "/p", messages: []testMessage{{"a long note that mentions the zebra parser once among plenty of other words", 20 * day}}},
	)
	run := func(q string, args ...interface{}) error { _, err := database.Exec(q, args...); return err }
	setEntrypoint(t, run, "check", "subagent")
	setEntrypoint(t, run, "worker", "subagent")

	order := func(f SearchFilters) string {
		t.Helper()
		results, err := SearchWithFilters(database, f)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, r := range results {
			ids = append(ids, r.SessionID)
		}
		return strings.Join(ids, " ")
	}
	if got := order(SearchFilters{Query: "zebra parser"}); got != "worker conversation check" {
		t.Errorf("order = %q, want the approval check last", got)
	}
	if got := order(SearchFilters{Query: "zebra parser", HideHeadless: true}); got != "conversation" {
		t.Errorf("headless hidden: %q, want only the conversation", got)
	}

	for _, tc := range []struct {
		name    string
		filters SearchFilters
		want    int
	}{
		{"both", SearchFilters{Query: "zebra parser", HideHeadless: true}, 2},
		{"project", SearchFilters{Query: "zebra", ProjectPath: "/elsewhere"}, 0},
		{"every word in one message", SearchFilters{Query: "assessing parser", Sort: SortRecent}, 1},
		{"no match", SearchFilters{Query: "giraffe"}, 0},
		{"too short", SearchFilters{Query: "z"}, 0},
	} {
		if n, more, err := CountHeadlessMatches(context.Background(), database, tc.filters); err != nil || n != tc.want || more {
			t.Errorf("%s: count = %d, more %v, %v; want %d", tc.name, n, more, err, tc.want)
		}
	}
}
