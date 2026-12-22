package outputjson

import (
	"encoding/json"
	"io"
	"strings"
	"unicode/utf8"
)

// Validate parses output as exactly one JSON object and validates it against
// the schema. Leading and trailing whitespace around the object is allowed;
// prose, markdown fences, trailing content, duplicate keys, undeclared fields,
// missing required fields, type mismatches, and enum violations are rejected
// with a safe *Error.
//
// The returned map contains only the validated required fields. Optional
// fields are validated when present but never exposed here.
func (s *Schema) Validate(output string) (map[string]any, error) {
	if s == nil {
		return nil, rootError(KindSyntax)
	}

	trimmed := trimJSONWhitespace(output)
	if trimmed == "" {
		return nil, rootError(KindEmpty)
	}
	if !utf8.ValidString(trimmed) || hasUnpairedSurrogate(trimmed) {
		return nil, rootError(KindSyntax)
	}

	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()

	tok, err := dec.Token()
	if err != nil {
		return nil, rootError(KindSyntax)
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return nil, rootError(KindNotObject)
	}

	values := make(map[string]any, len(s.required))
	seen := make(map[string]bool)

	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return nil, rootError(KindSyntax)
		}
		key, ok := kt.(string)
		if !ok {
			return nil, rootError(KindSyntax)
		}
		if seen[key] {
			return nil, rootError(KindDuplicateKey)
		}
		seen[key] = true

		vt, err := dec.Token()
		if err != nil {
			return nil, rootError(KindSyntax)
		}

		prop, declared := s.properties[key]
		if !declared {
			return nil, rootError(KindUnexpectedField)
		}
		value, err := validateValue(key, prop, vt)
		if err != nil {
			return nil, err
		}
		if s.requiredSet[key] {
			values[key] = value
		}
	}

	// Consume the closing brace.
	ct, err := dec.Token()
	if err != nil {
		return nil, rootError(KindSyntax)
	}
	if delim, ok := ct.(json.Delim); !ok || delim != '}' {
		return nil, rootError(KindSyntax)
	}

	// Exactly one JSON value is allowed: the next token must be EOF.
	if _, err := dec.Token(); err != io.EOF {
		return nil, rootError(KindTrailing)
	}

	for _, name := range s.required {
		if _, ok := values[name]; !ok {
			return nil, &Error{Kind: KindMissingRequired, Missing: name}
		}
	}
	return values, nil
}

func validateValue(field string, prop Property, tok json.Token) (any, error) {
	switch prop.Type {
	case TypeString:
		v, ok := tok.(string)
		if !ok {
			return nil, fieldError(field, KindTypeMismatch, TypeString)
		}
		if len(prop.Enum) > 0 {
			allowed := false
			for _, candidate := range prop.Enum {
				if v == candidate {
					allowed = true
					break
				}
			}
			if !allowed {
				return nil, fieldError(field, KindEnumMismatch, "")
			}
		}
		return v, nil
	case TypeNumber:
		v, ok := tok.(json.Number)
		if !ok {
			return nil, fieldError(field, KindTypeMismatch, TypeNumber)
		}
		return Number(v), nil
	case TypeInteger:
		v, ok := tok.(json.Number)
		if !ok || !isMathematicalInteger(string(v)) {
			return nil, fieldError(field, KindTypeMismatch, TypeInteger)
		}
		return Number(v), nil
	case TypeBoolean:
		v, ok := tok.(bool)
		if !ok {
			return nil, fieldError(field, KindTypeMismatch, TypeBoolean)
		}
		return v, nil
	default:
		return nil, fieldError(field, KindTypeMismatch, prop.Type)
	}
}

// isMathematicalInteger reports whether a valid JSON number literal represents
// an integer value. It works lexically on the literal: 1.0, 1e0, 150e-1 and
// arbitrarily large integer literals are integers; 1.5 and 1e-1 are not. No
// conversion to float64/int64/big.Int is performed, so precision and large
// exponents are handled without allocation proportional to the exponent.
func isMathematicalInteger(lit string) bool {
	s := lit
	if strings.HasPrefix(s, "-") {
		s = s[1:]
	}

	// Split exponent.
	exp := int64(0)
	if idx := strings.IndexAny(s, "eE"); idx >= 0 {
		mantissa := s[:idx]
		expPart := s[idx+1:]
		s = mantissa
		var expNeg bool
		if strings.HasPrefix(expPart, "+") {
			expPart = expPart[1:]
		} else if strings.HasPrefix(expPart, "-") {
			expNeg = true
			expPart = expPart[1:]
		}
		if expPart == "" {
			return false
		}
		// Saturate the exponent well beyond any possible mantissa length so
		// the comparisons below remain exact without overflow.
		const capValue = int64(1 << 30)
		for i := 0; i < len(expPart); i++ {
			c := expPart[i]
			if c < '0' || c > '9' {
				return false
			}
			if exp < capValue {
				exp = exp*10 + int64(c-'0')
				if exp > capValue {
					exp = capValue
				}
			}
		}
		if expNeg {
			exp = -exp
		}
	}

	// Split fractional part.
	fracLen := int64(0)
	if dot := strings.IndexByte(s, '.'); dot >= 0 {
		frac := s[dot+1:]
		if frac == "" {
			return false
		}
		fracLen = int64(len(frac))
		s = s[:dot] + frac
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	if len(s) == 0 {
		return false
	}

	allZero := true
	for i := 0; i < len(s); i++ {
		if s[i] != '0' {
			allZero = false
			break
		}
	}
	if allZero {
		return true
	}

	// Value = digits * 10^(exp - fracLen). It is an integer when the
	// effective exponent is non-negative or when the digits supply enough
	// trailing zeros to cancel the negative exponent.
	eff := exp - fracLen
	if eff >= 0 {
		return true
	}
	if -eff > int64(len(s)) {
		return false
	}
	trailingZeros := int64(0)
	for i := len(s) - 1; i >= 0 && s[i] == '0'; i-- {
		trailingZeros++
	}
	return trailingZeros >= -eff
}

// trimJSONWhitespace trims only the four whitespace characters allowed by the
// JSON grammar (space, tab, LF, CR). Unicode whitespace such as U+00A0 is not
// JSON whitespace and must not be silently discarded.
func trimJSONWhitespace(s string) string {
	start, end := 0, len(s)
	for start < end && isJSONWhitespace(s[start]) {
		start++
	}
	for end > start && isJSONWhitespace(s[end-1]) {
		end--
	}
	return s[start:end]
}

func isJSONWhitespace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r'
}

// hasUnpairedSurrogate reports whether a JSON string contains an unpaired
// UTF-16 surrogate escape. encoding/json silently replaces such escapes with
// U+FFFD, which would coerce the model value instead of rejecting it.
func hasUnpairedSurrogate(s string) bool {
	inString := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !inString {
			if c == '"' {
				inString = true
			}
			continue
		}
		if c == '"' {
			inString = false
			continue
		}
		if c != '\\' {
			continue
		}
		i++
		if i >= len(s) {
			return false // malformed escape; the JSON decoder rejects it
		}
		if s[i] != 'u' {
			continue
		}
		r, ok := parseHex4(s, i+1)
		if !ok {
			return false // malformed escape; the JSON decoder rejects it
		}
		i += 4
		if r >= 0xD800 && r <= 0xDBFF {
			if i+6 < len(s) && s[i+1] == '\\' && s[i+2] == 'u' {
				if r2, ok := parseHex4(s, i+3); ok && r2 >= 0xDC00 && r2 <= 0xDFFF {
					i += 6
					continue
				}
			}
			return true
		}
		if r >= 0xDC00 && r <= 0xDFFF {
			return true
		}
	}
	return false
}

func parseHex4(s string, start int) (rune, bool) {
	if start < 0 || start+4 > len(s) {
		return 0, false
	}
	var r rune
	for i := start; i < start+4; i++ {
		c := s[i]
		var digit rune
		switch {
		case c >= '0' && c <= '9':
			digit = rune(c - '0')
		case c >= 'a' && c <= 'f':
			digit = rune(c-'a') + 10
		case c >= 'A' && c <= 'F':
			digit = rune(c-'A') + 10
		default:
			return 0, false
		}
		r = r*16 + digit
	}
	return r, true
}
