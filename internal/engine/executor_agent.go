package engine

import (
	"context"
	"fmt"

	"alurai/internal/flow"
)

// agentExecutor runs an "agent" step: render the prompt, then call the harness.
type agentExecutor struct{}

var _ StepExecutor = (*agentExecutor)(nil)

func (e *agentExecutor) Execute(ctx context.Context, env *StepEnv, step flow.Step) (StepResult, error) {
	prompt, err := flow.Render(step.Prompt, flow.NewTemplateDataWithLoop(env.Dir, env.Input, env.Steps, env.Loop))
	if err != nil {
		return StepResult{Prompt: step.Prompt}, fmt.Errorf("failed to render prompt: %w", err)
	}

	res := StepResult{Prompt: prompt}
	ar, err := env.Harness.Run(ctx, AgentRequest{
		Dir:    env.Dir,
		Prompt: prompt,
		Agent:  step.Agent,
		Model:  step.Model,
		Title:  "Alurai: " + step.ID,
	})
	res.Output = ar.Output
	res.SessionID = ar.SessionID
	res.Raw = ar.Raw
	res.Stderr = ar.Stderr
	res.ExitCode = ar.ExitCode
	res.ToolErrors = ar.ToolErrors
	if err != nil {
		return res, err
	}
	return res, nil
}
