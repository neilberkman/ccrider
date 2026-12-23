package ccsessions

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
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
	// Snapshot marks a complete, rewritable enumerated transcript. A changed
	// snapshot replaces previous messages, including any no longer present.
	Snapshot bool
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
	// SyncState, when a parser sets it, is an opaque record of where the
	// parse stopped. Handing it back to the parser's tail function parses
	// only what the file gained since. Empty when the parser can't continue.
	SyncState string
	FilePath  string
	FileSize  int64
	FileMtime time.Time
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
//
// The returned session's SyncState records where the parse stopped, so a later
// ParseFileTail can read only what was appended since.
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
	return parseOpenFile(file, path, syncState{})
}

// ParseFileTail parses what was appended to a Claude Code session file since
// the parse that produced state (a ParsedSession.SyncState). The returned
// session holds only the new entries, numbered as a full parse would number
// them, and its SyncState continues from the new end.
//
// ok is false when the file can't be continued from state: the state is
// empty or from another format version, the file is shorter than it was, or
// the bytes just before the recorded position are not the ones recorded, so
// the file was rewritten rather than appended to. The caller then parses the
// whole file with ParseFile.
func ParseFileTail(path, state string) (session *ParsedSession, ok bool, err error) {
	from, valid := decodeSyncState(state)
	if !valid {
		return nil, false, nil
	}
	file, ferr := os.Open(path)
	if ferr != nil {
		return nil, false, fmt.Errorf("failed to open file: %w", ferr)
	}
	defer func() {
		if cerr := file.Close(); cerr != nil && err == nil {
			err = fmt.Errorf("failed to close file: %w", cerr)
		}
	}()
	info, err := file.Stat()
	if err != nil {
		return nil, false, fmt.Errorf("failed to stat file: %w", err)
	}
	if info.Size() < from.Offset {
		return nil, false, nil
	}
	anchor, err := anchorAt(file, from.Offset)
	if err != nil {
		return nil, false, fmt.Errorf("failed to read file: %w", err)
	}
	if anchor != from.Anchor {
		return nil, false, nil
	}
	session, err = parseOpenFile(file, path, from)
	if err != nil {
		return nil, false, err
	}
	return session, true, nil
}

// parseOpenFile parses file from the position in from (the zero state for
// the whole file).
func parseOpenFile(file *os.File, path string, from syncState) (*ParsedSession, error) {
	// Get file info for metadata
	info, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("failed to stat file: %w", err)
	}
	if _, err := file.Seek(from.Offset, io.SeekStart); err != nil {
		return nil, fmt.Errorf("failed to seek file: %w", err)
	}

	// Initialize session with filename-based ID
	sessionID := filepath.Base(path)
	sessionID = sessionID[:len(sessionID)-len(filepath.Ext(sessionID))]

	session := &ParsedSession{
		SessionID: sessionID,
		FilePath:  path,
		FileSize:  info.Size(),
		FileMtime: info.ModTime(),
		Messages:  make([]ParsedMessage, 0),
	}

	// Calls to subagent tools that have no result yet. They are the only
	// tool names a later entry can need, so they are what a continued parse
	// carries over.
	open := make(map[string]string, len(from.Open))
	toolNames := make(map[string]string, len(from.Open))
	for id, name := range from.Open {
		open[id] = name
		toolNames[id] = name
	}

	lineNum := from.Lines
	parseLine := func(line []byte) {
		lineNum++

		var raw rawEntry
		if err := json.Unmarshal(line, &raw); err != nil {
			// Skip corrupted lines (null bytes, truncated writes, etc.)
			// rather than discarding the entire session
			return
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
			return
		}

		// Extract sessionId from messages if we haven't found it yet
		if raw.SessionID != "" && session.SessionID == sessionID {
			session.SessionID = raw.SessionID
		}

		// Parse message entries; silently skip unsupported message types
		msg, err := parseMessage(&raw, lineNum, toolNames, open)
		if err != nil {
			return
		}

		session.Messages = append(session.Messages, *msg)
	}

	// The state describes the file up to its last newline-terminated line.
	// A final line without a newline is parsed too, as it always has been,
	// but it may still be being written, so the next parse starts before it.
	next := from
	reader := bufio.NewReaderSize(file, 1024*1024)
	offset := from.Offset
	for {
		line, err := reader.ReadBytes('\n')
		terminated := len(line) > 0 && line[len(line)-1] == '\n'
		if !terminated && len(line) > 0 {
			next = syncState{Offset: offset, Lines: lineNum, Open: copyOpen(open)}
		}
		offset += int64(len(line))
		text := bytes.TrimSuffix(bytes.TrimSuffix(line, []byte{'\n'}), []byte{'\r'})
		if len(text) > 0 {
			parseLine(text)
		}
		if terminated {
			next = syncState{Offset: offset, Lines: lineNum, Open: open}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("error reading file: %w", err)
		}
	}

	next.Anchor, err = anchorAt(file, next.Offset)
	if err != nil {
		return nil, fmt.Errorf("error reading file: %w", err)
	}
	session.SyncState = next.encode()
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
// so far to their tool names; assistant entries add to it and user entries
// read it to decide which tool results to index. open tracks the calls to
// subagent tools that have no result yet.
func parseMessage(raw *rawEntry, sequence int, toolNames, open map[string]string) (*ParsedMessage, error) {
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
					delete(open, block.ToolUseID)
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
						if subagentTools[block.Name] {
							open[block.ID] = block.Name
						}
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
