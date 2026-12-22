package flow

import (
	"strconv"
	"time"

	"gopkg.in/yaml.v3"
)

// BackoffKind selects how retry delays grow between attempts.
type BackoffKind string

const (
	// BackoffFixed waits the same delay before every retry.
	BackoffFixed BackoffKind = "fixed"
	// BackoffExponential doubles the delay before each retry.
	BackoffExponential BackoffKind = "exponential"
)

// FailureAction selects what happens after a step fails and its retries are
// exhausted.
type FailureAction string

const (
	// FailureActionAbort fails the run immediately (the default).
	FailureActionAbort FailureAction = "abort"
	// FailureActionGoto jumps to another step, bounded by MaxRounds.
	FailureActionGoto FailureAction = "goto"
)

// RetryPolicy bounds automatic retries of a failed step execution.
// MaxAttempts is the total number of attempts including the first; 1 disables
// retries. Delay is waited before the first retry; Backoff and MaxDelay (zero
// means no cap) control later delays.
type RetryPolicy struct {
	MaxAttempts int
	Delay       time.Duration
	Backoff     BackoffKind
	MaxDelay    time.Duration
}

// FailurePolicy controls what happens when a step fails after retries. It is
// configured by the optional on_failure mapping at flow level (default for
// every step) or step level (replaces the flow-level policy entirely).
type FailurePolicy struct {
	Retry     RetryPolicy
	Action    FailureAction
	GotoID    string
	MaxRounds int
}

func defaultFailurePolicy() FailurePolicy {
	return FailurePolicy{
		Retry: RetryPolicy{
			MaxAttempts: 1,
			Backoff:     BackoffFixed,
		},
		Action: FailureActionAbort,
	}
}

// OnFailure returns the explicit flow-level failure policy, or false when the
// flow has no on_failure field. It is populated by Validate.
func (f *Flow) OnFailure() (FailurePolicy, bool) {
	if f == nil || f.failure == nil {
		return FailurePolicy{}, false
	}
	return *f.failure, true
}

// OnFailure returns the explicit step-level failure policy, or false when the
// step has no on_failure field. It is populated by Validate.
func (s Step) OnFailure() (FailurePolicy, bool) {
	if s.failure == nil {
		return FailurePolicy{}, false
	}
	return *s.failure, true
}

// EffectiveOnFailure returns the failure policy used for the step at index:
// the explicit step-level policy when present, otherwise the explicit
// flow-level policy, otherwise the default (one attempt, abort on failure).
// Validate populates the explicit policies; without validation only the
// default is returned.
func (f *Flow) EffectiveOnFailure(stepIndex int) FailurePolicy {
	if f != nil && stepIndex >= 0 && stepIndex < len(f.Steps) {
		if policy, ok := f.Steps[stepIndex].OnFailure(); ok {
			return policy
		}
	}
	if f != nil {
		if policy, ok := f.OnFailure(); ok {
			return policy
		}
	}
	return defaultFailurePolicy()
}

func validateFailureNode(node *yaml.Node, stepIndexes map[string]int, currentIndex int) (*FailurePolicy, error) {
	const path = "on_failure"
	if node == nil || node.Kind == yaml.AliasNode || node.Kind != yaml.MappingNode {
		return nil, &configError{path: path, node: node, msg: "expected mapping"}
	}
	entries, err := readMapping(node, path)
	if err != nil {
		return nil, err
	}
	if err := checkKnown(entries, path, map[string]bool{
		"retry":      true,
		"action":     true,
		"goto":       true,
		"max_rounds": true,
	}); err != nil {
		return nil, err
	}
	byKey := indexEntries(entries)

	policy := defaultFailurePolicy()
	if retryEntry, ok := byKey["retry"]; ok {
		retry, rerr := validateRetryNode(retryEntry.value, path+".retry")
		if rerr != nil {
			return nil, rerr
		}
		policy.Retry = retry
	}
	if actionEntry, ok := byKey["action"]; ok {
		action, aerr := validateFailureActionNode(actionEntry.value, path+".action")
		if aerr != nil {
			return nil, aerr
		}
		policy.Action = action
	}

	gotoEntry, hasGoto := byKey["goto"]
	maxEntry, hasMaxRounds := byKey["max_rounds"]
	if policy.Action == FailureActionGoto {
		if !hasGoto {
			return nil, &configError{path: path + ".goto", node: node, msg: `field is required when action is "goto"`}
		}
		target, gerr := validateFailureGotoNode(gotoEntry.value, path+".goto", stepIndexes, currentIndex)
		if gerr != nil {
			return nil, gerr
		}
		policy.GotoID = target
		if !hasMaxRounds {
			return nil, &configError{path: path + ".max_rounds", node: node, msg: `field is required when action is "goto"`}
		}
		maxRounds, merr := validatePositiveIntNode(maxEntry.value, path+".max_rounds")
		if merr != nil {
			return nil, merr
		}
		policy.MaxRounds = maxRounds
		return &policy, nil
	}

	if hasGoto {
		return nil, &configError{path: path + ".goto", node: gotoEntry.value, msg: `only allowed when action is "goto"`}
	}
	if hasMaxRounds {
		return nil, &configError{path: path + ".max_rounds", node: maxEntry.value, msg: `only allowed when action is "goto"`}
	}
	return &policy, nil
}

func validateRetryNode(node *yaml.Node, path string) (RetryPolicy, error) {
	policy := RetryPolicy{MaxAttempts: 1, Backoff: BackoffFixed}
	if node == nil || node.Kind == yaml.AliasNode || node.Kind != yaml.MappingNode {
		return policy, &configError{path: path, node: node, msg: "expected mapping"}
	}
	entries, err := readMapping(node, path)
	if err != nil {
		return policy, err
	}
	if err := checkKnown(entries, path, map[string]bool{
		"max_attempts": true,
		"delay":        true,
		"backoff":      true,
		"max_delay":    true,
	}); err != nil {
		return policy, err
	}
	byKey := indexEntries(entries)

	maxEntry, ok := byKey["max_attempts"]
	if !ok {
		return policy, &configError{path: path + ".max_attempts", node: node, msg: "field is required"}
	}
	maxAttempts, err := validatePositiveIntNode(maxEntry.value, path+".max_attempts")
	if err != nil {
		return policy, err
	}
	policy.MaxAttempts = maxAttempts

	if delayEntry, ok := byKey["delay"]; ok {
		delay, derr := validateDurationNode(delayEntry.value, path+".delay", true)
		if derr != nil {
			return policy, derr
		}
		policy.Delay = delay
	}
	if backoffEntry, ok := byKey["backoff"]; ok {
		backoff, berr := validateBackoffNode(backoffEntry.value, path+".backoff")
		if berr != nil {
			return policy, berr
		}
		policy.Backoff = backoff
	}
	if maxDelayEntry, ok := byKey["max_delay"]; ok {
		maxDelay, derr := validateDurationNode(maxDelayEntry.value, path+".max_delay", false)
		if derr != nil {
			return policy, derr
		}
		if maxDelay < policy.Delay {
			return policy, &configError{
				path: path + ".max_delay",
				node: maxDelayEntry.value,
				msg:  "must be greater than or equal to delay",
			}
		}
		policy.MaxDelay = maxDelay
	}
	return policy, nil
}

func validateFailureActionNode(node *yaml.Node, path string) (FailureAction, error) {
	if node == nil || node.Kind == yaml.AliasNode || node.Kind != yaml.ScalarNode || node.Tag != "!!str" {
		return "", &configError{path: path, node: node, msg: `expected "abort" or "goto"`}
	}
	switch FailureAction(node.Value) {
	case FailureActionAbort, FailureActionGoto:
		return FailureAction(node.Value), nil
	default:
		return "", &configError{path: path, node: node, msg: `expected "abort" or "goto"`}
	}
}

func validateBackoffNode(node *yaml.Node, path string) (BackoffKind, error) {
	if node == nil || node.Kind == yaml.AliasNode || node.Kind != yaml.ScalarNode || node.Tag != "!!str" {
		return "", &configError{path: path, node: node, msg: `expected "fixed" or "exponential"`}
	}
	switch BackoffKind(node.Value) {
	case BackoffFixed, BackoffExponential:
		return BackoffKind(node.Value), nil
	default:
		return "", &configError{path: path, node: node, msg: `expected "fixed" or "exponential"`}
	}
}

func validateFailureGotoNode(node *yaml.Node, path string, stepIndexes map[string]int, currentIndex int) (string, error) {
	if node == nil || node.Kind == yaml.AliasNode || node.Kind != yaml.ScalarNode || node.Tag != "!!str" {
		return "", &configError{path: path, node: node, msg: "expected step id string"}
	}
	target := node.Value
	targetIndex, ok := stepIndexes[target]
	if !ok {
		return "", &configError{path: path, node: node, msg: "references an unknown step"}
	}
	if currentIndex >= 0 && targetIndex == currentIndex {
		return "", &configError{path: path, node: node, msg: "must not target the current step; use retry instead"}
	}
	return target, nil
}

func validatePositiveIntNode(node *yaml.Node, path string) (int, error) {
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

func validateDurationNode(node *yaml.Node, path string, allowZero bool) (time.Duration, error) {
	if node == nil || node.Kind == yaml.AliasNode || node.Kind != yaml.ScalarNode || node.Tag != "!!str" {
		return 0, &configError{path: path, node: node, msg: `expected a Go duration string (for example "2s")`}
	}
	d, err := time.ParseDuration(node.Value)
	if err != nil {
		return 0, &configError{path: path, node: node, msg: `invalid duration (use forms like "250ms", "2s", "1m")`}
	}
	if d < 0 {
		return 0, &configError{path: path, node: node, msg: "must not be negative"}
	}
	if !allowZero && d == 0 {
		return 0, &configError{path: path, node: node, msg: "must be a positive duration"}
	}
	return d, nil
}

// RetryDelay returns the wait before retryNumber (1-based) for a policy. It is
// deterministic: fixed waits Delay every time; exponential doubles Delay per
// retry and caps at MaxDelay when MaxDelay is greater than zero. A zero delay
// or non-positive retryNumber returns zero.
func RetryDelay(policy RetryPolicy, retryNumber int) time.Duration {
	if policy.Delay <= 0 || retryNumber <= 0 {
		return 0
	}
	delay := policy.Delay
	if policy.Backoff == BackoffExponential {
		const maxDuration = time.Duration(1<<63 - 1)
		for i := 1; i < retryNumber; i++ {
			if policy.MaxDelay > 0 && delay >= policy.MaxDelay {
				delay = policy.MaxDelay
				break
			}
			if delay > maxDuration/2 {
				delay = maxDuration
				break
			}
			delay *= 2
		}
	}
	if policy.MaxDelay > 0 && delay > policy.MaxDelay {
		delay = policy.MaxDelay
	}
	return delay
}
