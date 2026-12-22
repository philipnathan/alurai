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
		{"submits the command as a regular user chat prompt", strings.Contains(plugin, "ctx.session.prompt") && strings.Contains(plugin, "text: label") && strings.Contains(plugin, `kind: "instruction"`)},
		{"parses --save-output in the plugin", strings.Contains(plugin, "parseRunFlowArgs") && strings.Contains(plugin, "--save-output")},
		{"parses --flow and --flow= in the plugin", strings.Contains(plugin, "parseRunFlowArgs") && strings.Contains(plugin, `"--flow"`) && strings.Contains(plugin, `"--flow="`)},
		{"accepts -flow/-save-output aliases in the plugin", strings.Contains(plugin, `"-flow"`) && strings.Contains(plugin, `"-flow="`) && strings.Contains(plugin, `"-save-output"`)},
		{"parses --resume and --resume= aliases in the plugin", strings.Contains(plugin, `"--resume"`) && strings.Contains(plugin, `"--resume="`) && strings.Contains(plugin, `"-resume"`) && strings.Contains(plugin, `"-resume="`)},
		{"pre-checks resume before hidden instruction", strings.Contains(plugin, `["resume", "-check", "-dir", "."]`) && strings.Contains(plugin, "runResumeCheck")},
		{"spawns alurai resume for pending resume invocations", strings.Contains(plugin, `"resume",`) && strings.Contains(plugin, "invocation.kind === \"resume\"")},
		{"forwards -flow from the pending invocation", strings.Contains(plugin, `args.push("-flow", flow)`)},
		{"rejects incomplete --flow before user prompt", strings.Contains(plugin, "--flow requires a non-empty path") && strings.Contains(plugin, "if (error)")},
		{"validates selected flow before user prompt", strings.Contains(plugin, "validateFlowBeforeRun") && strings.Contains(plugin, `const args = ["validate"]`)},
		{"parses only leading flags in a loop", strings.Contains(plugin, "parseRunFlowArgs") && strings.Contains(plugin, "while (input !==") && strings.Contains(plugin, "SAVE_OUTPUT_FLAGS.includes(token)") && strings.Contains(plugin, `token === "--"`)},
		{"binds parsed arguments to a pending invocation", strings.Contains(plugin, "PendingInvocation") && strings.Contains(plugin, "enqueue(sessionID") && strings.Contains(plugin, "take(context.sessionID)") && strings.Contains(plugin, "no pending /run-flow invocation")},
		{"registers alurai_run tool", strings.Contains(plugin, `name: "alurai_run"`)},
		{"uses child sessions parent id", strings.Contains(plugin, `"-parent-session"`)},
		{"tool schema takes no required input properties", strings.Contains(plugin, "properties: {}") && strings.Contains(plugin, "additionalProperties: false") && !strings.Contains(plugin, `required: ["input"]`) && !strings.Contains(plugin, "save_output")},
		{"hidden instruction omits request arguments", strings.Contains(plugin, "GENERIC_INSTRUCTION") && strings.Contains(plugin, "exactly once without arguments") && !strings.Contains(plugin, "```json") && !strings.Contains(plugin, "formatRequest")},
		{"passes -save-output only when requested", strings.Contains(plugin, `if (saveOutput) args.push("-save-output")`)},
		{"parses the deterministic Alurai report", strings.Contains(plugin, "function parseRunReport") && strings.Contains(plugin, `artifactsLine.line.startsWith("artifacts: ")`)},
		{"formats chat Markdown output and metadata", strings.Contains(plugin, "function formatChatResult") && strings.Contains(plugin, `- **Status:** succeeded`) && strings.Contains(plugin, `- **Artifacts:**`)},
		{"maps failures to fixed safe categories", strings.Contains(plugin, "function safeFailureReason") && strings.Contains(plugin, "step output failed validation") && strings.Contains(plugin, "step execution failed")},
		{"sanitizes chat metadata and preflight errors", strings.Contains(plugin, "function sanitizeMetadata") && strings.Contains(plugin, "function safeValidationErrorMessage")},
		{"streams safe step progress from stderr", strings.Contains(plugin, "function reportProgress") && strings.Contains(plugin, `status: "Alurai: starting"`) && strings.Contains(plugin, "onStderrLine")},
		{"injects the hidden instruction into model context only", strings.Contains(plugin, "function injectAluraiInstruction") && strings.Contains(plugin, `kind: "instruction"`) && strings.Contains(plugin, "lastUserIndex")},
		{"requests verbatim Markdown passthrough", strings.Contains(plugin, "reply with its content exactly as returned") && strings.Contains(plugin, "Do not wrap it in a code fence")},
		{"registers a context hook for instruction injection and progress filtering", strings.Contains(plugin, `hook("context"`) && strings.Contains(plugin, "filterContextEvent =") && strings.Contains(plugin, "function isAluraiProgressNoticeMessage") && strings.Contains(plugin, "record.messages.filter") && strings.Contains(plugin, `source === "subagent"`) && strings.Contains(plugin, `source === "shell"`) && strings.Contains(plugin, `source === "codemode"`)},
		{"reports actual missing flow path names in preflight errors", strings.Contains(plugin, `flow file not found: "([^"`)},
		{"does not emit synthetic chat notices", !strings.Contains(plugin, "ctx.session.synthetic") && !strings.Contains(plugin, "reportChatProgress")},
		{"does not remove native background-result notifications", !strings.Contains(plugin, "isAluraiBackgroundResultMessage") && !strings.Contains(plugin, "retainedChildIDs") && !strings.Contains(plugin, "knownChildIDs") && !strings.Contains(plugin, "activeRuns") && !strings.Contains(plugin, "ALURAI_PLUGIN_CHILD_EVENTS") && !strings.Contains(plugin, "alurai-child-session: ")},
		{"does not leak raw exit_code in chat content", !strings.Contains(plugin, "exit_code:") && !strings.Contains(plugin, "exit_code")},
		{"does not depend on alurai-runner agent", !strings.Contains(plugin, "alurai-runner")},
	}
	for _, tc := range checks {
		if !tc.ok {
			t.Errorf("RunFlowPlugin failed check: %s", tc.name)
		}
	}
}
