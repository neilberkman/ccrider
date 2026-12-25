package tui

import (
	"math/rand"
	"strings"
	"testing"
	"time"

	"github.com/muesli/reflow/wordwrap"
)

func reflowWords(text string, width int) string {
	w := wordwrap.NewWriter(width)
	w.Breakpoints = nil
	_, _ = w.Write([]byte(text))
	_ = w.Close()
	return w.String()
}

// wrapWords gives what reflow's wordwrap gives, on text mixing words, runs of
// spaces, tabs, blank lines, wide characters and ANSI codes.
func TestWrapWordsMatchesReflow(t *testing.T) {
	pieces := []string{"a", "word", "longer-word", strings.Repeat("x", 30), " ", " ", " ", "   ", "\t", "\n", "\n\n", "日本語", "é", "🎉", "\u00a0", "\x1b[31m", "\x1b[0m", "\r", "\xff"}
	rng := rand.New(rand.NewSource(1))
	for range 20000 {
		var b strings.Builder
		for range rng.Intn(25) {
			b.WriteString(pieces[rng.Intn(len(pieces))])
		}
		text, width := b.String(), 1+rng.Intn(40)
		if got, want := wrapWords(text, width), reflowWords(text, width); got != want {
			t.Fatalf("width %d, %q:\ngot  %q\nwant %q", width, text, got, want)
		}
	}
}

// A long word without spaces, such as minified JSON, wraps in time that grows
// with its length, not with its square.
func TestWrapTextHandlesLongWords(t *testing.T) {
	start := time.Now()
	lines := strings.Split(wrapText(strings.Repeat("x", 500_000), 100), "\n")
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("wrapping a 500,000-character word took %v", took)
	}
	if len(lines) != 5000 {
		t.Errorf("got %d lines, want 5000", len(lines))
	}
}
