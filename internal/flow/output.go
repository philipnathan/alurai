package flow

import (
	"fmt"
	"sort"

	"gopkg.in/yaml.v3"

	"alurai/internal/outputjson"
)

// configError is a safe configuration error carrying the field path and YAML
// source location. It never includes raw model output.
type configError struct {
	path string
	node *yaml.Node
	msg  string
}

func (e *configError) Error() string {
	if e.node != nil && e.node.Line > 0 {
		return fmt.Sprintf("%s: %s (line %d, column %d)", e.path, e.msg, e.node.Line, e.node.Column)
	}
	return fmt.Sprintf("%s: %s", e.path, e.msg)
}

type mappingEntry struct {
	key     string
	keyNode *yaml.Node
	value   *yaml.Node
}

func readMapping(node *yaml.Node, path string) ([]mappingEntry, error) {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil, &configError{path: path, node: node, msg: "expected mapping"}
	}
	seen := make(map[string]bool, len(node.Content)/2)
	entries := make([]mappingEntry, 0, len(node.Content)/2)
	for i := 0; i+1 < len(node.Content); i += 2 {
		kn := node.Content[i]
		vn := node.Content[i+1]
		if kn.Kind != yaml.ScalarNode || kn.Tag != "!!str" {
			return nil, &configError{path: path, node: kn, msg: "mapping keys must be strings"}
		}
		if seen[kn.Value] {
			return nil, &configError{path: path, node: kn, msg: fmt.Sprintf("duplicate YAML key %q", kn.Value)}
		}
		seen[kn.Value] = true
		entries = append(entries, mappingEntry{key: kn.Value, keyNode: kn, value: vn})
	}
	return entries, nil
}

func configKeyPath(path, key string) string {
	if key != "" && len(key) <= 256 && isPlainPathKey(key) {
		return path + "." + key
	}
	return fmt.Sprintf("%s[%q]", path, key)
}

func isPlainPathKey(key string) bool {
	for _, r := range key {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			continue
		}
		return false
	}
	return true
}

func checkKnown(entries []mappingEntry, path string, allowed map[string]bool) error {
	for _, e := range entries {
		if !allowed[e.key] {
			key := e.key
			return &configError{path: configKeyPath(path, key), node: e.keyNode, msg: fmt.Sprintf("unknown field %q", key)}
		}
	}
	return nil
}

func indexEntries(entries []mappingEntry) map[string]mappingEntry {
	out := make(map[string]mappingEntry, len(entries))
	for _, e := range entries {
		out[e.key] = e
	}
	return out
}

func validateOutputNode(node *yaml.Node) (*outputjson.Schema, error) {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil, &configError{path: "output", node: node, msg: "expected mapping"}
	}
	entries, err := readMapping(node, "output")
	if err != nil {
		return nil, err
	}
	if err := checkKnown(entries, "output", map[string]bool{"format": true, "schema": true}); err != nil {
		return nil, err
	}
	byKey := indexEntries(entries)

	formatEntry, ok := byKey["format"]
	if !ok {
		return nil, &configError{path: "output.format", node: node, msg: "field is required"}
	}
	if formatEntry.value.Kind != yaml.ScalarNode || formatEntry.value.Tag != "!!str" || formatEntry.value.Value != "json" {
		return nil, &configError{path: "output.format", node: formatEntry.value, msg: `expected "json"`}
	}

	schemaEntry, ok := byKey["schema"]
	if !ok {
		return nil, &configError{path: "output.schema", node: node, msg: "field is required"}
	}
	return validateSchemaNode(schemaEntry.value)
}

func validateSchemaNode(node *yaml.Node) (*outputjson.Schema, error) {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil, &configError{path: "output.schema", node: node, msg: "expected mapping"}
	}
	entries, err := readMapping(node, "output.schema")
	if err != nil {
		return nil, err
	}
	if err := checkKnown(entries, "output.schema", map[string]bool{"type": true, "required": true, "properties": true}); err != nil {
		return nil, err
	}
	byKey := indexEntries(entries)

	if typeEntry, ok := byKey["type"]; ok {
		if typeEntry.value.Kind != yaml.ScalarNode || typeEntry.value.Tag != "!!str" || typeEntry.value.Value != "object" {
			return nil, &configError{path: "output.schema.type", node: typeEntry.value, msg: `expected "object"`}
		}
	}

	propsEntry, ok := byKey["properties"]
	if !ok {
		return nil, &configError{path: "output.schema.properties", node: node, msg: "field is required"}
	}
	if propsEntry.value.Kind != yaml.MappingNode {
		return nil, &configError{path: "output.schema.properties", node: propsEntry.value, msg: "expected mapping"}
	}
	propEntries, err := readMapping(propsEntry.value, "output.schema.properties")
	if err != nil {
		return nil, err
	}
	if len(propEntries) == 0 {
		return nil, &configError{path: "output.schema.properties", node: propsEntry.value, msg: "must not be empty"}
	}

	// Validate properties in sorted name order for deterministic diagnostics.
	sorted := append([]mappingEntry(nil), propEntries...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].key < sorted[j].key })

	properties := make(map[string]outputjson.Property, len(sorted))
	for _, pe := range sorted {
		name := pe.key
		if !outputjson.IsValidFieldName(name) {
			return nil, &configError{
				path: "output.schema.properties",
				node: pe.keyNode,
				msg:  fmt.Sprintf("invalid field name %q: must be non-empty, at most 256 bytes, and contain no control or format characters", name),
			}
		}
		prop, err := validatePropertyNode(name, pe.value)
		if err != nil {
			return nil, err
		}
		properties[name] = prop
	}

	var required []string
	if reqEntry, ok := byKey["required"]; ok {
		required, err = validateRequiredNode(reqEntry.value, properties)
		if err != nil {
			return nil, err
		}
	}

	return outputjson.NewSchema(properties, required), nil
}

func validatePropertyNode(name string, node *yaml.Node) (outputjson.Property, error) {
	path := configKeyPath("output.schema.properties", name)
	if node == nil || node.Kind != yaml.MappingNode {
		return outputjson.Property{}, &configError{path: path, node: node, msg: "expected mapping"}
	}
	entries, err := readMapping(node, path)
	if err != nil {
		return outputjson.Property{}, err
	}
	if err := checkKnown(entries, path, map[string]bool{"type": true, "enum": true}); err != nil {
		return outputjson.Property{}, err
	}
	byKey := indexEntries(entries)

	typeEntry, ok := byKey["type"]
	if !ok {
		return outputjson.Property{}, &configError{path: path + ".type", node: node, msg: "field is required"}
	}
	if typeEntry.value.Kind != yaml.ScalarNode || typeEntry.value.Tag != "!!str" {
		return outputjson.Property{}, &configError{
			path: path + ".type",
			node: typeEntry.value,
			msg:  `expected one of "string", "number", "integer", "boolean"`,
		}
	}
	fieldType := outputjson.FieldType(typeEntry.value.Value)
	switch fieldType {
	case outputjson.TypeString, outputjson.TypeNumber, outputjson.TypeInteger, outputjson.TypeBoolean:
	default:
		return outputjson.Property{}, &configError{
			path: path + ".type",
			node: typeEntry.value,
			msg:  `expected one of "string", "number", "integer", "boolean"`,
		}
	}

	prop := outputjson.Property{Type: fieldType}
	if enumEntry, ok := byKey["enum"]; ok {
		if fieldType != outputjson.TypeString {
			return outputjson.Property{}, &configError{
				path: path + ".enum",
				node: enumEntry.value,
				msg:  `enum is only supported for type "string"`,
			}
		}
		enumNode := enumEntry.value
		if enumNode == nil || enumNode.Kind != yaml.SequenceNode {
			return outputjson.Property{}, &configError{
				path: path + ".enum",
				node: enumNode,
				msg:  "expected non-empty array of unique strings",
			}
		}
		if len(enumNode.Content) == 0 {
			return outputjson.Property{}, &configError{path: path + ".enum", node: enumNode, msg: "must not be empty"}
		}
		seen := make(map[string]bool, len(enumNode.Content))
		values := make([]string, 0, len(enumNode.Content))
		for _, item := range enumNode.Content {
			if item.Kind != yaml.ScalarNode || item.Tag != "!!str" {
				return outputjson.Property{}, &configError{path: path + ".enum", node: item, msg: "expected string value"}
			}
			if seen[item.Value] {
				return outputjson.Property{}, &configError{path: path + ".enum", node: item, msg: "duplicate enum value"}
			}
			seen[item.Value] = true
			values = append(values, item.Value)
		}
		prop.Enum = values
	}
	return prop, nil
}

func validateRequiredNode(node *yaml.Node, properties map[string]outputjson.Property) ([]string, error) {
	const path = "output.schema.required"
	if node == nil || node.Kind != yaml.SequenceNode {
		return nil, &configError{path: path, node: node, msg: "expected array of unique property names"}
	}
	seen := make(map[string]bool, len(node.Content))
	required := make([]string, 0, len(node.Content))
	for _, item := range node.Content {
		if item.Kind != yaml.ScalarNode || item.Tag != "!!str" {
			return nil, &configError{path: path, node: item, msg: "expected string property name"}
		}
		name := item.Value
		if seen[name] {
			return nil, &configError{path: path, node: item, msg: fmt.Sprintf("duplicate property name %q", name)}
		}
		if _, ok := properties[name]; !ok {
			return nil, &configError{path: path, node: item, msg: fmt.Sprintf("references undeclared property %q", name)}
		}
		seen[name] = true
		required = append(required, name)
	}
	return required, nil
}
