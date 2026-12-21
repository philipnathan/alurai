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
  flow?: string;
  expiresAt: number;
};

const SAVE_OUTPUT_FLAGS = ["--save-output", "-save-output"];
const FLOW_FLAGS = ["--flow", "-flow"];
const FLOW_FLAG_PREFIXES = ["--flow=", "-flow="];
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

type ParsedRunFlow = {
  input: string;
  saveOutput: boolean;
  flow?: string;
  label: string;
  error?: string;
};

function isRecognizedFlagToken(token: string): boolean {
  return (
    SAVE_OUTPUT_FLAGS.includes(token) ||
    FLOW_FLAGS.includes(token) ||
    token === "--" ||
    FLOW_FLAG_PREFIXES.some((prefix) => token.startsWith(prefix))
  );
}

function parseRunFlowArgs(raw: string): ParsedRunFlow {
  const args = stripRunFlowCommand(raw);
  const label = args ? `/run-flow ${args}` : "/run-flow";

  let input = args;
  let saveOutput = false;
  let flow: string | undefined;
  // Only standalone flags immediately after /run-flow are parsed. The loop
  // accepts repeated flags; `--` ends flag parsing and leaves the rest as
  // literal input. The first non-flag token also ends flag parsing.
  while (input !== "") {
    const match = input.match(/^(\S+)(?:\s+([\s\S]*))?$/);
    if (!match) break;
    const token = match[1];
    const rest = match[2] ?? "";
    if (SAVE_OUTPUT_FLAGS.includes(token)) {
      saveOutput = true;
      input = rest;
      continue;
    }
    if (FLOW_FLAGS.includes(token)) {
      if (rest === "") {
        return {
          input,
          saveOutput,
          label,
          error: "--flow requires a non-empty path",
        };
      }
      const valueMatch = rest.match(/^(\S+)(?:\s+([\s\S]*))?$/);
      if (!valueMatch) {
        return {
          input,
          saveOutput,
          label,
          error: "--flow requires a non-empty path",
        };
      }
      const value = valueMatch[1];
      if (isRecognizedFlagToken(value)) {
        return {
          input,
          saveOutput,
          label,
          error: "--flow requires a non-empty path",
        };
      }
      flow = value;
      input = valueMatch[2] ?? "";
      continue;
    }
    const flowPrefix = FLOW_FLAG_PREFIXES.find((prefix) =>
      token.startsWith(prefix),
    );
    if (flowPrefix) {
      const value = token.slice(flowPrefix.length);
      if (value === "") {
        return {
          input,
          saveOutput,
          label,
          error: "--flow requires a non-empty path",
        };
      }
      flow = value;
      input = rest;
      continue;
    }
    if (token === "--") {
      input = rest;
      break;
    }
    break;
  }
  return { input, saveOutput, flow, label };
}

function formatRequest(
  input: string,
  saveOutput: boolean,
  flow?: string,
): string {
  const request: { input: string; flow?: string; save_output: boolean } = {
    input,
  };
  if (flow !== undefined) request.flow = flow;
  request.save_output = saveOutput;
  return JSON.stringify(request, null, 2);
}

export default Plugin.define({
  id: "alurai",
  async setup(ctx) {
    const pending = new Map<string, PendingInvocation[]>();

    const resolveProjectDir = async (sessionID: string): Promise<string> => {
      let dir = ctx.location?.directory;
      try {
        const session = await ctx.session.get({ sessionID });
        const sessionDir = (
          session as { location?: { directory?: string } }
        )?.location?.directory;
        if (sessionDir) dir = sessionDir;
      } catch {}
      if (!dir) dir = process.cwd();
      return dir;
    };

    const validateFlowBeforeRun = async (
      flow: string | undefined,
      dir: string,
    ) => {
      const bin = process.env.ALURAI_BIN?.trim() || "alurai";
      const args = ["validate"];
      if (flow !== undefined) args.push("-flow", flow);
      let result: AluraiResult;
      try {
        result = await runAlurai(bin, args, dir, new AbortController().signal);
      } catch (err) {
        const message = err instanceof Error ? err.message : String(err);
        throw new Error(`/run-flow: failed to validate flow: ${message}`);
      }
      if (result.code !== 0) {
        const detail =
          result.stderr.trim() || result.stdout.trim() || "flow validation failed";
        throw new Error(`/run-flow: ${detail}`);
      }
    };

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
          "Run this project's Alurai flow and return the final report. Leading flags: --flow <path> or --flow=<path> (aliases -flow/-flow=) selects a flow file; --save-output saves artifacts; -- ends flag parsing.",
        execute: async ({ sessionID, prompt, delivery }) => {
          const raw =
            typeof (prompt as { text?: unknown })?.text === "string"
              ? (prompt as { text: string }).text
              : "";
          const { input, saveOutput, flow, label, error } =
            parseRunFlowArgs(raw);
          if (error) {
            throw new Error(`/run-flow: ${error}`);
          }
          const dir = await resolveProjectDir(sessionID);
          await validateFlowBeforeRun(flow, dir);
          const instruction = [
            `The user ran ${label}.`,
            "",
            "Call the Alurai tool `alurai_run` exactly once. The plugin binds this invocation's parsed input, flow selection, and save flag; the arguments are:",
            "```json",
            formatRequest(input, saveOutput, flow),
            "```",
            "",
            "Do not call any other tools, do not run shell commands yourself, and do not answer or analyze the flow task yourself; `alurai_run` runs the selected Alurai flow, including all steps and web research.",
            "Reply with the tool content exactly as returned (keep the report fields, stderr/detail lines, and exit code intact). Do not summarize or rewrite it.",
          ].join("\n");
          const invocation: PendingInvocation = {
            input,
            saveOutput,
            expiresAt: Date.now() + PENDING_TTL_MS,
          };
          if (flow !== undefined) invocation.flow = flow;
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
          const { input: text, saveOutput, flow } = invocation;

          const dir = await resolveProjectDir(context.sessionID);

          const bin = process.env.ALURAI_BIN?.trim() || "alurai";
          const args = [
            "run",
            "-parent-session",
            context.sessionID,
            "-dir",
            ".",
          ];
          if (flow !== undefined) args.push("-flow", flow);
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
