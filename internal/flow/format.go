package flow

import (
	"fmt"
	"io"
)

// Formatting methods are a defense-in-depth privacy boundary. The AST walker
// rejects whole-object and root-data access, but if a legacy expression ever
// formats a StepOutput, JSONObject, or TemplateData, model JSON values and
// loaded file contents must not appear in prompts or diagnostics.

func (j JSONObject) Format(f fmt.State, _ rune) {
	io.WriteString(f, "[validated JSON output]")
}

func (s StepOutput) Format(f fmt.State, verb rune) {
	switch {
	case verb == 'v' && f.Flag('#'):
		// Keep the old single-field shape without exposing JSON.
		fmt.Fprintf(f, "flow.StepOutput{Output:%q}", s.Output)
	case verb == 'v' && f.Flag('+'):
		fmt.Fprintf(f, "{Output:%s}", s.Output)
	default:
		fmt.Fprintf(f, "{%s}", s.Output)
	}
}

func (l LoopContext) Format(f fmt.State, _ rune) {
	fmt.Fprintf(f, "{From:%q Round:%d Outcome:[validated JSON output]}", l.From, l.Round)
}

func (d TemplateData) Format(f fmt.State, _ rune) {
	io.WriteString(f, "[template data]")
}
