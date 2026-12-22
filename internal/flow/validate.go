package flow

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"alurai/internal/outputjson"
)

// ErrUnsupportedStepType marks an unsupported step type.
var ErrUnsupportedStepType = errors.New("unsupported step type")

var idPattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// Validate checks all YAML v1 rules, validates any output contracts, route
// configuration, and failure policies, and then dry-runs every prompt using
// Input "x", output "x", deterministic sample values for required JSON fields
// of previous steps, and zero Loop/Failure contexts. Relative .File and
// prompt_file paths resolve against projectRoot (cwd for validate, -dir for
// run).
func Validate(f *Flow, projectRoot string) error {
	if f == nil {
		return errors.New("flow is nil")
	}
	// Fail-closed: always recompute compiled schemas, routes, and failure
	// policies so a failed validation never leaves stale configuration behind.
	f.failure = nil
	for i := range f.Steps {
		f.Steps[i].schema = nil
		f.Steps[i].routes = nil
		f.Steps[i].failure = nil
		f.Steps[i].humanGate = nil
	}
	applyDefaults(f)

	if f.Version != 1 {
		return fmt.Errorf("flow version %d is not supported (use version 1)", f.Version)
	}
	if strings.TrimSpace(f.Name) == "" {
		return errors.New(`field "name" is required`)
	}
	if hasUnsafeNameRune(f.Name) {
		return errors.New(`field "name" must be a single line without control characters`)
	}
	if len(f.Steps) == 0 {
		return errors.New("flow must have at least 1 step")
	}

	seen := make(map[string]bool, len(f.Steps))
	schemas := make([]*outputjson.Schema, len(f.Steps))
	humanGates := make([]*HumanGate, len(f.Steps))
	stepIndexes := make(map[string]int, len(f.Steps))

	// First pass: validate step metadata and output configuration for every
	// step before rendering any template, so forward JSON references fail
	// deterministically.
	for i := range f.Steps {
		s := &f.Steps[i]
		idx := i + 1
		if s.ID == "" {
			return stepErrorf(idx, "", "field id is required")
		}
		if !idPattern.MatchString(s.ID) {
			return stepErrorf(idx, s.ID, "invalid id (must match ^[a-z][a-z0-9_]*$)")
		}
		if seen[s.ID] {
			return stepErrorf(idx, s.ID, "duplicate id")
		}
		seen[s.ID] = true
		stepIndexes[s.ID] = i

		if s.Type != "agent" {
			return fmt.Errorf("step #%d %q: %w: %q (only \"agent\" is supported)", idx, s.ID, ErrUnsupportedStepType, s.Type)
		}
		if s.humanGateNode != nil {
			gate, err := validateHumanGateNode(s.humanGateNode, s.ID)
			if err != nil {
				return stepErrorf(idx, s.ID, "%v", err)
			}
			humanGates[i] = gate
		}
		if err := validateStepPromptSource(s, idx); err != nil {
			return err
		}

		if s.outputNode != nil {
			schema, err := validateOutputNode(s.outputNode)
			if err != nil {
				return stepErrorf(idx, s.ID, "%v", err)
			}
			schemas[i] = schema
		}
	}

	// Pre-pass for routes: validate every route configuration using the
	// complete step ID map and compiled schemas before rendering any prompt or
	// reading any .File reference.
	routes := make([][]Route, len(f.Steps))
	for i := range f.Steps {
		s := &f.Steps[i]
		if s.routeNode == nil {
			continue
		}
		idx := i + 1
		compiled, err := validateRouteNode(s.routeNode, schemas[i], i, stepIndexes)
		if err != nil {
			return stepErrorf(idx, s.ID, "%v", err)
		}
		routes[i] = compiled
	}

	// Pre-pass for failure policies: validate flow-level defaults and explicit
	// step-level overrides using the complete step ID map before rendering any
	// prompt, reading any prompt_file, or reading any .File reference.
	var flowFailure *FailurePolicy
	if f.onFailureNode != nil {
		compiled, err := validateFailureNode(f.onFailureNode, stepIndexes, -1)
		if err != nil {
			return fmt.Errorf("invalid flow configuration: %w", err)
		}
		flowFailure = compiled
	}
	stepFailures := make([]*FailurePolicy, len(f.Steps))
	for i := range f.Steps {
		s := &f.Steps[i]
		if s.onFailureNode == nil {
			continue
		}
		compiled, err := validateFailureNode(s.onFailureNode, stepIndexes, i)
		if err != nil {
			return stepErrorf(i+1, s.ID, "%v", err)
		}
		stepFailures[i] = compiled
	}
	if flowFailure != nil && flowFailure.Action == FailureActionGoto {
		for i := range f.Steps {
			if stepFailures[i] == nil && f.Steps[i].ID == flowFailure.GotoID {
				return stepErrorf(i+1, f.Steps[i].ID,
					"inherited on_failure.goto %q must not target the current step; define a step-level on_failure for this step",
					flowFailure.GotoID)
			}
		}
	}

	// Second pass: dry-run render each prompt in order with sample previous
	// outputs. A prompt_file is read and checked like a .File reference.
	steps := make(map[string]StepOutput, len(f.Steps))
	for i := range f.Steps {
		s := &f.Steps[i]
		idx := i + 1

		tmpl, err := s.PromptTemplate(projectRoot)
		if err != nil {
			return stepErrorf(idx, s.ID, "failed to load prompt file: %v", err)
		}
		if _, err := Render(tmpl, NewTemplateData(projectRoot, "x", steps)); err != nil {
			return stepErrorf(idx, s.ID, "failed to render prompt: %v", err)
		}

		var jsonObj JSONObject
		if schemas[i] != nil {
			jsonObj = JSONObject(schemas[i].Sample())
			if jsonObj == nil {
				jsonObj = JSONObject{}
			}
		}
		steps[s.ID] = StepOutput{Output: "x", JSON: jsonObj}
	}

	// Commit compiled schemas, routes, and failure policies only after the
	// whole flow validates.
	f.failure = flowFailure
	for i := range f.Steps {
		f.Steps[i].schema = schemas[i]
		f.Steps[i].routes = routes[i]
		f.Steps[i].failure = stepFailures[i]
		f.Steps[i].humanGate = humanGates[i]
	}
	return nil
}

func validateStepPromptSource(s *Step, idx int) error {
	hasPrompt := s.promptSet || s.Prompt != ""
	hasPromptFile := s.promptFileSet || s.PromptFile != ""
	if hasPrompt && hasPromptFile {
		return stepErrorf(idx, s.ID, "prompt and prompt_file are mutually exclusive")
	}
	if hasPromptFile {
		if strings.TrimSpace(s.PromptFile) == "" {
			return stepErrorf(idx, s.ID, "prompt_file must not be empty")
		}
		return nil
	}
	if strings.TrimSpace(s.Prompt) == "" {
		return stepErrorf(idx, s.ID, "prompt is required (or set prompt_file)")
	}
	return nil
}

func hasUnsafeNameRune(name string) bool {
	for _, r := range name {
		if r == '\r' || r == '\n' || r == '\u2028' || r == '\u2029' {
			return true
		}
		if unicode.IsControl(r) {
			return true
		}
		if (r >= '\u202a' && r <= '\u202e') || (r >= '\u2066' && r <= '\u2069') {
			return true
		}
	}
	return false
}

func stepErrorf(index int, id, format string, args ...any) error {
	msg := fmt.Sprintf(format, args...)
	if id != "" {
		return fmt.Errorf("step #%d %q: %s", index, id, msg)
	}
	return fmt.Errorf("step #%d: %s", index, msg)
}
