package session

import (
	"regexp"
	"strings"
)

const (
	taskNotificationOpen  = "<task-notification>"
	taskNotificationClose = "</task-notification>"
)

// taskBookkeeping matches the parts of a task notification that only the
// agent needs: ids, paths, token counts and notes about how tasks work. The
// status goes too, since the summary states the outcome.
var taskBookkeeping = regexp.MustCompile(`(?s)<task-id>.*?</task-id>|<tool-use-id>.*?</tool-use-id>|<task-type>.*?</task-type>|` +
	`<output-file>.*?</output-file>|<status>.*?</status>|<usage>.*?</usage>|<note>.*?</note>`)

// ParseTaskNotification reads the message Claude Code adds to a conversation
// when a background task has news. summary says what happened, on one line;
// body is what the task reported (a subagent's result, a monitor's event),
// empty when it only finished. ok is false for any other text, including
// several notifications in one message.
func ParseTaskNotification(text string) (summary, body string, ok bool) {
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, taskNotificationOpen) {
		return "", "", false
	}
	// A result is free text that may itself quote notifications, so take it
	// out, up to its last closing tag, before reading the rest.
	rest, result := cutElement(strings.TrimPrefix(text, taskNotificationOpen), "result")
	if strings.Contains(rest, taskNotificationOpen) {
		return "", "", false
	}
	rest, event := cutElement(rest, "event")
	rest, summary = cutElement(rest, "summary")
	summary = strings.Join(strings.Fields(summary), " ")
	if summary == "" {
		return "", "", false
	}

	rest, after, _ := strings.Cut(rest, taskNotificationClose)
	if after = strings.TrimSpace(after); strings.HasPrefix(after, "Read the output file to retrieve the result:") {
		after = ""
	}
	// Whatever isn't known bookkeeping is kept, so new parts aren't lost.
	var parts []string
	for _, part := range []string{event, result, taskBookkeeping.ReplaceAllString(rest, ""), after} {
		if part = strings.TrimSpace(part); part != "" {
			parts = append(parts, part)
		}
	}
	return summary, strings.Join(parts, "\n\n"), true
}

// cutElement takes the element <tag>…</tag> out of text, up to its last
// closing tag, and returns the text without it and the element's content.
func cutElement(text, tag string) (rest, content string) {
	before, after, found := strings.Cut(text, "<"+tag+">")
	if !found {
		return text, ""
	}
	end := strings.LastIndex(after, "</"+tag+">")
	if end < 0 {
		return text, ""
	}
	return before + after[end+len("</"+tag+">"):], after[:end]
}
