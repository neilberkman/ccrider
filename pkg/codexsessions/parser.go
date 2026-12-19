package codexsessions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/neilberkman/ccrider/pkg/ccsessions"
)

type rawLine struct {
	Timestamp string          `json:"timestamp"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload"`
}

type sessionMetaPayload struct {
	ID string `json:"id"`
	// RootID is Codex's session_id, documented as the root thread's id.
	RootID            string          `json:"session_id"`
	CWD               string          `json:"cwd"`
	CLIVersion        string          `json:"cli_version"`
	MultiAgentVersion string          `json:"multi_agent_version"`
	Source            json.RawMessage `json:"source"`
}

// resumesThroughRoot reports whether Codex refuses a direct resume of this
// thread. Codex resumes a multi-agent v2 thread_spawn sub-agent only through
// its loaded parent (app-server can_accept_direct_input); every other source,
// v1 sub-agents included, resumes directly.
func (m sessionMetaPayload) resumesThroughRoot() bool {
	if m.MultiAgentVersion != "v2" {
		return false
	}
	var src struct {
		SubAgent struct {
			ThreadSpawn json.RawMessage `json:"thread_spawn"`
		} `json:"subagent"`
	}
	if err := json.Unmarshal(m.Source, &src); err != nil {
		return false
	}
	return len(src.SubAgent.ThreadSpawn) > 0 && string(src.SubAgent.ThreadSpawn) != "null"
}

type turnContextPayload struct {
	CWD   string `json:"cwd"`
	Model string `json:"model"`
}

type eventMsgPayload struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

type responseItemPayload struct {
	Type    string          `json:"type"`
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

// isSystemBoilerplate detects Codex CLI system instructions that get
// emitted as role=user response_item messages instead of role=developer.
func isSystemBoilerplate(text string) bool {
	return strings.HasPrefix(text, "# AGENTS.md") ||
		strings.HasPrefix(text, "<environment_context>") ||
		strings.HasPrefix(text, "<system-reminder>")
}

// resumeVia returns the session to resume in place of this thread, or "".
func (m sessionMetaPayload) resumeVia() string {
	if m.RootID != "" && m.RootID != m.ID && m.resumesThroughRoot() {
		return m.RootID
	}
	return ""
}

// entrypoint records how Codex started the thread: its source ("cli",
// "vscode", "exec", ...), or "subagent" for every sub-agent shape. It is ""
// when the source is missing or unreadable.
func (m sessionMetaPayload) entrypoint() string {
	var name string
	if json.Unmarshal(m.Source, &name) == nil {
		return name
	}
	var src map[string]json.RawMessage
	if json.Unmarshal(m.Source, &src) == nil {
		if _, ok := src["subagent"]; ok {
			return "subagent"
		}
	}
	return ""
}

var errStop = errors.New("stop")

// readFirstSessionMeta returns the first session_meta of the rollout at path,
// reading no further. Codex rollouts can run to gigabytes, so backfilling a
// field must not parse the whole transcript. found is false when the file
// has none.
func readFirstSessionMeta(path string) (meta sessionMetaPayload, found bool, err error) {
	file, err := openRolloutFile(path)
	if err != nil {
		return meta, false, err
	}
	defer func() { _ = file.Close() }()

	err = ccsessions.ForEachLine(file, func(line []byte) error {
		var raw rawLine
		if json.Unmarshal(line, &raw) != nil || raw.Type != "session_meta" {
			return nil
		}
		if json.Unmarshal(raw.Payload, &meta) == nil {
			found = true
			return errStop
		}
		return nil
	})
	if err != nil && !errors.Is(err, errStop) {
		return meta, false, err
	}
	return meta, found, nil
}

// ReadResumeVia returns the ParsedSession.ResumeVia that ParseFile would
// record for path, reading only the file's first session_meta line.
func ReadResumeVia(path string) (string, error) {
	meta, found, err := readFirstSessionMeta(path)
	if err != nil || !found {
		return "", err
	}
	return meta.resumeVia(), nil
}

// ReadEntrypoint returns the ParsedSession.Entrypoint that ParseFile would
// record for path, reading only the file's first session_meta line.
func ReadEntrypoint(ctx context.Context, path string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	meta, found, err := readFirstSessionMeta(path)
	if err != nil || !found {
		return "", err
	}
	return meta.entrypoint(), nil
}

func extractTextFromContent(raw json.RawMessage) string {
	return ccsessions.TextFromItems(raw, "input_text", "output_text")
}

// deterministicUUID keys messages by session id + sequence. The key string
// must never change: it determines the stored message UUIDs that re-imports
// upsert against.
func deterministicUUID(sessionID string, sequence int) string {
	return ccsessions.DeterministicUUID(sessionID + ":" + strconv.Itoa(sequence))
}

func ParseFile(path string) (*ccsessions.ParsedSession, error) {
	file, err := openRolloutFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to open file: %w", err)
	}
	defer func() { _ = file.Close() }()

	info, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("failed to stat file: %w", err)
	}

	sessionID := strings.TrimSuffix(filepath.Base(path), ".zst")
	sessionID = sessionID[:len(sessionID)-len(filepath.Ext(sessionID))]

	session := &ccsessions.ParsedSession{
		SessionID: sessionID,
		FilePath:  path,
		FileSize:  info.Size(),
		FileMtime: info.ModTime(),
		Messages:  make([]ccsessions.ParsedMessage, 0),
	}

	var currentCWD string
	var currentVersion string
	// A forked thread replays the session_meta of the thread it forked from
	// after its own; only the first line describes this file's thread.
	sawMeta := false

	// Dual-buffer: collect messages from both sources, prefer response_item
	var responseItemMsgs []ccsessions.ParsedMessage
	var eventMsgMsgs []ccsessions.ParsedMessage
	riSequence := 0
	emSequence := 0

	if err := ccsessions.ForEachLine(file, func(line []byte) error {
		var raw rawLine
		if err := json.Unmarshal(line, &raw); err != nil {
			return nil
		}

		ts, err := time.Parse(time.RFC3339Nano, raw.Timestamp)
		if err != nil {
			ts = session.FileMtime
		}

		switch raw.Type {
		case "session_meta":
			var meta sessionMetaPayload
			if err := json.Unmarshal(raw.Payload, &meta); err == nil {
				if meta.ID != "" {
					session.SessionID = meta.ID
				}
				if meta.CWD != "" {
					currentCWD = meta.CWD
				}
				if meta.CLIVersion != "" {
					currentVersion = meta.CLIVersion
				}
				if !sawMeta {
					session.ResumeVia = meta.resumeVia()
					session.Entrypoint = meta.entrypoint()
				}
				sawMeta = true
			}

		case "turn_context":
			var tc turnContextPayload
			if err := json.Unmarshal(raw.Payload, &tc); err == nil {
				if tc.CWD != "" {
					currentCWD = tc.CWD
				}
			}

		case "response_item":
			var ri responseItemPayload
			if err := json.Unmarshal(raw.Payload, &ri); err != nil {
				return nil
			}
			if ri.Type != "message" {
				return nil
			}
			switch ri.Role {
			// "developer" role carries system instructions, not conversation content — skip it
			case "user":
				text := extractTextFromContent(ri.Content)
				if text == "" || isSystemBoilerplate(text) {
					return nil
				}
				riSequence++
				responseItemMsgs = append(responseItemMsgs, ccsessions.ParsedMessage{
					UUID:        deterministicUUID(session.SessionID, riSequence),
					Type:        "user",
					Sender:      "human",
					TextContent: text,
					Timestamp:   ts,
					Sequence:    riSequence,
					CWD:         currentCWD,
					Version:     currentVersion,
				})
			case "assistant":
				text := extractTextFromContent(ri.Content)
				if text == "" {
					return nil
				}
				riSequence++
				responseItemMsgs = append(responseItemMsgs, ccsessions.ParsedMessage{
					UUID:        deterministicUUID(session.SessionID, riSequence),
					Type:        "assistant",
					Sender:      "assistant",
					TextContent: text,
					Timestamp:   ts,
					Sequence:    riSequence,
					CWD:         currentCWD,
					Version:     currentVersion,
				})
			}

		case "event_msg":
			var ev eventMsgPayload
			if err := json.Unmarshal(raw.Payload, &ev); err != nil {
				return nil
			}

			switch ev.Type {
			case "user_message":
				if ev.Message == "" {
					return nil
				}
				emSequence++
				eventMsgMsgs = append(eventMsgMsgs, ccsessions.ParsedMessage{
					UUID:        deterministicUUID(session.SessionID, emSequence),
					Type:        "user",
					Sender:      "human",
					TextContent: ev.Message,
					Timestamp:   ts,
					Sequence:    emSequence,
					CWD:         currentCWD,
					Version:     currentVersion,
				})

			case "agent_message":
				if ev.Message == "" {
					return nil
				}
				emSequence++
				eventMsgMsgs = append(eventMsgMsgs, ccsessions.ParsedMessage{
					UUID:        deterministicUUID(session.SessionID, emSequence),
					Type:        "assistant",
					Sender:      "assistant",
					TextContent: ev.Message,
					Timestamp:   ts,
					Sequence:    emSequence,
					CWD:         currentCWD,
					Version:     currentVersion,
				})
			}
		}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("error reading file: %w", err)
	}

	// Choose message source: prefer response_item if it captured more messages
	if len(responseItemMsgs) >= len(eventMsgMsgs) && len(responseItemMsgs) > 0 {
		session.Messages = responseItemMsgs
	} else {
		session.Messages = eventMsgMsgs
	}

	if session.Summary == "" {
		session.Summary = ccsessions.FirstUserSummary(session.Messages)
	}

	return session, nil
}
