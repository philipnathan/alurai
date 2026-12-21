package flow

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func writePromptTestFile(t *testing.T, root, rel string, data []byte) string {
	t.Helper()
	path := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRenderFileMultipleIncludesAndDuplicate(t *testing.T) {
	root := t.TempDir()
	writePromptTestFile(t, root, "docs/a.md", []byte("A-CONTENT"))
	writePromptTestFile(t, root, "docs/b.md", []byte("B-CONTENT"))

	prompt := `awal {{ .File "docs/a.md" }} tengah {{ .File "docs/b.md" }} akhir {{ .File "docs/a.md" }}`
	got, err := Render(prompt, NewTemplateData(root, "", nil))
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	want := "awal A-CONTENT tengah B-CONTENT akhir A-CONTENT"
	if got != want {
		t.Errorf("Render = %q, want %q", got, want)
	}
	if strings.Contains(got, "{{ .File") {
		t.Errorf("output still contains a .File action: %q", got)
	}

	f, err := Parse([]byte("name: include\nsteps:\n  - id: plan\n    prompt: '" + prompt + "'\n"))
	if err != nil {
		t.Fatal(err)
	}
	if err := Validate(f, root); err != nil {
		t.Fatalf("Validate with valid includes: %v", err)
	}
}

func TestRenderFileRootResolution(t *testing.T) {
	root := t.TempDir()
	other := t.TempDir()
	writePromptTestFile(t, root, "docs/rules.md", []byte("ROOT_OK"))
	writePromptTestFile(t, root, "shared/dotdot.md", []byte("DOTDOT_OK"))
	writePromptTestFile(t, t.TempDir(), "docs/rules.md", []byte("DECOY"))
	absPath := writePromptTestFile(t, t.TempDir(), "absolute.md", []byte("ABS_OK"))
	symlink := filepath.Join(root, "docs", "link.md")
	if err := os.Symlink(absPath, symlink); err != nil {
		t.Fatal(err)
	}
	writePromptTestFile(t, root, "docs/with space.md", []byte("SPACE_OK"))
	outside := t.TempDir()
	writePromptTestFile(t, outside, "outside.md", []byte("OUTSIDE_OK"))

	orig, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(other); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(orig) }()

	prompt := strings.Join([]string{
		`{{ .File "docs/rules.md" }}`,
		`{{ .File "` + absPath + `" }}`,
		`{{ .File "shared/../shared/dotdot.md" }}`,
		`{{ .File "docs/link.md" }}`,
		`{{ .File "docs/with space.md" }}`,
		`{{ .File "` + filepath.Join(outside, "outside.md") + `" }}`,
	}, "|")
	got, err := Render(prompt, NewTemplateData(root, "", nil))
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	want := "ROOT_OK|ABS_OK|DOTDOT_OK|ABS_OK|SPACE_OK|OUTSIDE_OK"
	if got != want {
		t.Errorf("Render = %q, want %q", got, want)
	}
	if strings.Contains(got, "DECOY") {
		t.Errorf("Render read a decoy from the process cwd: %q", got)
	}
}

func TestRenderFileRelativeDotDotOutsideRoot(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "project")
	writePromptTestFile(t, base, "shared/rules.md", []byte("OUTSIDE_OK"))
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := Render(`{{ .File "../shared/rules.md" }}`, NewTemplateData(root, "", nil))
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if got != "OUTSIDE_OK" {
		t.Errorf("Render = %q, want OUTSIDE_OK", got)
	}
}

func TestRenderFileErrors(t *testing.T) {
	root := t.TempDir()
	writePromptTestFile(t, root, "docs/secret.md", []byte("SECRET_BODY"))
	if err := os.MkdirAll(filepath.Join(root, "docs", "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	brokenLink := filepath.Join(root, "docs", "broken.md")
	if err := os.Symlink(filepath.Join(root, "docs", "does-not-exist.md"), brokenLink); err != nil {
		t.Fatal(err)
	}

	t.Run("missing", func(t *testing.T) {
		_, err := Render(`{{ .File "docs/missing.md" }}`, NewTemplateData(root, "", nil))
		if err == nil {
			t.Fatal("expected error")
		}
		for _, part := range []string{"docs/missing.md", "not found", filepath.Join(root, "docs", "missing.md")} {
			if !strings.Contains(err.Error(), part) {
				t.Errorf("error %q does not contain %q", err, part)
			}
		}
	})

	t.Run("directory", func(t *testing.T) {
		_, err := Render(`{{ .File "docs/dir" }}`, NewTemplateData(root, "", nil))
		if err == nil {
			t.Fatal("expected error")
		}
		for _, part := range []string{"docs/dir", "directory"} {
			if !strings.Contains(err.Error(), part) {
				t.Errorf("error %q does not contain %q", err, part)
			}
		}
	})

	t.Run("broken symlink", func(t *testing.T) {
		_, err := Render(`{{ .File "docs/broken.md" }}`, NewTemplateData(root, "", nil))
		if err == nil {
			t.Fatal("expected error")
		}
		for _, part := range []string{"docs/broken.md", "not found"} {
			if !strings.Contains(err.Error(), part) {
				t.Errorf("error %q does not contain %q", err, part)
			}
		}
	})

	t.Run("unreadable", func(t *testing.T) {
		if runtime.GOOS == "windows" || os.Geteuid() == 0 {
			t.Skip("requires non-root Unix permissions")
		}
		path := writePromptTestFile(t, root, "docs/unreadable.md", []byte("UNREADABLE_SECRET"))
		if err := os.Chmod(path, 0o000); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Chmod(path, 0o644) }()

		_, err := Render(`{{ .File "docs/unreadable.md" }}`, NewTemplateData(root, "", nil))
		if err == nil {
			t.Fatal("expected error")
		}
		for _, part := range []string{"docs/unreadable.md", "cannot be read"} {
			if !strings.Contains(err.Error(), part) {
				t.Errorf("error %q does not contain %q", err, part)
			}
		}
		if strings.Contains(err.Error(), "UNREADABLE_SECRET") {
			t.Errorf("error leaks file content: %v", err)
		}
	})

	t.Run("too large", func(t *testing.T) {
		oversized := bytes.Repeat([]byte("x"), MaxPromptFileBytes+1)
		copy(oversized, "TOPSECRET_FILE_BODY")
		writePromptTestFile(t, root, "docs/oversized.md", oversized)
		_, err := Render(`{{ .File "docs/oversized.md" }}`, NewTemplateData(root, "", nil))
		if err == nil {
			t.Fatal("expected error")
		}
		for _, part := range []string{"docs/oversized.md", "too large", "1048576"} {
			if !strings.Contains(err.Error(), part) {
				t.Errorf("error %q does not contain %q", err, part)
			}
		}
		if strings.Contains(err.Error(), "TOPSECRET_FILE_BODY") {
			t.Errorf("error leaks file content: %v", err)
		}
	})

	t.Run("exact limit accepted", func(t *testing.T) {
		exact := bytes.Repeat([]byte("y"), MaxPromptFileBytes)
		writePromptTestFile(t, root, "docs/exact.md", exact)
		got, err := Render(`{{ .File "docs/exact.md" }}`, NewTemplateData(root, "", nil))
		if err != nil {
			t.Fatalf("exact-size file must be accepted: %v", err)
		}
		if len(got) != MaxPromptFileBytes {
			t.Errorf("rendered length = %d, want %d", len(got), MaxPromptFileBytes)
		}
	})

	t.Run("two files each at limit accepted", func(t *testing.T) {
		a := bytes.Repeat([]byte("a"), MaxPromptFileBytes)
		b := bytes.Repeat([]byte("b"), MaxPromptFileBytes)
		writePromptTestFile(t, root, "docs/full-a.md", a)
		writePromptTestFile(t, root, "docs/full-b.md", b)
		got, err := Render(`{{ .File "docs/full-a.md" }}{{ .File "docs/full-b.md" }}`, NewTemplateData(root, "", nil))
		if err != nil {
			t.Fatalf("two files at the per-file limit must be accepted: %v", err)
		}
		if len(got) != 2*MaxPromptFileBytes {
			t.Errorf("rendered length = %d, want %d", len(got), 2*MaxPromptFileBytes)
		}
	})

	t.Run("empty file accepted", func(t *testing.T) {
		writePromptTestFile(t, root, "docs/empty.md", nil)
		got, err := Render(`A{{ .File "docs/empty.md" }}B`, NewTemplateData(root, "", nil))
		if err != nil {
			t.Fatalf("empty file must be accepted: %v", err)
		}
		if got != "AB" {
			t.Errorf("Render = %q, want AB", got)
		}
	})
}

func TestRenderFileLiteralContentNotReevaluated(t *testing.T) {
	root := t.TempDir()
	literal := "{{ .Input }}\n{{ .Steps.plan.Output }}\n{{ .File \"other.md\" }}\n{{ broken\nEND_LITERAL\r\n"
	writePromptTestFile(t, root, "docs/literal.md", []byte(literal))
	if _, err := os.Stat(filepath.Join(root, "other.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("other.md must not exist before the test")
	}
	// An unreferenced FIFO-like special path must not be scanned or opened.
	writePromptTestFile(t, root, "docs/unreferenced.md", bytes.Repeat([]byte("z"), MaxPromptFileBytes+1))

	got, err := Render(`A={{ .File "docs/literal.md" }}B`, NewTemplateData(root, "SECRET_INPUT", map[string]StepOutput{
		"plan": {Output: "SECRET_STEP_OUTPUT"},
	}))
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	want := "A=" + literal + "B"
	if got != want {
		t.Errorf("Render = %q, want %q", got, want)
	}
	if _, err := os.Stat(filepath.Join(root, "other.md")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("other.md must not be created/read: %v", err)
	}
}

func TestRenderFileMixedWithExistingTemplateFeatures(t *testing.T) {
	root := t.TempDir()
	writePromptTestFile(t, root, "docs/rule.md", []byte("  RULE_WITH_SPACES \n"))
	prompt := `I={{ .Input }}|S={{ .Steps.plan.Output }}|E={{ "{{" }}|F={{- .File "docs/rule.md" -}}|R={{ .File "docs/rule.md" }}`
	got, err := Render(prompt, NewTemplateData(root, "IN", map[string]StepOutput{
		"plan": {Output: "OUT"},
	}))
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	want := `I=IN|S=OUT|E={{|F=  RULE_WITH_SPACES 
|R=  RULE_WITH_SPACES 
`
	if got != want {
		t.Errorf("Render = %q, want %q", got, want)
	}
}

func TestRenderFileDeadBranchStillValidated(t *testing.T) {
	root := t.TempDir()
	writePromptTestFile(t, root, "docs/present.md", []byte("PRESENT"))
	prompt := `start{{ if false }}{{ .File "docs/missing.md" }}{{ end }}end`
	_, err := Render(prompt, NewTemplateData(root, "", nil))
	if err == nil {
		t.Fatal("expected missing file in an unselected branch to fail")
	}
	if !strings.Contains(err.Error(), "docs/missing.md") {
		t.Errorf("error = %v", err)
	}

	got, err := Render(`start{{ if false }}{{ .File "docs/present.md" }}{{ end }}end`, NewTemplateData(root, "", nil))
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if got != "startend" {
		t.Errorf("Render = %q, want startend", got)
	}
}

func TestRenderFileDefineAndBlockReferences(t *testing.T) {
	root := t.TempDir()
	writePromptTestFile(t, root, "docs/a.md", []byte("A"))
	prompt := `{{ define "part" }}{{ .File "docs/a.md" }}{{ end }}[{{ template "part" . }}]`
	got, err := Render(prompt, NewTemplateData(root, "", nil))
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if got != "[A]" {
		t.Errorf("Render = %q, want [A]", got)
	}

	_, err = Render(`{{ define "part" }}{{ .File "docs/missing.md" }}{{ end }}ok`, NewTemplateData(root, "", nil))
	if err == nil || !strings.Contains(err.Error(), "docs/missing.md") {
		t.Errorf("unused defined template with missing .File must fail, got: %v", err)
	}
}

func TestRenderFileInvalidForms(t *testing.T) {
	root := t.TempDir()
	writePromptTestFile(t, root, "a.md", []byte("A"))
	writePromptTestFile(t, root, "x", []byte("X"))

	tests := []struct {
		name   string
		prompt string
	}{
		{"no argument", `{{ .File }}`},
		{"empty argument", `{{ .File "" }}`},
		{"input argument", `{{ .File .Input }}`},
		{"number argument", `{{ .File 1 }}`},
		{"pipeline argument", `{{ .File (printf "a.md") }}`},
		{"too many arguments", `{{ .File "a.md" "b.md" }}`},
		{"field chain", `{{ .File.X }}`},
		{"method value", `{{ $f := .File }}{{ $f "a.md" }}`},
		{"call builtin", `{{ call .File "a.md" }}`},
		{"piped argument", `{{ "a.md" | .File }}`},
		{"pipeline input", `{{ $p := "a.md" }}{{ .File $p }}`},
		{"dollar root literal after preload", `{{ .File "a.md" }}{{ $.File "a.md" }}`},
		{"dollar root input after preload", `{{ .File "a.md" }}{{ $.File .Input }}`},
		{"dollar root field chain", `{{ $.File.X }}`},
		{"variable root literal after preload", `{{ .File "a.md" }}{{ $d := . }}{{ $d.File "a.md" }}`},
		{"variable root input after preload", `{{ .File "a.md" }}{{ $d := . }}{{ $d.File .Input }}`},
		{"variable root field chain", `{{ $d := . }}{{ $d.File.X }}`},
		{"variable method value", `{{ $f := $.File }}{{ $f "a.md" }}`},
		{"chain root literal after preload", `{{ .File "a.md" }}{{ (.).File "a.md" }}`},
		{"chain root input after preload", `{{ .File "a.md" }}{{ (.).File .Input }}`},
		{"chain root field chain", `{{ (.).File.X }}`},
		{"chain method value", `{{ $f := (.).File }}{{ $f "a.md" }}`},
		{"nested chain root", `{{ ((.).File) "a.md" }}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Render(tc.prompt, NewTemplateData(root, "a.md", map[string]StepOutput{}))
			if err == nil {
				t.Fatalf("Render(%q) must fail", tc.prompt)
			}
			if !strings.Contains(err.Error(), ".File") || !strings.Contains(err.Error(), "invalid") {
				t.Errorf("error %q must explain invalid .File use", err)
			}
		})
	}
}

func TestRenderFileInvalidReceiverDoesNotLeakInput(t *testing.T) {
	root := t.TempDir()
	writePromptTestFile(t, root, "x", []byte("X"))
	const secret = "SENSITIVE_MODEL_OUTPUT_999"
	_, err := Render(`{{ .File "x" }}{{ $.File .Input }}`, NewTemplateData(root, secret, nil))
	if err == nil {
		t.Fatal("expected invalid .File error")
	}
	if !strings.Contains(err.Error(), "invalid use of .File") {
		t.Errorf("error = %v", err)
	}
	if strings.Contains(err.Error(), secret) {
		t.Errorf("error leaks dynamic argument: %v", err)
	}
}

func TestTemplateDataFileMissingLookupDoesNotEchoPath(t *testing.T) {
	const secret = "SENSITIVE_DYNAMIC_PATH_888"
	data := NewTemplateData(t.TempDir(), "", nil)
	_, err := data.File(secret)
	if err == nil {
		t.Fatal("expected lookup error")
	}
	if strings.Contains(err.Error(), secret) {
		t.Errorf("error leaks path argument: %v", err)
	}
}

func TestRenderFileRequiresConfiguredAccess(t *testing.T) {
	_, err := Render(`{{ .File "a.md" }}`, TemplateData{Input: "x"})
	if err == nil {
		t.Fatal("expected error when TemplateData was not built with NewTemplateData")
	}
	if !strings.Contains(err.Error(), ".File") || !strings.Contains(err.Error(), "not configured") {
		t.Errorf("error = %v", err)
	}

	// A literal containing action-like text must not trigger file access.
	got, err := Render(`{{ "{{ .File \"a.md\" }}" }}`, TemplateData{Input: "x"})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if got != `{{ .File "a.md" }}` {
		t.Errorf("Render = %q", got)
	}
}

func TestRenderFileOrderErrors(t *testing.T) {
	root := t.TempDir()
	writePromptTestFile(t, root, "a.md", []byte("A"))

	// Parse error wins over invalid .File and missing file.
	if _, err := Render(`{{ .File "missing.md" }}{{ .Input`, NewTemplateData(root, "", nil)); err == nil || !strings.Contains(err.Error(), "template") {
		t.Errorf("expected parse error first, got: %v", err)
	}
	// Invalid .File shape wins over missing file.
	if _, err := Render(`{{ .File "missing.md" }}{{ .File .Input }}`, NewTemplateData(root, "", nil)); err == nil || !strings.Contains(err.Error(), "invalid use of .File") {
		t.Errorf("expected invalid .File error first, got: %v", err)
	}
	// File read error wins over missing step reference at execution time.
	if _, err := Render(`{{ .File "missing.md" }}{{ .Steps.nope.Output }}`, NewTemplateData(root, "", nil)); err == nil || !strings.Contains(err.Error(), "missing.md") {
		t.Errorf("expected file read error first, got: %v", err)
	}
	// With a valid file, execution error surfaces.
	if _, err := Render(`{{ .File "a.md" }}{{ .Steps.nope.Output }}`, NewTemplateData(root, "", nil)); err == nil || !strings.Contains(err.Error(), "nope") {
		t.Errorf("expected missing step error, got: %v", err)
	}
}

func TestValidateFileErrorsIncludeStepContext(t *testing.T) {
	root := t.TempDir()
	yaml := `name: include-test
steps:
  - id: plan
    prompt: "Plan"
  - id: implement
    prompt: 'Use {{ .File "docs/missing.md" }}'
`
	f, err := Parse([]byte(yaml))
	if err != nil {
		t.Fatal(err)
	}
	err = Validate(f, root)
	if err == nil {
		t.Fatal("expected validation error")
	}
	for _, part := range []string{`step #2 "implement"`, "failed to render prompt", "docs/missing.md", "not found"} {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("error %q does not contain %q", err, part)
		}
	}

	// .File in non-prompt fields is literal data, not a template action.
	literalFlow := `name: '{{ .File "missing-name.md" }}'
steps:
  - id: plan
    prompt: "hello"
`
	lf, err := Parse([]byte(literalFlow))
	if err != nil {
		t.Fatal(err)
	}
	if err := Validate(lf, root); err != nil {
		t.Fatalf("non-prompt fields must not be interpreted as templates: %v", err)
	}
}

func TestValidateWithoutFileDoesNotRequireRoot(t *testing.T) {
	f, err := Parse([]byte("name: plain\nsteps:\n  - id: plan\n    prompt: 'Hello {{ .Input }}'\n"))
	if err != nil {
		t.Fatal(err)
	}
	if err := Validate(f, ""); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}
