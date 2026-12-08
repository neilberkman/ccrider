package ccsessions

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
)

// syncStateVersion is bumped when a state written by an older parser must
// not be continued by this one (the numbering of entries or the meaning of
// a field changed). ParseFileTail then declines and the file is parsed whole.
const syncStateVersion = 1

// anchorBytes is how many bytes before the recorded position are hashed to
// recognise the file as the one parsed before.
const anchorBytes = 4096

// syncState is where a parse of a session file stopped.
type syncState struct {
	Version int `json:"v"`
	// Offset is the position just past the last newline-terminated line.
	Offset int64 `json:"offset"`
	// Lines is the number of non-empty lines before Offset, which is the
	// Sequence of the last of them.
	Lines int `json:"lines"`
	// Anchor is a hash of the bytes just before Offset (see anchorAt).
	Anchor string `json:"anchor"`
	// Open maps the id of each subagent tool call that has no result yet to
	// its tool name, so the result is recognised when it arrives.
	Open map[string]string `json:"open,omitempty"`
}

func (s syncState) encode() string {
	s.Version = syncStateVersion
	data, err := json.Marshal(s)
	if err != nil {
		return ""
	}
	return string(data)
}

// decodeSyncState reads a state written by encode. valid is false for an
// empty or malformed state and for one from another format version.
func decodeSyncState(state string) (s syncState, valid bool) {
	if state == "" {
		return syncState{}, false
	}
	if err := json.Unmarshal([]byte(state), &s); err != nil {
		return syncState{}, false
	}
	if s.Version != syncStateVersion || s.Offset < 0 || s.Lines < 0 {
		return syncState{}, false
	}
	return s, true
}

// anchorAt hashes the anchorBytes bytes of file that end at offset (fewer
// when the file is shorter), together with offset. A file that was appended
// to keeps these bytes; one that was truncated and rewritten, or replaced,
// almost never has the same bytes at the same position.
func anchorAt(file *os.File, offset int64) (string, error) {
	start := offset - anchorBytes
	if start < 0 {
		start = 0
	}
	buf := make([]byte, offset-start)
	if _, err := file.ReadAt(buf, start); err != nil && err != io.EOF {
		return "", err
	}
	h := sha256.New()
	_, _ = h.Write([]byte{byte(offset), byte(offset >> 8), byte(offset >> 16), byte(offset >> 24), byte(offset >> 32), byte(offset >> 40), byte(offset >> 48), byte(offset >> 56)})
	_, _ = h.Write(buf)
	return hex.EncodeToString(h.Sum(nil)[:16]), nil
}

func copyOpen(open map[string]string) map[string]string {
	if len(open) == 0 {
		return nil
	}
	c := make(map[string]string, len(open))
	for id, name := range open {
		c[id] = name
	}
	return c
}
