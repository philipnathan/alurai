package flow

import (
	"strings"
	"testing"
	"time"
)

const baseTwoSteps = `  - id: first
    prompt: "FIRST {{ .Input }}"
  - id: second
    prompt: "SECOND {{ .Steps.first.Output }}"
`

func TestValidateFailurePolicyValid(t *testing.T) {
	yaml := `version: 1
name: failure-valid
on_failure:
  retry:
    max_attempts: 3
    delay: 250ms
    backoff: exponential
    max_delay: 2s
  action: abort
steps:
` + baseTwoSteps + `  - id: third
    prompt: "THIRD"
    on_failure:
      retry:
        max_attempts: 1
      action: goto
      goto: first
      max_rounds: 2
`
	f, err := Parse([]byte(yaml))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if err := Validate(f, ""); err != nil {
		t.Fatalf("Validate: %v", err)
	}

	defaultPolicy := f.EffectiveOnFailure(0)
	if got, want := defaultPolicy.Retry.MaxAttempts, 3; got != want {
		t.Errorf("max attempts = %d, want %d", got, want)
	}
	if got, want := defaultPolicy.Retry.Delay, 250*time.Millisecond; got != want {
		t.Errorf("delay = %s, want %s", got, want)
	}
	if defaultPolicy.Retry.Backoff != BackoffExponential {
		t.Errorf("backoff = %q", defaultPolicy.Retry.Backoff)
	}
	if got, want := defaultPolicy.Retry.MaxDelay, 2*time.Second; got != want {
		t.Errorf("max delay = %s, want %s", got, want)
	}
	if defaultPolicy.Action != FailureActionAbort {
		t.Errorf("action = %q, want abort", defaultPolicy.Action)
	}

	override := f.EffectiveOnFailure(2)
	if override.Retry.MaxAttempts != 1 || override.Action != FailureActionGoto ||
		override.GotoID != "first" || override.MaxRounds != 2 {
		t.Errorf("step override = %+v", override)
	}
	if p, ok := f.Steps[0].OnFailure(); ok {
		t.Errorf("step 1 must not have explicit policy, got %+v", p)
	}
	if p, ok := f.OnFailure(); !ok || p.Retry.MaxAttempts != 3 {
		t.Errorf("flow policy = %+v, %v", p, ok)
	}
}

func TestValidateFailurePolicyOverrideAndEmpty(t *testing.T) {
	yaml := `name: override
on_failure:
  retry:
    max_attempts: 4
    delay: 1s
  action: goto
  goto: handler
  max_rounds: 2
steps:
  - id: first
    prompt: "first"
    on_failure: {}
  - id: second
    prompt: "second"
  - id: handler
    prompt: "handler"
    on_failure:
      retry:
        max_attempts: 2
`
	f, err := Parse([]byte(yaml))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if err := Validate(f, ""); err != nil {
		t.Fatalf("Validate: %v", err)
	}

	// Empty step-level on_failure explicitly replaces the flow-level policy
	// with defaults.
	first := f.EffectiveOnFailure(0)
	if first.Retry.MaxAttempts != 1 || first.Action != FailureActionAbort || first.GotoID != "" || first.MaxRounds != 0 {
		t.Errorf("first policy = %+v, want defaults", first)
	}
	// Second inherits flow-level goto.
	second := f.EffectiveOnFailure(1)
	if second.Action != FailureActionGoto || second.GotoID != "handler" || second.MaxRounds != 2 || second.Retry.MaxAttempts != 4 {
		t.Errorf("second policy = %+v", second)
	}
	// Handler overrides the inherited goto so validation succeeds; it keeps its
	// own retry settings and defaults to abort.
	handler := f.EffectiveOnFailure(2)
	if handler.Action != FailureActionAbort || handler.Retry.MaxAttempts != 2 || handler.Retry.Delay != 0 {
		t.Errorf("handler policy = %+v", handler)
	}
}

func TestValidateFailurePolicyInheritedGotoSelfRejected(t *testing.T) {
	yaml := `name: inherit-self
on_failure:
  action: goto
  goto: handler
  max_rounds: 1
steps:
  - id: first
    prompt: "first"
  - id: handler
    prompt: "handler"
`
	f, err := Parse([]byte(yaml))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	err = Validate(f, "")
	if err == nil {
		t.Fatal("expected inherited self-goto validation error")
	}
	for _, part := range []string{`step #2 "handler"`, "inherited on_failure.goto", "current step"} {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("error %q does not contain %q", err.Error(), part)
		}
	}
}

func TestValidateFailurePolicyErrors(t *testing.T) {
	cases := []struct {
		name     string
		yaml     string
		wantPart []string
	}{
		{
			name: "on_failure not mapping",
			yaml: `name: x
on_failure: [1]
steps:
  - id: a
    prompt: p
`,
			wantPart: []string{"on_failure", "expected mapping"},
		},
		{
			name: "null on_failure",
			yaml: `name: x
on_failure: null
steps:
  - id: a
    prompt: p
`,
			wantPart: []string{"on_failure", "expected mapping"},
		},
		{
			name: "step on_failure not mapping",
			yaml: `name: x
steps:
  - id: a
    prompt: p
    on_failure: "abort"
`,
			wantPart: []string{`step #1 "a"`, "on_failure", "expected mapping"},
		},
		{
			name: "unknown on_failure field",
			yaml: `name: x
on_failure:
  retries: {}
steps:
  - id: a
    prompt: p
`,
			wantPart: []string{"on_failure.retries", "unknown field", "line"},
		},
		{
			name: "duplicate on_failure key",
			yaml: `name: x
on_failure:
  action: abort
  action: goto
steps:
  - id: a
    prompt: p
`,
			wantPart: []string{"on_failure", "duplicate YAML key", "action"},
		},
		{
			name: "retry not mapping",
			yaml: `name: x
on_failure:
  retry: 3
steps:
  - id: a
    prompt: p
`,
			wantPart: []string{"on_failure.retry", "expected mapping"},
		},
		{
			name: "retry missing max_attempts",
			yaml: `name: x
on_failure:
  retry:
    delay: 1s
steps:
  - id: a
    prompt: p
`,
			wantPart: []string{"on_failure.retry.max_attempts", "required"},
		},
		{
			name: "retry zero max_attempts",
			yaml: `name: x
on_failure:
  retry:
    max_attempts: 0
steps:
  - id: a
    prompt: p
`,
			wantPart: []string{"on_failure.retry.max_attempts", "positive integer"},
		},
		{
			name: "retry negative max_attempts",
			yaml: `name: x
on_failure:
  retry:
    max_attempts: -2
steps:
  - id: a
    prompt: p
`,
			wantPart: []string{"on_failure.retry.max_attempts", "positive integer"},
		},
		{
			name: "retry string max_attempts",
			yaml: `name: x
on_failure:
  retry:
    max_attempts: "2"
steps:
  - id: a
    prompt: p
`,
			wantPart: []string{"on_failure.retry.max_attempts", "positive integer"},
		},
		{
			name: "retry float max_attempts",
			yaml: `name: x
on_failure:
  retry:
    max_attempts: 1.5
steps:
  - id: a
    prompt: p
`,
			wantPart: []string{"on_failure.retry.max_attempts", "positive integer"},
		},
		{
			name: "retry unknown field",
			yaml: `name: x
on_failure:
  retry:
    max_attempts: 2
    jitter: true
steps:
  - id: a
    prompt: p
`,
			wantPart: []string{"on_failure.retry.jitter", "unknown field"},
		},
		{
			name: "delay integer",
			yaml: `name: x
on_failure:
  retry:
    max_attempts: 2
    delay: 5
steps:
  - id: a
    prompt: p
`,
			wantPart: []string{"on_failure.retry.delay", "duration"},
		},
		{
			name: "delay malformed",
			yaml: `name: x
on_failure:
  retry:
    max_attempts: 2
    delay: soon
steps:
  - id: a
    prompt: p
`,
			wantPart: []string{"on_failure.retry.delay", "invalid duration"},
		},
		{
			name: "delay negative",
			yaml: `name: x
on_failure:
  retry:
    max_attempts: 2
    delay: -1s
steps:
  - id: a
    prompt: p
`,
			wantPart: []string{"on_failure.retry.delay", "must not be negative"},
		},
		{
			name: "delay zero allowed",
			yaml: `name: x
on_failure:
  retry:
    max_attempts: 2
    delay: 0s
steps:
  - id: a
    prompt: p
`,
		},
		{
			name: "invalid backoff",
			yaml: `name: x
on_failure:
  retry:
    max_attempts: 2
    backoff: linear
steps:
  - id: a
    prompt: p
`,
			wantPart: []string{"on_failure.retry.backoff", "fixed", "exponential"},
		},
		{
			name: "backoff wrong type",
			yaml: `name: x
on_failure:
  retry:
    max_attempts: 2
    backoff: 1
steps:
  - id: a
    prompt: p
`,
			wantPart: []string{"on_failure.retry.backoff", "fixed", "exponential"},
		},
		{
			name: "max_delay zero rejected",
			yaml: `name: x
on_failure:
  retry:
    max_attempts: 2
    delay: 1s
    max_delay: 0s
steps:
  - id: a
    prompt: p
`,
			wantPart: []string{"on_failure.retry.max_delay", "positive duration"},
		},
		{
			name: "max_delay smaller than delay",
			yaml: `name: x
on_failure:
  retry:
    max_attempts: 2
    delay: 2s
    max_delay: 1s
steps:
  - id: a
    prompt: p
`,
			wantPart: []string{"on_failure.retry.max_delay", "greater than or equal"},
		},
		{
			name: "invalid action",
			yaml: `name: x
on_failure:
  action: retry
steps:
  - id: a
    prompt: p
`,
			wantPart: []string{"on_failure.action", `"abort" or "goto"`},
		},
		{
			name: "action wrong type",
			yaml: `name: x
on_failure:
  action: true
steps:
  - id: a
    prompt: p
`,
			wantPart: []string{"on_failure.action", `"abort" or "goto"`},
		},
		{
			name: "goto without action",
			yaml: `name: x
on_failure:
  goto: a
steps:
  - id: a
    prompt: p
`,
			wantPart: []string{"on_failure.goto", `only allowed when action is "goto"`},
		},
		{
			name: "max_rounds without action",
			yaml: `name: x
on_failure:
  max_rounds: 2
steps:
  - id: a
    prompt: p
`,
			wantPart: []string{"on_failure.max_rounds", `only allowed when action is "goto"`},
		},
		{
			name: "goto missing for goto action",
			yaml: `name: x
on_failure:
  action: goto
  max_rounds: 1
steps:
  - id: a
    prompt: p
`,
			wantPart: []string{"on_failure.goto", "required"},
		},
		{
			name: "unknown goto target",
			yaml: `name: x
on_failure:
  action: goto
  goto: missing
  max_rounds: 1
steps:
  - id: a
    prompt: p
`,
			wantPart: []string{"on_failure.goto", "unknown step"},
		},
		{
			name: "step goto self",
			yaml: `name: x
steps:
  - id: a
    prompt: p
    on_failure:
      action: goto
      goto: a
      max_rounds: 1
`,
			wantPart: []string{`step #1 "a"`, "on_failure.goto", "must not target the current step"},
		},
		{
			name: "max_rounds missing",
			yaml: `name: x
steps:
  - id: a
    prompt: p
  - id: b
    prompt: q
    on_failure:
      action: goto
      goto: a
`,
			wantPart: []string{`step #2 "b"`, "on_failure.max_rounds", "required"},
		},
		{
			name: "max_rounds zero",
			yaml: `name: x
steps:
  - id: a
    prompt: p
  - id: b
    prompt: q
    on_failure:
      action: goto
      goto: a
      max_rounds: 0
`,
			wantPart: []string{"on_failure.max_rounds", "positive integer"},
		},
		{
			name: "max_rounds string",
			yaml: `name: x
steps:
  - id: a
    prompt: p
  - id: b
    prompt: q
    on_failure:
      action: goto
      goto: a
      max_rounds: "2"
`,
			wantPart: []string{"on_failure.max_rounds", "positive integer"},
		},
		{
			name: "step goto unknown target",
			yaml: `name: x
steps:
  - id: a
    prompt: p
    on_failure:
      action: goto
      goto: nope
      max_rounds: 1
`,
			wantPart: []string{`step #1 "a"`, "on_failure.goto", "unknown step"},
		},
		{
			name: "step on_failure unknown field",
			yaml: `name: x
steps:
  - id: a
    prompt: p
    on_failure:
      continue: true
`,
			wantPart: []string{`step #1 "a"`, "on_failure.continue", "unknown field"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, err := Parse([]byte(tc.yaml))
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			err = Validate(f, "")
			if len(tc.wantPart) == 0 {
				if err != nil {
					t.Fatalf("Validate: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("expected validation error")
			}
			for _, part := range tc.wantPart {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("error %q does not contain %q", err.Error(), part)
				}
			}
		})
	}
}

func TestRetryDelay(t *testing.T) {
	fixed := RetryPolicy{MaxAttempts: 3, Delay: 2 * time.Second, Backoff: BackoffFixed}
	for _, n := range []int{1, 2, 3} {
		if got := RetryDelay(fixed, n); got != 2*time.Second {
			t.Errorf("fixed retry %d = %s, want 2s", n, got)
		}
	}
	exp := RetryPolicy{MaxAttempts: 5, Delay: time.Second, Backoff: BackoffExponential, MaxDelay: 5 * time.Second}
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 5 * time.Second, 5 * time.Second}
	for i, w := range want {
		if got := RetryDelay(exp, i+1); got != w {
			t.Errorf("exponential retry %d = %s, want %s", i+1, got, w)
		}
	}
	if got := RetryDelay(RetryPolicy{Delay: 0, Backoff: BackoffExponential}, 3); got != 0 {
		t.Errorf("zero delay = %s, want 0", got)
	}
	if got := RetryDelay(exp, 0); got != 0 {
		t.Errorf("zero retry number = %s, want 0", got)
	}
}

func TestFailureTemplateContext(t *testing.T) {
	root := t.TempDir()
	f, err := Parse([]byte(`name: failure-template
steps:
  - id: first
    prompt: "first"
  - id: recover
    prompt: |
      {{- if .Failure.Step }}
      Recover from {{ .Failure.Step }} round {{ .Failure.Round }}: {{ .Failure.Error }}
      {{- else }}
      fresh
      {{- end }}
`))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if err := Validate(f, root); err != nil {
		t.Fatalf("Validate: %v", err)
	}

	data := NewTemplateDataWithContext(root, "IN", nil, LoopContext{}, FailureContext{
		Step:  "first",
		Round: 2,
		Error: "safe failure reason",
	})
	got, err := Render(f.Steps[1].Prompt, data)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if want := "Recover from first round 2: safe failure reason"; strings.TrimSpace(got) != want {
		t.Errorf("rendered = %q, want %q", got, want)
	}
}

func TestFailureTemplateInvalidUses(t *testing.T) {
	root := t.TempDir()
	bad := []string{
		`{{ .Failure }}`,
		`{{ $.Failure }}`,
		`{{ printf "%v" .Failure }}`,
		`{{ $f := .Failure }}{{ $f.Step }}`,
		`{{ with .Failure }}{{ .Step }}{{ end }}`,
		`{{ range .Failure }}{{ . }}{{ end }}`,
		`{{ index .Failure "Step" }}`,
		`{{ index .Failure "Step" "extra" }}`,
		`{{ index .Failure.Step "x" }}`,
		`{{ index .Failure.Round 1 }}`,
		`{{ (.Failure).Step }}`,
		`{{ (index .Failure "Step").x }}`,
		`{{ .Failure.Unknown }}`,
		`{{ .Failure.Step.x }}`,
		`{{ define "x" }}{{ . }}{{ end }}{{ template "x" .Failure }}`,
		`{{ define "x" }}{{ .Step }}{{ end }}{{ template "x" .Failure }}`,
	}
	for _, tmpl := range bad {
		t.Run(tmpl, func(t *testing.T) {
			yaml := "name: bad-failure-template\nsteps:\n  - id: p\n    prompt: " + yamlQuote(tmpl) + "\n"
			f, err := Parse([]byte(yaml))
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			err = Validate(f, root)
			if err == nil {
				t.Fatal("expected validation error")
			}
			if !strings.Contains(err.Error(), "invalid use of .Failure") {
				t.Errorf("error = %q, want invalid use of .Failure", err)
			}
		})
	}

	allowed := []string{
		`{{ .Failure.Step }}`,
		`{{ .Failure.Round }}`,
		`{{ .Failure.Error }}`,
		`{{ if .Failure.Step }}{{ .Failure.Step }}:{{ .Failure.Round }}:{{ .Failure.Error }}{{ else }}none{{ end }}`,
		`{{ printf "%s" .Failure.Step }}`,
		`{{ $s := .Failure.Step }}{{ $s }}`,
	}
	for _, tmpl := range allowed {
		t.Run("allowed "+tmpl, func(t *testing.T) {
			yaml := "name: good-failure-template\nsteps:\n  - id: p\n    prompt: " + yamlQuote(tmpl) + "\n"
			f, err := Parse([]byte(yaml))
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if err := Validate(f, root); err != nil {
				t.Errorf("Validate: %v", err)
			}
		})
	}
}

func yamlQuote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(s) + `"`
}
