package examples

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"alurai/internal/flow"
)

func TestCompleteExampleDemonstratesBoundedRouteAndLoop(t *testing.T) {
	f, err := flow.LoadFile("flow-complete.yaml")
	if err != nil {
		t.Fatalf("LoadFile: %v", err)
	}
	if err := flow.Validate(f, ".."); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	var implement *flow.Step
	routed := map[string]bool{}
	for i := range f.Steps {
		step := &f.Steps[i]
		switch step.ID {
		case "implement":
			implement = step
		case "review", "security":
			if len(step.Routes()) == 0 {
				t.Errorf("step %q must declare at least one route", step.ID)
			}
			for _, route := range step.Routes() {
				if route.Goto() != "implement" || route.MaxRounds() <= 0 {
					t.Errorf("step %q route = goto %q max %d, want implement positive max_rounds", step.ID, route.Goto(), route.MaxRounds())
				}
			}
			routed[step.ID] = true
		}
	}
	if implement == nil {
		t.Fatal("complete example must contain an implement step")
	}
	for _, want := range []string{".Loop.From", ".Loop.Round", ".Loop.Outcome.feedback"} {
		if !strings.Contains(implement.Prompt, want) {
			t.Errorf("implement prompt must demonstrate %s", want)
		}
	}
	if !routed["review"] || !routed["security"] {
		t.Fatal("complete example must demonstrate QA/review and security routes")
	}
}

func TestPublicDocsAvoidLegacyTerm(t *testing.T) {
	paths, err := filepath.Glob(filepath.Join("..", "docs", "*.md"))
	if err != nil {
		t.Fatalf("glob docs: %v", err)
	}
	if len(paths) == 0 {
		t.Fatal("no docs files found")
	}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		if strings.Contains(strings.ToLower(string(data)), "legacy") {
			t.Errorf("%s must not use the term legacy", path)
		}
	}
}
