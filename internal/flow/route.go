package flow

import (
	"fmt"
	"strconv"

	"gopkg.in/yaml.v3"

	"alurai/internal/outputjson"
)

// Route is a compiled, validated routing rule from a step to an earlier step.
// Conditions are stored in YAML declaration order and evaluated with AND.
type Route struct {
	when      []routeCondition
	gotoID    string
	maxRounds int
}

type routeCondition struct {
	field string
	kind  outputjson.FieldType
	text  string
	flag  bool
	num   outputjson.Number
}

// Goto returns the target step ID of the route.
func (r Route) Goto() string { return r.gotoID }

// MaxRounds returns the maximum number of jumps this route allows.
func (r Route) MaxRounds() int { return r.maxRounds }

// Matches reports whether every condition in the route matches the validated
// JSON object. Comparison is exact per type with no coercion.
func (r Route) Matches(values JSONObject) bool {
	if len(r.when) == 0 {
		return false
	}
	for _, cond := range r.when {
		value, ok := values[cond.field]
		if !ok {
			return false
		}
		switch cond.kind {
		case outputjson.TypeString:
			s, ok := value.(string)
			if !ok || s != cond.text {
				return false
			}
		case outputjson.TypeBoolean:
			b, ok := value.(bool)
			if !ok || b != cond.flag {
				return false
			}
		case outputjson.TypeNumber, outputjson.TypeInteger:
			n, ok := value.(outputjson.Number)
			if !ok || !outputjson.EqualNumbers(n, cond.num) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// Routes returns a copy of the compiled routes for the step.
func (s Step) Routes() []Route {
	if len(s.routes) == 0 {
		return nil
	}
	out := make([]Route, len(s.routes))
	for i, r := range s.routes {
		r.when = append([]routeCondition(nil), r.when...)
		out[i] = r
	}
	return out
}

func validateRouteNode(node *yaml.Node, schema *outputjson.Schema, stepIndex int, stepIndexes map[string]int) ([]Route, error) {
	if schema == nil {
		return nil, &configError{
			path: "route",
			node: node,
			msg:  "route requires an output contract with format json",
		}
	}
	if node == nil || node.Kind == yaml.AliasNode || node.Kind != yaml.SequenceNode {
		return nil, &configError{path: "route", node: node, msg: "expected non-empty array"}
	}
	if len(node.Content) == 0 {
		return nil, &configError{path: "route", node: node, msg: "must not be empty"}
	}

	required := make(map[string]bool)
	for _, name := range schema.RequiredFields() {
		required[name] = true
	}

	routes := make([]Route, 0, len(node.Content))
	for i, item := range node.Content {
		itemPath := fmt.Sprintf("route[%d]", i)
		if item == nil || item.Kind == yaml.AliasNode || item.Kind != yaml.MappingNode {
			return nil, &configError{path: itemPath, node: item, msg: "expected mapping"}
		}
		entries, err := readMapping(item, itemPath)
		if err != nil {
			return nil, err
		}
		if err := checkKnown(entries, itemPath, map[string]bool{"when": true, "goto": true, "max_rounds": true}); err != nil {
			return nil, err
		}
		byKey := indexEntries(entries)

		whenEntry, ok := byKey["when"]
		if !ok {
			return nil, &configError{path: itemPath + ".when", node: item, msg: "field is required"}
		}
		conditions, err := validateWhenNode(whenEntry.value, itemPath+".when", schema, required)
		if err != nil {
			return nil, err
		}

		gotoEntry, ok := byKey["goto"]
		if !ok {
			return nil, &configError{path: itemPath + ".goto", node: item, msg: "field is required"}
		}
		gotoID, err := validateGotoNode(gotoEntry.value, itemPath+".goto", stepIndex, stepIndexes)
		if err != nil {
			return nil, err
		}

		maxEntry, ok := byKey["max_rounds"]
		if !ok {
			return nil, &configError{path: itemPath + ".max_rounds", node: item, msg: "field is required"}
		}
		maxRounds, err := validateMaxRoundsNode(maxEntry.value, itemPath+".max_rounds")
		if err != nil {
			return nil, err
		}

		routes = append(routes, Route{
			when:      conditions,
			gotoID:    gotoID,
			maxRounds: maxRounds,
		})
	}
	return routes, nil
}

func validateWhenNode(node *yaml.Node, path string, schema *outputjson.Schema, required map[string]bool) ([]routeCondition, error) {
	if node == nil || node.Kind == yaml.AliasNode || node.Kind != yaml.MappingNode {
		return nil, &configError{path: path, node: node, msg: "expected non-empty mapping"}
	}
	entries, err := readMapping(node, path)
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, &configError{path: path, node: node, msg: "must not be empty"}
	}

	conditions := make([]routeCondition, 0, len(entries))
	for _, e := range entries {
		fieldPath := configKeyPath(path, e.key)
		prop, declared := schema.Property(e.key)
		if !declared {
			return nil, &configError{
				path: fieldPath,
				node: e.keyNode,
				msg:  fmt.Sprintf("field %q is not declared in the output schema", e.key),
			}
		}
		if !required[e.key] {
			return nil, &configError{
				path: fieldPath,
				node: e.keyNode,
				msg:  fmt.Sprintf("field %q is not a required output field", e.key),
			}
		}
		cond, err := validateWhenValue(e.value, fieldPath, e.key, prop)
		if err != nil {
			return nil, err
		}
		conditions = append(conditions, cond)
	}
	return conditions, nil
}

func validateWhenValue(node *yaml.Node, path, field string, prop outputjson.Property) (routeCondition, error) {
	cond := routeCondition{field: field, kind: prop.Type}
	if node == nil || node.Kind == yaml.AliasNode || node.Kind != yaml.ScalarNode {
		return cond, &configError{path: path, node: node, msg: "expected scalar value"}
	}

	switch prop.Type {
	case outputjson.TypeString:
		if node.Tag != "!!str" {
			return cond, &configError{path: path, node: node, msg: "expected string value"}
		}
		if len(prop.Enum) > 0 {
			allowed := false
			for _, candidate := range prop.Enum {
				if node.Value == candidate {
					allowed = true
					break
				}
			}
			if !allowed {
				return cond, &configError{path: path, node: node, msg: "value is not one of the declared enum values"}
			}
		}
		cond.text = node.Value
	case outputjson.TypeBoolean:
		if node.Tag != "!!bool" {
			return cond, &configError{path: path, node: node, msg: "expected boolean value"}
		}
		var b bool
		if err := node.Decode(&b); err != nil {
			return cond, &configError{path: path, node: node, msg: "expected boolean value"}
		}
		cond.flag = b
	case outputjson.TypeNumber, outputjson.TypeInteger:
		if node.Tag != "!!int" && node.Tag != "!!float" {
			return cond, &configError{path: path, node: node, msg: "expected numeric value"}
		}
		if !outputjson.ValidNumberLiteral(node.Value) {
			return cond, &configError{path: path, node: node, msg: "expected decimal number literal"}
		}
		if prop.Type == outputjson.TypeInteger && !outputjson.IsIntegerNumberLiteral(node.Value) {
			return cond, &configError{path: path, node: node, msg: "expected integer value"}
		}
		cond.num = outputjson.Number(node.Value)
	default:
		return cond, &configError{path: path, node: node, msg: "unsupported property type"}
	}
	return cond, nil
}

func validateGotoNode(node *yaml.Node, path string, stepIndex int, stepIndexes map[string]int) (string, error) {
	if node == nil || node.Kind == yaml.AliasNode || node.Kind != yaml.ScalarNode || node.Tag != "!!str" {
		return "", &configError{path: path, node: node, msg: "expected step id string"}
	}
	target := node.Value
	targetIndex, ok := stepIndexes[target]
	if !ok {
		return "", &configError{path: path, node: node, msg: "goto references an unknown step"}
	}
	if targetIndex == stepIndex {
		return "", &configError{path: path, node: node, msg: "goto must not target the current step"}
	}
	if targetIndex > stepIndex {
		return "", &configError{path: path, node: node, msg: "goto must target an earlier step"}
	}
	return target, nil
}

func validateMaxRoundsNode(node *yaml.Node, path string) (int, error) {
	if node == nil || node.Kind == yaml.AliasNode || node.Kind != yaml.ScalarNode || node.Tag != "!!int" {
		return 0, &configError{path: path, node: node, msg: "expected a positive integer"}
	}
	value, err := strconv.ParseInt(node.Value, 10, 64)
	if err != nil {
		return 0, &configError{path: path, node: node, msg: "expected a positive integer"}
	}
	maxInt := int64(^uint(0) >> 1)
	if value <= 0 || value > maxInt {
		return 0, &configError{path: path, node: node, msg: "expected a positive integer"}
	}
	return int(value), nil
}
