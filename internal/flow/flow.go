// Package flow loads, normalizes, validates, and renders YAML v1 flows without
// I/O to a harness or model.
package flow

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"path/filepath"

	"gopkg.in/yaml.v3"

	"alurai/internal/outputjson"
)

// Flow is a single Alurai flow document.
type Flow struct {
	Version int    `yaml:"version"`
	Name    string `yaml:"name"`
	Steps   []Step `yaml:"steps"`

	// Raw stores the original YAML bytes used for the flow.yaml snapshot.
	Raw []byte `yaml:"-"`
}

// Step is one ordered step inside a flow.
type Step struct {
	ID     string `yaml:"id"`
	Type   string `yaml:"type"`
	Prompt string `yaml:"prompt"`
	Agent  string `yaml:"agent"`
	Model  string `yaml:"model"`

	// outputNode is the raw YAML value of the optional output field, retained
	// so configuration validation can report step context and YAML locations.
	outputNode *yaml.Node
	// routeNode is the raw YAML value of the optional route field, retained
	// for strict node validation with YAML locations.
	routeNode *yaml.Node
	// schema is the compiled output contract, populated only after Validate
	// succeeds. It stays nil for steps without an output field.
	schema *outputjson.Schema
	// routes is the compiled routing configuration, populated only after
	// Validate succeeds.
	routes []Route
}

// OutputSchema returns the compiled output schema for the step, or nil when
// the step has no output contract. It is populated by Validate.
func (s Step) OutputSchema() *outputjson.Schema { return s.schema }

// JSONObject is the validated JSON fields available to templates at
// .Steps.<id>.JSON. It contains only declared required fields. The named map
// type lets the template index guard distinguish validated JSON objects from
// ordinary maps.
type JSONObject map[string]any

// StepOutput is one step's output available to templates.
type StepOutput struct {
	Output string
	JSON   JSONObject
}

// LoopContext is the loop state available to templates at .Loop. It is a
// snapshot of the most recent route jump; before any jump it is the zero value
// with From "", Round 0, and an empty Outcome object.
type LoopContext struct {
	From    string
	Round   int
	Outcome JSONObject
}

// TemplateData is the data passed to text/template when rendering prompts.
type TemplateData struct {
	Input string
	Steps map[string]StepOutput
	Loop  LoopContext

	projectRoot string
	fileAccess  bool
	files       map[string]string
}

// NewTemplateData builds the template dot with an explicit project root used to
// resolve relative {{ .File "path" }} references. Relative roots are normalized
// to an absolute path once here so later resolution does not depend on the
// process working directory. Loop uses its zero value with an empty Outcome.
func NewTemplateData(projectRoot, input string, steps map[string]StepOutput) TemplateData {
	return NewTemplateDataWithLoop(projectRoot, input, steps, LoopContext{})
}

// NewTemplateDataWithLoop builds the template dot with an explicit loop
// context. The Outcome map is normalized to a non-nil empty object and copied
// so later caller mutation cannot change the rendered data.
func NewTemplateDataWithLoop(projectRoot, input string, steps map[string]StepOutput, loop LoopContext) TemplateData {
	root := projectRoot
	if root == "" {
		root = "."
	}
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	outcome := JSONObject{}
	for k, v := range loop.Outcome {
		outcome[k] = v
	}
	loop.Outcome = outcome
	return TemplateData{
		Input:       input,
		Steps:       steps,
		Loop:        loop,
		projectRoot: root,
		fileAccess:  true,
	}
}

// flowYAML mirrors Flow for strict decoding while retaining the raw output node
// per step.
type flowYAML struct {
	Version int        `yaml:"version"`
	Name    string     `yaml:"name"`
	Steps   []stepYAML `yaml:"steps"`
}

type stepYAML struct {
	ID     string    `yaml:"id"`
	Type   string    `yaml:"type"`
	Prompt string    `yaml:"prompt"`
	Agent  string    `yaml:"agent"`
	Model  string    `yaml:"model"`
	Output yaml.Node `yaml:"output"`
	Route  yaml.Node `yaml:"route"`
}

// Parse strictly decodes YAML (unknown fields rejected, single document only),
// then applies the defaults version=1 and type=agent.
func Parse(data []byte) (*Flow, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, errors.New("flow content is empty")
	}

	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)

	var raw flowYAML
	if err := dec.Decode(&raw); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("flow content is empty")
		}
		return nil, fmt.Errorf("invalid YAML format: %w", err)
	}

	var extra yaml.Node
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return nil, errors.New("flow must contain exactly one YAML document")
		}
		return nil, fmt.Errorf("invalid YAML format: %w", err)
	}

	f := &Flow{
		Version: raw.Version,
		Name:    raw.Name,
		Steps:   make([]Step, len(raw.Steps)),
		Raw:     append([]byte(nil), data...),
	}
	for i, rs := range raw.Steps {
		var outputNode *yaml.Node
		if rs.Output.Kind != 0 {
			n := rs.Output
			outputNode = &n
		}
		var routeNode *yaml.Node
		if rs.Route.Kind != 0 {
			n := rs.Route
			routeNode = &n
		}
		f.Steps[i] = Step{
			ID:         rs.ID,
			Type:       rs.Type,
			Prompt:     rs.Prompt,
			Agent:      rs.Agent,
			Model:      rs.Model,
			outputNode: outputNode,
			routeNode:  routeNode,
		}
	}
	applyDefaults(f)
	return f, nil
}

// MaxFlowFileBytes bounds how much of a flow file Alurai reads into memory.
const MaxFlowFileBytes = 1 << 20

// LoadFile reads a flow file and parses it. The regular-file check and the
// bounded read are performed on the same open handle so a path swapped after
// an earlier stat check cannot redirect the read to a FIFO/device or exceed the
// size limit.
func LoadFile(path string) (*Flow, error) {
	data, err := readBoundedRegularFile(path, MaxFlowFileBytes)
	if err != nil {
		return nil, wrapFlowFileError(path, err)
	}
	f, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("flow %q is invalid: %w", path, err)
	}
	return f, nil
}

func applyDefaults(f *Flow) {
	if f.Version == 0 {
		f.Version = 1
	}
	for i := range f.Steps {
		if f.Steps[i].Type == "" {
			f.Steps[i].Type = "agent"
		}
	}
}
