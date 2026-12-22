package flow

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFlowTestFile(t *testing.T, root, rel, content string) string {
	t.Helper()
	path := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestValidatePromptFileAndRender(t *testing.T) {
	root := t.TempDir()
	writeFlowTestFile(t, root, "rules.md", "RULES_LITERAL {{ .Input }}")
	writeFlowTestFile(t, root, "skills/plan/SKILL.md", "Plan for {{ .Input }} using {{ .File \"rules.md\" }}.")
	writeFlowTestFile(t, root, "skills/implement/SKILL.md", "Implement from {{ .Steps.plan.Output }}.")

	yaml := `version: 1
name: prompt-files
steps:
  - id: plan
    prompt_file: skills/plan/SKILL.md
  - id: implement
    prompt_file: skills/implement/SKILL.md
`
	f, err := Parse([]byte(yaml))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if err := Validate(f, root); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if f.Steps[0].PromptFile != "skills/plan/SKILL.md" || f.Steps[0].Prompt != "" {
		t.Errorf("step 1 prompt fields = %+v", f.Steps[0])
	}

	planTmpl, err := f.Steps[0].PromptTemplate(root)
	if err != nil {
		t.Fatalf("PromptTemplate: %v", err)
	}
	if want := "Plan for {{ .Input }} using {{ .File \"rules.md\" }}."; planTmpl != want {
		t.Errorf("PromptTemplate = %q, want %q", planTmpl, want)
	}
	got, err := Render(planTmpl, NewTemplateData(root, "topic", nil))
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if want := "Plan for topic using RULES_LITERAL {{ .Input }}."; got != want {
		t.Errorf("rendered plan = %q, want %q", got, want)
	}
}

func TestValidatePromptFileAbsolutePath(t *testing.T) {
	root := t.TempDir()
	skills := t.TempDir()
	abs := writeFlowTestFile(t, skills, "SKILL.md", "Absolute {{ .Input }}")
	f, err := Parse([]byte("name: abs\nsteps:\n  - id: plan\n    prompt_file: " + abs + "\n"))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if err := Validate(f, root); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	tmpl, err := f.Steps[0].PromptTemplate(root)
	if err != nil || tmpl != "Absolute {{ .Input }}" {
		t.Fatalf("PromptTemplate = %q, %v", tmpl, err)
	}
}

func TestPromptFileRejectedCases(t *testing.T) {
	cases := []struct {
		name     string
		setup    func(t *testing.T, root string) string
		wantPart []string
	}{
		{
			name: "prompt and prompt_file together",
			setup: func(t *testing.T, root string) string {
				writeFlowTestFile(t, root, "skills/plan/SKILL.md", "file")
				return `name: both
steps:
  - id: plan
    prompt: inline
    prompt_file: skills/plan/SKILL.md
`
			},
			wantPart: []string{`step #1 "plan"`, "mutually exclusive"},
		},
		{
			name: "explicit empty prompt and prompt_file together",
			setup: func(t *testing.T, root string) string {
				writeFlowTestFile(t, root, "skills/plan/SKILL.md", "file")
				return `name: both-empty
steps:
  - id: plan
    prompt: ""
    prompt_file: skills/plan/SKILL.md
`
			},
			wantPart: []string{`step #1 "plan"`, "mutually exclusive"},
		},
		{
			name: "empty prompt_file",
			setup: func(t *testing.T, root string) string {
				return `name: empty
steps:
  - id: plan
    prompt_file: ""
`
			},
			wantPart: []string{`step #1 "plan"`, "prompt_file must not be empty"},
		},
		{
			name: "neither prompt nor prompt_file",
			setup: func(t *testing.T, root string) string {
				return `name: missing
steps:
  - id: plan
`
			},
			wantPart: []string{`step #1 "plan"`, "prompt is required"},
		},
		{
			name: "missing prompt_file",
			setup: func(t *testing.T, root string) string {
				return `name: missing-file
steps:
  - id: plan
    prompt_file: skills/plan/SKILL.md
`
			},
			wantPart: []string{`step #1 "plan"`, "failed to load prompt file", "skills/plan/SKILL.md", "not found"},
		},
		{
			name: "prompt_file is directory",
			setup: func(t *testing.T, root string) string {
				if err := os.MkdirAll(filepath.Join(root, "skills/plan/SKILL.md"), 0o755); err != nil {
					t.Fatal(err)
				}
				return `name: dir
steps:
  - id: plan
    prompt_file: skills/plan/SKILL.md
`
			},
			wantPart: []string{"skills/plan/SKILL.md", "directory"},
		},
		{
			name: "prompt_file too large",
			setup: func(t *testing.T, root string) string {
				writeFlowTestFile(t, root, "skills/plan/SKILL.md", strings.Repeat("x", MaxPromptFileBytes+1))
				return `name: huge
steps:
  - id: plan
    prompt_file: skills/plan/SKILL.md
`
			},
			wantPart: []string{"skills/plan/SKILL.md", "too large", "1048576"},
		},
		{
			name: "invalid template in prompt_file",
			setup: func(t *testing.T, root string) string {
				writeFlowTestFile(t, root, "skills/plan/SKILL.md", "Broken {{ .Input")
				return `name: bad-template
steps:
  - id: plan
    prompt_file: skills/plan/SKILL.md
`
			},
			wantPart: []string{`step #1 "plan"`, "failed to render prompt", "template"},
		},
		{
			name: "invalid file include in prompt_file",
			setup: func(t *testing.T, root string) string {
				writeFlowTestFile(t, root, "skills/plan/SKILL.md", `{{ .File "docs/missing.md" }}`)
				return `name: bad-include
steps:
  - id: plan
    prompt_file: skills/plan/SKILL.md
`
			},
			wantPart: []string{`step #1 "plan"`, "failed to render prompt", "docs/missing.md", "not found"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			yaml := tc.setup(t, root)
			f, err := Parse([]byte(yaml))
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			err = Validate(f, root)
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

func TestPromptTemplateRejectsBothSources(t *testing.T) {
	if _, err := (Step{Prompt: "inline", PromptFile: "file.md"}).PromptTemplate(t.TempDir()); err == nil {
		t.Fatal("PromptTemplate with both sources must fail")
	}
}

func TestValidatePromptFileConfigBeforeReadingLayer(t *testing.T) {
	// Failure policy configuration is validated before prompt files are read,
	// so a bad on_failure fails without depending on missing files.
	root := t.TempDir()
	f, err := Parse([]byte(`name: order
on_failure:
  action: goto
steps:
  - id: plan
    prompt_file: skills/missing/SKILL.md
`))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	err = Validate(f, root)
	if err == nil {
		t.Fatal("expected validation error")
	}
	if !strings.Contains(err.Error(), "on_failure.goto") {
		t.Errorf("error = %q, want failure-policy error before prompt file read", err)
	}
}
