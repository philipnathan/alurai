package opencode

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return data
}

func TestParseFixtures(t *testing.T) {
	tests := []struct {
		name        string
		fixture     string
		wantOutput  string
		wantSession string
		wantTools   int
		wantHasErr  bool
		wantErrMsg  string
		wantCounts  map[string]int
	}{
		{
			name:        "success",
			fixture:     "success.ndjson",
			wantOutput:  "OK",
			wantSession: "ses_abc123",
			wantCounts:  map[string]int{"step_start": 1, "mystery": 1, "text": 1, "step_finish": 1},
		},
		{
			name:        "multi text and first sessionID",
			fixture:     "multi_text.ndjson",
			wantOutput:  "Hello\nworld  \nthird",
			wantSession: "ses_multi",
			wantCounts:  map[string]int{"step_start": 1, "text": 3, "step_finish": 1},
		},
		{
			name:        "tool_use error does not fail the step",
			fixture:     "tool_error.ndjson",
			wantOutput:  "Finished without tool",
			wantSession: "ses_tool",
			wantTools:   2,
			wantCounts:  map[string]int{"step_start": 1, "tool_use": 3, "text": 1, "step_finish": 1},
		},
		{
			name:        "error event",
			fixture:     "error_event.ndjson",
			wantOutput:  "",
			wantSession: "ses_err",
			wantHasErr:  true,
			wantErrMsg:  "Model unavailable: fake/missing",
			wantCounts:  map[string]int{"step_start": 1, "error": 1},
		},
		{
			name:        "empty stdout",
			fixture:     "empty.ndjson",
			wantOutput:  "",
			wantSession: "",
			wantCounts:  map[string]int{},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			parsed, err := ParseBytes(readFixture(t, tc.fixture))
			if err != nil {
				t.Fatalf("ParseBytes: %v", err)
			}
			if parsed.Output != tc.wantOutput {
				t.Errorf("Output = %q, want %q", parsed.Output, tc.wantOutput)
			}
			if parsed.SessionID != tc.wantSession {
				t.Errorf("SessionID = %q, want %q", parsed.SessionID, tc.wantSession)
			}
			if parsed.ToolErrors != tc.wantTools {
				t.Errorf("ToolErrors = %d, want %d", parsed.ToolErrors, tc.wantTools)
			}
			if parsed.HasError != tc.wantHasErr {
				t.Errorf("HasError = %v, want %v", parsed.HasError, tc.wantHasErr)
			}
			if parsed.ErrorMessage != tc.wantErrMsg {
				t.Errorf("ErrorMessage = %q, want %q", parsed.ErrorMessage, tc.wantErrMsg)
			}
			if len(parsed.EventCounts) != len(tc.wantCounts) {
				t.Errorf("EventCounts = %v, want %v", parsed.EventCounts, tc.wantCounts)
			}
			for k, v := range tc.wantCounts {
				if parsed.EventCounts[k] != v {
					t.Errorf("EventCounts[%q] = %d, want %d", k, parsed.EventCounts[k], v)
				}
			}
		})
	}
}

func TestParseBadLine(t *testing.T) {
	parsed, err := ParseBytes(readFixture(t, "bad_line.ndjson"))
	if err == nil {
		t.Fatal("must return an error for a broken line")
	}
	var pe *ParseError
	if !errors.As(err, &pe) {
		t.Fatalf("error is not *ParseError: %T %v", err, err)
	}
	if pe.Line != 3 {
		t.Errorf("Line = %d, want 3 (blank lines are still counted)", pe.Line)
	}
	if !strings.Contains(err.Error(), "line 3") {
		t.Errorf("error message does not mention the line number: %v", err)
	}
	if !strings.Contains(err.Error(), "snippet") {
		t.Errorf("error message does not include the line snippet: %v", err)
	}
	if parsed.SessionID != "ses_bad" {
		t.Errorf("partial SessionID = %q, want ses_bad", parsed.SessionID)
	}
	if parsed.Output != "start" {
		t.Errorf("partial Output = %q, want start", parsed.Output)
	}
	if pe.LogMessage() != "line 3 is not valid JSON" {
		t.Errorf("LogMessage = %q", pe.LogMessage())
	}
	if strings.Contains(pe.LogMessage(), "broken") {
		t.Errorf("LogMessage includes the NDJSON snippet: %q", pe.LogMessage())
	}
}

func TestParseEdgeCases(t *testing.T) {
	tests := []struct {
		name       string
		input      string
		wantOutput string
		wantSess   string
		wantTools  int
		wantHasErr bool
		wantMsg    string
		wantErr    bool
		wantLine   int
	}{
		{
			name:  "blank and whitespace lines are ignored",
			input: "\n   \n\t\n" + `{"type":"text","sessionID":"ses_1","part":{"type":"text","text":"  answer  "}}` + "\n\n",
			// TrimSpace is applied after joining.
			wantOutput: "answer",
			wantSess:   "ses_1",
		},
		{
			name:       "CRLF line endings",
			input:      "{\"type\":\"text\",\"sessionID\":\"ses_crlf\",\"part\":{\"type\":\"text\",\"text\":\"a\"}}\r\n{\"type\":\"text\",\"part\":{\"type\":\"text\",\"text\":\"b\"}}\r\n",
			wantOutput: "a\nb",
			wantSess:   "ses_crlf",
		},
		{
			name:     "valid JSON object without type is ignored",
			input:    "{\"sessionID\":\"ses_x\"}\n",
			wantSess: "ses_x",
		},
		{
			name:     "number is not an event object",
			input:    "{\"type\":\"text\",\"part\":{\"type\":\"text\",\"text\":\"ok\"}}\n123\n",
			wantErr:  true,
			wantLine: 2,
		},
		{
			name:     "array is not an event object",
			input:    "[]\n",
			wantErr:  true,
			wantLine: 1,
		},
		{
			name:     "string is not an event object",
			input:    "\"hello\"\n",
			wantErr:  true,
			wantLine: 1,
		},
		{
			name:       "error event without message is still an error",
			input:      `{"type":"error","sessionID":"ses_e","error":{"type":"provider.unknown"}}` + "\n",
			wantSess:   "ses_e",
			wantHasErr: true,
			wantMsg:    "",
		},
		{
			name:       "first error message is used",
			input:      "{\"type\":\"error\",\"error\":{\"message\":\"first\"}}\n{\"type\":\"error\",\"error\":{\"message\":\"second\"}}\n",
			wantHasErr: true,
			wantMsg:    "first",
		},
		{
			name:       "error without message then error with message",
			input:      "{\"type\":\"error\",\"error\":{}}\n{\"type\":\"error\",\"error\":{\"message\":\"second\"}}\n",
			wantHasErr: true,
			wantMsg:    "second",
		},
		{
			name: "tool_use with other statuses is not counted",
			input: "{\"type\":\"tool_use\",\"part\":{\"type\":\"tool-use\",\"state\":{\"status\":\"completed\"}}}\n" +
				"{\"type\":\"tool_use\",\"part\":{\"type\":\"tool-use\",\"state\":{\"status\":\"pending\"}}}\n" +
				"{\"type\":\"tool_use\"}\n" +
				"{\"type\":\"tool_use\",\"part\":{\"state\":{\"status\":\"error\"}}}\n",
			wantTools: 1,
		},
		{
			name:       "all empty text yields empty output",
			input:      "{\"type\":\"text\",\"part\":{\"type\":\"text\",\"text\":\"   \"}}\n{\"type\":\"text\",\"part\":{\"type\":\"text\",\"text\":\"\"}}\n",
			wantOutput: "",
		},
		{
			name:       "unknown event is ignored",
			input:      "{\"type\":\"reasoning\",\"part\":{\"text\":\"do not keep\"}}\n{\"type\":\"text\",\"part\":{\"type\":\"text\",\"text\":\"keep\"}}\n",
			wantOutput: "keep",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			parsed, err := Parse(strings.NewReader(tc.input))
			if tc.wantErr {
				if err == nil {
					t.Fatal("must return an error")
				}
				var pe *ParseError
				if !errors.As(err, &pe) {
					t.Fatalf("error is not *ParseError: %T %v", err, err)
				}
				if pe.Line != tc.wantLine {
					t.Errorf("Line = %d, want %d", pe.Line, tc.wantLine)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if parsed.Output != tc.wantOutput {
				t.Errorf("Output = %q, want %q", parsed.Output, tc.wantOutput)
			}
			if parsed.SessionID != tc.wantSess {
				t.Errorf("SessionID = %q, want %q", parsed.SessionID, tc.wantSess)
			}
			if parsed.ToolErrors != tc.wantTools {
				t.Errorf("ToolErrors = %d, want %d", parsed.ToolErrors, tc.wantTools)
			}
			if parsed.HasError != tc.wantHasErr {
				t.Errorf("HasError = %v, want %v", parsed.HasError, tc.wantHasErr)
			}
			if parsed.ErrorMessage != tc.wantMsg {
				t.Errorf("ErrorMessage = %q, want %q", parsed.ErrorMessage, tc.wantMsg)
			}
		})
	}
}

func TestParseLongLineWithinLimit(t *testing.T) {
	// A long line (below 10 MB) is still read; the default 64 KB scanner buffer
	// is not enough.
	big := strings.Repeat("x", 200*1024)
	input := `{"type":"text","sessionID":"ses_big","part":{"type":"text","text":"` + big + `"}}` + "\n"
	parsed, err := Parse(strings.NewReader(input))
	if err != nil {
		t.Fatalf("Parse long line: %v", err)
	}
	if parsed.Output != big {
		t.Errorf("Output length = %d, want %d", len(parsed.Output), len(big))
	}
	if parsed.SessionID != "ses_big" {
		t.Errorf("SessionID = %q", parsed.SessionID)
	}
}
