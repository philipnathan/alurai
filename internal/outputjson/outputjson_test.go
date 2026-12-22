package outputjson

import (
	"errors"
	"strings"
	"testing"
)

func qaSchema() *Schema {
	return NewSchema(map[string]Property{
		"verdict":  {Type: TypeString, Enum: []string{"pass", "changes_requested"}},
		"feedback": {Type: TypeString},
		"count":    {Type: TypeInteger},
		"score":    {Type: TypeNumber},
		"ok":       {Type: TypeBoolean},
		"note":     {Type: TypeString},
	}, []string{"verdict", "feedback", "count", "score", "ok"})
}

func TestValidateValidOutputs(t *testing.T) {
	s := qaSchema()
	tests := []struct {
		name   string
		output string
		note   bool
	}{
		{"all required", `{"verdict":"pass","feedback":"ok","count":2,"score":1.5,"ok":true}`, false},
		{"with optional", `{"verdict":"pass","feedback":"ok","count":2,"score":1.5,"ok":true,"note":"catatan"}`, true},
		{"surrounding whitespace", " \n\t {\"verdict\":\"changes_requested\",\"feedback\":\"\",\"count\":0,\"score\":0,\"ok\":false} \n", false},
		{"zero and empty values present", `{"verdict":"pass","feedback":"","count":0,"score":0,"ok":false}`, false},
		{"big literal preserved", `{"verdict":"pass","feedback":"ok","count":123456789012345678901234567890,"score":1e999,"ok":true}`, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			values, err := s.Validate(tc.output)
			if err != nil {
				t.Fatalf("Validate: %v", err)
			}
			if len(values) != 5 {
				t.Fatalf("values = %#v, want 5 required fields", values)
			}
			for _, required := range []string{"verdict", "feedback", "count", "score", "ok"} {
				if _, ok := values[required]; !ok {
					t.Errorf("missing required field %q in %#v", required, values)
				}
			}
			if _, ok := values["note"]; ok {
				t.Errorf("optional field must not be exposed: %#v", values)
			}
			if tc.name == "big literal preserved" {
				if got, want := values["count"], Number("123456789012345678901234567890"); got != want {
					t.Errorf("count = %#v (%T), want Number(%q)", got, got, want)
				}
				if got, want := values["score"], Number("1e999"); got != want {
					t.Errorf("score = %#v (%T), want Number(%q)", got, got, want)
				}
			}
		})
	}
}

func TestValidateRequiredEmpty(t *testing.T) {
	s := NewSchema(map[string]Property{"note": {Type: TypeString}}, nil)
	values, err := s.Validate(`{}`)
	if err != nil {
		t.Fatalf("Validate empty object: %v", err)
	}
	if values == nil || len(values) != 0 {
		t.Errorf("values = %#v, want non-nil empty map", values)
	}
	sample := s.Sample()
	if sample == nil || len(sample) != 0 {
		t.Errorf("Sample = %#v, want non-nil empty map", sample)
	}
}

func TestValidateSyntaxAndParsing(t *testing.T) {
	s := qaSchema()
	cases := []struct {
		name   string
		output string
		kind   Kind
	}{
		{"empty", "", KindEmpty},
		{"whitespace", " \n\t ", KindEmpty},
		{"prose before", `Here is the answer: {"verdict":"pass","feedback":"ok","count":1,"score":1,"ok":true}`, KindSyntax},
		{"prose after", `{"verdict":"pass","feedback":"ok","count":1,"score":1,"ok":true} done`, KindTrailing},
		{"code fence", "```json\n{\"verdict\":\"pass\",\"feedback\":\"ok\",\"count\":1,\"score\":1,\"ok\":true}\n```", KindSyntax},
		{"two objects", `{"verdict":"pass","feedback":"ok","count":1,"score":1,"ok":true}{"x":1}`, KindTrailing},
		{"broken json", `{"verdict":"pass","feedback":`, KindSyntax},
		{"root array", `[{"verdict":"pass"}]`, KindNotObject},
		{"root string", `"hello"`, KindNotObject},
		{"root number", `1`, KindNotObject},
		{"root bool", `true`, KindNotObject},
		{"root null", `null`, KindNotObject},
		{"unquoted key", `{verdict:"pass"}`, KindSyntax},
		{"nested value for primitive", `{"verdict":{"a":"pass"},"feedback":"ok","count":1,"score":1,"ok":true}`, KindTypeMismatch},
		{"array value for primitive", `{"verdict":["pass"],"feedback":"ok","count":1,"score":1,"ok":true}`, KindTypeMismatch},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := s.Validate(tc.output)
			if err == nil {
				t.Fatal("expected error")
			}
			var oe *Error
			if !errors.As(err, &oe) {
				t.Fatalf("error type = %T (%v), want *outputjson.Error", err, err)
			}
			if oe.Kind != tc.kind {
				t.Errorf("Kind = %q, want %q (error: %v)", oe.Kind, tc.kind, err)
			}
			if tc.kind == KindNotObject || tc.kind == KindSyntax || tc.kind == KindTrailing || tc.kind == KindEmpty {
				if !oe.AtRoot {
					t.Errorf("root parse error must be at root: %v", err)
				}
			}
		})
	}
}

func TestValidateRuntimeSchemaViolations(t *testing.T) {
	s := qaSchema()
	cases := []struct {
		name     string
		output   string
		wantPath string // "" for root, otherwise field
		kind     Kind
	}{
		{"missing required", `{"feedback":"ok","count":1,"score":1,"ok":true}`, "MISSING:verdict", KindMissingRequired},
		{"missing required feedback", `{"verdict":"pass","count":1,"score":1,"ok":true}`, "MISSING:feedback", KindMissingRequired},
		{"unknown field", `{"verdict":"pass","feedback":"ok","count":1,"score":1,"ok":true,"x_sentinel_unknown_field_4b2e":"SENTINEL_VALUE_9f3c7a"}`, "", KindUnexpectedField},
		{"dedup unknown before required", `{"x_sentinel_unknown_field_4b2e":1,"verdict":"pass"}`, "", KindUnexpectedField},
		{"string for integer", `{"verdict":"pass","feedback":"ok","count":"1","score":1,"ok":true}`, "count", KindTypeMismatch},
		{"fraction for integer", `{"verdict":"pass","feedback":"ok","count":1.5,"score":1,"ok":true}`, "count", KindTypeMismatch},
		{"null for integer", `{"verdict":"pass","feedback":"ok","count":null,"score":1,"ok":true}`, "count", KindTypeMismatch},
		{"string for number", `{"verdict":"pass","feedback":"ok","count":1,"score":"1.5","ok":true}`, "score", KindTypeMismatch},
		{"bool for number", `{"verdict":"pass","feedback":"ok","count":1,"score":true,"ok":true}`, "score", KindTypeMismatch},
		{"number for boolean", `{"verdict":"pass","feedback":"ok","count":1,"score":1,"ok":1}`, "ok", KindTypeMismatch},
		{"string for boolean", `{"verdict":"pass","feedback":"ok","count":1,"score":1,"ok":"true"}`, "ok", KindTypeMismatch},
		{"number for string", `{"verdict":"pass","feedback":1,"count":1,"score":1,"ok":true}`, "feedback", KindTypeMismatch},
		{"null for string", `{"verdict":"pass","feedback":null,"count":1,"score":1,"ok":true}`, "feedback", KindTypeMismatch},
		{"nested object for string", `{"verdict":"pass","feedback":{"x":1},"count":1,"score":1,"ok":true}`, "feedback", KindTypeMismatch},
		{"array for string", `{"verdict":"pass","feedback":["x"],"count":1,"score":1,"ok":true}`, "feedback", KindTypeMismatch},
		{"invalid enum", `{"verdict":"maybe","feedback":"ok","count":1,"score":1,"ok":true}`, "verdict", KindEnumMismatch},
		{"enum wrong case", `{"verdict":"PASS","feedback":"ok","count":1,"score":1,"ok":true}`, "verdict", KindEnumMismatch},
		{"optional wrong type", `{"verdict":"pass","feedback":"ok","count":1,"score":1,"ok":true,"note":123}`, "note", KindTypeMismatch},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := s.Validate(tc.output)
			if err == nil {
				t.Fatal("expected error")
			}
			var oe *Error
			if !errors.As(err, &oe) {
				t.Fatalf("error type = %T (%v)", err, err)
			}
			if oe.Kind != tc.kind {
				t.Errorf("Kind = %q, want %q (%v)", oe.Kind, tc.kind, err)
			}
			if strings.HasPrefix(tc.wantPath, "MISSING:") {
				want := strings.TrimPrefix(tc.wantPath, "MISSING:")
				if oe.Missing != want {
					t.Errorf("Missing = %q, want %q", oe.Missing, want)
				}
				return
			}
			if tc.wantPath == "" {
				if !oe.AtRoot {
					t.Errorf("error must be at root: %v", err)
				}
			} else {
				if oe.AtRoot || oe.Field != tc.wantPath {
					t.Errorf("path = root=%v field=%q, want field %q", oe.AtRoot, oe.Field, tc.wantPath)
				}
			}
		})
	}
}

func TestValidateIntegerAndNumber(t *testing.T) {
	s := NewSchema(map[string]Property{
		"int": {Type: TypeInteger},
		"num": {Type: TypeNumber},
	}, []string{"int", "num"})

	validInts := []string{
		"1", "-2", "0", "-0", "1.0", "1.00", "1e0", "150e-1", "100e-2",
		"1.2e1", "123456789012345678901234567890", "1e999999", "1e100000000",
		"1e999999999999999999999999", "0e-999999", "0.000000e-50",
	}
	for _, lit := range validInts {
		t.Run("valid int "+lit, func(t *testing.T) {
			out := `{"int":` + lit + `,"num":1}`
			values, err := s.Validate(out)
			if err != nil {
				t.Fatalf("Validate(%s): %v", out, err)
			}
			if values["int"] != Number(lit) {
				t.Errorf("int = %#v, want Number(%q)", values["int"], lit)
			}
		})
	}

	invalidInts := []string{`1.5`, `1e-1`, `1e-2`, `1e-999999999999999999999999`, `10e-2`, `"1"`, `true`, `null`, `[1]`, `{"a":1}`}
	for _, lit := range invalidInts {
		t.Run("invalid int "+lit, func(t *testing.T) {
			_, err := s.Validate(`{"int":` + lit + `,"num":1}`)
			if err == nil {
				t.Fatalf("expected error for %s", lit)
			}
			if strings.Contains(err.Error(), "SENTINEL") {
				t.Errorf("unexpected sentinel in error: %v", err)
			}
		})
	}

	validNums := []string{"1", "1.5", "-2e3", "1e999999", "123456789012345678901234567890.5"}
	for _, lit := range validNums {
		t.Run("valid number "+lit, func(t *testing.T) {
			values, err := s.Validate(`{"int":1,"num":` + lit + `}`)
			if err != nil {
				t.Fatalf("Validate: %v", err)
			}
			if values["num"] != Number(lit) {
				t.Errorf("num = %#v, want Number(%q)", values["num"], lit)
			}
		})
	}
}

func TestValidateStrictWhitespaceUTF8AndSurrogates(t *testing.T) {
	s := qaSchema()
	valid := `{"verdict":"pass","feedback":"ok","count":1,"score":1,"ok":true}`

	invalid := []struct {
		name   string
		output string
	}{
		{"nbsp leading", "\u00a0" + valid + "\u00a0"},
		{"invalid utf8 in string", "{\"verdict\":\"pass\",\"feedback\":\"\xff\",\"count\":1,\"score\":1,\"ok\":true}"},
		{"unpaired high surrogate", `{"verdict":"pass","feedback":"\ud800","count":1,"score":1,"ok":true}`},
		{"unpaired low surrogate", `{"verdict":"pass","feedback":"\udc00","count":1,"score":1,"ok":true}`},
		{"high surrogate followed by non-low", `{"verdict":"pass","feedback":"\ud83d\u0041","count":1,"score":1,"ok":true}`},
		{"escaped backslash then surrogate", `{"verdict":"pass","feedback":"\\\ud800","count":1,"score":1,"ok":true}`},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			_, err := s.Validate(tc.output)
			if err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
			var oe *Error
			if !errors.As(err, &oe) || oe.Kind != KindSyntax || !oe.AtRoot {
				t.Fatalf("error = %v, want root syntax error", err)
			}
		})
	}

	// A properly paired surrogate and JSON-whitespace-only trimming stay valid.
	paired := `{"verdict":"pass","feedback":"\ud83d\ude00","count":1,"score":1,"ok":true}`
	values, err := s.Validate("\t\r\n " + paired + " \n")
	if err != nil {
		t.Fatalf("paired surrogate should be valid: %v", err)
	}
	if values["feedback"] != "😀" {
		t.Errorf("feedback = %q, want emoji", values["feedback"])
	}
}

func TestValidateDuplicateKeys(t *testing.T) {
	s := qaSchema()
	cases := []struct {
		name   string
		output string
	}{
		{"exact duplicate", `{"verdict":"pass","verdict":"changes_requested","feedback":"ok","count":1,"score":1,"ok":true}`},
		{"escaped equivalent", `{"\u0076erdict":"pass","verdict":"pass","feedback":"ok","count":1,"score":1,"ok":true}`},
		{"duplicate optional", `{"verdict":"pass","feedback":"ok","count":1,"score":1,"ok":true,"note":"a","note":"b"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := s.Validate(tc.output)
			if err == nil {
				t.Fatal("expected duplicate key error")
			}
			var oe *Error
			if !errors.As(err, &oe) || oe.Kind != KindDuplicateKey {
				t.Fatalf("error = %v, want duplicate key kind", err)
			}
			for _, sentinel := range []string{"verdict", "note", "x_sentinel_unknown_field_4b2e", "SENTINEL"} {
				if strings.Contains(err.Error(), sentinel) {
					t.Errorf("duplicate key error leaks %q: %v", sentinel, err)
				}
			}
		})
	}
}

func TestErrorPrivacyAndLogMessage(t *testing.T) {
	s := qaSchema()
	const (
		valueSentinel   = "SENTINEL_VALUE_9f3c7a"
		foreignSentinel = "x_sentinel_unknown_field_4b2e"
		snippetSentinel = "SENTINEL_SNIPPET_7d1a"
	)
	inputs := []string{
		`{"verdict":"pass","feedback":"` + valueSentinel + `","count":"` + valueSentinel + `","score":1,"ok":true}`,
		`{"verdict":"pass","feedback":"ok","count":1,"score":1,"ok":true,"` + foreignSentinel + `":"` + valueSentinel + `"}`,
		`{"verdict":"pass","feedback":"ok","count":1,"score":1,"ok":true,"` + foreignSentinel + `":1, "broken": ` + snippetSentinel,
		`{"verdict":"` + valueSentinel + `","feedback":"ok","count":1,"score":1,"ok":true}`,
		`{"broken` + snippetSentinel,
	}
	for i, in := range inputs {
		err1 := func() error { _, err := s.Validate(in); return err }()
		err2 := func() error { _, err := s.Validate(in); return err }()
		if err1 == nil {
			t.Fatalf("case %d: expected error", i)
		}
		if err1.Error() != err2.Error() {
			t.Errorf("case %d: nondeterministic error: %q vs %q", i, err1.Error(), err2.Error())
		}
		var oe *Error
		if errors.As(err1, &oe) {
			if oe.LogMessage() != err1.Error() {
				t.Errorf("case %d: LogMessage = %q, Error = %q", i, oe.LogMessage(), err1.Error())
			}
		}
		for _, secret := range []string{valueSentinel, foreignSentinel, snippetSentinel} {
			if strings.Contains(err1.Error(), secret) {
				t.Errorf("case %d: error leaks %q: %v", i, secret, err1)
			}
		}
		if !strings.Contains(err1.Error(), "invalid JSON output") {
			t.Errorf("case %d: error missing stable prefix: %v", i, err1)
		}
	}
}

func TestSample(t *testing.T) {
	s := NewSchema(map[string]Property{
		"verdict": {Type: TypeString, Enum: []string{"pass", "changes_requested"}},
		"plain":   {Type: TypeString},
		"score":   {Type: TypeNumber},
		"count":   {Type: TypeInteger},
		"ok":      {Type: TypeBoolean},
		"note":    {Type: TypeString},
	}, []string{"verdict", "plain", "score", "count", "ok"})
	sample := s.Sample()
	if len(sample) != 5 {
		t.Fatalf("Sample = %#v, want 5 required fields", sample)
	}
	if sample["verdict"] != "pass" {
		t.Errorf("enum sample = %#v, want pass (first enum value)", sample["verdict"])
	}
	if sample["plain"] != "x" {
		t.Errorf("string sample = %#v, want x", sample["plain"])
	}
	if sample["score"] != Number("0") || sample["count"] != Number("0") {
		t.Errorf("number/integer samples = %#v/%#v, want Number(0)", sample["score"], sample["count"])
	}
	if sample["ok"] != false {
		t.Errorf("boolean sample = %#v, want false", sample["ok"])
	}
	if _, ok := sample["note"]; ok {
		t.Errorf("optional field must not be sampled: %#v", sample)
	}
	for i := 0; i < 3; i++ {
		again := s.Sample()
		for k, v := range sample {
			if again[k] != v {
				t.Errorf("Sample not deterministic for %q: %#v vs %#v", k, v, again[k])
			}
		}
		if len(again) != len(sample) {
			t.Errorf("Sample length changed")
		}
	}
}

func TestSchemaCopyIsolation(t *testing.T) {
	props := map[string]Property{
		"verdict": {Type: TypeString, Enum: []string{"pass"}},
	}
	req := []string{"verdict"}
	s := NewSchema(props, req)
	props["verdict"] = Property{Type: TypeBoolean}
	props["extra"] = Property{Type: TypeString}
	req[0] = "extra"

	values, err := s.Validate(`{"verdict":"pass"}`)
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if len(values) != 1 || values["verdict"] != "pass" {
		t.Errorf("values = %#v", values)
	}
	fields := s.RequiredFields()
	if len(fields) != 1 || fields[0] != "verdict" {
		t.Errorf("RequiredFields = %v", fields)
	}
	fields[0] = "mutated"
	if got := s.RequiredFields(); got[0] != "verdict" {
		t.Errorf("RequiredFields returned aliased slice: %v", got)
	}
}

func TestIsValidFieldName(t *testing.T) {
	valid := []string{"verdict", "verdict-code", "a", "field with spaces", strings.Repeat("a", 256)}
	for _, name := range valid {
		if !IsValidFieldName(name) {
			t.Errorf("IsValidFieldName(%q) = false, want true", name)
		}
	}
	invalid := []string{"", "   ", "a\nb", "a\tb", "a\x00b", "a\x1bb", "a\u2028b", "a\u2029b", "a\u200bb", "a\u202eb", strings.Repeat("a", 257)}
	for _, name := range invalid {
		if IsValidFieldName(name) {
			t.Errorf("IsValidFieldName(%q) = true, want false", name)
		}
	}
}
