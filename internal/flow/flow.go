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

	// onFailureNode is the raw YAML value of the optional flow-level
	// on_failure default policy.
	onFailureNode *yaml.Node
	// failure is the compiled flow-level default policy, populated only after
	// Validate succeeds.
	failure *FailurePolicy
}

// Step is one ordered step inside a flow.
type Step struct {
	ID         string `yaml:"id"`
	Type       string `yaml:"type"`
	Prompt     string `yaml:"prompt"`
	PromptFile string `yaml:"prompt_file"`
	Agent      string `yaml:"agent"`
	Model      string `yaml:"model"`

	// outputNode is the raw YAML value of the optional output field, retained
	// so configuration validation can report step context and YAML locations.
	outputNode *yaml.Node
	// routeNode is the raw YAML value of the optional route field, retained
	// for strict node validation with YAML locations.
	routeNode *yaml.Node
	// onFailureNode is the raw YAML value of the optional step-level
	// on_failure field, retained for strict node validation.
	onFailureNode *yaml.Node
	// humanGateNode is the raw YAML value of the optional human_gate field,
	// retained for strict node validation.
	humanGateNode *yaml.Node
	// promptSet/promptFileSet record whether the YAML keys were present, so
	// explicit empty values and mutually exclusive fields are diagnosed.
	promptSet     bool
	promptFileSet bool
	// schema is the compiled output contract, populated only after Validate
	// succeeds. It stays nil for steps without an output field.
	schema *outputjson.Schema
	// routes is the compiled routing configuration, populated only after
	// Validate succeeds.
	routes []Route
	// failure is the compiled explicit step-level failure policy, populated
	// only after Validate succeeds (nil means inherit flow-level or default).
	failure *FailurePolicy
	// humanGate is the compiled human gate, populated only after Validate
	// succeeds. It stays nil for steps without human_gate.
	humanGate *HumanGate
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

// FailureContext is the failure state available to templates at .Failure. It
// is a snapshot of the most recent on_failure goto jump; before any jump it is
// the zero value with empty Step/Error and Round 0.
type FailureContext struct {
	Step  string
	Round int
	Error string
}

// TemplateData is the data passed to text/template when rendering prompts.
type TemplateData struct {
	Input   string
	Steps   map[string]StepOutput
	Loop    LoopContext
	Failure FailureContext
	Human   HumanContext

	projectRoot string
	fileAccess  bool
	files       map[string]string
}

// NewTemplateData builds the template dot with an explicit project root used to
// resolve relative {{ .File "path" }} references. Relative roots are normalized
// to an absolute path once here so later resolution does not depend on the
// process working directory. Loop and Failure use their zero values.
func NewTemplateData(projectRoot, input string, steps map[string]StepOutput) TemplateData {
	return NewTemplateDataWithContext(projectRoot, input, steps, LoopContext{}, FailureContext{})
}

// NewTemplateDataWithLoop builds the template dot with an explicit loop
// context. The Outcome map is normalized to a non-nil empty object and copied
// so later caller mutation cannot change the rendered data.
func NewTemplateDataWithLoop(projectRoot, input string, steps map[string]StepOutput, loop LoopContext) TemplateData {
	return NewTemplateDataWithContext(projectRoot, input, steps, loop, FailureContext{})
}

// NewTemplateDataWithContext builds the template dot with explicit loop and
// failure contexts. The loop Outcome map is normalized to a non-nil empty
// object and copied so later caller mutation cannot change the rendered data.
func NewTemplateDataWithContext(projectRoot, input string, steps map[string]StepOutput, loop LoopContext, failure FailureContext) TemplateData {
	return NewTemplateDataWithHumanContext(projectRoot, input, steps, loop, failure, HumanContext{})
}

// NewTemplateDataWithHumanContext builds the template dot with explicit loop,
// failure, and human revision contexts. The loop Outcome map is normalized to a
// non-nil empty object and copied so later caller mutation cannot change the
// rendered data.
func NewTemplateDataWithHumanContext(projectRoot, input string, steps map[string]StepOutput, loop LoopContext, failure FailureContext, human HumanContext) TemplateData {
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
		Failure:     failure,
		Human:       human,
		projectRoot: root,
		fileAccess:  true,
	}
}

// flowYAML mirrors Flow for strict decoding while retaining the raw output node
// per step.
type flowYAML struct {
	Version   int        `yaml:"version"`
	Name      string     `yaml:"name"`
	Steps     []stepYAML `yaml:"steps"`
	OnFailure yaml.Node  `yaml:"on_failure"`
}

type stepYAML struct {
	ID         string    `yaml:"id"`
	Type       string    `yaml:"type"`
	Prompt     *string   `yaml:"prompt"`
	PromptFile *string   `yaml:"prompt_file"`
	Agent      string    `yaml:"agent"`
	Model      string    `yaml:"model"`
	Output     yaml.Node `yaml:"output"`
	Route      yaml.Node `yaml:"route"`
	OnFailure  yaml.Node `yaml:"on_failure"`
	HumanGate  yaml.Node `yaml:"human_gate"`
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
	if raw.OnFailure.Kind != 0 {
		n := raw.OnFailure
		f.onFailureNode = &n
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
		var onFailureNode *yaml.Node
		if rs.OnFailure.Kind != 0 {
			n := rs.OnFailure
			onFailureNode = &n
		}
		var humanGateNode *yaml.Node
		if rs.HumanGate.Kind != 0 {
			n := rs.HumanGate
			humanGateNode = &n
		}
		step := Step{
			ID:            rs.ID,
			Type:          rs.Type,
			Agent:         rs.Agent,
			Model:         rs.Model,
			outputNode:    outputNode,
			routeNode:     routeNode,
			onFailureNode: onFailureNode,
			humanGateNode: humanGateNode,
		}
		if rs.Prompt != nil {
			step.Prompt = *rs.Prompt
			step.promptSet = true
		}
		if rs.PromptFile != nil {
			step.PromptFile = *rs.PromptFile
			step.promptFileSet = true
		}
		f.Steps[i] = step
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
