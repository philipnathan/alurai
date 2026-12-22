package flow

import (
	"fmt"
	"strings"
	"testing"

	"alurai/internal/outputjson"
)

const routeTestOutputBlock = `output:
  format: json
  schema:
    required: [verdict, feedback, ok, count, score]
    properties:
      verdict:
        type: string
        enum: [pass, changes_requested]
      feedback:
        type: string
      ok:
        type: boolean
      count:
        type: integer
      score:
        type: number
      note:
        type: string`

func routeFlowYAML(outputBlock, routeBlock string) string {
	var b strings.Builder
	b.WriteString("name: route-test\nsteps:\n")
	b.WriteString("  - id: implement\n    prompt: \"Implement\"\n")
	b.WriteString("  - id: qa\n    prompt: \"QA\"\n")
	if outputBlock != "" {
		b.WriteString(indentLines(outputBlock, "    "))
		b.WriteString("\n")
	}
	if routeBlock != "" {
		b.WriteString(indentLines(routeBlock, "    "))
		b.WriteString("\n")
	}
	return b.String()
}

func routeBlock(entries ...string) string {
	return "route:\n" + strings.Join(entries, "")
}

func routeEntry(when, gotoID, maxRounds string) string {
	return fmt.Sprintf("  - when: {%s}\n    goto: %s\n    max_rounds: %s\n", when, gotoID, maxRounds)
}

func routeEntryWhenValue(whenValue, gotoID, maxRounds string) string {
	return fmt.Sprintf("  - when: %s\n    goto: %s\n    max_rounds: %s\n", whenValue, gotoID, maxRounds)
}

func validRouteFlowYAML() string {
	return routeFlowYAML(routeTestOutputBlock, routeBlock(routeEntry("verdict: changes_requested", "implement", "3")))
}

func TestRouteConfigValidMatrix(t *testing.T) {
	cases := []struct {
		name      string
		output    string
		route     string
		wantGotos []string
		wantMax   []int
	}{
		{
			name:      "single route",
			output:    routeTestOutputBlock,
			route:     routeBlock(routeEntry("verdict: changes_requested", "implement", "3")),
			wantGotos: []string{"implement"},
			wantMax:   []int{3},
		},
		{
			name:   "multiple routes",
			output: routeTestOutputBlock,
			route: routeBlock(
				routeEntry("verdict: changes_requested", "implement", "2"),
				routeEntry("verdict: pass", "implement", "1"),
			),
			wantGotos: []string{"implement", "implement"},
			wantMax:   []int{2, 1},
		},
		{
			name:   "multi field when all primitive types",
			output: routeTestOutputBlock,
			route: routeBlock(routeEntry(
				"verdict: pass, ok: true, count: 1, score: 1.0, feedback: exact",
				"implement",
				"1",
			)),
			wantGotos: []string{"implement"},
			wantMax:   []int{1},
		},
		{
			name:   "number exponent literal",
			output: routeTestOutputBlock,
			route: routeBlock(routeEntry(
				"score: 1e0, count: 150e-1",
				"implement",
				"5",
			)),
			wantGotos: []string{"implement"},
			wantMax:   []int{5},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, err := parseAndValidate(t, routeFlowYAML(tc.output, tc.route))
			if err != nil {
				t.Fatalf("Validate: %v", err)
			}
			routes := f.Steps[1].Routes()
			if len(routes) != len(tc.wantGotos) {
				t.Fatalf("routes = %d, want %d", len(routes), len(tc.wantGotos))
			}
			for i, route := range routes {
				if route.Goto() != tc.wantGotos[i] || route.MaxRounds() != tc.wantMax[i] {
					t.Errorf("route[%d] = goto %q max %d, want %q %d", i, route.Goto(), route.MaxRounds(), tc.wantGotos[i], tc.wantMax[i])
				}
			}
		})
	}
}

func TestRouteConfigInvalidStructure(t *testing.T) {
	cases := []struct {
		name     string
		route    string
		wantErrs []string
	}{
		{"route empty", "route: []", []string{"step #2 \"qa\"", "route", "must not be empty"}},
		{"route scalar", "route: nope", []string{"step #2 \"qa\"", "route", "expected non-empty array"}},
		{"route null", "route: null", []string{"step #2 \"qa\"", "route", "expected non-empty array"}},
		{"route item scalar", "route:\n  - nope", []string{"route[0]", "expected mapping"}},
		{"route item missing when", "route:\n  - goto: implement\n    max_rounds: 1", []string{"route[0].when", "field is required"}},
		{"route item missing goto", "route:\n  - when: {verdict: pass}\n    max_rounds: 1", []string{"route[0].goto", "field is required"}},
		{"route item missing max_rounds", "route:\n  - when: {verdict: pass}\n    goto: implement", []string{"route[0].max_rounds", "field is required"}},
		{"route item unknown field", "route:\n  - when: {verdict: pass}\n    goto: implement\n    max_rounds: 1\n    extra: 1", []string{"route[0].extra", "unknown field"}},
		{"route item duplicate key", "route:\n  - when: {verdict: pass}\n    goto: implement\n    goto: implement\n    max_rounds: 1", []string{"route[0]", "duplicate YAML key"}},
		{"when duplicate key", "route:\n  - when: {verdict: pass, verdict: changes_requested}\n    goto: implement\n    max_rounds: 1", []string{"route[0].when", "duplicate YAML key"}},
		{"route item alias", "route:\n  - &r {when: {verdict: pass}, goto: implement, max_rounds: 1}\n  - *r", []string{"route[1]", "expected mapping"}},
		{"when alias", "route:\n  - when: &w {verdict: pass}\n    goto: implement\n    max_rounds: 1\n  - when: *w\n    goto: implement\n    max_rounds: 1", []string{"route[1].when", "expected non-empty mapping"}},
		{"when value alias", "route:\n  - when: {verdict: &v pass}\n    goto: implement\n    max_rounds: 1\n  - when: {verdict: *v}\n    goto: implement\n    max_rounds: 1", []string{"route[1].when.verdict", "expected scalar value"}},
		{"when unknown field in when", "route:\n  - when: {verdict: pass, extra: x}\n    goto: implement\n    max_rounds: 1", []string{"route[0].when.extra", "not declared"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			yaml := routeFlowYAML(routeTestOutputBlock, tc.route)
			err := validateFlowYAML(yaml)
			if err == nil {
				t.Fatal("expected validation error")
			}
			msg := err.Error()
			for _, want := range tc.wantErrs {
				if !strings.Contains(msg, want) {
					t.Errorf("error %q does not contain %q", msg, want)
				}
			}
			if !strings.Contains(msg, "line ") || !strings.Contains(msg, "column ") {
				t.Errorf("error %q does not include YAML location", msg)
			}
		})
	}
}

func TestRouteStrictYAMLRejectsUnknownFlowAndStepFields(t *testing.T) {
	cases := []struct {
		name string
		yaml string
	}{
		{
			name: "unknown flow field",
			yaml: "name: strict\nrouting: true\nsteps:\n  - id: a\n    prompt: A\n",
		},
		{
			name: "unknown step field",
			yaml: "name: strict\nsteps:\n  - id: a\n    prompt: A\n    routes: []\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Parse([]byte(tc.yaml)); err == nil {
				t.Fatal("expected strict YAML parse error")
			}
		})
	}
}

func TestRouteWhenSemanticValidation(t *testing.T) {
	cases := []struct {
		name     string
		when     string
		route    string
		wantErrs []string
	}{
		{"unknown field", "missing: x", "", []string{"route[0].when.missing", "not declared"}},
		{"optional field", "note: x", "", []string{"route[0].when.note", "not a required output field"}},
		{"when empty", "", routeBlock(routeEntryWhenValue("{}", "implement", "1")), []string{"route[0].when", "must not be empty"}},
		{"when scalar", "", routeBlock(routeEntryWhenValue("verdict", "implement", "1")), []string{"route[0].when", "expected non-empty mapping"}},
		{"when sequence", "", routeBlock(routeEntryWhenValue("[verdict]", "implement", "1")), []string{"route[0].when", "expected non-empty mapping"}},
		{"when null value", "verdict: null", "", []string{"route[0].when.verdict", "expected string value"}},
		{"when array value", "verdict: [pass]", "", []string{"route[0].when.verdict", "expected scalar value"}},
		{"when mapping value", "verdict: {a: b}", "", []string{"route[0].when.verdict", "expected scalar value"}},
		{"string type mismatch", "verdict: 1", "", []string{"route[0].when.verdict", "expected string value"}},
		{"boolean type mismatch", "ok: \"true\"", "", []string{"route[0].when.ok", "expected boolean value"}},
		{"boolean null", "ok: null", "", []string{"route[0].when.ok", "expected boolean value"}},
		{"number type mismatch", "score: true", "", []string{"route[0].when.score", "expected numeric value"}},
		{"number string", "score: \"1\"", "", []string{"route[0].when.score", "expected numeric value"}},
		{"number null", "score: null", "", []string{"route[0].when.score", "expected numeric value"}},
		{"number hex", "score: 0x10", "", []string{"route[0].when.score", "expected decimal number literal"}},
		{"integer float", "count: 1.5", "", []string{"route[0].when.count", "expected integer value"}},
		{"integer string", "count: \"1\"", "", []string{"route[0].when.count", "expected numeric value"}},
		{"integer hex", "count: 0x10", "", []string{"route[0].when.count", "expected decimal number literal"}},
		{"enum mismatch", "verdict: SENTINEL_BAD_ENUM", "", []string{"route[0].when.verdict", "declared enum values"}},
		{"enum type mismatch", "verdict: true", "", []string{"route[0].when.verdict", "expected string value"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			route := tc.route
			if route == "" {
				route = routeBlock(routeEntry(tc.when, "implement", "1"))
			}
			err := validateFlowYAML(routeFlowYAML(routeTestOutputBlock, route))
			if err == nil {
				t.Fatal("expected validation error")
			}
			msg := err.Error()
			for _, want := range tc.wantErrs {
				if !strings.Contains(msg, want) {
					t.Errorf("error %q does not contain %q", msg, want)
				}
			}
			if strings.Contains(msg, "SENTINEL_BAD_ENUM") {
				t.Errorf("error leaks when literal: %s", msg)
			}
			if !strings.Contains(msg, "line ") || !strings.Contains(msg, "column ") {
				t.Errorf("error %q does not include YAML location", msg)
			}
		})
	}
}

func TestRouteGotoAndMaxRoundsValidation(t *testing.T) {
	cases := []struct {
		name     string
		route    string
		wantErrs []string
	}{
		{"goto unknown", routeBlock(routeEntry("verdict: pass", "missing", "1")), []string{"route[0].goto", "unknown step"}},
		{"goto self", routeBlock(routeEntry("verdict: pass", "qa", "1")), []string{"route[0].goto", "current step"}},
		{"goto non string", "route:\n  - when: {verdict: pass}\n    goto: 1\n    max_rounds: 1", []string{"route[0].goto", "step id string"}},
		{"max rounds zero", routeBlock(routeEntry("verdict: pass", "implement", "0")), []string{"route[0].max_rounds", "positive integer"}},
		{"max rounds negative", routeBlock(routeEntry("verdict: pass", "implement", "-1")), []string{"route[0].max_rounds", "positive integer"}},
		{"max rounds string", routeBlock(routeEntry("verdict: pass", "implement", "\"1\"")), []string{"route[0].max_rounds", "positive integer"}},
		{"max rounds float", routeBlock(routeEntry("verdict: pass", "implement", "1.0")), []string{"route[0].max_rounds", "positive integer"}},
		{"max rounds boolean", routeBlock(routeEntry("verdict: pass", "implement", "true")), []string{"route[0].max_rounds", "positive integer"}},
		{"max rounds null", routeBlock(routeEntry("verdict: pass", "implement", "null")), []string{"route[0].max_rounds", "positive integer"}},
		{"max rounds hex", routeBlock(routeEntry("verdict: pass", "implement", "0x10")), []string{"route[0].max_rounds", "positive integer"}},
		{"max rounds overflow", routeBlock(routeEntry("verdict: pass", "implement", "999999999999999999999999999999")), []string{"route[0].max_rounds", "positive integer"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateFlowYAML(routeFlowYAML(routeTestOutputBlock, tc.route))
			if err == nil {
				t.Fatal("expected validation error")
			}
			msg := err.Error()
			for _, want := range tc.wantErrs {
				if !strings.Contains(msg, want) {
					t.Errorf("error %q does not contain %q", msg, want)
				}
			}
			if !strings.Contains(msg, "line ") || !strings.Contains(msg, "column ") {
				t.Errorf("error %q does not include YAML location", msg)
			}
		})
	}

	t.Run("forward goto rejected", func(t *testing.T) {
		yaml := "name: forward\nsteps:\n" +
			"  - id: a\n    prompt: A\n" +
			indentLines(routeTestOutputBlock, "    ") + "\n" +
			indentLines(routeBlock(routeEntry("verdict: pass", "b", "1")), "    ") + "\n" +
			"  - id: b\n    prompt: B\n"
		err := validateFlowYAML(yaml)
		if err == nil || !strings.Contains(err.Error(), "earlier step") {
			t.Fatalf("expected forward goto error, got %v", err)
		}
		if !strings.Contains(err.Error(), `step #1 "a"`) || !strings.Contains(err.Error(), "route[0].goto") {
			t.Errorf("error lacks step/path context: %v", err)
		}
	})
}

func TestRouteRequiresJSONOutputContract(t *testing.T) {
	t.Run("no output", func(t *testing.T) {
		yaml := routeFlowYAML("", routeBlock(routeEntry("verdict: pass", "implement", "1")))
		err := validateFlowYAML(yaml)
		if err == nil || !strings.Contains(err.Error(), "route requires an output contract with format json") {
			t.Fatalf("expected route output contract error, got %v", err)
		}
	})
	t.Run("output on earlier step only", func(t *testing.T) {
		yaml := "name: route-no-output\nsteps:\n" +
			"  - id: implement\n    prompt: A\n" +
			indentLines(routeTestOutputBlock, "    ") + "\n" +
			"  - id: qa\n    prompt: B\n" +
			indentLines(routeBlock(routeEntry("verdict: pass", "implement", "1")), "    ") + "\n"
		err := validateFlowYAML(yaml)
		if err == nil || !strings.Contains(err.Error(), "route requires an output contract") {
			t.Fatalf("expected route output contract error, got %v", err)
		}
	})
}

func TestRouteConfigErrorPrecedesFileRead(t *testing.T) {
	yaml := "name: route-before-file\nsteps:\n" +
		"  - id: first\n    prompt: 'Use {{ .File \"missing-file.txt\" }}'\n" +
		"  - id: qa\n    prompt: QA\n" +
		indentLines(routeTestOutputBlock, "    ") + "\n" +
		indentLines(routeBlock(routeEntry("verdict: pass", "missing", "1")), "    ") + "\n"
	err := validateFlowYAML(yaml)
	if err == nil {
		t.Fatal("expected validation error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "route[0].goto") {
		t.Errorf("expected route configuration error first, got: %s", msg)
	}
	if strings.Contains(msg, "missing-file.txt") || strings.Contains(msg, "failed to render prompt") {
		t.Errorf("route error must precede .File read: %s", msg)
	}
}

func TestRouteValidationResetsStateAndIsRepeatable(t *testing.T) {
	invalid := routeFlowYAML(routeTestOutputBlock, routeBlock(routeEntry("verdict: pass", "missing", "1")))
	f, err := Parse([]byte(invalid))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if err := Validate(f, ""); err == nil {
		t.Fatal("expected validation error")
	}
	if f.Steps[1].OutputSchema() != nil {
		t.Error("failed validation must not leave compiled schema behind")
	}
	if len(f.Steps[1].Routes()) != 0 {
		t.Error("failed validation must not leave compiled routes behind")
	}
	if err := Validate(f, ""); err == nil || !strings.Contains(err.Error(), "route[0].goto") {
		t.Fatalf("repeated validation error = %v", err)
	}

	valid := validRouteFlowYAML()
	vf, err := Parse([]byte(valid))
	if err != nil {
		t.Fatalf("Parse valid: %v", err)
	}
	for i := 0; i < 3; i++ {
		if err := Validate(vf, ""); err != nil {
			t.Fatalf("Validate pass %d: %v", i+1, err)
		}
		if got := len(vf.Steps[1].Routes()); got != 1 {
			t.Fatalf("routes after pass %d = %d, want 1", i+1, got)
		}
	}
}

func TestRouteMatchesTypedAndAND(t *testing.T) {
	f, err := parseAndValidate(t, routeFlowYAML(routeTestOutputBlock, routeBlock(
		routeEntry("verdict: pass, ok: true, count: 1, score: 1.0, feedback: exact", "implement", "1"),
		routeEntry("verdict: pass", "implement", "1"),
	)))
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	routes := f.Steps[1].Routes()
	if len(routes) != 2 {
		t.Fatalf("routes = %d, want 2", len(routes))
	}
	andRoute := routes[0]

	base := JSONObject{
		"verdict":  "pass",
		"ok":       true,
		"count":    outputjson.Number("1"),
		"score":    outputjson.Number("1.0"),
		"feedback": "exact",
	}
	if !andRoute.Matches(base) {
		t.Error("AND route must match when every field matches")
	}
	for name, mutate := range map[string]func(JSONObject){
		"verdict mismatch": func(m JSONObject) { m["verdict"] = "changes_requested" },
		"bool mismatch":    func(m JSONObject) { m["ok"] = false },
		"int mismatch":     func(m JSONObject) { m["count"] = outputjson.Number("2") },
		"number mismatch":  func(m JSONObject) { m["score"] = outputjson.Number("2.0") },
		"string mismatch":  func(m JSONObject) { m["feedback"] = "other" },
		"missing field":    func(m JSONObject) { delete(m, "feedback") },
	} {
		t.Run(name, func(t *testing.T) {
			m := JSONObject{}
			for k, v := range base {
				m[k] = v
			}
			mutate(m)
			if andRoute.Matches(m) {
				t.Errorf("AND route matched after mutation %s", name)
			}
		})
	}

	t.Run("no coercion", func(t *testing.T) {
		m := JSONObject{"verdict": "pass", "ok": "true", "count": outputjson.Number("1"), "score": outputjson.Number("1.0"), "feedback": "exact"}
		if andRoute.Matches(m) {
			t.Error(`boolean true must not match string "true"`)
		}
		m = JSONObject{"verdict": "pass", "ok": true, "count": "1", "score": outputjson.Number("1.0"), "feedback": "exact"}
		if andRoute.Matches(m) {
			t.Error(`string "1" must not match number 1`)
		}
		m = JSONObject{"verdict": "PASS", "ok": true, "count": outputjson.Number("1"), "score": outputjson.Number("1.0"), "feedback": "exact"}
		if andRoute.Matches(m) {
			t.Error("string comparison must be exact without case folding")
		}
		m = JSONObject{"verdict": "pass", "ok": true, "count": outputjson.Number("1"), "score": outputjson.Number("1.0"), "feedback": " exact "}
		if andRoute.Matches(m) {
			t.Error("string comparison must be exact without trimming")
		}
	})

	t.Run("numeric exact equivalents", func(t *testing.T) {
		for _, score := range []string{"1", "1.0", "1e0", "1.00e0"} {
			for _, count := range []string{"1", "1.0", "1e0"} {
				m := JSONObject{"verdict": "pass", "ok": true, "count": outputjson.Number(count), "score": outputjson.Number(score), "feedback": "exact"}
				if !andRoute.Matches(m) {
					t.Errorf("expected match for count=%q score=%q", count, score)
				}
			}
		}
	})

	t.Run("second route matches independently", func(t *testing.T) {
		m := JSONObject{"verdict": "pass"}
		if !routes[1].Matches(m) {
			t.Error("second route must match only its own when")
		}
	})

	t.Run("deterministic repeated evaluation", func(t *testing.T) {
		for i := 0; i < 100; i++ {
			if !andRoute.Matches(base) {
				t.Fatalf("evaluation %d was not deterministic", i)
			}
		}
	})
}

func TestRouteMatchesBigNumbersExact(t *testing.T) {
	f, err := parseAndValidate(t, routeFlowYAML(routeTestOutputBlock, routeBlock(
		routeEntry("count: 123456789012345678901234567890", "implement", "1"),
	)))
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	route := f.Steps[1].Routes()[0]
	if !route.Matches(JSONObject{"count": outputjson.Number("123456789012345678901234567890.0")}) {
		t.Error("equivalent big number must match")
	}
	if route.Matches(JSONObject{"count": outputjson.Number("123456789012345678901234567891")}) {
		t.Error("different big number must not match")
	}
}

func TestLoopTemplateValidAccessAndZeroValue(t *testing.T) {
	data := NewTemplateDataWithLoop("", "IN", nil, LoopContext{
		From:  "qa",
		Round: 2,
		Outcome: JSONObject{
			"feedback": "FIX_THIS",
			"build-id": "BUILD_42",
		},
	})
	prompt := `from={{ .Loop.From }} round={{ .Loop.Round }} feedback={{ .Loop.Outcome.feedback }} id={{ index .Loop.Outcome "build-id" }}`
	got, err := Render(prompt, data)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	want := "from=qa round=2 feedback=FIX_THIS id=BUILD_42"
	if got != want {
		t.Errorf("Render = %q, want %q", got, want)
	}

	zero, err := Render(`from={{ .Loop.From }} round={{ .Loop.Round }}{{ if .Loop.From }}rework{{ else }}fresh{{ end }}`, NewTemplateData("", "IN", nil))
	if err != nil {
		t.Fatalf("Render zero: %v", err)
	}
	if zero != "from= round=0fresh" {
		t.Errorf("zero loop render = %q", zero)
	}
}

func TestLoopTemplateFailClosedAccess(t *testing.T) {
	const sentinel = "SENTINEL_LOOP_VALUE_7f2c"
	data := NewTemplateDataWithLoop("", "IN", nil, LoopContext{
		From:  "qa",
		Round: 1,
		Outcome: JSONObject{
			"feedback": sentinel,
		},
	})
	templates := []string{
		`{{ .Loop }}`,
		`{{ .Loop.Outcome }}`,
		`{{ $x := .Loop }}{{ $x }}`,
		`{{ $x := .Loop.Outcome }}{{ $x }}`,
		`{{ printf "%v" .Loop }}`,
		`{{ printf "%v" .Loop.Outcome }}`,
		`{{ define "x" }}{{ . }}{{ end }}{{ template "x" .Loop.Outcome }}`,
		`{{ define "x" }}{{ . }}{{ end }}{{ template "x" .Loop }}`,
		`{{ with .Loop.Outcome }}{{ . }}{{ end }}`,
		`{{ range .Loop.Outcome }}{{ . }}{{ end }}`,
		`{{ with .Loop }}{{ .From }}{{ end }}`,
		`{{ index .Loop.Outcome .Input }}`,
		`{{ index .Loop.Outcome "feedback" "extra" }}`,
		`{{ index .Loop.Outcome.feedback 0 }}`,
		`{{ index .Loop.Outcome.feedback }}`,
		`{{ index .Loop.From "x" }}`,
		`{{ index .Loop.Round 1 }}`,
		`{{ index .Loop "From" }}`,
		`{{ .Loop.Outcome.feedback.x }}`,
		`{{ .Loop.From.x }}`,
		`{{ $l := .Loop }}{{ $l.From }}`,
		`{{ $o := .Loop.Outcome }}{{ $o.feedback }}`,
		`{{ $.Loop }}`,
		`{{ $.Loop.Outcome }}`,
		`{{ (index .Loop.Outcome "feedback").x }}`,
		`{{ (.Loop.Outcome).feedback }}`,
		`{{ len .Loop.Outcome }}`,
	}
	for _, tmpl := range templates {
		t.Run(tmpl, func(t *testing.T) {
			_, err := Render(tmpl, data)
			if err == nil {
				t.Fatal("expected fail-closed template error")
			}
			if !strings.Contains(err.Error(), "invalid use of .Loop") {
				t.Errorf("error = %q, want invalid use of .Loop", err)
			}
			if strings.Contains(err.Error(), sentinel) {
				t.Errorf("error leaks sentinel: %v", err)
			}
		})
	}
}

func TestLoopTemplateMissingFieldSafe(t *testing.T) {
	const sentinel = "SENTINEL_FEEDBACK_42a1"
	data := NewTemplateDataWithLoop("", "IN", nil, LoopContext{
		From:    "qa",
		Round:   1,
		Outcome: JSONObject{"feedback": sentinel},
	})
	for _, tc := range []struct {
		tmpl     string
		wantText string
	}{
		{`{{ .Loop.Outcome.tidak_ada }}`, ""},
		{`{{ index .Loop.Outcome "tidak_ada" }}`, "invalid use of .Loop"},
	} {
		t.Run(tc.tmpl, func(t *testing.T) {
			_, err := Render(tc.tmpl, data)
			if err == nil {
				t.Fatal("expected missing field error")
			}
			if strings.Contains(err.Error(), sentinel) {
				t.Errorf("error leaks sentinel: %v", err)
			}
			if tc.wantText != "" && !strings.Contains(err.Error(), tc.wantText) {
				t.Errorf("error = %q, want %q", err, tc.wantText)
			}
			if strings.Contains(err.Error(), "invalid use of .JSON") {
				t.Errorf("loop index error must not mention .JSON: %v", err)
			}
		})
	}
}

func TestLoopFormatRedactsOutcome(t *testing.T) {
	const sentinel = "SENTINEL_FORMAT_1a2b"
	loop := LoopContext{From: "qa", Round: 1, Outcome: JSONObject{"feedback": sentinel}}
	got := fmt.Sprintf("%v %+v %#v", loop, loop, loop)
	if strings.Contains(got, sentinel) {
		t.Errorf("LoopContext formatting leaks outcome: %q", got)
	}
	if !strings.Contains(got, "[validated JSON output]") {
		t.Errorf("LoopContext formatting must redact outcome: %q", got)
	}
	data := NewTemplateDataWithLoop("", "IN", nil, loop)
	if strings.Contains(fmt.Sprintf("%v", data), sentinel) {
		t.Errorf("TemplateData formatting leaks outcome")
	}
}

func TestValidateLoopGuardsAndUnguardedAccess(t *testing.T) {
	guardedPrompts := []string{
		`{{ if .Loop.From }}rework {{ .Loop.Round }} {{ .Loop.Outcome.feedback }}{{ else }}fresh {{ .Input }}{{ end }}`,
		`{{ if eq .Loop.From "qa" }}{{ .Loop.Outcome.feedback }}{{ else }}fresh{{ end }}`,
		`{{ if eq .Loop.From "qa" }}{{ index .Loop.Outcome "feedback" }}{{ else }}fresh{{ end }}`,
	}
	for _, prompt := range guardedPrompts {
		t.Run("guarded", func(t *testing.T) {
			yaml := "name: loop-guard\nsteps:\n" +
				"  - id: implement\n    prompt: " + fmt.Sprintf("%q", prompt) + "\n" +
				"  - id: qa\n    prompt: QA\n" +
				indentLines(routeTestOutputBlock, "    ") + "\n" +
				indentLines(routeBlock(routeEntry("verdict: changes_requested", "implement", "2")), "    ") + "\n"
			if err := validateFlowYAML(yaml); err != nil {
				t.Fatalf("guarded validate failed: %v", err)
			}
		})
	}

	t.Run("invalid loop index forms fail validation", func(t *testing.T) {
		for _, prompt := range []string{
			`{{ if .Loop.From }}{{ index .Loop.Outcome.feedback 0 }}{{ end }}`,
			`{{ if .Loop.From }}{{ index .Loop.From "x" }}{{ end }}`,
		} {
			yaml := "name: loop-invalid-index\nsteps:\n" +
				"  - id: implement\n    prompt: " + fmt.Sprintf("%q", prompt) + "\n" +
				"  - id: qa\n    prompt: QA\n" +
				indentLines(routeTestOutputBlock, "    ") + "\n" +
				indentLines(routeBlock(routeEntry("verdict: changes_requested", "implement", "2")), "    ") + "\n"
			err := validateFlowYAML(yaml)
			if err == nil {
				t.Fatalf("expected validation error for %s", prompt)
			}
			if !strings.Contains(err.Error(), "invalid use of .Loop") {
				t.Errorf("error = %q, want invalid use of .Loop", err)
			}
		}
	})

	t.Run("unguarded access fails safely", func(t *testing.T) {
		yaml := "name: loop-unguarded\nsteps:\n" +
			"  - id: implement\n    prompt: 'Rework: {{ .Loop.Outcome.feedback }}'\n" +
			"  - id: qa\n    prompt: QA\n" +
			indentLines(routeTestOutputBlock, "    ") + "\n" +
			indentLines(routeBlock(routeEntry("verdict: changes_requested", "implement", "2")), "    ") + "\n"
		err := validateFlowYAML(yaml)
		if err == nil {
			t.Fatal("expected unguarded loop access to fail validation")
		}
		if !strings.Contains(err.Error(), `step #1 "implement"`) || !strings.Contains(err.Error(), "failed to render prompt") {
			t.Errorf("unexpected error: %v", err)
		}
	})
}

func TestValidateLoopKeepsStepsJSONRegression(t *testing.T) {
	yaml := "name: loop-steps-regression\nsteps:\n" +
		"  - id: implement\n    prompt: 'Implement {{ .Input }}'\n" +
		"  - id: qa\n    prompt: 'QA {{ .Steps.implement.Output }}'\n" +
		indentLines(routeTestOutputBlock, "    ") + "\n" +
		indentLines(routeBlock(routeEntry("verdict: changes_requested", "implement", "1")), "    ") + "\n" +
		"  - id: report\n    prompt: 'verdict={{ .Steps.qa.JSON.verdict }} feedback={{ .Steps.qa.JSON.feedback }}'\n"
	if err := validateFlowYAML(yaml); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}
