package flow

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// ErrUnsupportedStepType marks an unsupported step type.
var ErrUnsupportedStepType = errors.New("unsupported step type")

var idPattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// Validate checks all YAML v1 rules, including a dry-run prompt render for each
// step using Input "x" and output "x" for previous steps. Relative .File paths
// resolve against projectRoot (cwd for validate, -dir for run).
func Validate(f *Flow, projectRoot string) error {
	if f == nil {
		return errors.New("flow is nil")
	}
	applyDefaults(f)

	if f.Version != 1 {
		return fmt.Errorf("flow version %d is not supported (use version 1)", f.Version)
	}
	if strings.TrimSpace(f.Name) == "" {
		return errors.New(`field "name" is required`)
	}
	if len(f.Steps) == 0 {
		return errors.New("flow must have at least 1 step")
	}

	seen := make(map[string]bool, len(f.Steps))
	steps := make(map[string]StepOutput, len(f.Steps))

	for i, s := range f.Steps {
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

		if s.Type != "agent" {
			return fmt.Errorf("step #%d %q: %w: %q (only \"agent\" is supported)", idx, s.ID, ErrUnsupportedStepType, s.Type)
		}
		if strings.TrimSpace(s.Prompt) == "" {
			return stepErrorf(idx, s.ID, "prompt is required")
		}

		if _, err := Render(s.Prompt, NewTemplateData(projectRoot, "x", steps)); err != nil {
			return stepErrorf(idx, s.ID, "failed to render prompt: %v", err)
		}
		steps[s.ID] = StepOutput{Output: "x"}
	}
	return nil
}

func stepErrorf(index int, id, format string, args ...any) error {
	msg := fmt.Sprintf(format, args...)
	if id != "" {
		return fmt.Errorf("step #%d %q: %s", index, id, msg)
	}
	return fmt.Errorf("step #%d: %s", index, msg)
}
