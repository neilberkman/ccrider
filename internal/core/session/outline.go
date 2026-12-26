package session

import (
	"bytes"
	"encoding/json"
	"io"
	"strconv"
	"strings"
)

// maxOutlineDepth is how deep OutlineJSON follows nested values, including
// JSON held in strings; anything deeper is left as JSON.
const maxOutlineDepth = 12

// jsonField is one member of an object, which keeps its order in the text.
type jsonField struct {
	key   string
	value any
}

// OutlineJSON lays a JSON object or array out for reading: a field per line,
// nested values indented, strings decoded with their line breaks, and empty
// fields left out. ok is false when text is anything else.
func OutlineJSON(text string) (outline string, ok bool) {
	value, ok := parseJSON(text)
	if !ok {
		return "", false
	}
	lines := outlineLines(value, 0)
	if len(lines) == 0 {
		return "(empty)", true
	}
	return strings.Join(lines, "\n"), true
}

// parseJSON reads text as one JSON object ([]jsonField) or array ([]any).
func parseJSON(text string) (any, bool) {
	text = strings.TrimSpace(text)
	if text == "" || (text[0] != '{' && text[0] != '[') || !json.Valid([]byte(text)) {
		return nil, false
	}
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	value, err := readJSON(dec, 0)
	if err != nil {
		return nil, false
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, false
	}
	return value, true
}

func readJSON(dec *json.Decoder, depth int) (any, error) {
	if depth > maxOutlineDepth {
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, err
		}
		var compact bytes.Buffer
		if err := json.Compact(&compact, raw); err != nil {
			return nil, err
		}
		return compact.String(), nil
	}
	token, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch token {
	case json.Delim('{'):
		var fields []jsonField
		for dec.More() {
			key, err := dec.Token()
			if err != nil {
				return nil, err
			}
			value, err := readJSON(dec, depth+1)
			if err != nil {
				return nil, err
			}
			name, _ := key.(string)
			fields = append(fields, jsonField{name, value})
		}
		_, err := dec.Token()
		return fields, err
	case json.Delim('['):
		items := []any{}
		for dec.More() {
			item, err := readJSON(dec, depth+1)
			if err != nil {
				return nil, err
			}
			items = append(items, item)
		}
		_, err := dec.Token()
		return items, err
	}
	return token, nil
}

// outlineLines lays value out over lines, without the caller's indent. It
// returns none for an empty value.
func outlineLines(value any, depth int) []string {
	switch v := value.(type) {
	case nil:
		return nil
	case bool:
		return []string{strconv.FormatBool(v)}
	case json.Number:
		return []string{v.String()}
	case string:
		// Tools often return JSON inside a JSON string.
		if depth < maxOutlineDepth {
			if nested, ok := parseJSON(v); ok {
				return outlineLines(nested, depth+1)
			}
		}
		v = strings.TrimSpace(strings.ReplaceAll(v, "\r\n", "\n"))
		if v == "" {
			return nil
		}
		return strings.Split(v, "\n")
	case []jsonField:
		var lines []string
		for _, f := range v {
			value := outlineLines(f.value, depth+1)
			switch {
			case len(value) == 0:
			case len(value) == 1 && !isContainer(f.value):
				lines = append(lines, f.key+": "+value[0])
			default:
				head := f.key + ":"
				if items, ok := f.value.([]any); ok {
					head += " " + strconv.Itoa(len(items))
				}
				lines = append(lines, head)
				lines = append(lines, indentLines(value, "  ", "  ")...)
			}
		}
		return lines
	case []any:
		var lines []string
		for _, item := range v {
			lines = append(lines, indentLines(outlineLines(item, depth+1), "- ", "  ")...)
		}
		return lines
	}
	return nil
}

func isContainer(value any) bool {
	switch v := value.(type) {
	case []jsonField, []any:
		return true
	case string:
		_, ok := parseJSON(v)
		return ok
	}
	return false
}

// indentLines puts first before the first line and rest before the others.
func indentLines(lines []string, first, rest string) []string {
	out := make([]string, len(lines))
	for i, line := range lines {
		if i == 0 {
			out[i] = first + line
		} else {
			out[i] = rest + line
		}
	}
	return out
}
