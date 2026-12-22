package flow

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFileForTest(t *testing.T, dir, name, content string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func parseValidateHuman(t *testing.T, yaml string) (*Flow, error) {
	t.Helper()
	f, err := Parse([]byte(yaml))
	if err != nil {
		return nil, err
	}
	err = Validate(f, t.TempDir())
	return f, err
}

func TestHumanGateValidMatrix(t *testing.T) {
	base := func(step string) string {
		return "version: 1\nname: human-gate\nsteps:\n" + step
	}
	cases := []struct {
		name string
		yaml string
		step string
		want string
		has  bool
	}{
		{
			name: "absent",
			yaml: base("  - id: plan\n    prompt: \"Plan {{ .Input }}\"\n"),
			step: "plan",
			has:  false,
		},
		{
			name: "empty mapping default",
			yaml: base("  - id: plan\n    prompt: \"Plan\"\n    human_gate: {}\n"),
			step: "plan",
			want: "Review step plan output: reply to continue or provide changes.",
			has:  true,
		},
		{
			name: "custom question unicode multiline",
			yaml: base("  - id: review\n    prompt: \"Review\"\n    human_gate:\n      question: \"Apakah sudah sesuai? ✅\\nBalas lanjutkan.\"\n"),
			step: "review",
			want: "Apakah sudah sesuai? ✅\nBalas lanjutkan.",
			has:  true,
		},
		{
			name: "second step",
			yaml: base("  - id: plan\n    prompt: \"Plan\"\n  - id: design\n    prompt: \"Design\"\n    human_gate: {}\n"),
			step: "design",
			want: "Review step design output: reply to continue or provide changes.",
			has:  true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, err := parseValidateHuman(t, tc.yaml)
			if err != nil {
				t.Fatalf("valid flow rejected: %v", err)
			}
			var got Step
			for _, s := range f.Steps {
				if s.ID == tc.step {
					got = s
				}
			}
			gate, ok := got.HumanGate()
			if ok != tc.has {
				t.Fatalf("HumanGate() ok = %v, want %v", ok, tc.has)
			}
			if tc.has && gate.Question != tc.want {
				t.Errorf("question = %q, want %q", gate.Question, tc.want)
			}
		})
	}
}

func TestHumanGateQuestionInvalidWithLocation(t *testing.T) {
	questions := []string{
		`""`,
		`"   \n\t "`,
		`123`,
		`true`,
		`null`,
		`{a: b}`,
		`[a, b]`,
	}
	for _, q := range questions {
		t.Run(q, func(t *testing.T) {
			yaml := "version: 1\nname: bad-gate\nsteps:\n  - id: plan\n    prompt: \"Plan\"\n  - id: review\n    prompt: \"Review\"\n    human_gate:\n      question: " + q + "\n"
			_, err := parseValidateHuman(t, yaml)
			if err == nil {
				t.Fatal("invalid question accepted")
			}
			msg := err.Error()
			if !strings.Contains(msg, "human_gate.question") {
				t.Errorf("error missing path: %v", err)
			}
			if !strings.Contains(msg, "(line ") || !strings.Contains(msg, "column ") {
				t.Errorf("error missing line/column: %v", err)
			}
			if !strings.Contains(msg, `step #2 "review"`) {
				t.Errorf("error missing step context: %v", err)
			}
		})
	}
}

func TestHumanGateStructureErrorsWithLocation(t *testing.T) {
	cases := []struct {
		name string
		gate string
		want string
	}{
		{"unknown max_revisions", "    human_gate:\n      max_revisions: 3\n", "human_gate.max_revisions"},
		{"unknown prompt", "    human_gate:\n      prompt: x\n", "human_gate.prompt"},
		{"string", "    human_gate: nope\n", "human_gate"},
		{"list", "    human_gate: [a, b]\n", "human_gate"},
		{"bool", "    human_gate: true\n", "human_gate"},
		{"null", "    human_gate: null\n", "human_gate"},
		{"number", "    human_gate: 3\n", "human_gate"},
		{"duplicate key", "    human_gate:\n      question: one\n      question: two\n", "duplicate YAML key"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			yaml := "version: 1\nname: bad-gate\nsteps:\n  - id: plan\n    prompt: \"Plan\"\n" + tc.gate
			_, err := parseValidateHuman(t, yaml)
			if err == nil {
				t.Fatal("invalid human_gate accepted")
			}
			msg := err.Error()
			if !strings.Contains(msg, tc.want) {
				t.Errorf("error = %q, want to contain %q", msg, tc.want)
			}
			if !strings.Contains(msg, "(line ") || !strings.Contains(msg, "column ") {
				t.Errorf("error missing line/column: %v", err)
			}
		})
	}
}

func TestHumanGatePrePassBeforeFileRead(t *testing.T) {
	t.Run("invalid gate before missing prompt_file", func(t *testing.T) {
		yaml := `version: 1
name: pre-pass
steps:
  - id: plan
    prompt_file: missing-file.md
    human_gate:
      question: ""
`
		_, err := parseValidateHuman(t, yaml)
		if err == nil {
			t.Fatal("expected validation error")
		}
		if !strings.Contains(err.Error(), "human_gate.question") {
			t.Errorf("expected gate error before prompt_file read, got: %v", err)
		}
		if strings.Contains(err.Error(), "prompt file") || strings.Contains(err.Error(), "missing-file") {
			t.Errorf("prompt_file was read/validated before gate: %v", err)
		}
	})
	t.Run("invalid gate before missing .File include", func(t *testing.T) {
		yaml := `version: 1
name: pre-pass-file
steps:
  - id: plan
    prompt: 'Use {{ .File "missing.txt" }}'
    human_gate:
      unknown: true
`
		_, err := parseValidateHuman(t, yaml)
		if err == nil {
			t.Fatal("expected validation error")
		}
		if !strings.Contains(err.Error(), "human_gate.unknown") {
			t.Errorf("expected gate error before .File read, got: %v", err)
		}
		if strings.Contains(err.Error(), "prompt file") || strings.Contains(err.Error(), "missing.txt") {
			t.Errorf(".File was read before gate validation: %v", err)
		}
	})
	t.Run("unsupported type with gate", func(t *testing.T) {
		yaml := `version: 1
name: pre-pass-type
steps:
  - id: plan
    type: shell
    prompt: "echo hi"
    human_gate: {}
`
		_, err := parseValidateHuman(t, yaml)
		if !errors.Is(err, ErrUnsupportedStepType) {
			t.Fatalf("error = %v, want ErrUnsupportedStepType", err)
		}
	})
	t.Run("valid gate and existing file control", func(t *testing.T) {
		dir := t.TempDir()
		f, err := Parse([]byte(`version: 1
name: control
steps:
  - id: plan
    prompt: 'Use {{ .File "prompt.txt" }}'
    human_gate: {}
`))
		if err != nil {
			t.Fatal(err)
		}
		writeFileForTest(t, dir, "prompt.txt", "hello")
		if err := Validate(f, dir); err != nil {
			t.Fatalf("valid flow rejected: %v", err)
		}
	})
}

func TestHumanTemplateValidAccessAndZeroValue(t *testing.T) {
	yaml := `version: 1
name: human-template
steps:
  - id: plan
    prompt: "Feedback={{ .Human.Feedback }}|Round={{ .Human.Round }}|Prev={{ .Human.PreviousOutput }}|Input={{ .Input }}"
`
	f, err := parseValidateHuman(t, yaml)
	if err != nil {
		t.Fatalf("validate with .Human fields failed: %v", err)
	}
	tmpl, err := f.Steps[0].PromptTemplate(".")
	if err != nil {
		t.Fatal(err)
	}
	zero, err := Render(tmpl, NewTemplateData(".", "IN", nil))
	if err != nil {
		t.Fatalf("render zero human: %v", err)
	}
	if zero != "Feedback=|Round=0|Prev=|Input=IN" {
		t.Errorf("zero render = %q", zero)
	}
	withHuman, err := Render(tmpl, NewTemplateDataWithHumanContext(".", "IN", nil, LoopContext{}, FailureContext{}, HumanContext{
		Feedback: "F1", Round: 2, PreviousOutput: "O0",
	}))
	if err != nil {
		t.Fatalf("render filled human: %v", err)
	}
	if withHuman != "Feedback=F1|Round=2|Prev=O0|Input=IN" {
		t.Errorf("filled render = %q", withHuman)
	}
}

func TestHumanTemplateFailClosed(t *testing.T) {
	templates := []string{
		`{{ .Human }}`,
		`{{ .Human.X }}`,
		`{{ index .Human "Feedback" }}`,
		`{{ printf "%v" .Human }}`,
		`{{ $h := .Human }}{{ $h }}`,
		`{{ with .Human }}{{ . }}{{ end }}`,
		`{{ (index .Human "Feedback") }}`,
		`{{ .Human.Feedback.X }}`,
		`{{ $.Human }}`,
	}
	for _, tmpl := range templates {
		t.Run(tmpl, func(t *testing.T) {
			yaml := "version: 1\nname: human-guard\nsteps:\n  - id: plan\n    prompt: '" + strings.ReplaceAll(tmpl, "'", "''") + "'\n"
			f, err := Parse([]byte(yaml))
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			err = Validate(f, t.TempDir())
			if err == nil {
				t.Fatalf("template %q accepted", tmpl)
			}
			if !strings.Contains(err.Error(), "invalid use of .Human") {
				t.Errorf("error = %v, want invalid use of .Human", err)
			}
		})
	}
}
