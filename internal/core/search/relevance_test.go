package search

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/neilberkman/ccrider/internal/core/db"
)

type testMessage struct {
	text string
	age  time.Duration
}

type testSession struct {
	id, project, provider string
	messages              []testMessage
}

// relevanceDB stores the sessions beside a background session of unrelated
// messages. bm25 weighs a word by how few messages hold it, so with only a
// handful of messages every word would weigh next to nothing.
func relevanceDB(t *testing.T, sessions ...testSession) *db.DB {
	t.Helper()
	var background []testMessage
	for i := range 30 {
		background = append(background, testMessage{fmt.Sprintf("lunch menu %d had soup, salad and bread", i), 50 * day})
	}
	sessions = append(sessions, testSession{id: "background", project: "/elsewhere", messages: background})
	database, err := db.New(filepath.Join(t.TempDir(), "relevance.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	now := time.Now().UTC()
	for _, s := range sessions {
		provider := s.provider
		if provider == "" {
			provider = "claude"
		}
		res, err := database.Exec(`INSERT INTO sessions (session_id, project_path, summary, provider, created_at, updated_at)
			VALUES (?, ?, ?, ?, datetime('now'), datetime('now'))`, s.id, s.project, "Session "+s.id, provider)
		if err != nil {
			t.Fatal(err)
		}
		row, err := res.LastInsertId()
		if err != nil {
			t.Fatal(err)
		}
		for i, m := range s.messages {
			if _, err := database.Exec(`INSERT INTO messages (uuid, session_id, type, text_content, timestamp, sequence)
				VALUES (?, ?, 'user', ?, ?, ?)`, fmt.Sprintf("%s-%d", s.id, i), row, m.text, now.Add(-m.age).Format(time.RFC3339), i+1); err != nil {
				t.Fatal(err)
			}
		}
	}
	return database
}

func sessionIDs(results []SessionSearchResult) []string {
	var ids []string
	for _, r := range results {
		ids = append(ids, r.SessionID)
	}
	return ids
}

const day = 24 * time.Hour

func TestRelevanceRanksRareWordsAboveRepeatedCommonOnes(t *testing.T) {
	var noisy []testMessage
	for range 12 {
		noisy = append(noisy, testMessage{"the parser changed again today", day})
	}
	database := relevanceDB(t,
		testSession{id: "noisy", project: "/p", messages: noisy},
		testSession{id: "answer", project: "/p", messages: []testMessage{
			{"we looked at the logs", day},
			{"the parser crashed on latin1 labels", day},
		}},
	)
	results, err := SearchWithFilters(database, SearchFilters{Query: "parser crash latin1 labels"})
	if err != nil {
		t.Fatal(err)
	}
	if ids := sessionIDs(results); len(ids) == 0 || ids[0] != "answer" {
		t.Errorf("sessions = %v, want answer first", ids)
	}
}

func TestRelevanceFindsWordsSpreadOverMessages(t *testing.T) {
	database := relevanceDB(t, testSession{id: "spread", project: "/p", messages: []testMessage{
		{"please deploy the api", day},
		{"use the staging cluster", day},
	}})
	results, err := SearchWithFilters(database, SearchFilters{Query: "deploy staging"})
	if err != nil {
		t.Fatal(err)
	}
	if ids := sessionIDs(results); len(ids) != 1 || ids[0] != "spread" {
		t.Errorf("relevance: sessions = %v, want [spread]", ids)
	}
	results, err = SearchWithFilters(database, SearchFilters{Query: "deploy staging", Sort: SortRecent})
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 0 {
		t.Errorf("recent: sessions = %v, want none, since no one message has both words", sessionIDs(results))
	}
}

func TestRelevanceMatch(t *testing.T) {
	cases := []struct{ query, want string }{
		{"what did we decide about the parser", `"decide" OR "parser"`},
		{"what is the", `"what" "is" "the"`},
		{`"the parser" crash`, `"the parser" OR "crash"`},
		{`"exact phrase"`, `"exact phrase"`},
		{"pars* crash", `"pars"* OR "crash"`},
		{"deploy", `"deploy"`},
		{"Why, then?", `"Why," "then?"`},
		{`say "hello`, `"say" OR """hello"`},
		{"4 tests, 0 failures", `"4" OR "tests," OR "0" OR "failures"`},
	}
	for _, c := range cases {
		if got := relevanceMatch(c.query); got != c.want {
			t.Errorf("relevanceMatch(%q) = %s, want %s", c.query, got, c.want)
		}
	}
}

func TestRecencySettlesEqualMatchesButNotStrongOnes(t *testing.T) {
	database := relevanceDB(t,
		testSession{id: "old", project: "/p", messages: []testMessage{{"rotated the gateway signing key", 200 * day}}},
		testSession{id: "new", project: "/p", messages: []testMessage{{"rotated the gateway signing key", day}}},
	)
	results, err := SearchWithFilters(database, SearchFilters{Query: "gateway signing key"})
	if err != nil {
		t.Fatal(err)
	}
	if ids := sessionIDs(results); strings.Join(ids, ",") != "new,old" {
		t.Errorf("equal matches: sessions = %v, want new before old", ids)
	}

	database = relevanceDB(t,
		testSession{id: "old-exact", project: "/p", messages: []testMessage{{"rotated the gateway signing key for pelican", 200 * day}}},
		testSession{id: "new-loose", project: "/p", messages: []testMessage{{"pelican notes", day}}},
	)
	results, err = SearchWithFilters(database, SearchFilters{Query: "pelican gateway signing key rotated"})
	if err != nil {
		t.Fatal(err)
	}
	if ids := sessionIDs(results); len(ids) == 0 || ids[0] != "old-exact" {
		t.Errorf("strong old match: sessions = %v, want old-exact first", ids)
	}
}

func TestSessionUpdatedAtIsNewestMatchWhenSortedByRelevance(t *testing.T) {
	database := relevanceDB(t, testSession{id: "s", project: "/p", messages: []testMessage{
		{"tuning the parser and the lexer and the parser", 10 * day},
		{"parser", day},
	}})
	results, err := SearchWithFilters(database, SearchFilters{Query: "parser lexer"})
	if err != nil || len(results) != 1 {
		t.Fatalf("results = %v, err = %v", results, err)
	}
	if got := parseDBTimestamp(results[0].UpdatedAt); time.Since(got) > 2*day {
		t.Errorf("UpdatedAt = %s, want the newest match, a day old", results[0].UpdatedAt)
	}
	if len(results[0].Matches) != 2 || !strings.Contains(results[0].Matches[0].MessageText, "lexer") {
		t.Errorf("matches = %+v, want the message with both words first", results[0].Matches)
	}
}

// Newer matches elsewhere cannot fill the limit before a filter applies.
func TestFiltersApplyBeforeTheMatchLimit(t *testing.T) {
	var crowd []testMessage
	for range 5 {
		crowd = append(crowd, testMessage{"parser work", day})
	}
	database := relevanceDB(t,
		testSession{id: "crowd", project: "/work/alpha", provider: "codex", messages: crowd},
		testSession{id: "wanted", project: "/work/beta", messages: []testMessage{{"parser work", 30 * day}}},
	)
	for _, sortBy := range []string{SortRelevance, SortRecent} {
		for name, q := range map[string]matchQuery{
			"project":         {project: "beta"},
			"provider":        {provider: "claude"},
			"current session": {currentSession: "wanted"},
			"exclude current": {currentSession: "crowd", excludeCurrent: true},
			"before date":     {before: time.Now().Add(-10 * day).UTC().Format(time.RFC3339)},
		} {
			q.text, q.table, q.limit, q.sort = "parser", "messages_fts", 3, sortBy
			hits, err := search(context.Background(), database, q)
			if err != nil {
				t.Fatal(err)
			}
			if len(hits) != 1 || hits[0].SessionID != "wanted" {
				var got []string
				for _, h := range hits {
					got = append(got, h.SessionID)
				}
				t.Errorf("%s, %s: matched %v, want only wanted", sortBy, name, got)
			}
		}
	}
}

func TestSortRecentListsNewestFirst(t *testing.T) {
	database := relevanceDB(t,
		testSession{id: "older", project: "/p", messages: []testMessage{{"parser parser parser crash", 5 * day}}},
		testSession{id: "newer", project: "/p", messages: []testMessage{{"parser crash", day}}},
	)
	results, err := SearchWithFilters(database, SearchFilters{Query: "parser crash", Sort: "recent"})
	if err != nil {
		t.Fatal(err)
	}
	if ids := sessionIDs(results); strings.Join(ids, ",") != "newer,older" {
		t.Errorf("sessions = %v, want newer, older", ids)
	}
}

func TestNormalizeSort(t *testing.T) {
	for in, want := range map[string]string{"": SortRelevance, "relevance": SortRelevance, "Best": SortRelevance, "recent": SortRecent, " newest ": SortRecent, "date": SortRecent} {
		if got, err := NormalizeSort(in); err != nil || got != want {
			t.Errorf("NormalizeSort(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := NormalizeSort("oldest"); !errors.Is(err, ErrInvalidSort) {
		t.Errorf("NormalizeSort(oldest) error = %v, want ErrInvalidSort", err)
	}
	database := relevanceDB(t)
	if _, err := SearchWithFilters(database, SearchFilters{Query: "parser", Sort: "oldest"}); !errors.Is(err, ErrInvalidSort) {
		t.Errorf("SearchWithFilters with sort oldest: error = %v, want ErrInvalidSort", err)
	}
}

func TestParseQueryReadsSort(t *testing.T) {
	f := ParseQuery("sort:recent deploy staging")
	if f.Sort != "recent" || f.Query != "deploy staging" {
		t.Errorf("ParseQuery = sort %q, query %q", f.Sort, f.Query)
	}
}

func TestHighlightTerms(t *testing.T) {
	cases := map[string]string{
		`what did we decide about the parser`: "decide|parser",
		`"the parser" crash`:                  "the parser|crash",
		`pars* crash`:                         "pars|crash",
		`what is the`:                         "what|is|the",
	}
	for query, want := range cases {
		if got := strings.Join(HighlightTerms(query), "|"); got != want {
			t.Errorf("HighlightTerms(%q) = %q, want %q", query, got, want)
		}
	}
}
