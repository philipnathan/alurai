package opencode

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

const (
	maxLineBytes    = 10 * 1024 * 1024
	parseSnippetMax = 120
)

// ParseError marks a stdout line that is not valid JSON.
type ParseError struct {
	Line    int
	Snippet string
	Err     error
}

func (e *ParseError) Error() string {
	if e.Snippet != "" {
		return fmt.Sprintf("line %d is not valid JSON: %v (snippet: %q)", e.Line, e.Err, e.Snippet)
	}
	return fmt.Sprintf("line %d could not be read: %v", e.Line, e.Err)
}

func (e *ParseError) Unwrap() error { return e.Err }

// LogMessage is the log-safe version of the parse error (without the NDJSON snippet).
func (e *ParseError) LogMessage() string {
	return fmt.Sprintf("line %d is not valid JSON", e.Line)
}

// Parsed is the result of parsing stdout NDJSON from `opencode run --format json`.
type Parsed struct {
	Output       string
	SessionID    string
	ToolErrors   int
	HasError     bool
	ErrorMessage string
	EventCounts  map[string]int
}

type event struct {
	Type      string `json:"type"`
	SessionID string `json:"sessionID"`
	Part      struct {
		Type  string `json:"type"`
		Text  string `json:"text"`
		State struct {
			Status string `json:"status"`
		} `json:"state"`
	} `json:"part"`
	Error struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
}

// Parse reads stdout NDJSON line by line:
//   - blank lines are ignored; a line that is not valid JSON is a *ParseError (with its line number);
//   - the first non-empty sessionID is kept;
//   - part.text from "text" events is collected in order, joined with "\n", then trimmed;
//   - an "error" event sets HasError along with the error.message;
//   - a "tool_use" event with part.state.status == "error" increments ToolErrors;
//   - other events are ignored.
//
// When parsing fails, the partial result before the bad line is still returned.
func Parse(r io.Reader) (Parsed, error) {
	parsed := Parsed{EventCounts: map[string]int{}}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), maxLineBytes)

	var texts []string
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}

		var ev event
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			parsed.Output = strings.TrimSpace(strings.Join(texts, "\n"))
			return parsed, &ParseError{Line: lineNo, Snippet: snippet(line), Err: err}
		}

		key := ev.Type
		if key == "" {
			key = "unknown"
		}
		parsed.EventCounts[key]++

		if parsed.SessionID == "" && ev.SessionID != "" {
			parsed.SessionID = ev.SessionID
		}

		switch ev.Type {
		case "text":
			if ev.Part.Text != "" {
				texts = append(texts, ev.Part.Text)
			}
		case "error":
			parsed.HasError = true
			if parsed.ErrorMessage == "" && ev.Error.Message != "" {
				parsed.ErrorMessage = ev.Error.Message
			}
		case "tool_use":
			if ev.Part.State.Status == "error" {
				parsed.ToolErrors++
			}
		}
	}
	if err := sc.Err(); err != nil {
		parsed.Output = strings.TrimSpace(strings.Join(texts, "\n"))
		return parsed, &ParseError{Line: lineNo + 1, Snippet: "", Err: err}
	}

	parsed.Output = strings.TrimSpace(strings.Join(texts, "\n"))
	return parsed, nil
}

// ParseBytes is Parse for a raw stdout byte slice.
func ParseBytes(data []byte) (Parsed, error) {
	return Parse(bytes.NewReader(data))
}

func snippet(line string) string {
	r := []rune(line)
	if len(r) <= parseSnippetMax {
		return line
	}
	return string(r[:parseSnippetMax]) + "..."
}
