import { Plugin } from "@opencode/plugin";
import { spawn } from "node:child_process";

type AluraiResult = {
  code: number | null;
  stdout: string;
  stderr: string;
  aborted: boolean;
};

type PendingInvocation = {
  input: string;
  saveOutput: boolean;
  expiresAt: number;
};

const SAVE_OUTPUT_FLAG = "--save-output";
const PENDING_TTL_MS = 10 * 60 * 1000;

function runAlurai(
  bin: string,
  args: string[],
  cwd: string,
  signal: AbortSignal,
): Promise<AluraiResult> {
  return new Promise((resolve, reject) => {
    const child = spawn(bin, args, {
      cwd,
      env: process.env,
      stdio: ["ignore", "pipe", "pipe"],
    });
    let stdout = "";
    let stderr = "";
    let settled = false;
    let killTimer: ReturnType<typeof setTimeout> | undefined;

    const abort = () => {
      if (child.exitCode !== null) return;
      try {
        child.kill("SIGINT");
      } catch {}
      killTimer = setTimeout(() => {
        if (child.exitCode === null) {
          try {
            child.kill("SIGKILL");
          } catch {}
        }
      }, 10_000);
      (killTimer as { unref?: () => void }).unref?.();
    };

    const cleanup = () => {
      signal.removeEventListener("abort", abort);
      if (killTimer) clearTimeout(killTimer);
    };

    if (signal.aborted) abort();
    else signal.addEventListener("abort", abort, { once: true });

    child.stdout?.on("data", (chunk) => {
      stdout += chunk.toString();
    });
    child.stderr?.on("data", (chunk) => {
      stderr += chunk.toString();
    });
    child.on("error", (err) => {
      if (settled) return;
      settled = true;
      cleanup();
      reject(err);
    });
    child.on("close", (code) => {
      if (settled) return;
      settled = true;
      cleanup();
      resolve({ code, stdout, stderr, aborted: signal.aborted });
    });
  });
}

function formatResult(result: AluraiResult): string {
  const parts: string[] = [];
  const stdout = result.stdout.trimEnd();
  const stderr = result.stderr.trimEnd();
  if (stdout) parts.push(stdout);
  if ((result.code ?? 1) !== 0 || !stdout) {
    if (stderr) parts.push(stderr);
  }
  parts.push(`exit_code: ${result.code ?? -1}`);
  return parts.join("\n\n");
}

function stripRunFlowCommand(raw: string): string {
  let args = raw;
  if (args === "/run-flow") return "";
  if (
    args.startsWith("/run-flow") &&
    /^\s/.test(args.slice("/run-flow".length))
  ) {
    args = args.slice("/run-flow".length);
  }
  return args.replace(/^\s+/, "");
}

function parseRunFlowArgs(raw: string): {
  input: string;
  saveOutput: boolean;
  label: string;
} {
  const args = stripRunFlowCommand(raw);
  const label = args ? `/run-flow ${args}` : "/run-flow";

  let input = args;
  let saveOutput = false;
  // Only standalone flags immediately after /run-flow are parsed. The loop
  // accepts repeated flags; `--` ends flag parsing and leaves the rest as
  // literal input. The first non-flag token also ends flag parsing.
  while (input !== "") {
    const match = input.match(/^(\S+)(?:\s+([\s\S]*))?$/);
    if (!match) break;
    const token = match[1];
    const rest = match[2] ?? "";
    if (token === SAVE_OUTPUT_FLAG) {
      saveOutput = true;
      input = rest;
      continue;
    }
    if (token === "--") {
      input = rest;
      break;
    }
    break;
  }
  return { input, saveOutput, label };
}

function formatRequest(input: string, saveOutput: boolean): string {
  return JSON.stringify({ input, save_output: saveOutput }, null, 2);
}

export default Plugin.define({
  id: "alurai",
  async setup(ctx) {
    const pending = new Map<string, PendingInvocation[]>();

    const pruneExpired = (now: number) => {
      for (const [sessionID, queue] of pending) {
        const live = queue.filter((item) => item.expiresAt > now);
        if (live.length === 0) pending.delete(sessionID);
        else if (live.length !== queue.length) pending.set(sessionID, live);
      }
    };

    const enqueue = (sessionID: string, invocation: PendingInvocation) => {
      pruneExpired(Date.now());
      const queue = pending.get(sessionID);
      if (queue) queue.push(invocation);
      else pending.set(sessionID, [invocation]);
    };

    const discard = (sessionID: string, invocation: PendingInvocation) => {
      const queue = pending.get(sessionID);
      if (!queue) return;
      const next = queue.filter((queued) => queued !== invocation);
      if (next.length === 0) pending.delete(sessionID);
      else pending.set(sessionID, next);
    };

    const take = (sessionID: string): PendingInvocation | undefined => {
      pruneExpired(Date.now());
      const queue = pending.get(sessionID);
      if (!queue || queue.length === 0) return undefined;
      const invocation = queue.shift()!;
      if (queue.length === 0) pending.delete(sessionID);
      return invocation;
    };

    await ctx.command.transform((editor) => {
      editor.add({
        name: "run-flow",
        description:
          "Run this project's Alurai flow and return the final report (leading --save-output flags save artifacts)",
        execute: async ({ sessionID, prompt, delivery }) => {
          const raw =
            typeof (prompt as { text?: unknown })?.text === "string"
              ? (prompt as { text: string }).text
              : "";
          const { input, saveOutput, label } = parseRunFlowArgs(raw);
          const instruction = [
            `The user ran ${label}.`,
            "",
            "Call the Alurai tool `alurai_run` exactly once. The plugin binds this invocation's parsed input and save flag; the arguments are:",
            "```json",
            formatRequest(input, saveOutput),
            "```",
            "",
            "Do not call any other tools, do not run shell commands yourself, and do not answer or analyze the flow task yourself; `alurai_run` runs the project's Alurai flow, including all steps and web research.",
            "Reply with the tool content exactly as returned (keep the report fields, stderr/detail lines, and exit code intact). Do not summarize or rewrite it.",
          ].join("\n");
          const invocation: PendingInvocation = {
            input,
            saveOutput,
            expiresAt: Date.now() + PENDING_TTL_MS,
          };
          // Bind the parsed arguments to this invocation so the tool does not
          // depend on the model forwarding them verbatim.
          enqueue(sessionID, invocation);
          try {
            await ctx.session.synthetic({
              sessionID,
              text: instruction,
              description: label,
              delivery,
            });
          } catch (err) {
            discard(sessionID, invocation);
            throw err;
          }
        },
      });
    });

    await ctx.tool.transform((editor) => {
      editor.add({
        name: "alurai_run",
        description:
          "Run this project's Alurai flow with the given input in native OpenCode child sessions. Returns the Alurai report and exit code.",
        options: { codemode: false },
        input: {
          type: "object",
          properties: {
            input: {
              type: "string",
              description: "Verbatim flow input text (may be empty).",
            },
            save_output: {
              type: "boolean",
              description:
                "Save run artifacts and logs under .alurai/runs/ (default false).",
            },
          },
          required: ["input"],
          additionalProperties: false,
        },
        execute: async (_input, context) => {
          const invocation = take(context.sessionID);
          if (!invocation) {
            return {
              content:
                "error: alurai_run failed: no pending /run-flow invocation for this session; run /run-flow first",
            };
          }
          const { input: text, saveOutput } = invocation;

          let dir = ctx.location?.directory;
          try {
            const session = await ctx.session.get({
              sessionID: context.sessionID,
            });
            const sessionDir = (
              session as { location?: { directory?: string } }
            )?.location?.directory;
            if (sessionDir) dir = sessionDir;
          } catch {}
          if (!dir) dir = process.cwd();

          const bin = process.env.ALURAI_BIN?.trim() || "alurai";
          const args = [
            "run",
            "-parent-session",
            context.sessionID,
            "-dir",
            ".",
          ];
          if (saveOutput) args.push("-save-output");
          if (text !== "") args.push("-input", text);

          try {
            const result = await runAlurai(bin, args, dir, context.signal);
            if (result.aborted) {
              throw new Error("alurai run canceled");
            }
            return { content: formatResult(result) };
          } catch (err) {
            if (context.signal.aborted) throw err;
            const message = err instanceof Error ? err.message : String(err);
            return { content: `error: alurai_run failed: ${message}` };
          }
        },
      });
    });
  },
});
