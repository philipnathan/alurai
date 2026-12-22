package outputjson

// Schema is a compiled output schema. Construct it with NewSchema from an
// already validated configuration.
type Schema struct {
	properties  map[string]Property
	required    []string
	requiredSet map[string]bool
}

// NewSchema builds a Schema from validated property definitions and required
// field names. It copies its inputs so later caller mutation cannot change the
// compiled contract.
func NewSchema(properties map[string]Property, required []string) *Schema {
	props := make(map[string]Property, len(properties))
	for name, p := range properties {
		cp := Property{Type: p.Type}
		if len(p.Enum) > 0 {
			cp.Enum = append([]string(nil), p.Enum...)
		}
		props[name] = cp
	}
	req := append([]string(nil), required...)
	set := make(map[string]bool, len(req))
	for _, name := range req {
		set[name] = true
	}
	return &Schema{properties: props, required: req, requiredSet: set}
}

// RequiredFields returns a copy of the required field list in declaration order.
func (s *Schema) RequiredFields() []string {
	if s == nil {
		return nil
	}
	return append([]string(nil), s.required...)
}

// Property returns the declared property for name, if any.
func (s *Schema) Property(name string) (Property, bool) {
	if s == nil {
		return Property{}, false
	}
	p, ok := s.properties[name]
	return p, ok
}

// Sample returns deterministic example values for the required fields only.
// enum uses its first value, string uses "x", number/integer use Number("0"),
// and boolean uses false.
func (s *Schema) Sample() map[string]any {
	values := make(map[string]any)
	if s == nil {
		return values
	}
	for _, name := range s.required {
		prop, ok := s.properties[name]
		if !ok {
			continue
		}
		switch prop.Type {
		case TypeString:
			if len(prop.Enum) > 0 {
				values[name] = prop.Enum[0]
			} else {
				values[name] = "x"
			}
		case TypeNumber, TypeInteger:
			values[name] = Number("0")
		case TypeBoolean:
			values[name] = false
		}
	}
	return values
}
