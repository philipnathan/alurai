package outputjson

// Number is a validated JSON number literal preserved verbatim. It is a
// string-based type with no conversion methods that return errors, so template
// execution errors can never echo the literal through strconv diagnostics.
type Number string

// String returns the original JSON number literal.
func (n Number) String() string { return string(n) }
