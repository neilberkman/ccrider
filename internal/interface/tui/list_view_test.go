package tui

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/mattn/go-runewidth"
)

var ansiCodes = regexp.MustCompile(`\x1b\[[0-9;]*m`)

func plain(s string) string { return ansiCodes.ReplaceAllString(s, "") }

var listNow = time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

func TestSessionRowsLineUp(t *testing.T) {
	sessions := []struct {
		s        sessionItem
		selected bool
	}{
		{sessionItem{ID: "a", Summary: "Fix the parser", Provider: "claude", LastCwd: "/work/app", MessageCount: 42, UpdatedAt: "2026-12-20T11:46:00Z"}, false},
		{sessionItem{ID: "b", Summary: "Long antigravity run", Provider: "antigravity-desktop", LastCwd: "/work/app", MessageCount: 1, UpdatedAt: "2026-12-18T12:00:00Z", Live: true}, true},
		{sessionItem{ID: "c", Summary: "Here and live", Provider: "codex", LastCwd: "/work/app", MessageCount: 3, UpdatedAt: "2026-12-20T09:00:00Z", MatchesCurrentDir: true, Live: true}, false},
		{sessionItem{ID: "d", Summary: "No provider", LastCwd: "/work/app", MessageCount: 7, UpdatedAt: "2026-11-01T12:00:00Z"}, false},
	}
	summaryCol, metaCol := -1, -1
	for _, c := range sessions {
		first, second := renderSessionRow(c.s, 80, c.selected, listNow)
		first, second = plain(first), plain(second)
		for _, line := range []string{first, second} {
			if w := runewidth.StringWidth(line); w != 80 {
				t.Errorf("%s: line %q is %d cells wide, want 80", c.s.ID, line, w)
			}
		}
		col := runewidth.StringWidth(first[:strings.Index(first, c.s.Summary)])
		meta := runewidth.StringWidth(second[:strings.Index(second, "/work/app")])
		if summaryCol == -1 {
			summaryCol, metaCol = col, meta
		}
		if col != summaryCol || meta != metaCol {
			t.Errorf("%s: summary at %d and folder at %d, want %d and %d", c.s.ID, col, meta, summaryCol, metaCol)
		}
		if strings.HasPrefix(first, ">") != c.selected {
			t.Errorf("%s: first line %q, selected %v", c.s.ID, first, c.selected)
		}
		if strings.HasSuffix(strings.TrimRight(second, " "), "LIVE") != c.s.Live {
			t.Errorf("%s: second line %q, live %v", c.s.ID, second, c.s.Live)
		}
		if strings.Contains(second, "· here") != c.s.MatchesCurrentDir {
			t.Errorf("%s: second line %q, in current folder %v", c.s.ID, second, c.s.MatchesCurrentDir)
		}
	}
	first, second := renderSessionRow(sessions[1].s, 80, true, listNow)
	if !strings.Contains(plain(first), "agy-desk ") || !strings.HasSuffix(strings.TrimRight(plain(first), " "), "2d") || !strings.Contains(plain(second), "1 msg ") {
		t.Errorf("rows = %q / %q, want provider agy-desk, age 2d and 1 msg", plain(first), plain(second))
	}
}

func TestSessionRowTruncatesToWidth(t *testing.T) {
	s := sessionItem{ID: "x", Summary: strings.Repeat("very long summary ", 20), Provider: "opencode", LastCwd: "/" + strings.Repeat("deep/", 30) + "end", MessageCount: 12345, UpdatedAt: "2026-12-20T11:59:30Z"}
	for _, width := range []int{120, 80, 60, 49, 40} {
		first, second := renderSessionRow(s, width, false, listNow)
		for _, line := range []string{plain(first), plain(second)} {
			if w := runewidth.StringWidth(line); w > width {
				t.Errorf("width %d: line %q is %d cells", width, line, w)
			}
		}
		if !strings.Contains(plain(first), "…") || !strings.Contains(plain(second), "end") {
			t.Errorf("width %d: %q / %q, want a cut summary and the folder's last part", width, plain(first), plain(second))
		}
		narrow := width < listNarrowWidth
		if strings.HasPrefix(plain(second), "  opencode · ") != narrow {
			t.Errorf("width %d: second line %q, provider on it: %v", width, plain(second), narrow)
		}
	}
}

func TestSessionTitleFallsBackToID(t *testing.T) {
	if got := sessionTitle(sessionItem{ID: "abc123def456789abc"}); got != "abc123def456…" {
		t.Errorf("long ID: %q", got)
	}
	if got := sessionTitle(sessionItem{ID: "short"}); got != "short" {
		t.Errorf("short ID: %q", got)
	}
}

func TestShortenPath(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip(err)
	}
	cases := []struct {
		path  string
		width int
		want  string
	}{
		{filepath.Join(home, "work", "ccrider"), 40, "~/work/ccrider"},
		{"/tmp", 40, "/tmp"},
		{"/Users/x/work/clients/acme/projects/api/server", 24, "/…/projects/api/server"},
		{"/Users/x/work/clients/acme/projects/api/server", 12, "/…/server"},
		{"/averyveryverylongfoldername", 10, "…oldername"},
	}
	for _, c := range cases {
		if got := shortenPath(c.path, c.width); got != c.want {
			t.Errorf("shortenPath(%q, %d) = %q, want %q", c.path, c.width, got, c.want)
		}
	}
}

func TestCompactAge(t *testing.T) {
	for ts, want := range map[string]string{
		"2026-12-20T11:59:30Z":            "now",
		"2026-12-20T11:46:00Z":            "14m",
		"2026-12-20T09:00:00Z":            "3h",
		"2026-12-18T12:00:00Z":            "2d",
		"2026-11-15T12:00:00Z":            "5w",
		"2026-04-20T12:00:00Z":            "8mo",
		"2024-12-01T12:00:00Z":            "2y",
		"2026-12-20 10:30:00.5 +0000 UTC": "1h",
		"not a time":                      "",
	} {
		if got := compactAge(ts, listNow); got != want {
			t.Errorf("compactAge(%q) = %q, want %q", ts, got, want)
		}
	}
}

func TestListFooterFitsTheWidth(t *testing.T) {
	headless := "a show headless (425 hidden)"
	if got := listFooter(200, headless); got != "↑↓ move · / search · "+headless+" · e export · y copy ID · ? help · q quit" {
		t.Errorf("wide footer = %q", got)
	}
	for _, width := range []int{80, 60} {
		got := listFooter(width, headless)
		if runewidth.StringWidth(got) > width {
			t.Errorf("footer at %d = %q, %d cells", width, got, runewidth.StringWidth(got))
		}
		for _, keep := range []string{"/ search", headless, "? help", "q quit"} {
			if !strings.Contains(got, keep) {
				t.Errorf("footer at %d = %q, want %q kept", width, got, keep)
			}
		}
	}
}

func TestSessionListItem_FilterValue(t *testing.T) {
	item := sessionListItem{session: sessionItem{Summary: "Fix bug", LastCwd: "/home/user/project"}}
	if fv := item.FilterValue(); !strings.Contains(fv, "Fix bug") || !strings.Contains(fv, "/home/user/project") {
		t.Errorf("FilterValue() = %q", fv)
	}
}
