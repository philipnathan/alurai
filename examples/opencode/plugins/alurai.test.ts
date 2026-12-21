import {
  afterAll,
  afterEach,
  beforeAll,
  describe,
  expect,
  mock,
  test,
} from "bun:test"
import { chmodSync, mkdtempSync, rmSync, writeFileSync } from "node:fs"
import { tmpdir } from "node:os"
import { join } from "node:path"

// The plugin imports the OpenCode plugin API only to register itself. Stub it
// so this test can exercise the real command/tool handlers outside OpenCode.
mock.module("@opencode/plugin", () => ({
  Plugin: { define: (plugin: unknown) => plugin },
}))

const { default: plugin } = await import("./alurai.ts")

type CommandDef = {
  execute: (input: {
    sessionID: string
    prompt?: { text?: string }
    delivery: string
  }) => Promise<void>
}

type ToolDef = {
  execute: (
    input: { input?: string; save_output?: boolean },
    context: { sessionID: string; signal: AbortSignal },
  ) => Promise<{ content: string }>
}

type SyntheticPayload = {
  sessionID: string
  text: string
  description: string
  delivery: string
}

type Harness = {
  command: CommandDef
  tool: ToolDef
  synthetic: SyntheticPayload[]
}

let tempDir = ""
let fakeBin = ""
let originalAluraiBin: string | undefined
const realDateNow = Date.now

beforeAll(() => {
  tempDir = mkdtempSync(join(tmpdir(), "alurai-plugin-test-"))
  fakeBin = join(tempDir, "alurai-fake")
  writeFileSync(
    fakeBin,
    [
      "#!/bin/sh",
      "printf 'fake-alurai'",
      'for arg in "$@"; do printf \' [%s]\' "$arg"; done',
      "printf '\\n'",
      "exit 0",
      "",
    ].join("\n"),
  )
  chmodSync(fakeBin, 0o755)
  originalAluraiBin = process.env.ALURAI_BIN
  process.env.ALURAI_BIN = fakeBin
})

afterAll(() => {
  if (originalAluraiBin === undefined) delete process.env.ALURAI_BIN
  else process.env.ALURAI_BIN = originalAluraiBin
  rmSync(tempDir, { recursive: true, force: true })
})

afterEach(() => {
  Date.now = realDateNow
})

async function createHarness(): Promise<Harness> {
  let command: CommandDef | undefined
  let tool: ToolDef | undefined
  const synthetic: SyntheticPayload[] = []

  const ctx = {
    location: { directory: tempDir },
    command: {
      transform: async (fn: (editor: { add: (def: CommandDef) => void }) => void) =>
        fn({ add: (def: CommandDef) => (command = def) }),
    },
    tool: {
      transform: async (fn: (editor: { add: (def: ToolDef) => void }) => void) =>
        fn({ add: (def: ToolDef) => (tool = def) }),
    },
    session: {
      synthetic: async (payload: SyntheticPayload) => {
        synthetic.push(payload)
      },
      get: async () => ({ location: { directory: tempDir } }),
    },
  }

  await plugin.setup(ctx)
  if (!command || !tool) throw new Error("plugin did not register command and tool")
  return { command, tool, synthetic }
}

function requestFromInstruction(text: string): {
  input: string
  save_output: boolean
} {
  const match = text.match(/```json\n([\s\S]*?)\n```/)
  if (!match) throw new Error(`instruction has no JSON block:\n${text}`)
  return JSON.parse(match[1])
}

async function runFlow(
  h: Harness,
  typed: string,
  sessionID = "ses_test",
): Promise<SyntheticPayload> {
  await h.command.execute({
    sessionID,
    prompt: { text: typed },
    delivery: "immediate",
  })
  const payload = h.synthetic.at(-1)
  if (!payload) throw new Error("command did not send a synthetic message")
  return payload
}

function toolContext(sessionID = "ses_test") {
  return { sessionID, signal: new AbortController().signal }
}

describe("parseRunFlowArgs via /run-flow handler", () => {
  const cases: Array<{
    name: string
    typed: string
    input: string
    saveOutput: boolean
  }> = [
    {
      name: "plain input",
      typed: "/run-flow riset X",
      input: "riset X",
      saveOutput: false,
    },
    {
      name: "leading save flag",
      typed: "/run-flow --save-output riset X",
      input: "riset X",
      saveOutput: true,
    },
    {
      name: "repeated leading save flags",
      typed: "/run-flow --save-output --save-output riset X",
      input: "riset X",
      saveOutput: true,
    },
    {
      name: "trailing flag is literal input",
      typed: "/run-flow riset X --save-output",
      input: "riset X --save-output",
      saveOutput: false,
    },
    {
      name: "leading flag with trailing literal input",
      typed: "/run-flow --save-output riset X --save-output",
      input: "riset X --save-output",
      saveOutput: true,
    },
    {
      name: "flag in the middle is input",
      typed: "/run-flow riset --save-output X",
      input: "riset --save-output X",
      saveOutput: false,
    },
    {
      name: "separator makes leading flag literal",
      typed: "/run-flow -- --save-output riset",
      input: "--save-output riset",
      saveOutput: false,
    },
    {
      name: "flag before separator",
      typed: "/run-flow --save-output -- --save-output riset",
      input: "--save-output riset",
      saveOutput: true,
    },
    {
      name: "repeated flags before separator",
      typed: "/run-flow --save-output --save-output -- riset",
      input: "riset",
      saveOutput: true,
    },
    {
      name: "separator only",
      typed: "/run-flow --",
      input: "",
      saveOutput: false,
    },
    {
      name: "unknown leading token stays input",
      typed: "/run-flow --other riset",
      input: "--other riset",
      saveOutput: false,
    },
    {
      name: "flag only",
      typed: "/run-flow --save-output",
      input: "",
      saveOutput: true,
    },
    {
      name: "no arguments",
      typed: "/run-flow",
      input: "",
      saveOutput: false,
    },
    {
      name: "separator text is not the flag",
      typed: "/run-flow riset--save-output",
      input: "riset--save-output",
      saveOutput: false,
    },
  ]

  for (const tc of cases) {
    test(tc.name, async () => {
      const h = await createHarness()
      const payload = await runFlow(h, tc.typed)
      expect(payload.description).toBe(tc.typed)
      expect(requestFromInstruction(payload.text)).toEqual({
        input: tc.input,
        save_output: tc.saveOutput,
      })
    })
  }
})

describe("alurai_run tool uses the pending /run-flow invocation", () => {
  test("ignores model-supplied arguments and uses the plugin-parsed ones", async () => {
    const h = await createHarness()
    await runFlow(h, "/run-flow --save-output riset X")

    const result = await h.tool.execute(
      { input: "model changed this", save_output: false },
      toolContext(),
    )

    expect(result.content).toContain("[run]")
    expect(result.content).toContain("[-parent-session] [ses_test]")
    expect(result.content).toContain("[-dir] [.]")
    expect(result.content).toContain("[-save-output]")
    expect(result.content).toContain("[-input] [riset X]")
    expect(result.content).not.toContain("model changed this")
    expect(result.content).not.toContain("riset X --save-output")
    expect(result.content).toContain("exit_code: 0")
  })

  test("treats a trailing --save-output as literal input", async () => {
    const h = await createHarness()
    await runFlow(h, "/run-flow riset X --save-output")

    const result = await h.tool.execute(
      { input: "riset X", save_output: true },
      toolContext(),
    )

    expect(result.content).toContain("[-input] [riset X --save-output]")
    expect(result.content).not.toContain("[-save-output]")
  })

  test("does not add -save-output when the flag was absent, even if the model asks", async () => {
    const h = await createHarness()
    await runFlow(h, "/run-flow riset X")

    const result = await h.tool.execute(
      { input: "riset X", save_output: true },
      toolContext(),
    )

    expect(result.content).toContain("[-input] [riset X]")
    expect(result.content).not.toContain("[-save-output]")
  })

  test("omits -input for empty input", async () => {
    const h = await createHarness()
    await runFlow(h, "/run-flow --save-output")

    const result = await h.tool.execute({ input: "ignored" }, toolContext())

    expect(result.content).toContain("[-save-output]")
    expect(result.content).not.toContain("[-input]")
  })

  test("fails without spawning when there is no pending invocation", async () => {
    const h = await createHarness()
    process.env.ALURAI_BIN = "/nonexistent/alurai"
    try {
      const result = await h.tool.execute(
        { input: "riset X", save_output: true },
        toolContext("ses_other"),
      )
      expect(result.content).toContain("no pending /run-flow invocation")
      expect(result.content).not.toContain("fake-alurai")
    } finally {
      process.env.ALURAI_BIN = fakeBin
    }
  })

  test("consumes the pending invocation exactly once", async () => {
    const h = await createHarness()
    await runFlow(h, "/run-flow riset X")

    const first = await h.tool.execute({ input: "riset X" }, toolContext())
    const second = await h.tool.execute({ input: "riset X" }, toolContext())

    expect(first.content).toContain("fake-alurai")
    expect(second.content).toContain("no pending /run-flow invocation")
  })

  test("keeps pending invocations per session and in order", async () => {
    const h = await createHarness()
    await runFlow(h, "/run-flow first", "ses_a")
    await runFlow(h, "/run-flow --save-output second", "ses_a")
    await runFlow(h, "/run-flow other", "ses_b")

    const b = await h.tool.execute({ input: "x" }, toolContext("ses_b"))
    expect(b.content).toContain("[-input] [other]")

    const a1 = await h.tool.execute({ input: "x" }, toolContext("ses_a"))
    expect(a1.content).toContain("[-input] [first]")
    expect(a1.content).not.toContain("[-save-output]")

    const a2 = await h.tool.execute({ input: "x" }, toolContext("ses_a"))
    expect(a2.content).toContain("[-input] [second]")
    expect(a2.content).toContain("[-save-output]")
  })

  test("expires stale pending invocations", async () => {
    const h = await createHarness()
    Date.now = () => new Date("2026-12-21T00:00:00Z").getTime()
    await runFlow(h, "/run-flow riset X")

    Date.now = () => new Date("2026-12-21T00:11:00Z").getTime()
    const result = await h.tool.execute({ input: "riset X" }, toolContext())
    expect(result.content).toContain("no pending /run-flow invocation")
  })
})
