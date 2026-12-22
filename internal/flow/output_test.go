package flow

import (
	"reflect"
	"strings"
	"testing"
	"text/template"

	"gopkg.in/yaml.v3"

	"alurai/internal/outputjson"
)

func indentLines(s, prefix string) string {
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		if line != "" {
			lines[i] = prefix + line
		}
	}
	return strings.Join(lines, "\n")
}

func singleStepFlowWithOutput(block string) string {
	return "name: cfg-test\nsteps:\n  - id: qa\n    prompt: \"Return JSON\"\n" + indentLines(block, "    ") + "\n"
}

const validOutputBlock = `output:
  format: json
  schema:
    type: object
    required: [verdict, feedback]
    properties:
      verdict:
        type: string
        enum: [pass, changes_requested]
      feedback:
        type: string`

func validateFlowYAML(yaml string) error {
	f, err := Parse([]byte(yaml))
	if err != nil {
		return err
	}
	return Validate(f, "")
}

func parseAndValidate(t *testing.T, yaml string) (*Flow, error) {
	t.Helper()
	f, err := Parse([]byte(yaml))
	if err != nil {
		return nil, err
	}
	return f, Validate(f, "")
}

func TestOutputConfigValidMatrix(t *testing.T) {
	cases := []struct {
		name  string
		block string
	}{
		{"full QA", validOutputBlock},
		{"root type omitted", `output:
  format: json
  schema:
    required: [verdict]
    properties:
      verdict:
        type: string
        enum: [pass, fail]`},
		{"required omitted", `output:
  format: json
  schema:
    properties:
      note:
        type: string`},
		{"required empty", `output:
  format: json
  schema:
    required: []
    properties:
      verdict:
        type: string`},
		{"all primitive types", `output:
  format: json
  schema:
    type: object
    required: [s, n, i, b]
    properties:
      s:
        type: string
      n:
        type: number
      i:
        type: integer
      b:
        type: boolean`},
		{"non identifier field name", `output:
  format: json
  schema:
    required: [verdict-code]
    properties:
      verdict-code:
        type: string`},
		{"field names with spaces and letters", `output:
  format: json
  schema:
    required: [review note]
    properties:
      review note:
        type: string`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := validateFlowYAML(singleStepFlowWithOutput(tc.block)); err != nil {
				t.Fatalf("Validate: %v", err)
			}
		})
	}
}

func TestOutputConfigInvalidMatrix(t *testing.T) {
	cases := []struct {
		name     string
		block    string
		wantErrs []string
	}{
		{"output null", "output: null", []string{"output", "expected mapping"}},
		{"output empty", "output: {}", []string{"output.format", "field is required"}},
		{"output scalar", `output: json`, []string{"output", "expected mapping"}},
		{"output sequence", `output: [json]`, []string{"output", "expected mapping"}},
		{"output unknown field", `output:
  format: json
  extra: 1
  schema:
    properties:
      a:
        type: string`, []string{"output.extra", "unknown field"}},
		{"format missing", `output:
  schema:
    properties:
      a:
        type: string`, []string{"output.format", "field is required"}},
		{"format empty", `output:
  format: ""
  schema:
    properties:
      a:
        type: string`, []string{"output.format", `expected "json"`}},
		{"format yaml", `output:
  format: yaml
  schema:
    properties:
      a:
        type: string`, []string{"output.format", `expected "json"`}},
		{"format null", `output:
  format: null
  schema:
    properties:
      a:
        type: string`, []string{"output.format", `expected "json"`}},
		{"format bool", `output:
  format: true
  schema:
    properties:
      a:
        type: string`, []string{"output.format", `expected "json"`}},
		{"format number", `output:
  format: 1
  schema:
    properties:
      a:
        type: string`, []string{"output.format", `expected "json"`}},
		{"schema missing", `output:
  format: json`, []string{"output.schema", "field is required"}},
		{"schema null", `output:
  format: json
  schema: null`, []string{"output.schema", "expected mapping"}},
		{"schema sequence", `output:
  format: json
  schema: []`, []string{"output.schema", "expected mapping"}},
		{"schema scalar", `output:
  format: json
  schema: bad`, []string{"output.schema", "expected mapping"}},
		{"root type array", `output:
  format: json
  schema:
    type: array
    properties:
      a:
        type: string`, []string{"output.schema.type", `expected "object"`}},
		{"root type null", `output:
  format: json
  schema:
    type: null
    properties:
      a:
        type: string`, []string{"output.schema.type", `expected "object"`}},
		{"properties missing", `output:
  format: json
  schema:
    type: object`, []string{"output.schema.properties", "field is required"}},
		{"properties empty", `output:
  format: json
  schema:
    properties: {}`, []string{"output.schema.properties", "must not be empty"}},
		{"properties scalar", `output:
  format: json
  schema:
    properties: bad`, []string{"output.schema.properties", "expected mapping"}},
		{"properties sequence", `output:
  format: json
  schema:
    properties: []`, []string{"output.schema.properties", "expected mapping"}},
		{"property missing type", `output:
  format: json
  schema:
    properties:
      a: {}`, []string{"output.schema.properties.a.type", "field is required"}},
		{"property type object", `output:
  format: json
  schema:
    properties:
      a:
        type: object`, []string{"output.schema.properties.a.type", `expected one of`}},
		{"property type array", `output:
  format: json
  schema:
    properties:
      a:
        type: array`, []string{"output.schema.properties.a.type"}},
		{"property type unknown", `output:
  format: json
  schema:
    properties:
      a:
        type: date`, []string{"output.schema.properties.a.type"}},
		{"property type null", `output:
  format: json
  schema:
    properties:
      a:
        type: null`, []string{"output.schema.properties.a.type"}},
		{"property path quotes name with quote", `output:
  format: json
  schema:
    properties:
      "a\"b":
        type: date`, []string{`output.schema.properties["a\"b"].type`, "expected one of"}},
		{"property path quotes name with space", `output:
  format: json
  schema:
    properties:
      "review note":
        type: date`, []string{`output.schema.properties["review note"].type`, "expected one of"}},
		{"property path quotes unknown keyword", `output:
  format: json
  schema:
    properties:
      "review note":
        type: string
        minLength: 1`, []string{`output.schema.properties["review note"].minLength`, "unknown field"}},
		{"property nested schema", `output:
  format: json
  schema:
    properties:
      a:
        type: object
        properties:
          b:
            type: string`, []string{"output.schema.properties.a", "unknown field"}},
		{"property unknown keyword", `output:
  format: json
  schema:
    properties:
      a:
        type: string
        minLength: 1`, []string{"output.schema.properties.a.minLength", "unknown field"}},
		{"schema unknown keyword", `output:
  format: json
  schema:
    type: object
    additionalProperties: false
    properties:
      a:
        type: string`, []string{"output.schema.additionalProperties", "unknown field"}},
		{"duplicate YAML key in output", `output:
  format: json
  format: yaml
  schema:
    properties:
      a:
        type: string`, []string{"output", "duplicate YAML key"}},
		{"duplicate YAML key in schema", `output:
  format: json
  schema:
    type: object
    type: array
    properties:
      a:
        type: string`, []string{"output.schema", "duplicate YAML key"}},
		{"duplicate YAML key in property", `output:
  format: json
  schema:
    properties:
      a:
        type: string
        type: number`, []string{"output.schema.properties.a", "duplicate YAML key"}},
		{"duplicate property name", `output:
  format: json
  schema:
    properties:
      a:
        type: string
      a:
        type: string`, []string{"output.schema.properties", "duplicate YAML key"}},
		{"required null", `output:
  format: json
  schema:
    required: null
    properties:
      a:
        type: string`, []string{"output.schema.required", "expected array"}},
		{"required scalar", `output:
  format: json
  schema:
    required: a
    properties:
      a:
        type: string`, []string{"output.schema.required", "expected array"}},
		{"required duplicate", `output:
  format: json
  schema:
    required: [a, a]
    properties:
      a:
        type: string`, []string{"output.schema.required", "duplicate property name"}},
		{"required non-string", `output:
  format: json
  schema:
    required: [a, 1]
    properties:
      a:
        type: string`, []string{"output.schema.required", "expected string"}},
		{"required undeclared", `output:
  format: json
  schema:
    required: [a, missing]
    properties:
      a:
        type: string`, []string{"output.schema.required", "undeclared property"}},
		{"enum empty", `output:
  format: json
  schema:
    properties:
      a:
        type: string
        enum: []`, []string{"output.schema.properties.a.enum", "must not be empty"}},
		{"enum duplicate", `output:
  format: json
  schema:
    properties:
      a:
        type: string
        enum: [x, x]`, []string{"output.schema.properties.a.enum", "duplicate enum value"}},
		{"enum non-string", `output:
  format: json
  schema:
    properties:
      a:
        type: string
        enum: [x, 2]`, []string{"output.schema.properties.a.enum", "expected string"}},
		{"enum null", `output:
  format: json
  schema:
    properties:
      a:
        type: string
        enum: null`, []string{"output.schema.properties.a.enum", "expected non-empty array"}},
		{"enum on number", `output:
  format: json
  schema:
    properties:
      a:
        type: number
        enum: [1]`, []string{"output.schema.properties.a.enum", `only supported for type "string"`}},
		{"enum on integer", `output:
  format: json
  schema:
    properties:
      a:
        type: integer
        enum: [1]`, []string{"output.schema.properties.a.enum", `only supported for type "string"`}},
		{"enum on boolean", `output:
  format: json
  schema:
    properties:
      a:
        type: boolean
        enum: [true]`, []string{"output.schema.properties.a.enum", `only supported for type "string"`}},
		{"empty field name", `output:
  format: json
  schema:
    properties:
      "":
        type: string`, []string{"output.schema.properties", "invalid field name"}},
		{"whitespace field name", `output:
  format: json
  schema:
    properties:
      "   ":
        type: string`, []string{"output.schema.properties", "invalid field name"}},
		{"newline field name", `output:
  format: json
  schema:
    properties:
      "a\nb":
        type: string`, []string{"output.schema.properties", "invalid field name"}},
		{"control field name", `output:
  format: json
  schema:
    properties:
      "a\u0000b":
        type: string`, []string{"output.schema.properties", "invalid field name"}},
		{"bidi field name", `output:
  format: json
  schema:
    properties:
      "a\u202eb":
        type: string`, []string{"output.schema.properties", "invalid field name"}},
		{"long field name", `output:
  format: json
  schema:
    properties:
      "` + strings.Repeat("a", 257) + `":
        type: string`, []string{"output.schema.properties", "invalid field name"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateFlowYAML(singleStepFlowWithOutput(tc.block))
			if err == nil {
				t.Fatalf("expected config error containing %v", tc.wantErrs)
			}
			for _, want := range tc.wantErrs {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not contain %q", err.Error(), want)
				}
			}
			if !strings.Contains(err.Error(), `step #1 "qa"`) {
				t.Errorf("error lacks step context: %v", err)
			}
		})
	}
}

func TestOutputConfigErrorContextAndLocationOnStepTwo(t *testing.T) {
	yaml := `name: cfg-location
steps:
  - id: plan
    prompt: "Plan"
  - id: qa
    prompt: "Return JSON"
    output:
      format: json
      schema:
        properties:
          verdict:
            type: date
`
	err := validateFlowYAML(yaml)
	if err == nil {
		t.Fatal("expected error")
	}
	msg := err.Error()
	for _, want := range []string{`step #2 "qa"`, "output.schema.properties.verdict.type", "expected one of", "line ", "column "} {
		if !strings.Contains(msg, want) {
			t.Errorf("error %q does not contain %q", msg, want)
		}
	}
}

func TestOutputValidationIdempotentAndNoStaleSchema(t *testing.T) {
	f, err := Parse([]byte(singleStepFlowWithOutput(validOutputBlock)))
	if err != nil {
		t.Fatal(err)
	}
	if err := Validate(f, ""); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if f.Steps[0].OutputSchema() == nil {
		t.Fatal("schema not compiled after Validate")
	}
	if err := Validate(f, ""); err != nil {
		t.Fatalf("second Validate: %v", err)
	}
	if f.Steps[0].OutputSchema() == nil {
		t.Fatal("schema missing after second Validate")
	}

	// A subsequent failed validation must not leave the old compiled schema.
	bad := yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "broken"}
	f.Steps[0].outputNode = &bad
	if err := Validate(f, ""); err == nil {
		t.Fatal("expected validation error for broken output config")
	}
	if f.Steps[0].OutputSchema() != nil {
		t.Errorf("stale schema remained after failed Validate: %#v", f.Steps[0].OutputSchema())
	}
}

const qaFlowForTemplate = `name: qa-template
steps:
  - id: qa
    prompt: "Return JSON"
    output:
      format: json
      schema:
        type: object
        required: [verdict, feedback, count, score, ok, verdict-code]
        properties:
          verdict:
            type: string
            enum: [pass, changes_requested]
          feedback:
            type: string
          count:
            type: integer
          score:
            type: number
          ok:
            type: boolean
          verdict-code:
            type: string
          note:
            type: string
  - id: next
    prompt: "Use {{ .Steps.qa.JSON.verdict }} {{ .Steps.qa.JSON.feedback }} {{ .Steps.qa.JSON.count }} {{ .Steps.qa.JSON.score }} {{ .Steps.qa.JSON.ok }} {{ index .Steps.qa.JSON \"verdict-code\" }} RAW={{ .Steps.qa.Output }}"
`

func TestTemplateJSONAccessValid(t *testing.T) {
	f, err := parseAndValidate(t, qaFlowForTemplate)
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	schema := f.Steps[0].OutputSchema()
	if schema == nil {
		t.Fatal("missing compiled schema")
	}
	sample := schema.Sample()
	wantSample := map[string]any{
		"verdict":      "pass",
		"feedback":     "x",
		"ok":           false,
		"verdict-code": "x",
	}
	for k, want := range wantSample {
		if sample[k] != want {
			t.Errorf("sample[%q] = %#v, want %#v", k, sample[k], want)
		}
	}
	if sample["count"] != outputjson.Number("0") || sample["score"] != outputjson.Number("0") {
		t.Errorf("sample number/integer = %#v/%#v, want outputjson.Number(0)", sample["count"], sample["score"])
	}
	if len(sample) != 6 {
		t.Errorf("sample has %d fields (%#v), optional note must not be sampled", len(sample), sample)
	}
	if _, ok := sample["note"]; ok {
		t.Errorf("optional field sampled: %#v", sample)
	}

	// Dry-run rendering uses those exact sample values.
	steps := map[string]StepOutput{
		"qa": {Output: "x", JSON: JSONObject(schema.Sample())},
	}
	got, err := Render("{{ .Steps.qa.JSON.verdict }}|{{ .Steps.qa.JSON.feedback }}|{{ .Steps.qa.JSON.count }}|{{ .Steps.qa.JSON.score }}|{{ .Steps.qa.JSON.ok }}|{{ index .Steps.qa.JSON \"verdict-code\" }}", NewTemplateData("", "x", steps))
	if err != nil {
		t.Fatalf("Render sample: %v", err)
	}
	if want := "pass|x|0|0|false|x"; got != want {
		t.Errorf("sample render = %q, want %q", got, want)
	}
}

func TestTemplateJSONAccessInvalid(t *testing.T) {
	basePrompt := func(prompt string) string {
		return `name: invalid-template
steps:
  - id: qa
    prompt: "Return JSON"
    output:
      format: json
      schema:
        required: [verdict, verdict-code]
        properties:
          verdict:
            type: string
          verdict-code:
            type: string
          note:
            type: string
  - id: next
    prompt: '` + prompt + `'
`
	}
	cases := []struct {
		name     string
		prompt   string
		wantPart []string
	}{
		{"optional dot", `{{ .Steps.qa.JSON.note }}`, []string{`.JSON`, "note"}},
		{"optional index", `{{ index .Steps.qa.JSON "note" }}`, []string{`.JSON`, "note"}},
		{"unknown field dot", `{{ .Steps.qa.JSON.unknown }}`, []string{`.JSON`, "unknown"}},
		{"unknown field index", `{{ index .Steps.qa.JSON "unknown" }}`, []string{`.JSON`, "unknown"}},
		{"whole object", `{{ .Steps.qa.JSON }}`, []string{"invalid use of .JSON"}},
		{"whole object range", `{{ range .Steps.qa.JSON }}x{{ end }}`, []string{"invalid use of .JSON"}},
		{"whole object printf", `{{ printf "%v" .Steps.qa.JSON }}`, []string{"invalid use of .JSON"}},
		{"whole object alias", `{{ $j := .Steps.qa.JSON }}{{ $j }}`, []string{"invalid use of .JSON"}},
		{"whole object template arg", `{{ define "x" }}{{ . }}{{ end }}{{ template "x" .Steps.qa.JSON }}`, []string{"invalid use of .JSON"}},
		{"steps alias", `{{ $s := .Steps }}{{ $s.qa.JSON.verdict }}`, []string{"invalid use of .JSON"}},
		{"with index steps", `{{ with index .Steps "qa" }}{{ .JSON.verdict }}{{ end }}`, []string{"invalid use of .JSON"}},
		{"with step JSON field", `{{ with .Steps.qa }}{{ .JSON.verdict }}{{ end }}`, []string{"invalid use of .JSON"}},
		{"range steps JSON field", `{{ range .Steps }}{{ .JSON.verdict }}{{ end }}`, []string{"invalid use of .JSON"}},
		{"with steps JSON field", `{{ with .Steps }}{{ .qa.JSON.verdict }}{{ end }}`, []string{"invalid use of .JSON"}},
		{"root data bare", `{{ . }}`, []string{"printing or passing the root template data"}},
		{"root data inside if", `{{ if .Input }}{{ . }}{{ end }}`, []string{"printing or passing the root template data"}},
		{"root data printf", `{{ printf "%+v" . }}`, []string{"printing or passing the root template data"}},
		{"root data alias", `{{ $r := . }}{{ printf "%+v" $r }}`, []string{"printing or passing the root template data"}},
		{"root variable bare", `{{ $ }}`, []string{"printing or passing the root template data"}},
		{"root variable printf", `{{ printf "%+v" $ }}`, []string{"printing or passing the root template data"}},
		{"root variable alias", `{{ $r := $ }}{{ $r }}`, []string{"printing or passing the root template data"}},
		{"chain", `{{ (index .Steps "qa").JSON.verdict }}`, []string{"invalid use of .JSON"}},
		{"dynamic key", `{{ index .Steps.qa.JSON .Input }}`, []string{".JSON", "string literal"}},
		{"non-literal key expression", `{{ index .Steps.qa.JSON (printf "%s" "verdict") }}`, []string{".JSON", "string literal"}},
		{"too many index args", `{{ index .Steps.qa.JSON "verdict" "extra" }}`, []string{".JSON", "exactly one"}},
		{"nested field", `{{ .Steps.qa.JSON.verdict.x }}`, []string{"invalid use of .JSON"}},
		{"self reference", `{{ .Steps.qa.JSON.verdict }}`, nil},
		{"missing key via dot", `{{ .Steps.qa.JSON.verdict }}`, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var yaml string
			if tc.name == "self reference" {
				yaml = `name: self
steps:
  - id: qa
    prompt: '{{ .Steps.qa.JSON.verdict }}'
    output:
      format: json
      schema:
        required: [verdict]
        properties:
          verdict:
            type: string
`
			} else if tc.name == "missing key via dot" {
				yaml = `name: missing
steps:
  - id: qa
    prompt: '{{ .Steps.qa.Output }}'
  - id: next
    prompt: '{{ .Steps.qa.Output }}'
`
			} else {
				yaml = basePrompt(tc.prompt)
			}
			err := validateFlowYAML(yaml)
			if err == nil {
				t.Fatalf("expected validation error for template %q", tc.prompt)
			}
			if tc.wantPart == nil {
				// Self/missing step/template failure must still be a clear error.
				if !strings.Contains(err.Error(), "failed to render prompt") {
					t.Errorf("error = %v, want render failure", err)
				}
				return
			}
			for _, want := range tc.wantPart {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not contain %q", err.Error(), want)
				}
			}
			if !strings.Contains(err.Error(), `step #2 "next"`) {
				t.Errorf("error lacks step context: %v", err)
			}
		})
	}
}

func TestTemplateJSONOnStepWithoutContractAndForward(t *testing.T) {
	cases := []struct {
		name string
		yaml string
	}{
		{"step without contract", `name: no-contract
steps:
  - id: plain
    prompt: "Plain"
  - id: next
    prompt: "{{ .Steps.plain.JSON.verdict }}"
`},
		{"forward reference", `name: forward
steps:
  - id: first
    prompt: "{{ .Steps.qa.JSON.verdict }}"
  - id: qa
    prompt: "Return JSON"
    output:
      format: json
      schema:
        required: [verdict]
        properties:
          verdict:
            type: string
`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateFlowYAML(tc.yaml)
			if err == nil {
				t.Fatal("expected error")
			}
			if !strings.Contains(err.Error(), ".JSON") {
				t.Errorf("error = %v, want .JSON error", err)
			}
		})
	}
}

func TestRuntimeTemplateJSONValuesAreLiteralAndOutputRaw(t *testing.T) {
	steps := map[string]StepOutput{
		"qa": {
			Output: "  RAW {{ .Input }}  ",
			JSON: JSONObject{
				"verdict":      "pass",
				"verdict-code": "PASS-1",
				"feedback":     "{{ .Input }} {{ .Steps.qa.Output }}",
				"ok":           false,
			},
		},
	}
	data := NewTemplateData("", "SECRET_INPUT", steps)
	prompt := `{{ .Steps.qa.Output }}|{{ .Steps.qa.JSON.verdict }}|{{ .Steps.qa.JSON.feedback }}|{{ index .Steps.qa.JSON "verdict-code" }}|{{ .Steps.qa.JSON.ok }}`
	got, err := Render(prompt, data)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	want := `  RAW {{ .Input }}  |pass|{{ .Input }} {{ .Steps.qa.Output }}|PASS-1|false`
	if got != want {
		t.Errorf("Render = %q, want %q", got, want)
	}
}

func TestRuntimeTemplateInvalidJSONReferenceFails(t *testing.T) {
	steps := map[string]StepOutput{
		"qa": {Output: "raw", JSON: JSONObject{"verdict": "pass"}},
	}
	cases := []string{
		`{{ .Steps.qa.JSON.note }}`,
		`{{ index .Steps.qa.JSON "note" }}`,
		`{{ .Steps.qa.JSON }}`,
	}
	for _, tmpl := range cases {
		if _, err := Render(tmpl, NewTemplateData("", "x", steps)); err == nil {
			t.Errorf("Render(%q) must fail", tmpl)
		}
	}
	// Step without a contract has JSON nil.
	stepsNoContract := map[string]StepOutput{"plain": {Output: "x"}}
	if _, err := Render(`{{ .Steps.plain.JSON.verdict }}`, NewTemplateData("", "x", stepsNoContract)); err == nil {
		t.Error("JSON access on step without contract must fail")
	}
}

func TestSafeIndexForNonJSONTypesMatchesBuiltin(t *testing.T) {
	v, err := safeIndex(reflect.ValueOf([]int{10, 20}), reflect.ValueOf(1))
	if err != nil || v.Int() != 20 {
		t.Errorf("slice index = %v, %v", v, err)
	}
	v, err = safeIndex(reflect.ValueOf([2]string{"a", "b"}), reflect.ValueOf(0))
	if err != nil || v.String() != "a" {
		t.Errorf("array index = %v, %v", v, err)
	}
	v, err = safeIndex(reflect.ValueOf("abc"), reflect.ValueOf(2))
	if err != nil || v.Uint() != 'c' {
		t.Errorf("string index = %v, %v", v, err)
	}
	m := map[string]int{"a": 5}
	v, err = safeIndex(reflect.ValueOf(m), reflect.ValueOf("a"))
	if err != nil || v.Int() != 5 {
		t.Errorf("map hit = %v, %v", v, err)
	}
	v, err = safeIndex(reflect.ValueOf(m), reflect.ValueOf("missing"))
	if err != nil || v.Int() != 0 {
		t.Errorf("map miss should return zero value like builtin: %v, %v", v, err)
	}
	var nilPtr *[]int
	if _, err := safeIndex(reflect.ValueOf(nilPtr), reflect.ValueOf(0)); err == nil {
		t.Error("nil pointer index must fail")
	}
	if _, err := safeIndex(reflect.ValueOf([]int{1}), reflect.ValueOf(5)); err == nil {
		t.Error("out of range index must fail")
	}
}

func TestSafeIndexJSONObjectGuard(t *testing.T) {
	obj := JSONObject{"verdict": "pass"}
	v, err := safeIndex(reflect.ValueOf(obj), reflect.ValueOf("verdict"))
	if err != nil || v.Interface() != "pass" {
		t.Errorf("JSONObject hit = %v (%#v), %v", v, v.Interface(), err)
	}
	const secretKey = "SENTINEL_KEY_DYNAMIC_123"
	_, err = safeIndex(reflect.ValueOf(obj), reflect.ValueOf(secretKey))
	if err == nil {
		t.Fatal("missing JSON field must fail")
	}
	if strings.Contains(err.Error(), secretKey) || strings.Contains(err.Error(), "pass") {
		t.Errorf("index guard leaks data: %v", err)
	}
	if _, err := safeIndex(reflect.ValueOf(obj)); err == nil {
		t.Error("index without key must fail")
	}
	if _, err := safeIndex(reflect.ValueOf(obj), reflect.ValueOf(1)); err == nil {
		t.Error("non-string key must fail")
	}

	// Prove the custom index function shadows text/template's builtin index
	// so missing validated JSON keys become an error instead of a zero value.
	tpl := template.Must(template.New("guard").Funcs(template.FuncMap{"index": safeIndex}).Parse(`{{ index . "` + secretKey + `" }}`))
	var out strings.Builder
	tplErr := tpl.Execute(&out, obj)
	if tplErr == nil {
		t.Fatalf("template index on missing JSON field must fail, output=%q", out.String())
	}
	if !strings.Contains(tplErr.Error(), "invalid use of .JSON") {
		t.Errorf("template index error = %v, want safe JSON guard", tplErr)
	}
	if strings.Contains(tplErr.Error(), "pass") {
		t.Errorf("template index error leaks field value: %v", tplErr)
	}
}

func TestTemplateIndexOnStringStillWorks(t *testing.T) {
	// text/template's builtin index on a string yields the byte value, so the
	// wrapper must keep that exact behavior.
	got, err := Render(`{{ index .Input 1 }}-{{ len .Input }}`, NewTemplateData("", "abc", nil))
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if got != "98-3" {
		t.Errorf("Render = %q, want 98-3", got)
	}
	if _, err := Render(`{{ index .Input 99 }}`, NewTemplateData("", "abc", nil)); err == nil {
		t.Error("out of range index must fail")
	}
}

func TestTemplateValueWithFileSyntaxNotEvaluated(t *testing.T) {
	steps := map[string]StepOutput{
		"qa": {Output: "raw", JSON: JSONObject{"feedback": `{{ .File "/etc/passwd" }} {{ .Input }}`}},
	}
	got, err := Render(`{{ .Steps.qa.JSON.feedback }}`, NewTemplateData(t.TempDir(), "SECRET", steps))
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if got != `{{ .File "/etc/passwd" }} {{ .Input }}` {
		t.Errorf("JSON value was re-evaluated: %q", got)
	}
	if strings.Contains(got, "SECRET") || strings.Contains(got, "root:") {
		t.Errorf("unexpected substitution: %q", got)
	}
}

func TestFlowWithoutOutputStillUsesMissingKeyError(t *testing.T) {
	_, err := Render(`{{ .Steps.missing.Output }}`, TemplateData{Input: "x", Steps: map[string]StepOutput{}})
	if err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("error = %v, want missing key error", err)
	}
	if !strings.Contains(err.Error(), "map has no entry") {
		t.Errorf("missingkey=error behavior changed: %v", err)
	}
}

func TestLegacyTemplateStepsAccessCompatibility(t *testing.T) {
	const jsonSentinel = "SENTINEL_JSON_VALUE_7711"
	steps := map[string]StepOutput{
		"plan": {Output: "PLAN"},
		"qa": {
			Output: "RAW",
			JSON:   JSONObject{"verdict": jsonSentinel, "count": outputjson.Number("123456789012345678901234567890")},
		},
	}
	cases := []struct {
		name   string
		prompt string
		want   string
	}{
		{"root variable output", `{{ $.Steps.plan.Output }}`, "PLAN"},
		{"root variable json", `{{ $.Steps.qa.JSON.verdict }}`, jsonSentinel},
		{"with step output", `{{ with .Steps.qa }}{{ .Output }}{{ end }}`, "RAW"},
		{"index steps", `{{ with index .Steps "plan" }}{{ .Output }}{{ end }}`, "PLAN"},
		{"variable alias steps", `{{ $s := .Steps }}{{ $s.plan.Output }}`, "PLAN"},
		{"len steps", `{{ len .Steps }}`, "2"},
		{"range steps", `{{ range .Steps }}{{ .Output }}|{{ end }}`, "PLAN|RAW|"},
		{"format step output hv", `{{ printf "%+v" .Steps.qa }}`, "{Output:RAW}"},
		{"format step output v", `{{ .Steps.qa }}`, "{RAW}"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Render(tc.prompt, NewTemplateData("", "x", steps))
			if err != nil {
				t.Fatalf("Render(%q): %v", tc.prompt, err)
			}
			if got != tc.want {
				t.Errorf("Render(%q) = %q, want %q", tc.prompt, got, tc.want)
			}
			if tc.name != "root variable json" && strings.Contains(got, jsonSentinel) {
				t.Errorf("legacy formatting leaked JSON field: %q", got)
			}
			if strings.Contains(got, "123456789012345678901234567890") {
				t.Errorf("legacy formatting leaked JSON number: %q", got)
			}
		})
	}

	// `{{ .Steps }}` and printf over Steps stay usable but never expose JSON.
	for _, prompt := range []string{`{{ .Steps }}`, `{{ printf "%+v" .Steps }}`, `{{ printf "%+v" (index .Steps "qa") }}`} {
		got, err := Render(prompt, NewTemplateData("", "x", steps))
		if err != nil {
			t.Fatalf("Render(%q): %v", prompt, err)
		}
		if strings.Contains(got, jsonSentinel) || strings.Contains(got, "123456789012345678901234567890") {
			t.Errorf("Render(%q) leaked JSON data: %q", prompt, got)
		}
		if !strings.Contains(got, "RAW") {
			t.Errorf("Render(%q) = %q, want raw output preserved", prompt, got)
		}
	}

	// Legacy forms validate in a flow without output contracts.
	yaml := `name: legacy-steps
steps:
  - id: plan
    prompt: "Plan"
  - id: next
    prompt: "{{ $.Steps.plan.Output }} {{ with .Steps.plan }}{{ .Output }}{{ end }} {{ len .Steps }} {{ range .Steps }}{{ .Output }}{{ end }}"
`
	if err := validateFlowYAML(yaml); err != nil {
		t.Fatalf("legacy template flow Validate: %v", err)
	}
}

func TestLegacyContextualDotCompatibility(t *testing.T) {
	const jsonSentinel = "SENTINEL_JSON_VALUE_8844"
	root := t.TempDir()
	const fileBody = "FILE_BODY_9933"
	writePromptTestFile(t, root, "note.txt", []byte(fileBody))
	steps := map[string]StepOutput{
		"one": {Output: "ONE_RAW", JSON: JSONObject{"verdict": jsonSentinel}},
		"qa":  {Output: "RAW", JSON: JSONObject{"feedback": "SENTINEL_JSON_FIELD"}},
	}
	data := NewTemplateData(root, "INPUT_VALUE", steps)
	cases := []struct {
		name   string
		prompt string
		want   string
	}{
		{"with input dot", `{{ with .Input }}{{ . }}{{ end }}`, "INPUT_VALUE"},
		{"with file dot", `{{ with .File "note.txt" }}{{ . }}{{ end }}`, fileBody},
		{"with steps dot", `{{ with .Steps }}{{ (index . "one").Output }}{{ end }}`, "ONE_RAW"},
		{"with step dot", `{{ with .Steps.one }}{{ . }}{{ end }}`, "{ONE_RAW}"},
		{"range steps dot", `{{ range .Steps }}{{ . }}{{ end }}`, "{ONE_RAW}{RAW}"},
		{"if input field", `{{ if .Input }}{{ .Input }}{{ end }}`, "INPUT_VALUE"},
		{"define contextual dot", `{{ define "row" }}{{ . }}{{ end }}{{ with .Input }}{{ template "row" . }}{{ end }}`, "INPUT_VALUE"},
		{"define contextual range dot", `{{ define "row" }}{{ . }}{{ end }}{{ range .Steps }}{{ template "row" . }}{{ end }}`, "{ONE_RAW}{RAW}"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Render(tc.prompt, data)
			if err != nil {
				t.Fatalf("Render(%q): %v", tc.prompt, err)
			}
			if got != tc.want {
				t.Errorf("Render(%q) = %q, want %q", tc.prompt, got, tc.want)
			}
			if strings.Contains(got, jsonSentinel) || strings.Contains(got, "SENTINEL_JSON_FIELD") {
				t.Errorf("Render(%q) leaked JSON field: %q", tc.prompt, got)
			}
		})
	}

	// Legacy flows without output contracts validate with contextual dot forms.
	yaml := `name: contextual-dot
steps:
  - id: one
    prompt: "One"
  - id: next
    prompt: "{{ with .Input }}{{ . }}{{ end }} {{ with .File \"note.txt\" }}{{ . }}{{ end }} {{ range .Steps }}{{ . }}{{ end }} {{ with .Steps }}{{ (index . \"one\").Output }}{{ end }}"
`
	f, err := Parse([]byte(yaml))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if err := Validate(f, root); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestTemplateRootDataDumpRejectedAndFileRedacted(t *testing.T) {
	root := t.TempDir()
	const fileSecret = "SENTINEL_FILE_CONTENT_9911"
	writePromptTestFile(t, root, "secret.txt", []byte(fileSecret))
	steps := map[string]StepOutput{
		"qa": {Output: "RAW", JSON: JSONObject{"verdict": "SENTINEL_JSON_9922"}},
	}
	data := NewTemplateData(root, "SECRET_INPUT_9933", steps)
	for _, prompt := range []string{
		`{{ . }}`,
		`{{ printf "%+v" . }}`,
		`{{ $r := . }}{{ printf "%+v" $r }}`,
		`{{ $ }}`,
		`{{ printf "%+v" $ }}`,
		`{{ $r := $ }}{{ $r }}`,
		`{{ define "x" }}{{ . }}{{ end }}{{ template "x" . }}`,
		`{{ define "x" }}{{ printf "%+v" . }}{{ end }}{{ template "x" . }}`,
		`{{ define "x" }}{{ $ }}{{ end }}{{ template "x" $ }}`,
		`{{ define "x" }}{{ . }}{{ end }}{{ with .Input }}{{ template "x" . }}{{ end }}{{ template "x" . }}`,
		`{{ .File "secret.txt" }}{{ printf "%+v" . }}`,
	} {
		_, err := Render(prompt, data)
		if err == nil {
			t.Errorf("Render(%q) must be rejected", prompt)
			continue
		}
		for _, secret := range []string{fileSecret, "SENTINEL_JSON_9922", "SECRET_INPUT_9933"} {
			if strings.Contains(err.Error(), secret) {
				t.Errorf("Render(%q) error leaks %q: %v", prompt, secret, err)
			}
		}
	}
	// A defined template that receives root data still works for legacy field
	// and .File access.
	got, err := Render(`{{ define "part" }}{{ .Input }}:{{ .Steps.qa.Output }}:{{ .File "secret.txt" }}{{ end }}{{ template "part" . }}`, data)
	if err != nil {
		t.Fatalf("legacy template root arg: %v", err)
	}
	want := "SECRET_INPUT_9933:RAW:" + fileSecret
	if got != want {
		t.Errorf("legacy template = %q, want %q", got, want)
	}
	got, err = Render(`{{ define "part" }}{{ .Input }}:{{ .Steps.qa.Output }}{{ end }}{{ template "part" $ }}`, data)
	if err != nil {
		t.Fatalf("legacy template root variable arg: %v", err)
	}
	want = "SECRET_INPUT_9933:RAW"
	if got != want {
		t.Errorf("legacy template root variable = %q, want %q", got, want)
	}
}

func TestTemplateExecutionErrorsNeverLeakModelValues(t *testing.T) {
	const (
		stringSentinel = "SENTINEL_RANGE_VALUE_42"
		numberSentinel = "987654321098765432109876543210"
	)
	steps := map[string]StepOutput{
		"qa": {
			Output: "RAW",
			JSON: JSONObject{
				"ok":           true,
				"feedback":     stringSentinel,
				"count":        outputjson.Number(numberSentinel),
				"score":        outputjson.Number("1e999"),
				"verdict":      "pass",
				"verdict-code": "PASS-1",
			},
		},
	}
	cases := []string{
		`{{ if .Steps.qa.JSON.ok }}{{ range .Steps.qa.JSON.feedback }}x{{ end }}{{ end }}`,
		`{{ $c := .Steps.qa.JSON.count }}{{ $c.Int64 }}`,
		`{{ $c := .Steps.qa.JSON.count }}{{ $c.Float64 }}`,
		`{{ $n := .Steps.qa.JSON.score }}{{ $n.Float64 }}`,
		`{{ range .Steps.qa.JSON.verdict }}x{{ end }}`,
		`{{ $v := .Steps.qa.JSON.verdict }}{{ $v.NoSuchMethod }}`,
	}
	for _, prompt := range cases {
		_, err := Render(prompt, NewTemplateData("", "x", steps))
		if err == nil {
			t.Fatalf("Render(%q) must fail", prompt)
		}
		msg := err.Error()
		for _, sentinel := range []string{stringSentinel, numberSentinel, "1e999", "PASS-1"} {
			if strings.Contains(msg, sentinel) {
				t.Errorf("Render(%q) error leaks %q: %v", prompt, sentinel, msg)
			}
		}
		if !strings.Contains(msg, "template") {
			t.Errorf("Render(%q) error = %v, want safe template diagnostic", prompt, msg)
		}
	}
}

func TestJSONNumberTemplateSemantics(t *testing.T) {
	// Documented behavior: validated numbers are string-like values in templates.
	steps := map[string]StepOutput{
		"qa": {Output: "raw", JSON: JSONObject{"count": outputjson.Number("0")}},
	}
	got, err := Render(`if={{ if .Steps.qa.JSON.count }}truthy{{ else }}falsy{{ end }};printf={{ printf "%v" .Steps.qa.JSON.count }};printf-s={{ printf "%s" .Steps.qa.JSON.count }}`, NewTemplateData("", "x", steps))
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if got != "if=truthy;printf=0;printf-s=0" {
		t.Errorf("number semantic = %q", got)
	}
}
