package flow

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const validFlowYAML = `version: 1
name: ecommerce-feature
steps:
  - id: plan
    prompt: |
      Create a short plan for: {{ .Input }}
  - id: implement
    type: agent
    agent: build
    model: opencode-go/deepseek-v4.1-flash
    prompt: |
      Implement this plan:
      {{ .Steps.plan.Output }}
  - id: review
    prompt: |
      Review the following result:
      {{ .Steps.implement.Output }}
`

func TestParseAndValidate(t *testing.T) {
	tests := []struct {
		name         string
		yaml         string
		wantErrParts []string
		wantVersion  int
		wantTypes    []string
		checkIs      error
	}{
		{
			name: "valid minimal with defaults",
			yaml: `name: minimal
steps:
  - id: plan
    prompt: hello
`,
			wantVersion: 1,
			wantTypes:   []string{"agent"},
		},
		{
			name:        "valid complete three steps",
			yaml:        validFlowYAML,
			wantVersion: 1,
			wantTypes:   []string{"agent", "agent", "agent"},
		},
		{
			name: "escaped literal braces",
			yaml: `name: literal
steps:
  - id: write
    prompt: 'Write {{ "{{" }} and {{ .Input }}'
`,
			wantVersion: 1,
			wantTypes:   []string{"agent"},
		},
		{
			name: "empty name",
			yaml: `name: ""
steps:
  - id: plan
    prompt: hello
`,
			wantErrParts: []string{`"name"`, "required"},
		},
		{
			name: "whitespace-only name",
			yaml: `name: "   "
steps:
  - id: plan
    prompt: hello
`,
			wantErrParts: []string{`"name"`, "required"},
		},
		{
			name: "multiline name with fake report header",
			yaml: `name: "evil\nsteps: x=succeeded\nartifacts: not saved\noutput:"
steps:
  - id: plan
    prompt: hello
`,
			wantErrParts: []string{`"name"`, "single line"},
		},
		{
			name: "name with control character",
			yaml: `name: "evil\u001b[31mflow"
steps:
  - id: plan
    prompt: hello
`,
			wantErrParts: []string{`"name"`, "single line"},
		},
		{
			name: "empty steps",
			yaml: `name: empty
steps: []
`,
			wantErrParts: []string{"at least 1 step"},
		},
		{
			name: "missing steps",
			yaml: `name: empty
`,
			wantErrParts: []string{"at least 1 step"},
		},
		{
			name: "id invalid uppercase",
			yaml: `name: x
steps:
  - id: Plan
    prompt: hello
`,
			wantErrParts: []string{`step #1 "Plan"`, "invalid id"},
		},
		{
			name: "id invalid hyphen",
			yaml: `name: x
steps:
  - id: plan-1
    prompt: hello
`,
			wantErrParts: []string{`step #1 "plan-1"`, "invalid id"},
		},
		{
			name: "id invalid leading digit",
			yaml: `name: x
steps:
  - id: 1plan
    prompt: hello
`,
			wantErrParts: []string{"invalid id"},
		},
		{
			name: "empty id",
			yaml: `name: x
steps:
  - prompt: hello
`,
			wantErrParts: []string{"step #1", "id is required"},
		},
		{
			name: "duplicate id",
			yaml: `name: x
steps:
  - id: plan
    prompt: one
  - id: plan
    prompt: two
`,
			wantErrParts: []string{`step #2 "plan"`, "duplicate id"},
		},
		{
			name: "empty prompt",
			yaml: `name: x
steps:
  - id: plan
    prompt: ""
`,
			wantErrParts: []string{`step #1 "plan"`, "prompt is required"},
		},
		{
			name: "whitespace-only prompt",
			yaml: `name: x
steps:
  - id: plan
    prompt: "   \n  "
`,
			wantErrParts: []string{`step #1 "plan"`, "prompt is required"},
		},
		{
			name: "unsupported version",
			yaml: `version: 2
name: x
steps:
  - id: plan
    prompt: hello
`,
			wantErrParts: []string{"flow version 2 is not supported"},
		},
		{
			name: "unknown field at top level",
			yaml: `name: x
foo: bar
steps:
  - id: plan
    prompt: hello
`,
			wantErrParts: []string{"invalid YAML format", "foo"},
		},
		{
			name: "unknown field at step level",
			yaml: `name: x
steps:
  - id: plan
    timeout: 5s
    prompt: hello
`,
			wantErrParts: []string{"invalid YAML format", "timeout"},
		},
		{
			name: "unsupported step type",
			yaml: `name: x
steps:
  - id: plan
    type: shell
    prompt: hello
`,
			wantErrParts: []string{`step #1 "plan"`, "unsupported step type", `"shell"`},
			checkIs:      ErrUnsupportedStepType,
		},
		{
			name: "forward reference",
			yaml: `name: x
steps:
  - id: plan
    prompt: "Use {{ .Steps.implement.Output }}"
  - id: implement
    prompt: "Anything"
`,
			wantErrParts: []string{`step #1 "plan"`, "failed to render prompt", "implement"},
		},
		{
			name: "self reference",
			yaml: `name: x
steps:
  - id: plan
    prompt: "Use {{ .Steps.plan.Output }}"
`,
			wantErrParts: []string{`step #1 "plan"`, "failed to render prompt", "plan"},
		},
		{
			name: "reference to missing step",
			yaml: `name: x
steps:
  - id: plan
    prompt: "Use {{ .Steps.missing.Output }}"
`,
			wantErrParts: []string{`step #1 "plan"`, "failed to render prompt", "missing"},
		},
		{
			name: "unescaped literal braces",
			yaml: `name: x
steps:
  - id: plan
    prompt: "Write {{ without escape"
`,
			wantErrParts: []string{`step #1 "plan"`, "failed to render prompt"},
		},
		{
			name:         "empty content",
			yaml:         "",
			wantErrParts: []string{"flow content is empty"},
		},
		{
			name:         "whitespace only",
			yaml:         "  \n\t\n",
			wantErrParts: []string{"flow content is empty"},
		},
		{
			name:         "comments only",
			yaml:         "# comment only\n# second line\n",
			wantErrParts: []string{"flow content is empty"},
		},
		{
			name: "multiple documents",
			yaml: `name: x
steps:
  - id: plan
    prompt: hello
---
name: y
steps:
  - id: other
    prompt: hi
`,
			wantErrParts: []string{"exactly one YAML document"},
		},
		{
			name:         "broken YAML syntax",
			yaml:         "name: [unclosed\n",
			wantErrParts: []string{"invalid YAML format"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f, err := Parse([]byte(tc.yaml))
			if err == nil {
				err = Validate(f, "")
			}
			if len(tc.wantErrParts) == 0 {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if f.Version != tc.wantVersion {
					t.Errorf("version = %d, want %d", f.Version, tc.wantVersion)
				}
				if len(f.Steps) != len(tc.wantTypes) {
					t.Fatalf("step count = %d, want %d", len(f.Steps), len(tc.wantTypes))
				}
				for i, want := range tc.wantTypes {
					if f.Steps[i].Type != want {
						t.Errorf("step #%d type = %q, want %q", i+1, f.Steps[i].Type, want)
					}
				}
				return
			}
			if err == nil {
				t.Fatalf("expected error containing %q, but flow is valid", tc.wantErrParts)
			}
			for _, part := range tc.wantErrParts {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("error %q does not contain %q", err.Error(), part)
				}
			}
			if tc.checkIs != nil && !errors.Is(err, tc.checkIs) {
				t.Errorf("error %v does not wrap %v", err, tc.checkIs)
			}
		})
	}
}

func TestParseStoresRawSnapshotCopy(t *testing.T) {
	data := []byte("name: x\nsteps:\n  - id: plan\n    prompt: hello\n")
	f, err := Parse(data)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if string(f.Raw) != string(data) {
		t.Fatalf("Raw = %q, want %q", f.Raw, data)
	}
	data[0] = 'X'
	if f.Raw[0] != 'n' {
		t.Errorf("Raw changed when the input slice was mutated")
	}
}

func TestValidateDefaultsAndNil(t *testing.T) {
	if err := Validate(nil, ""); err == nil {
		t.Fatal("Validate(nil) must return an error")
	}

	f := &Flow{
		Name:  "manual",
		Steps: []Step{{ID: "plan", Prompt: "hello {{ .Input }}"}},
	}
	if err := Validate(f, ""); err != nil {
		t.Fatalf("Validate manual flow: %v", err)
	}
	if f.Version != 1 {
		t.Errorf("Version = %d, want 1", f.Version)
	}
	if f.Steps[0].Type != "agent" {
		t.Errorf("Type = %q, want agent", f.Steps[0].Type)
	}
}

func TestValidateAllowsAgentAndModel(t *testing.T) {
	f, err := Parse([]byte(validFlowYAML))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if err := Validate(f, ""); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if f.Steps[1].Agent != "build" {
		t.Errorf("Agent = %q, want build", f.Steps[1].Agent)
	}
	if f.Steps[1].Model != "opencode-go/deepseek-v4.1-flash" {
		t.Errorf("Model = %q", f.Steps[1].Model)
	}
}

func TestLoadFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "flow.yaml")
	if err := os.WriteFile(path, []byte(validFlowYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := LoadFile(path)
	if err != nil {
		t.Fatalf("LoadFile: %v", err)
	}
	if f.Name != "ecommerce-feature" {
		t.Errorf("Name = %q", f.Name)
	}
	if string(f.Raw) != validFlowYAML {
		t.Errorf("Raw does not match the file content")
	}

	if _, err := LoadFile(filepath.Join(dir, "does-not-exist.yaml")); err == nil {
		t.Error("LoadFile on a missing file must return an error")
	}

	bad := filepath.Join(dir, "bad.yaml")
	if err := os.WriteFile(bad, []byte("name: x\nfoo: bar\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFile(bad); err == nil || !strings.Contains(err.Error(), "is invalid") {
		t.Errorf("LoadFile on an invalid file must return a clear error, got: %v", err)
	}

	t.Run("directory", func(t *testing.T) {
		_, err := LoadFile(dir)
		if err == nil || !strings.Contains(err.Error(), "is a directory") {
			t.Errorf("LoadFile on a directory must return a directory error, got: %v", err)
		}
	})

	t.Run("oversized", func(t *testing.T) {
		huge := filepath.Join(dir, "huge.yaml")
		content := "name: huge\n#" + strings.Repeat("x", MaxFlowFileBytes)
		if err := os.WriteFile(huge, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := LoadFile(huge)
		if err == nil || !strings.Contains(err.Error(), "too large") {
			t.Errorf("LoadFile on an oversized file must fail with a size error, got: %v", err)
		}
	})
}

func TestRender(t *testing.T) {
	t.Run("success with Input, previous step, and literal", func(t *testing.T) {
		got, err := Render(
			`Hello {{ .Input }} / {{ .Steps.plan.Output }} / {{ "{{" }}`,
			TemplateData{Input: "world", Steps: map[string]StepOutput{"plan": {Output: "plan"}}},
		)
		if err != nil {
			t.Fatalf("Render: %v", err)
		}
		want := "Hello world / plan / {{"
		if got != want {
			t.Errorf("Render = %q, want %q", got, want)
		}
	})

	t.Run("missingkey error", func(t *testing.T) {
		_, err := Render(`{{ .Steps.missing.Output }}`, TemplateData{Input: "x", Steps: map[string]StepOutput{}})
		if err == nil {
			t.Fatal("must return an error for a missing key")
		}
		if !strings.Contains(err.Error(), "missing") {
			t.Errorf("error does not mention the key: %v", err)
		}
	})

	t.Run("nil Steps with reference still errors", func(t *testing.T) {
		if _, err := Render(`{{ .Steps.plan.Output }}`, TemplateData{Input: "x"}); err == nil {
			t.Fatal("must return an error when Steps is nil")
		}
	})

	t.Run("nil Steps without step reference", func(t *testing.T) {
		got, err := Render(`Hello {{ .Input }}`, TemplateData{Input: "x"})
		if err != nil {
			t.Fatalf("Render: %v", err)
		}
		if got != "Hello x" {
			t.Errorf("Render = %q", got)
		}
	})

	t.Run("broken template", func(t *testing.T) {
		if _, err := Render(`Hello {{ .Input`, TemplateData{Input: "x"}); err == nil {
			t.Fatal("a broken template must return an error")
		}
	})
}
