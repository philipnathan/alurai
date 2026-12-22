// Package outputjson parses and validates agent output against the small,
// deterministic JSON schema subset supported by Alurai.
//
// The package is pure: it does not touch the filesystem, network, templates,
// or the flow package. Errors returned by Validate are safe to expose in logs
// and reports: they contain only a schema path (or "root") and a fixed reason,
// never raw model output, field values, snippets, or undeclared field names.
package outputjson

import (
	"fmt"
	"strings"
)

// FieldType is a supported primitive JSON property type.
type FieldType string

const (
	TypeString  FieldType = "string"
	TypeNumber  FieldType = "number"
	TypeInteger FieldType = "integer"
	TypeBoolean FieldType = "boolean"
)

// Property describes one declared field of an output schema.
type Property struct {
	Type FieldType
	Enum []string // only valid for TypeString; empty means unconstrained
}

// Kind classifies a validation failure without carrying model data.
type Kind string

const (
	KindEmpty           Kind = "empty"
	KindSyntax          Kind = "syntax"
	KindNotObject       Kind = "not_object"
	KindTrailing        Kind = "trailing"
	KindDuplicateKey    Kind = "duplicate_key"
	KindUnexpectedField Kind = "unexpected_field"
	KindMissingRequired Kind = "missing_required"
	KindTypeMismatch    Kind = "type_mismatch"
	KindEnumMismatch    Kind = "enum_mismatch"
)

// Error is a safe validation error. It identifies the schema path (root or a
// declared field name) and a fixed reason.
type Error struct {
	Kind     Kind
	AtRoot   bool
	Field    string    // declared schema field name when AtRoot is false
	Missing  string    // declared required field name for KindMissingRequired
	Expected FieldType // expected type for KindTypeMismatch
}

var _ error = (*Error)(nil)

// Error implements error. The message never contains output content.
func (e *Error) Error() string {
	reason := e.reason()
	if e.Kind == KindMissingRequired {
		return fmt.Sprintf("invalid JSON output: missing required field %q", e.Missing)
	}
	if e.AtRoot {
		return "invalid JSON output at root: " + reason
	}
	return fmt.Sprintf("invalid JSON output at field %q: %s", e.Field, reason)
}

// LogMessage returns the same safe message as Error.
func (e *Error) LogMessage() string { return e.Error() }

func (e *Error) reason() string {
	switch e.Kind {
	case KindEmpty:
		return "output is empty"
	case KindSyntax:
		return "invalid JSON syntax"
	case KindNotObject:
		return "expected a single JSON object"
	case KindTrailing:
		return "unexpected trailing content after JSON object"
	case KindDuplicateKey:
		return "duplicate field in JSON object"
	case KindUnexpectedField:
		return "JSON object contains a field not declared by the output schema"
	case KindMissingRequired:
		return "missing required field"
	case KindTypeMismatch:
		return "expected type " + string(e.Expected)
	case KindEnumMismatch:
		return "value is not one of the declared enum values"
	default:
		return "output does not satisfy the schema"
	}
}

func rootError(kind Kind) *Error {
	return &Error{Kind: kind, AtRoot: true}
}

func fieldError(field string, kind Kind, expected FieldType) *Error {
	return &Error{Kind: kind, Field: field, Expected: expected}
}

// isSafeDeclaredFieldName reports whether name is acceptable as a schema field
// name: non-empty, valid UTF-8, not whitespace-only, bounded in length, and
// without control, format, or line/paragraph separator characters.
func isSafeDeclaredFieldName(name string) bool {
	if name == "" || len(name) > 256 || strings.TrimSpace(name) == "" {
		return false
	}
	for _, r := range name {
		if r == '\uFFFD' {
			// Invalid UTF-8 bytes decode to RuneError; reject them.
			return false
		}
		if r <= 0x1f || (r >= 0x7f && r <= 0x9f) {
			return false
		}
		if r == '\u2028' || r == '\u2029' || r == '\u200b' || r == '\ufeff' {
			return false
		}
		// Unicode format characters (bidirectional controls, zero-width, etc.)
		// and other non-printing separators are not allowed in field names.
		if isFormatOrSeparator(r) {
			return false
		}
	}
	return true
}

// IsValidFieldName reports whether name is a valid declared schema field name.
func IsValidFieldName(name string) bool { return isSafeDeclaredFieldName(name) }
