package session

import "testing"

func TestParseTaskNotification(t *testing.T) {
	const ids = "<task-notification>\n<task-id>b1</task-id>\n<tool-use-id>toolu_1</tool-use-id>\n<output-file>/tmp/b1.output</output-file>\n<status>completed</status>\n"
	for _, tc := range []struct {
		name, text, summary, body string
		ok                        bool
	}{
		{"command", ids + "<summary>Background command \"Run tests\" completed (exit code 0)</summary>\n</task-notification>",
			`Background command "Run tests" completed (exit code 0)`, "", true},
		{"agent result", ids + "<summary>Agent \"Review\" finished</summary>\n<note>May notify again.</note>\n<result>Two bugs.\n\nSee <task-notification> handling.</result>\n<usage><subagent_tokens>9</subagent_tokens></usage>\n</task-notification>",
			`Agent "Review" finished`, "Two bugs.\n\nSee <task-notification> handling.", true},
		{"monitor event", "<task-notification>\n<task-id>b1</task-id>\n<summary>Monitor event: \"CI\"</summary>\n<event>build: failed</event>\n</task-notification>",
			`Monitor event: "CI"`, "build: failed", true},
		{"output file hint", ids + "<summary>Done</summary>\n</task-notification>\nRead the output file to retrieve the result: /tmp/b1.output", "Done", "", true},
		{"unknown part kept", ids + "<summary>Done</summary>\n<failures>x.go</failures>\n</task-notification>", "Done", "<failures>x.go</failures>", true},
		{"two notifications", ids + "<summary>One</summary>\n</task-notification>\n" + ids + "<summary>Two</summary>\n</task-notification>", "", "", false},
		{"no summary", ids + "</task-notification>", "", "", false},
		{"quoted by the user", "what does <task-notification> mean?", "", "", false},
	} {
		summary, body, ok := ParseTaskNotification(tc.text)
		if summary != tc.summary || body != tc.body || ok != tc.ok {
			t.Errorf("%s: got (%q, %q, %v), want (%q, %q, %v)", tc.name, summary, body, ok, tc.summary, tc.body, tc.ok)
		}
	}
}

func TestParsePeerMessage(t *testing.T) {
	for _, tc := range []struct {
		name, text, from, body string
		ok                     bool
	}{
		{"named session", "Another Claude session sent a message:\n<cross-session-message from=\"uds:/tmp/1.sock\" from-name=\"demo-7a\" from-mode=\"bypass\">\nReleased.\n\nGo ahead.\n</cross-session-message>\n\nThis came from another Claude session.",
			"demo-7a", "Released.\n\nGo ahead.", true},
		{"agent without a name", "Another Claude session sent a message:\n<agent-message from=\"a1c4\">\nDone.\n</agent-message>\n\nThat agent works for you.", "", "Done.", true},
		{"quoted by the user", "why did it say Another Claude session sent a message: <agent-message from=\"a\">x</agent-message>", "", "", false},
		{"no message", "Another Claude session sent a message: hello", "", "", false},
	} {
		from, body, ok := ParsePeerMessage(tc.text)
		if from != tc.from || body != tc.body || ok != tc.ok {
			t.Errorf("%s: got (%q, %q, %v), want (%q, %q, %v)", tc.name, from, body, ok, tc.from, tc.body, tc.ok)
		}
	}
}
