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
			if err := flow.Validate(f, "."); err != nil {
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
	if err := flow.Validate(data, "."); err != nil {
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
