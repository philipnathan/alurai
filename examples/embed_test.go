package examples

import (
	"strings"
	"testing"
)

func TestRunFlowPluginTemplate(t *testing.T) {
	plugin := RunFlowPlugin
	checks := []struct {
		name string
		ok   bool
	}{
		{"defines alurai plugin", strings.Contains(plugin, `id: "alurai"`)},
		{"registers /run-flow command via command transform", strings.Contains(plugin, "ctx.command.transform") && strings.Contains(plugin, `name: "run-flow"`)},
		{"hands the command to the current agent via synthetic message", strings.Contains(plugin, "ctx.session.synthetic") && strings.Contains(plugin, "description: label")},
		{"parses --save-output in the plugin", strings.Contains(plugin, "parseRunFlowArgs") && strings.Contains(plugin, "--save-output")},
		{"parses --flow and --flow= in the plugin", strings.Contains(plugin, "parseRunFlowArgs") && strings.Contains(plugin, `"--flow"`) && strings.Contains(plugin, `"--flow="`)},
		{"accepts -flow/-save-output aliases in the plugin", strings.Contains(plugin, `"-flow"`) && strings.Contains(plugin, `"-flow="`) && strings.Contains(plugin, `"-save-output"`)},
		{"forwards -flow from the pending invocation", strings.Contains(plugin, `args.push("-flow", flow)`)},
		{"rejects incomplete --flow before synthetic prompt", strings.Contains(plugin, "--flow requires a non-empty path") && strings.Contains(plugin, "if (error)")},
		{"validates selected flow before synthetic prompt", strings.Contains(plugin, "validateFlowBeforeRun") && strings.Contains(plugin, `const args = ["validate"]`)},
		{"parses only leading flags in a loop", strings.Contains(plugin, "parseRunFlowArgs") && strings.Contains(plugin, "while (input !==") && strings.Contains(plugin, "SAVE_OUTPUT_FLAGS.includes(token)") && strings.Contains(plugin, `token === "--"`)},
		{"binds parsed arguments to a pending invocation", strings.Contains(plugin, "PendingInvocation") && strings.Contains(plugin, "enqueue(sessionID") && strings.Contains(plugin, "take(context.sessionID)") && strings.Contains(plugin, "no pending /run-flow invocation")},
		{"registers alurai_run tool", strings.Contains(plugin, `name: "alurai_run"`)},
		{"uses child sessions parent id", strings.Contains(plugin, `"-parent-session"`)},
		{"accepts save_output input", strings.Contains(plugin, "save_output")},
		{"passes -save-output only when requested", strings.Contains(plugin, `if (saveOutput) args.push("-save-output")`)},
		{"does not depend on alurai-runner agent", !strings.Contains(plugin, "alurai-runner")},
	}
	for _, tc := range checks {
		if !tc.ok {
			t.Errorf("RunFlowPlugin failed check: %s", tc.name)
		}
	}
}
