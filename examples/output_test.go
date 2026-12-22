package examples

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"alurai/internal/flow"
)

func TestExampleFlowsValidateOffline(t *testing.T) {
	for _, name := range []string{"flow.yaml", "flow-complete.yaml"} {
		t.Run(name, func(t *testing.T) {
			f, err := flow.LoadFile(name)
			if err != nil {
				t.Fatalf("LoadFile(%s): %v", name, err)
			}
			if err := flow.Validate(f, ".."); err != nil {
				t.Fatalf("Validate(%s): %v", name, err)
			}
		})
	}
}

func TestCompleteExampleUsesValidatedJSONOutput(t *testing.T) {
	data, err := flow.LoadFile("flow-complete.yaml")
	if err != nil {
		t.Fatalf("LoadFile: %v", err)
	}
	if err := flow.Validate(data, ".."); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	var review, report *flow.Step
	for i := range data.Steps {
		switch data.Steps[i].ID {
		case "review":
			review = &data.Steps[i]
		case "report":
			report = &data.Steps[i]
		}
	}
	if review == nil || review.OutputSchema() == nil {
		t.Fatal("complete example must declare an output contract on the review step")
	}
	if report == nil || !strings.Contains(report.Prompt, ".Steps.review.JSON.verdict") || !strings.Contains(report.Prompt, ".Steps.review.JSON.feedback") {
		t.Fatal("complete example must reference required JSON fields from a later step")
	}
}

func TestCompleteExampleUsesPromptFileAndFailurePolicies(t *testing.T) {
	f, err := flow.LoadFile("flow-complete.yaml")
	if err != nil {
		t.Fatalf("LoadFile: %v", err)
	}
	if err := flow.Validate(f, ".."); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	var plan, implement, security *flow.Step
	for i := range f.Steps {
		switch f.Steps[i].ID {
		case "plan":
			plan = &f.Steps[i]
		case "implement":
			implement = &f.Steps[i]
		case "security":
			security = &f.Steps[i]
		}
	}
	if plan == nil || plan.PromptFile != "examples/skills/plan/SKILL.md" || plan.Prompt != "" {
		t.Fatalf("plan step must demonstrate prompt_file: %+v", plan)
	}
	tmpl, err := plan.PromptTemplate("..")
	if err != nil {
		t.Fatalf("plan PromptTemplate: %v", err)
	}
	if !strings.Contains(tmpl, "{{ .Input }}") {
		t.Errorf("example skill file was not loaded/rendered: %q", tmpl)
	}
	if implement == nil || !strings.Contains(implement.Prompt, ".Failure.Step") ||
		!strings.Contains(implement.Prompt, ".Failure.Round") ||
		!strings.Contains(implement.Prompt, ".Failure.Error") {
		t.Error("complete example implement prompt must demonstrate .Failure fields")
	}
	flowPolicy := f.EffectiveOnFailure(0)
	if flowPolicy.Retry.MaxAttempts != 2 || flowPolicy.Retry.Backoff != flow.BackoffExponential ||
		flowPolicy.Retry.Delay <= 0 || flowPolicy.Retry.MaxDelay < flowPolicy.Retry.Delay {
		t.Errorf("flow-level on_failure policy = %+v", flowPolicy)
	}
	if security == nil {
		t.Fatal("missing security step")
	}
	securityPolicy := f.EffectiveOnFailure(3)
	if securityPolicy.Action != flow.FailureActionGoto || securityPolicy.GotoID != "implement" ||
		securityPolicy.MaxRounds != 1 || securityPolicy.Retry.MaxAttempts != 2 ||
		securityPolicy.Retry.Backoff != flow.BackoffFixed {
		t.Errorf("security step on_failure policy = %+v", securityPolicy)
	}
}

func TestWritingFlowsExampleSnippetMatchesCompleteFlow(t *testing.T) {
	doc, err := os.ReadFile(filepath.Join("..", "docs", "02-writing-flows.md"))
	if err != nil {
		t.Fatalf("read docs: %v", err)
	}
	text := string(doc)
	section := strings.Index(text, "## Complete example")
	if section < 0 {
		t.Fatal("docs/02-writing-flows.md is missing the Complete example section")
	}
	open := strings.Index(text[section:], "```yaml\n")
	if open < 0 {
		t.Fatal("Complete example section has no yaml code block")
	}
	start := section + open + len("```yaml\n")
	closeRel := strings.Index(text[start:], "\n```\n")
	if closeRel < 0 {
		t.Fatal("Complete example yaml code block is not closed")
	}
	snippet := text[start:start+closeRel] + "\n"
	file, err := os.ReadFile("flow-complete.yaml")
	if err != nil {
		t.Fatalf("read flow-complete.yaml: %v", err)
	}
	if snippet != string(file) {
		t.Errorf("docs/02-writing-flows.md complete example snippet is out of sync with examples/flow-complete.yaml")
	}
}
