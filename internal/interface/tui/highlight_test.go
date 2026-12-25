package tui

import (
	"regexp"
	"strings"
	"testing"
)

var colorCodes = regexp.MustCompile(`\x1b\[[0-9;]*m`)

// Some characters change byte length when lower-cased (Ⱥ grows, İ shrinks).
func TestHighlightKeepsTextWhenLowerCaseChangesLength(t *testing.T) {
	for _, tc := range []struct{ text, query string }{
		{"ȺȺȺȺ x", "x"},
		{"İİİİ привет", "ПРИВЕТ"},
		{"aȺb Ⱥ", "ⱥ"},
		{"straße", "STRAẞE"},
		{"i", "İ"},
	} {
		for name, got := range map[string]string{
			"search result": highlightTerms(tc.text, []string{tc.query}),
			"session line":  highlightLineWithOccurrence(tc.text, tc.query, true, 0),
		} {
			if plain := colorCodes.ReplaceAllString(got, ""); plain != tc.text {
				t.Errorf("%s: highlighting %q in %q gave %q", name, tc.query, tc.text, plain)
			}
		}
	}
}

func TestCutFold(t *testing.T) {
	for _, tc := range []struct{ text, query, want string }{
		{"say Hello", "hello", "Hello"},
		{"ȺȺ xY z", "Xy", "xY"},
		{"İİ привет!", "ПРИВЕТ", "привет"},
		{"aȺb", "ⱥ", "Ⱥ"},
		{"straße", "STRAẞE", "straße"},
		{"i", "İ", "i"},
		{"abc", "z", ""},
	} {
		before, match, after, _, found := cutFold(tc.text, strings.ToLower(tc.text), strings.ToLower(tc.query))
		if match != tc.want || found != (tc.want != "") || before+match+after != tc.text {
			t.Errorf("cutFold(%q, %q) = %q, %q, %q, %v; want match %q", tc.text, tc.query, before, match, after, found, tc.want)
		}
	}
}
