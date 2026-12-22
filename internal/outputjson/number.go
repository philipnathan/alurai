package outputjson

import (
	"strconv"
	"strings"
)

// Number is a validated JSON number literal preserved verbatim. It is a
// string-based type with no conversion methods that return errors, so template
// execution errors can never echo the literal through strconv diagnostics.
type Number string

// String returns the original JSON number literal.
func (n Number) String() string { return string(n) }

// decimalValue is the normalized lexical form of a decimal number literal:
// sign, significant digits without leading/trailing zeros, and a signed
// decimal exponent. Zero is always positive with digits "0" and exponent "0".
type decimalValue struct {
	neg       bool
	digits    string
	expNeg    bool
	expDigits string
}

// ValidNumberLiteral reports whether lit is a decimal number literal accepted
// by route conditions. It accepts the JSON number grammar (optional minus,
// integer part, optional fraction, optional exponent) and rejects non-decimal
// forms such as hex, underscores, NaN, infinity, and leading plus signs.
func ValidNumberLiteral(lit string) bool {
	_, ok := parseDecimalLiteral(lit)
	return ok
}

// IsIntegerNumberLiteral reports whether lit is a valid decimal number literal
// that represents a mathematical integer (for example 1, 1.0, 1e0, 150e-1).
func IsIntegerNumberLiteral(lit string) bool {
	v, ok := parseDecimalLiteral(lit)
	if !ok {
		return false
	}
	if v.digits == "0" {
		return true
	}
	return !v.expNeg
}

// EqualNumbers reports whether two validated number literals represent the
// same mathematical value. Comparison is exact and lexical: no conversion to
// float64, int64, big.Rat, or big.Int is performed, and the cost is
// proportional to the literal length rather than the exponent value.
func EqualNumbers(a, b Number) bool {
	va, ok := parseDecimalLiteral(string(a))
	if !ok {
		return false
	}
	vb, ok := parseDecimalLiteral(string(b))
	if !ok {
		return false
	}
	return va.neg == vb.neg &&
		va.digits == vb.digits &&
		va.expNeg == vb.expNeg &&
		va.expDigits == vb.expDigits
}

func parseDecimalLiteral(lit string) (decimalValue, bool) {
	if lit == "" {
		return decimalValue{}, false
	}
	s := lit
	neg := false
	if s[0] == '-' {
		neg = true
		s = s[1:]
	} else if s[0] == '+' {
		return decimalValue{}, false
	}
	if s == "" {
		return decimalValue{}, false
	}

	// Split optional exponent.
	expNeg := false
	expDigits := "0"
	if idx := strings.IndexAny(s, "eE"); idx >= 0 {
		mantissa := s[:idx]
		expPart := s[idx+1:]
		if strings.IndexAny(expPart, "eE") >= 0 {
			return decimalValue{}, false
		}
		s = mantissa
		if expPart == "" {
			return decimalValue{}, false
		}
		if expPart[0] == '+' {
			expPart = expPart[1:]
		} else if expPart[0] == '-' {
			expNeg = true
			expPart = expPart[1:]
		}
		if expPart == "" {
			return decimalValue{}, false
		}
		for i := 0; i < len(expPart); i++ {
			if expPart[i] < '0' || expPart[i] > '9' {
				return decimalValue{}, false
			}
		}
		expPart = strings.TrimLeft(expPart, "0")
		if expPart == "" {
			expNeg = false
			expDigits = "0"
		} else {
			expDigits = expPart
		}
	}

	// Split optional fraction and validate the integer part.
	intPart := s
	fracPart := ""
	if dot := strings.IndexByte(s, '.'); dot >= 0 {
		intPart = s[:dot]
		fracPart = s[dot+1:]
		if fracPart == "" {
			return decimalValue{}, false
		}
		for i := 0; i < len(fracPart); i++ {
			if fracPart[i] < '0' || fracPart[i] > '9' {
				return decimalValue{}, false
			}
		}
	}
	if intPart == "" {
		return decimalValue{}, false
	}
	if len(intPart) > 1 && intPart[0] == '0' {
		return decimalValue{}, false
	}
	for i := 0; i < len(intPart); i++ {
		if intPart[i] < '0' || intPart[i] > '9' {
			return decimalValue{}, false
		}
	}

	allDigits := intPart + fracPart
	digits := strings.TrimLeft(allDigits, "0")
	if digits == "" {
		return decimalValue{neg: false, digits: "0", expNeg: false, expDigits: "0"}, true
	}
	trailingZeros := 0
	for len(digits) > 0 && digits[len(digits)-1] == '0' {
		digits = digits[:len(digits)-1]
		trailingZeros++
	}

	delta := int64(trailingZeros - len(fracPart))
	expNeg, expDigits = addExpDelta(expNeg, expDigits, delta)
	return decimalValue{neg: neg, digits: digits, expNeg: expNeg, expDigits: expDigits}, true
}

// addExpDelta adds a small signed offset (bounded by the literal length) to a
// signed decimal exponent represented as sign plus magnitude digits.
func addExpDelta(neg bool, digits string, delta int64) (bool, string) {
	if delta == 0 {
		return neg, digits
	}
	dNeg := delta < 0
	var mag uint64
	if dNeg {
		mag = uint64(-(delta + 1)) + 1
	} else {
		mag = uint64(delta)
	}
	dDigits := strconv.FormatUint(mag, 10)

	if neg == dNeg {
		return normalizeExp(neg, addDecimalStrings(digits, dDigits))
	}
	cmp := compareDecimalStrings(digits, dDigits)
	switch {
	case cmp == 0:
		return false, "0"
	case cmp > 0:
		return normalizeExp(neg, subDecimalStrings(digits, dDigits))
	default:
		return normalizeExp(dNeg, subDecimalStrings(dDigits, digits))
	}
}

func normalizeExp(neg bool, digits string) (bool, string) {
	digits = strings.TrimLeft(digits, "0")
	if digits == "" {
		return false, "0"
	}
	return neg, digits
}

func compareDecimalStrings(a, b string) int {
	if len(a) != len(b) {
		if len(a) < len(b) {
			return -1
		}
		return 1
	}
	if a == b {
		return 0
	}
	if a < b {
		return -1
	}
	return 1
}

func addDecimalStrings(a, b string) string {
	if len(a) < len(b) {
		a, b = b, a
	}
	out := make([]byte, len(a)+1)
	carry := 0
	ia := len(a) - 1
	ib := len(b) - 1
	for i := len(out) - 1; i >= 0; i-- {
		sum := carry
		if ia >= 0 {
			sum += int(a[ia] - '0')
			ia--
		}
		if ib >= 0 {
			sum += int(b[ib] - '0')
			ib--
		}
		out[i] = byte('0' + sum%10)
		carry = sum / 10
	}
	return string(out)
}

// subDecimalStrings returns a-b for normalized non-negative decimal strings
// with a >= b.
func subDecimalStrings(a, b string) string {
	out := make([]byte, len(a))
	borrow := 0
	ia := len(a) - 1
	ib := len(b) - 1
	for i := len(out) - 1; i >= 0; i-- {
		diff := int(a[ia]-'0') - borrow
		ia--
		if ib >= 0 {
			diff -= int(b[ib] - '0')
			ib--
		}
		if diff < 0 {
			diff += 10
			borrow = 1
		} else {
			borrow = 0
		}
		out[i] = byte('0' + diff)
	}
	return string(out)
}
