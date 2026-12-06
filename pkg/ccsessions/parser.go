package ccsessions

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ParsedSession represents a fully parsed session file
type ParsedSession struct {
	SessionID string
	// ImportID is the stable database key for providers whose files do not
	// have a unique filename per session. Empty preserves filename-based keys.
	ImportID string
	// ResumeVia is the provider session id to resume in place of this one when
	// the provider CLI refuses to resume it directly. Empty means resume the
	// session itself.
	ResumeVia   string
	ProjectPath string
	Summary     string
	LeafUUID    string
	// Entrypoint is how the session was started, as named by its first
	// record that names one ("cli" for interactive, "sdk-cli" for headless
	// `claude -p` runs). Empty when no record names it.
	Entrypoint string
	Messages   []ParsedMessage
	FilePath   string
	FileSize   int64
	FileMtime  time.Time
}

// ParsedMessage represents a parsed JSONL message entry
type ParsedMessage struct {
	UUID        string
	ParentUUID  string
	Type        string
	Sender      string
	Content     json.RawMessage
	TextContent string
	Timestamp   time.Time
	Sequence    int
	IsSidechain bool
	CWD         string
	GitBranch   string
	Version     string
}

// rawEntry represents a raw JSONL line
type rawEntry struct {
	Type        string          `json:"type"`
	Summary     string          `json:"summary,omitempty"`
	LeafUUID    string          `json:"leafUuid,omitempty"`
	UUID        string          `json:"uuid,omitempty"`
	ParentUUID  string          `json:"parentUuid,omitempty"`
	SessionID   string          `json:"sessionId,omitempty"`
	Message     json.RawMessage `json:"message,omitempty"`
	Timestamp   string          `json:"timestamp,omitempty"`
	IsSidechain bool            `json:"isSidechain,omitempty"`
	CWD         string          `json:"cwd,omitempty"`
	GitBranch   string          `json:"gitBranch,omitempty"`
	Version     string          `json:"version,omitempty"`
	Entrypoint  string          `json:"entrypoint,omitempty"`
	// ToolUseResult is Claude Code's structured record of the tool result on
	// this line. Its shape depends on the tool; only asyncLaunch reads it.
	ToolUseResult json.RawMessage `json:"toolUseResult,omitempty"`
}

// ParseFile parses a Claude Code session JSONL file.
// Corrupted or unparseable lines are silently skipped so that a single bad line
// (e.g. null bytes from incomplete writes) doesn't discard the entire session.
func ParseFile(path string) (session *ParsedSession, err error) {
	file, ferr := os.Open(path)
	if ferr != nil {
		return nil, fmt.Errorf("failed to open file: %w", ferr)
	}
	defer func() {
		if cerr := file.Close(); cerr != nil && err == nil {
			err = fmt.Errorf("failed to close file: %w", cerr)
		}
	}()

	// Get file info for metadata
	info, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("failed to stat file: %w", err)
	}

	// Initialize session with filename-based ID
	sessionID := filepath.Base(path)
	sessionID = sessionID[:len(sessionID)-len(filepath.Ext(sessionID))]

	session = &ParsedSession{
		SessionID: sessionID,
		FilePath:  path,
		FileSize:  info.Size(),
		FileMtime: info.ModTime(),
		Messages:  make([]ParsedMessage, 0),
	}

	lineNum := 0
	toolNames := make(map[string]string)
	if err := ForEachLine(file, func(line []byte) error {
		lineNum++

		var raw rawEntry
		if err := json.Unmarshal(line, &raw); err != nil {
			// Skip corrupted lines (null bytes, truncated writes, etc.)
			// rather than discarding the entire session
			return nil
		}

		if session.Entrypoint == "" {
			session.Entrypoint = raw.Entrypoint
		}

		// Handle summary if present (may not be first line, or may not exist)
		if raw.Type == "summary" {
			session.Summary = raw.Summary
			session.LeafUUID = raw.LeafUUID
			// Extract sessionId from summary if available
			if raw.SessionID != "" {
				session.SessionID = raw.SessionID
			}
			return nil
		}

		// Extract sessionId from messages if we haven't found it yet
		if raw.SessionID != "" && session.SessionID == sessionID {
			session.SessionID = raw.SessionID
		}

		// Parse message entries; silently skip unsupported message types
		msg, err := parseMessage(&raw, lineNum, toolNames)
		if err != nil {
			return nil
		}

		session.Messages = append(session.Messages, *msg)
		return nil
	}); err != nil {
		return nil, fmt.Errorf("error reading file: %w", err)
	}

	return session, nil
}

// subagentTools names the tools whose result is a subagent's report: prose a
// model wrote to answer a question. Those results are indexed, except the
// receipt a background launch returns (see asyncLaunch). Every other tool's
// output (file reads, command output, search hits, MCP payloads, including
// ccrider's own search results) is left out of TextContent so it doesn't
// crowd conversation out of search.
//
// A tool is identified by the tool_use earlier in the same file. A result
// whose call isn't in the file is treated as an unnamed tool and not indexed.
var subagentTools = map[string]bool{
	"Agent": true,
	"Task":  true, // the Agent tool's earlier name
}

// asyncLaunchPrefix opens the receipt Claude Code returns when an agent is
// launched in the background, in versions that don't write a toolUseResult
// for it. The agent's report arrives later as a <task-notification> message,
// which is indexed as ordinary text.
const asyncLaunchPrefix = "Async agent launched"

// asyncLaunch reports whether a subagent tool result is only the receipt for
// a background launch rather than the agent's report.
func asyncLaunch(toolUseResult json.RawMessage, text string) bool {
	var record struct {
		Status  string `json:"status"`
		IsAsync bool   `json:"isAsync"`
	}
	// toolUseResult is an object for Agent results; for other shapes the
	// unmarshal fails and only the text is checked.
	if json.Unmarshal(toolUseResult, &record) == nil && (record.Status == "async_launched" || record.IsAsync) {
		return true
	}
	return strings.HasPrefix(strings.TrimSpace(text), asyncLaunchPrefix)
}

// contentBlock is one block of a message's content array.
type contentBlock struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
	// tool_use blocks
	ID   string `json:"id,omitempty"`
	Name string `json:"name,omitempty"`
	// tool_result blocks. Content is a plain string or an array of blocks,
	// depending on the tool.
	ToolUseID string          `json:"tool_use_id,omitempty"`
	Content   json.RawMessage `json:"content,omitempty"`
}

// toolResultText returns the text of a tool_result's content, which Claude
// Code writes either as a plain string or as an array of content blocks.
func toolResultText(content json.RawMessage) string {
	if len(content) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(content, &s); err == nil {
		return s
	}
	var blocks []contentBlock
	if err := json.Unmarshal(content, &blocks); err != nil {
		return ""
	}
	var parts []string
	for _, b := range blocks {
		if b.Type == "text" && b.Text != "" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// parseMessage parses one transcript entry. toolNames maps tool_use ids seen
// so far in the file to their tool names; assistant entries add to it and user
// entries read it to decide which tool results to index.
func parseMessage(raw *rawEntry, sequence int, toolNames map[string]string) (*ParsedMessage, error) {
	msg := &ParsedMessage{
		UUID:        raw.UUID,
		ParentUUID:  raw.ParentUUID,
		Type:        raw.Type,
		Sequence:    sequence,
		IsSidechain: raw.IsSidechain,
		CWD:         raw.CWD,
		GitBranch:   raw.GitBranch,
		Version:     raw.Version,
		Content:     raw.Message,
	}

	// Parse timestamp
	if raw.Timestamp != "" {
		t, err := time.Parse(time.RFC3339, raw.Timestamp)
		if err != nil {
			return nil, fmt.Errorf("invalid timestamp: %w", err)
		}
		msg.Timestamp = t
	}

	// Extract text content and sender based on type
	switch raw.Type {
	case "user":
		// Try array format first (newer format with tool_use/tool_result)
		var userMsgArray struct {
			Content []contentBlock `json:"content"`
		}
		if err := json.Unmarshal(raw.Message, &userMsgArray); err == nil {
			for _, block := range userMsgArray.Content {
				switch block.Type {
				case "text":
					msg.TextContent += block.Text + "\n"
				case "tool_result":
					// Only a subagent's report is indexed; see subagentTools.
					if subagentTools[toolNames[block.ToolUseID]] {
						text := toolResultText(block.Content)
						if text != "" && !asyncLaunch(raw.ToolUseResult, text) {
							msg.TextContent += text + "\n"
						}
					}
				}
			}
			msg.Sender = "human"
		} else {
			// Fall back to string format (older format)
			var userMsgString struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			}
			if err := json.Unmarshal(raw.Message, &userMsgString); err == nil {
				msg.TextContent = userMsgString.Content
				msg.Sender = "human"
			}
		}

	case "assistant":
		var assistantMsg struct {
			Content []contentBlock `json:"content"`
		}
		if err := json.Unmarshal(raw.Message, &assistantMsg); err == nil {
			for _, block := range assistantMsg.Content {
				switch block.Type {
				case "text":
					msg.TextContent += block.Text + "\n"
				case "tool_use":
					// Remembered so the matching tool_result, which names
					// only the call id, can be judged by the tool's name.
					if block.ID != "" {
						toolNames[block.ID] = block.Name
					}
				}
			}
			msg.Sender = "assistant"
		}

	case "system", "file-history-snapshot", "queue-operation":
		// These types don't have extractable text content
		msg.TextContent = ""

	default:
		// Unknown message type - warn but don't fail
		// Just store the type and continue processing
		msg.TextContent = ""
		msg.Sender = "unknown"
	}

	return msg, nil
}
