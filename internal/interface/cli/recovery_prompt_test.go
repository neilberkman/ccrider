package cli

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/neilberkman/ccrider/internal/core/db"
)

func TestRecoveryPromptKeepsWholeCharacters(t *testing.T) {
	long := []db.SessionMessage{{Type: "user", Content: strings.Repeat("日本語", 200)}}
	got := buildRecoveryPrompt(&db.RecoveryContext{FirstMsgs: long, LastMsgs: long})

	if !utf8.ValidString(got) {
		t.Fatal("prompt is not valid UTF-8")
	}
	want := "**User**: " + strings.Repeat("日本語", 55) + "日...\n"
	if n := strings.Count(got, want); n != 2 {
		t.Errorf("found the 500-byte excerpt %d times, want 2", n)
	}
}
