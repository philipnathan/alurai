package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const outputValidFlowYAML = `name: output-valid
steps:
  - id: qa
    prompt: "Return JSON for {{ .Input }}"
    output:
      format: json
      schema:
        type: object
        required: [verdict, feedback]
        properties:
          verdict:
            type: string
            enum: [pass, changes_requested]
          feedback:
            type: string
          note:
            type: string
  - id: next
    prompt: "Verdict={{ .Steps.qa.JSON.verdict }};Feedback={{ .Steps.qa.JSON.feedback }};RAW={{ .Steps.qa.Output }}"
`

func TestRunLegacyContextualDotTemplates(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "note.txt"), []byte("NOTE_BODY"), 0o600); err != nil {
		t.Fatal(err)
	}
	yaml := `name: legacy-contextual-dot
steps:
  - id: plan
    prompt: "Plan"
  - id: next
    prompt: "{{ with .Input }}{{ . }}{{ end }}|{{ with .File \"note.txt\" }}{{ . }}{{ end }}|{{ with .Steps }}{{ (index . \"plan\").Output }}{{ end }}|{{ range .Steps }}{{ . }}{{ end }}"
`
	f := mustFlow(t, yaml)
	h := &fakeHarness{}
	h.fn = func(ctx context.Context, req AgentRequest) (AgentResult, error) {
		if len(h.calls) == 1 {
			return AgentResult{Output: "PLAN_RAW", SessionID: "ses_plan"}, nil
		}
		return AgentResult{Output: "done", SessionID: "ses_next"}, nil
	}
	store := &fakeStore{createdRunID: "run-legacy-context"}
	r := newRunner(t, h, store)

	res, err := r.Run(context.Background(), f, RunOptions{Dir: root, Input: "INPUT_X"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Status != StatusSucceeded || res.Output != "done" {
		t.Errorf("result = %+v", res)
	}
	if len(h.calls) != 2 {
		t.Fatalf("harness calls = %d, want 2", len(h.calls))
	}
	if got, want := h.calls[1].Prompt, "INPUT_X|NOTE_BODY|PLAN_RAW|{PLAN_RAW}"; got != want {
		t.Errorf("step 2 prompt = %q, want %q", got, want)
	}
}

func TestRunValidatedJSONOutputPassedToNextStep(t *testing.T) {
	f := mustFlow(t, outputValidFlowYAML)
	validOutput := `{"verdict":"pass","feedback":"looks good","note":"optional note"}`
	h := &fakeHarness{fn: func(ctx context.Context, req AgentRequest) (AgentResult, error) {
		if req.Prompt == "Return JSON for build feature" {
			return AgentResult{
				Output:    validOutput,
				SessionID: "ses_qa",
				Raw:       []byte(`{"type":"text","text":"qa"}`),
				Stderr:    []byte("qa-stderr"),
			}, nil
		}
		return AgentResult{Output: "done", SessionID: "ses_next"}, nil
	}}
	store := &fakeStore{createdRunID: "run-output-ok"}
	r := newRunner(t, h, store)

	res, err := r.Run(context.Background(), f, RunOptions{Dir: "/project", Input: "build feature"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Status != StatusSucceeded || res.Output != "done" {
		t.Errorf("result = %+v", res)
	}
	if len(h.calls) != 2 {
		t.Fatalf("harness calls = %d, want 2", len(h.calls))
	}
	// Prompt is the writer's rendered template, with no automatic JSON
	// instructions or schema appended by Alurai.
	if got, want := h.calls[0].Prompt, "Return JSON for build feature"; got != want {
		t.Errorf("step 1 prompt = %q, want %q", got, want)
	}
	wantPrompt2 := "Verdict=pass;Feedback=looks good;RAW=" + validOutput
	if got := h.calls[1].Prompt; got != wantPrompt2 {
		t.Errorf("step 2 prompt = %q, want %q", got, wantPrompt2)
	}
	if len(store.records) != 2 || store.records[0].Status != StatusSucceeded || store.records[1].Status != StatusSucceeded {
		t.Errorf("step records = %+v", store.records)
	}
	if string(store.artifacts[0].Output) != validOutput {
		t.Errorf("artifact output 1 = %q", store.artifacts[0].Output)
	}
	if string(store.artifacts[1].Output) != "done" {
		t.Errorf("artifact output 2 = %q", store.artifacts[1].Output)
	}
}

func TestRunValidatedJSONValueNotReevaluatedAsTemplate(t *testing.T) {
	yaml := `name: literal-value
steps:
  - id: qa
    prompt: "Return JSON"
    output:
      format: json
      schema:
        required: [verdict, feedback]
        properties:
          verdict:
            type: string
          feedback:
            type: string
  - id: next
    prompt: "Value={{ .Steps.qa.JSON.feedback }}"
`
	f := mustFlow(t, yaml)
	h := &fakeHarness{}
	h.fn = func(ctx context.Context, req AgentRequest) (AgentResult, error) {
		if len(h.calls) == 1 {
			return AgentResult{Output: `{"verdict":"pass","feedback":"{{ .Input }} {{ .File \"/etc/passwd\" }}"}`}, nil
		}
		return AgentResult{Output: "done"}, nil
	}
	store := &fakeStore{createdRunID: "run-literal"}
	r := newRunner(t, h, store)
	if _, err := r.Run(context.Background(), f, RunOptions{Dir: "/project", Input: "SECRET_INPUT"}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(h.calls) != 2 {
		t.Fatalf("calls = %d", len(h.calls))
	}
	if got, want := h.calls[1].Prompt, `Value={{ .Input }} {{ .File "/etc/passwd" }}`; got != want {
		t.Errorf("next prompt = %q, want literal %q", got, want)
	}
	if strings.Contains(h.calls[1].Prompt, "SECRET_INPUT") {
		t.Errorf("JSON value was re-evaluated with Input: %q", h.calls[1].Prompt)
	}
}

func TestRunOutputValidationFailFastAndPrivate(t *testing.T) {
	yaml := `name: output-invalid
steps:
  - id: plan
    prompt: "One"
  - id: qa
    prompt: "Two"
    output:
      format: json
      schema:
        required: [verdict, feedback]
        properties:
          verdict:
            type: string
            enum: [pass, changes_requested]
          feedback:
            type: string
          note:
            type: string
  - id: review
    prompt: "Three {{ .Steps.qa.Output }}"
`
	const (
		valueSentinel   = "SENTINEL_VALUE_9f3c7a"
		foreignSentinel = "x_sentinel_unknown_field_4b2e"
		snippetSentinel = "SENTINEL_SNIPPET_7d1a"
	)

	cases := []struct {
		name       string
		output     string
		wantReason string
		wantPath   string
	}{
		{"missing required", `{"feedback":"` + valueSentinel + `"}`, "missing required field", ""},
		{"unknown field", `{"verdict":"pass","feedback":"ok","` + foreignSentinel + `":"` + valueSentinel + `"}`, "not declared by the output schema", "at root"},
		{"wrong type with sentinel", `{"verdict":"pass","feedback":"ok","note":12345}`, "expected type string", `field "note"`},
		{"invalid enum sentinel", `{"verdict":"` + valueSentinel + `","feedback":"ok"}`, "declared enum values", `field "verdict"`},
		{"broken JSON sentinel", `{"verdict":"pass","feedback":"` + snippetSentinel, "invalid JSON syntax", "at root"},
		{"prose sentinel", `Here is JSON: {"verdict":"pass","feedback":"ok"} ` + snippetSentinel, "invalid JSON syntax", "at root"},
		{"trailing sentinel", `{"verdict":"pass","feedback":"ok"} ` + snippetSentinel, "trailing content", "at root"},
		{"root array sentinel", `["` + valueSentinel + `"]`, "expected a single JSON object", "at root"},
		{"duplicate key", `{"verdict":"pass","verdict":"changes_requested","feedback":"ok"}`, "duplicate field", "at root"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := mustFlow(t, yaml)
			h := &fakeHarness{fn: func(ctx context.Context, req AgentRequest) (AgentResult, error) {
				switch req.Prompt {
				case "One":
					return AgentResult{Output: "ok1", SessionID: "ses_1"}, nil
				case "Two":
					return AgentResult{
						Output:    tc.output,
						SessionID: "ses_2",
						Raw:       []byte(`{"type":"text","text":"` + snippetSentinel + `"}`),
						Stderr:    []byte(snippetSentinel),
					}, nil
				default:
					return AgentResult{Output: "ok3", SessionID: "ses_3"}, nil
				}
			}}
			store := &fakeStore{createdRunID: "run-invalid"}
			r := newRunner(t, h, store)

			res, err := r.Run(context.Background(), f, RunOptions{Dir: "/project"})
			if err == nil {
				t.Fatal("expected run error")
			}
			if len(h.calls) != 2 {
				t.Fatalf("harness calls = %d, want 2 (step 3 must not run)", len(h.calls))
			}
			for _, call := range h.calls {
				if call.Prompt == "Three ok1" || strings.HasPrefix(call.Prompt, "Three") {
					t.Errorf("step 3 was called: %q", call.Prompt)
				}
			}
			if res.Status != StatusFailed || res.FailedStep != "qa" {
				t.Errorf("result status/failed = %q/%q, want failed/qa", res.Status, res.FailedStep)
			}
			if len(res.Steps) != 2 || res.Steps[0].Status != StatusSucceeded || res.Steps[1].Status != StatusFailed {
				t.Errorf("step records = %+v", res.Steps)
			}
			if len(store.records) != 2 || store.records[1].Status != StatusFailed {
				t.Errorf("stored records = %+v", store.records)
			}
			if len(store.finishStatuses) != 1 || store.finishStatuses[0] != StatusFailed {
				t.Errorf("FinishRun statuses = %v", store.finishStatuses)
			}

			errMsg := err.Error()
			for _, want := range []string{`step #2 "qa"`, "invalid JSON output", tc.wantReason} {
				if !strings.Contains(errMsg, want) {
					t.Errorf("run error %q does not contain %q", errMsg, want)
				}
			}
			if tc.wantPath != "" && !strings.Contains(errMsg, tc.wantPath) {
				t.Errorf("run error %q does not contain path %q", errMsg, tc.wantPath)
			}
			if strings.Contains(errMsg, foreignSentinel) {
				t.Errorf("run error leaks foreign field name: %v", err)
			}
			// All diagnostic channels must be sentinel-free.
			channels := map[string]string{
				"step record error": store.records[1].Error,
				"finish error":      store.finishErrors[0],
				"finish error 2":    store.finishErrors[len(store.finishErrors)-1],
				"log":               store.logBuf.String(),
				"run error":         errMsg,
			}
			for name, text := range channels {
				for _, sentinel := range []string{valueSentinel, foreignSentinel, snippetSentinel} {
					if strings.Contains(text, sentinel) {
						t.Errorf("%s leaks %q: %s", name, sentinel, text)
					}
				}
			}
			// Artifact keeps the raw invalid output only because the store
			// holds it; it is not a diagnostic channel.
			if len(store.artifacts) != 2 || string(store.artifacts[1].Output) != tc.output {
				t.Errorf("raw output artifact = %q, want raw invalid output", string(store.artifacts[1].Output))
			}
			// The log records failure metadata but no raw output.
			records := parseLogRecords(t, store.logBuf.String())
			failedLogs := logsByMsg(records, "step failed")
			if len(failedLogs) != 1 {
				t.Errorf("step failed log count = %d, want 1", len(failedLogs))
			} else if !strings.Contains(failedLogs[0]["error"].(string), "invalid JSON output") {
				t.Errorf("step failed log error = %v", failedLogs[0]["error"])
			}
			// No retry: exactly one harness call per attempted step.
			if got := len(h.calls); got != 2 {
				t.Errorf("harness calls = %d, want 2 (no retry)", got)
			}
		})
	}
}

func TestRunOutputContractEmptyOutputIsJSONErrorNotEmptySentinel(t *testing.T) {
	yaml := `name: empty-contract
steps:
  - id: qa
    prompt: "Return JSON"
    output:
      format: json
      schema:
        required: [verdict]
        properties:
          verdict:
            type: string
`
	f := mustFlow(t, yaml)
	h := &fakeHarness{fn: func(ctx context.Context, req AgentRequest) (AgentResult, error) {
		return AgentResult{Output: "   \n\t "}, nil
	}}
	store := &fakeStore{createdRunID: "run-empty"}
	r := newRunner(t, h, store)
	_, err := r.Run(context.Background(), f, RunOptions{Dir: "."})
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "invalid JSON output") || !strings.Contains(err.Error(), "output is empty") {
		t.Errorf("error = %v, want invalid JSON empty output", err)
	}
	if len(store.records) != 1 || store.records[0].Status != StatusFailed {
		t.Errorf("records = %+v", store.records)
	}
	if len(h.calls) != 1 {
		t.Errorf("harness calls = %d, want 1 (no retry)", len(h.calls))
	}
}

func TestRunOutputPreflightRejectsInvalidConfigAndTemplateBeforeCreateRun(t *testing.T) {
	cases := []struct {
		name     string
		yaml     string
		wantPart string
	}{
		{
			name: "invalid output config",
			yaml: `name: bad-config
steps:
  - id: qa
    prompt: "Answer"
    output:
      format: yaml
      schema:
        properties:
          verdict:
            type: string
`,
			wantPart: "output.format",
		},
		{
			name: "invalid schema",
			yaml: `name: bad-schema
steps:
  - id: qa
    prompt: "Answer"
    output:
      format: json
      schema:
        required: [missing]
        properties:
          verdict:
            type: string
`,
			wantPart: "undeclared property",
		},
		{
			name: "template references optional field",
			yaml: `name: bad-template
steps:
  - id: qa
    prompt: "Answer"
    output:
      format: json
      schema:
        required: [verdict]
        properties:
          verdict:
            type: string
          note:
            type: string
  - id: next
    prompt: "{{ .Steps.qa.JSON.note }}"
`,
			wantPart: "note",
		},
		{
			name: "template references JSON on step without contract",
			yaml: `name: no-contract
steps:
  - id: plain
    prompt: "Answer"
  - id: next
    prompt: "{{ .Steps.plain.JSON.verdict }}"
`,
			wantPart: "no output contract",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := mustFlow(t, tc.yaml)
			h := &fakeHarness{}
			store := &fakeStore{createdRunID: "should-not-exist"}
			r := newRunner(t, h, store)
			_, err := r.Run(context.Background(), f, RunOptions{Dir: "."})
			if err == nil {
				t.Fatal("expected preflight error")
			}
			if !strings.Contains(err.Error(), tc.wantPart) {
				t.Errorf("error %q does not contain %q", err.Error(), tc.wantPart)
			}
			if len(h.calls) != 0 {
				t.Errorf("harness was called %d times before config failure", len(h.calls))
			}
			if store.createCalls != 0 {
				t.Errorf("CreateRun called %d times, want 0", store.createCalls)
			}
			if len(store.finishStatuses) != 0 {
				t.Errorf("FinishRun called on preflight failure: %v", store.finishStatuses)
			}
		})
	}
}

func TestRunOutputInvalidJSONWithSaveStoreArtifactsAllFourFiles(t *testing.T) {
	// Using a real filerun store would require importing it from engine; the
	// fake store verifies the engine still passes all four artifact payloads
	// including raw invalid output on failure. CLI tests cover filerun on disk.
	yaml := `name: artifact-check
steps:
  - id: qa
    prompt: "Return JSON"
    output:
      format: json
      schema:
        required: [verdict]
        properties:
          verdict:
            type: string
`
	f := mustFlow(t, yaml)
	rawOut := `{"verdict":"wrong"`
	h := &fakeHarness{fn: func(ctx context.Context, req AgentRequest) (AgentResult, error) {
		return AgentResult{
			Output: rawOut,
			Raw:    []byte("raw-events"),
			Stderr: []byte("raw-stderr"),
		}, nil
	}}
	store := &fakeStore{createdRunID: "run-artifacts"}
	r := newRunner(t, h, store)
	_, err := r.Run(context.Background(), f, RunOptions{Dir: "."})
	if err == nil {
		t.Fatal("expected output validation failure")
	}
	if len(store.artifacts) != 1 {
		t.Fatalf("artifacts recorded = %d, want 1", len(store.artifacts))
	}
	art := store.artifacts[0]
	if string(art.Output) != rawOut {
		t.Errorf("artifact output = %q, want raw invalid output", art.Output)
	}
	if string(art.Prompt) != "Return JSON" || string(art.Events) != "raw-events" || string(art.Stderr) != "raw-stderr" {
		t.Errorf("artifact payloads = prompt %q events %q stderr %q", art.Prompt, art.Events, art.Stderr)
	}
	if store.records[0].Error == "" || !strings.Contains(store.records[0].Error, "invalid JSON output") {
		t.Errorf("step record error = %q", store.records[0].Error)
	}
}

func TestRunOutputOptionalFieldNotExposedInStepOutput(t *testing.T) {
	// If the next prompt references an optional field, flow validation rejects
	// it before the harness is called.
	yaml := `name: optional-not-exposed
steps:
  - id: qa
    prompt: "Return JSON"
    output:
      format: json
      schema:
        required: [verdict]
        properties:
          verdict:
            type: string
          note:
            type: string
  - id: next
    prompt: "{{ .Steps.qa.JSON.note }}"
`
	f := mustFlow(t, yaml)
	h := &fakeHarness{}
	store := &fakeStore{}
	r := newRunner(t, h, store)
	_, err := r.Run(context.Background(), f, RunOptions{})
	if err == nil || !strings.Contains(err.Error(), ".JSON") {
		t.Fatalf("expected optional reference error, got %v", err)
	}
	if len(h.calls) != 0 || store.createCalls != 0 {
		t.Errorf("calls=%d create=%d, want 0/0", len(h.calls), store.createCalls)
	}
}

func TestRunTemplateExecutionErrorFailFastAndPrivate(t *testing.T) {
	const (
		stringSentinel = "SENTINEL_RANGE_VALUE_42"
		numberSentinel = "987654321098765432109876543210"
	)
	prompts := map[string]string{
		"range over string": `{{ if .Steps.qa.JSON.ok }}{{ range .Steps.qa.JSON.feedback }}x{{ else }}safe{{ end }}{{ end }}`,
		"number method":     `{{ $c := .Steps.qa.JSON.count }}{{ if .Steps.qa.JSON.ok }}{{ $c.Int64 }}{{ end }}`,
		"number float":      `{{ $c := .Steps.qa.JSON.count }}{{ if .Steps.qa.JSON.ok }}{{ $c.Float64 }}{{ end }}`,
	}
	for name, template := range prompts {
		t.Run(name, func(t *testing.T) {
			yaml := `name: template-error-private
steps:
  - id: qa
    prompt: "Return JSON"
    output:
      format: json
      schema:
        required: [ok, feedback, count]
        properties:
          ok:
            type: boolean
          feedback:
            type: string
          count:
            type: integer
  - id: next
    prompt: '` + template + `'
`
			f := mustFlow(t, yaml)
			h := &fakeHarness{fn: func(ctx context.Context, req AgentRequest) (AgentResult, error) {
				return AgentResult{
					Output: `{"ok":true,"feedback":"` + stringSentinel + `","count":` + numberSentinel + `}`,
					Raw:    []byte("raw-events"),
					Stderr: []byte("raw-stderr"),
				}, nil
			}}
			store := &fakeStore{createdRunID: "run-template-error"}
			r := newRunner(t, h, store)

			res, err := r.Run(context.Background(), f, RunOptions{Dir: "."})
			if err == nil {
				t.Fatal("expected render failure")
			}
			// Step 2 fails while rendering, before calling the harness.
			if len(h.calls) != 1 {
				t.Fatalf("harness calls = %d, want 1 (step 2 must not reach harness)", len(h.calls))
			}
			if res.Status != StatusFailed || res.FailedStep != "next" {
				t.Errorf("result status/failed = %q/%q, want failed/next", res.Status, res.FailedStep)
			}
			if len(res.Steps) != 2 || res.Steps[0].Status != StatusSucceeded || res.Steps[1].Status != StatusFailed {
				t.Errorf("step records = %+v", res.Steps)
			}
			if len(store.finishStatuses) != 1 || store.finishStatuses[0] != StatusFailed {
				t.Errorf("FinishRun statuses = %v", store.finishStatuses)
			}
			channels := map[string]string{
				"run error":         err.Error(),
				"step record error": store.records[1].Error,
				"finish error":      store.finishErrors[len(store.finishErrors)-1],
				"log":               store.logBuf.String(),
			}
			for channel, text := range channels {
				for _, sentinel := range []string{stringSentinel, numberSentinel} {
					if strings.Contains(text, sentinel) {
						t.Errorf("%s leaks %q: %s", channel, sentinel, text)
					}
				}
				if !strings.Contains(text, "failed to render prompt") && !strings.Contains(text, "template") {
					if channel != "log" {
						t.Errorf("%s error is not a clear render failure: %s", channel, text)
					}
				}
			}
			// Only the recorded artifact keeps the raw model output for local
			// diagnosis with -save-output.
			if len(store.artifacts) != 2 {
				t.Fatalf("artifacts = %d, want 2", len(store.artifacts))
			}
			if got := string(store.artifacts[0].Output); !strings.Contains(got, stringSentinel) || !strings.Contains(got, numberSentinel) {
				t.Errorf("qa output artifact = %q, want raw model output preserved", got)
			}
		})
	}
}

func TestRunJSONOutputValidFixtureMatchesSchema(t *testing.T) {
	// Ensure validated number values survive into next prompt intact for big numbers.
	yaml := `name: big-numbers
steps:
  - id: qa
    prompt: "Return numbers"
    output:
      format: json
      schema:
        required: [big, score]
        properties:
          big:
            type: integer
          score:
            type: number
  - id: next
    prompt: "big={{ .Steps.qa.JSON.big }} score={{ .Steps.qa.JSON.score }}"
`
	f := mustFlow(t, yaml)
	h := &fakeHarness{}
	h.fn = func(ctx context.Context, req AgentRequest) (AgentResult, error) {
		if len(h.calls) == 1 {
			return AgentResult{Output: `{"big":123456789012345678901234567890,"score":1.5}`}, nil
		}
		return AgentResult{Output: "done"}, nil
	}
	store := &fakeStore{createdRunID: "run-big"}
	r := newRunner(t, h, store)
	if _, err := r.Run(context.Background(), f, RunOptions{}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got, want := h.calls[1].Prompt, "big=123456789012345678901234567890 score=1.5"; got != want {
		t.Errorf("next prompt = %q, want %q", got, want)
	}
}
