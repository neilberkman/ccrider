package llm

import (
	"strings"
	"testing"
)

func TestSummaryTextKeepsWholeCharacters(t *testing.T) {
	got := formatMessages([]Message{{Type: "user", Content: strings.Repeat("я", MaxContentLen+1)}})
	if want := "Human: " + strings.Repeat("я", MaxContentLen/2) + "...\n\n"; got != want {
		t.Errorf("formatMessages() = %q, want %q", got, want)
	}

	oneLine, _ := parseSummaryResponse(strings.Repeat("é", 101))
	if want := strings.Repeat("é", 48) + "..."; oneLine != want {
		t.Errorf("parseSummaryResponse() one line = %q, want %q", oneLine, want)
	}

	if got, want := cleanSummary("The user привет"), "Привет"; got != want {
		t.Errorf("cleanSummary() = %q, want %q", got, want)
	}
}
