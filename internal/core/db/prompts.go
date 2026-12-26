package db

import "strings"

// injectedUserMessagePatterns are LIKE patterns for messages stored with the
// user role that the user did not type: text a coding agent's harness adds to
// the conversation. Each pattern is anchored at the start of the message, so
// a prompt that merely quotes one of these still counts as the user's.
// Patterns must not contain a single quote; UserPromptSQL inlines them.
var injectedUserMessagePatterns = []string{
	"This session is being continued%", // compaction summary
	"Resuming session from%",
	"[Request interrupted by user%", // interrupt marker
	"Warmup",
	"Base directory for this skill:%", // skill instructions
	"Caveat: The messages below%",     // older slash-command notice
	"<local-command-caveat>%",         // slash-command notice and output
	"<local-command-stdout>%",
	"<local-command-stderr>%",
	"<bash-stdout>%", // output of ! shell commands
	"<bash-stderr>%",
	"<bash-notification>%",
	"<task-notification>%", // background task results
	"<system-reminder>%",
	"<cross-session-message%",
	"Another Claude session sent a message:%",
	"# /loop — %",        // the /loop skill's instructions
	"[Image: source:%",   // where an attached image came from
	"[Image: original %", // an attached image's size
	"<recommended_plugins>%",
	"<turn_aborted>%",
	"<subagent_notification>%",
}

// ToolOutputSQL returns a SQL condition, true when the message aliased m holds
// a tool's output: its stored content has a tool_result block. m is always a
// constant alias, never input.
func ToolOutputSQL(m string) string {
	// CASE, not AND: SQLite may evaluate AND's sides in any order, and the
	// JSON functions fail on content that isn't JSON.
	return "(CASE WHEN json_valid(" + m + ".content) THEN" +
		" COALESCE(json_type(" + m + ".content, '$.content') = 'array', 0)" +
		" AND EXISTS (SELECT 1 FROM json_each(" + m + ".content, '$.content')" +
		" WHERE json_extract(value, '$.type') = 'tool_result') ELSE 0 END)"
}

// UserPromptSQL returns a SQL condition, true when the message aliased m was
// written by the user: a user-role message that is neither a tool's output
// (Claude Code stores tool results as user messages; their stored content
// holds a tool_result block) nor text the harness injected (see
// injectedUserMessagePatterns). m is always a constant alias, never input.
func UserPromptSQL(m string) string {
	parts := []string{
		m + ".type = 'user'",
		"NOT " + ToolOutputSQL(m),
	}
	for _, pattern := range injectedUserMessagePatterns {
		parts = append(parts, m+".text_content NOT LIKE '"+pattern+"'")
	}
	return "(" + strings.Join(parts, " AND ") + ")"
}
