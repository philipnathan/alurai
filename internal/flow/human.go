package flow

import (
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"
)

// HumanGate is the compiled human_gate configuration of an agent step. When a
// step with a human gate succeeds, the run pauses in waiting_human before route
// evaluation and before the next step starts.
type HumanGate struct {
	Question string
}

// HumanContext is the revision state available to templates at .Human. It is
// the zero value during validation dry-runs and before the first revision; on
// a revision attempt it carries the user's feedback, the 1-based revision
// round, and the previous effective step output.
type HumanContext struct {
	Feedback       string
	Round          int
	PreviousOutput string
}

// HumanGate returns the compiled human gate of the step, or false when the step
// has no human_gate field. It is populated by Validate.
func (s Step) HumanGate() (HumanGate, bool) {
	if s.humanGate == nil {
		return HumanGate{}, false
	}
	return *s.humanGate, true
}

func defaultHumanGateQuestion(stepID string) string {
	return fmt.Sprintf("Review step %s output: reply to continue or provide changes.", stepID)
}

// validateHumanGateNode validates the optional human_gate mapping at a step.
// Unknown fields, non-mapping values, duplicate keys, and empty/whitespace
// questions are rejected with the field path and YAML source location.
func validateHumanGateNode(node *yaml.Node, stepID string) (*HumanGate, error) {
	const path = "human_gate"
	if node == nil || node.Kind == yaml.AliasNode || node.Kind != yaml.MappingNode {
		return nil, &configError{path: path, node: node, msg: "expected mapping"}
	}
	entries, err := readMapping(node, path)
	if err != nil {
		return nil, err
	}
	if err := checkKnown(entries, path, map[string]bool{"question": true}); err != nil {
		return nil, err
	}
	gate := &HumanGate{Question: defaultHumanGateQuestion(stepID)}
	byKey := indexEntries(entries)
	if questionEntry, ok := byKey["question"]; ok {
		qn := questionEntry.value
		if qn == nil || qn.Kind == yaml.AliasNode || qn.Kind != yaml.ScalarNode || qn.Tag != "!!str" {
			return nil, &configError{path: path + ".question", node: qn, msg: "expected a non-empty string"}
		}
		if strings.TrimSpace(qn.Value) == "" {
			return nil, &configError{path: path + ".question", node: qn, msg: "must not be empty or whitespace-only"}
		}
		gate.Question = qn.Value
	}
	return gate, nil
}
