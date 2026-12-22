package outputjson

import "testing"

func TestEqualNumbersExact(t *testing.T) {
	cases := []struct {
		name string
		a, b Number
		want bool
	}{
		{"integer and decimal", "1", "1.0", true},
		{"integer and exponent", "1", "1e0", true},
		{"decimal and exponent", "1.0", "1e0", true},
		{"zero and negative zero", "0", "-0", true},
		{"zero and decimal zero", "0", "0.000", true},
		{"zero and negative decimal zero", "-0.0", "0", true},
		{"hundred and exponent", "100", "1e2", true},
		{"exponent plus sign", "1e+2", "100", true},
		{"uppercase exponent", "1E2", "100", true},
		{"fraction and negative exponent", "0.1", "1e-1", true},
		{"fraction trailing zeros", "1.500", "1.5", true},
		{"big equivalent", "123456789012345678901234567890", "123456789012345678901234567890.0", true},
		{"big differing last digit", "123456789012345678901234567890", "123456789012345678901234567891", false},
		{"float64 precision boundary", "9007199254740992", "9007199254740993", false},
		{"huge equivalent exponents", "1e1000000000", "10e999999999", true},
		{"huge differing exponents", "1e100000000000000000000000001", "1e100000000000000000000000002", false},
		{"negative equal", "-1", "-1.0", true},
		{"negative unequal", "-1", "1", false},
		{"ten vs one", "10", "1", false},
		{"invalid left", "not-a-number", "1", false},
		{"invalid right", "1", "0x10", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := EqualNumbers(tc.a, tc.b); got != tc.want {
				t.Errorf("EqualNumbers(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
			}
		})
	}
}

func TestNumberLiteralValidation(t *testing.T) {
	valid := []string{
		"0", "-0", "1", "-1", "1.0", "1e0", "1E+2", "0.5", "123",
		"1e1000000000", "123456789012345678901234567890",
	}
	for _, lit := range valid {
		if !ValidNumberLiteral(lit) {
			t.Errorf("ValidNumberLiteral(%q) = false, want true", lit)
		}
	}
	invalid := []string{
		"", "+1", "01", "00", ".5", "1.", "1e", "1e+", "NaN", "Infinity",
		"-Infinity", "0x10", "1_000", "1.2.3", "1e1e1", "--1", " 1", "1 ",
		"1e+-1", "1e-", "abc", "0b10", "0o10",
	}
	for _, lit := range invalid {
		if ValidNumberLiteral(lit) {
			t.Errorf("ValidNumberLiteral(%q) = true, want false", lit)
		}
		if IsIntegerNumberLiteral(lit) {
			t.Errorf("IsIntegerNumberLiteral(%q) = true, want false", lit)
		}
	}
}

func TestNumberLiteralIntegerCheck(t *testing.T) {
	integer := []string{"0", "-0", "1", "-1", "1.0", "1e0", "150e-1", "100e-2", "1e1000000000"}
	for _, lit := range integer {
		if !IsIntegerNumberLiteral(lit) {
			t.Errorf("IsIntegerNumberLiteral(%q) = false, want true", lit)
		}
	}
	nonInteger := []string{"1.5", "1e-1", "0.1", "-1.5", "150e-2", "1e-1000000000"}
	for _, lit := range nonInteger {
		if IsIntegerNumberLiteral(lit) {
			t.Errorf("IsIntegerNumberLiteral(%q) = true, want false", lit)
		}
	}
}
