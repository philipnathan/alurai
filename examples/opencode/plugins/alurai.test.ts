import {
  afterAll,
  afterEach,
  beforeAll,
  describe,
  expect,
  mock,
  test,
} from "bun:test"
import {
  chmodSync,
  existsSync,
  mkdtempSync,
  rmSync,
  writeFileSync,
} from "node:fs"
import { tmpdir } from "node:os"
import { join } from "node:path"

// The plugin imports the OpenCode plugin API only to register itself. Stub it
// so this test can exercise the real command/tool handlers outside OpenCode.
mock.module("@opencode/plugin", () => ({
  Plugin: { define: (plugin: unknown) => plugin },
}))

const { default: plugin } = await import("./alurai.ts")

type CommandDef = {
  description?: string
  execute: (input: {
    sessionID: string
    prompt?: { text?: string }
    delivery: string
  }) => Promise<void>
}

type ToolDef = {
  description?: string
  input?: {
    type?: string
    properties?: Record<string, unknown>
    required?: string[]
    additionalProperties?: boolean
  }
  execute: (
    input: { input?: string; save_output?: boolean; flow?: string },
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
      'if [ "$1" = "validate" ]; then',
      '  if [ -n "$ALURAI_FAKE_VALIDATE_FAIL" ]; then',
      '    printf \'%s\\n\' "$ALURAI_FAKE_VALIDATE_FAIL" >&2',
      "    exit 1",
      "  fi",
      "  printf 'OK\\n'",
      "  exit 0",
      "fi",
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
  flow?: string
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

describe("/run-flow --flow flag parsing and forwarding", () => {
  test("selects a flow and keeps the input and transcript label", async () => {
    const h = await createHarness()
    const typed =
      "/run-flow --flow .alurai/flows/bugfix.yaml perbaiki login timeout"
    const payload = await runFlow(h, typed)
    expect(payload.description).toBe(typed)
    expect(requestFromInstruction(payload.text)).toEqual({
      input: "perbaiki login timeout",
      flow: ".alurai/flows/bugfix.yaml",
      save_output: false,
    })

    const result = await h.tool.execute(
      { input: "ignored" },
      toolContext(),
    )
    expect(result.content).toContain(
      "[run] [-parent-session] [ses_test] [-dir] [.] [-flow] [.alurai/flows/bugfix.yaml] [-input] [perbaiki login timeout]",
    )
    expect(result.content).toContain("exit_code: 0")
  })

  test("accepts --flow=<path> and combines with --save-output in any order", async () => {
    const cases = [
      "/run-flow --save-output --flow=.alurai/flows/development.yaml tambah fitur",
      "/run-flow --flow .alurai/flows/development.yaml --save-output tambah fitur",
      "/run-flow --flow=.alurai/flows/development.yaml --save-output tambah fitur",
      "/run-flow --save-output --flow .alurai/flows/development.yaml tambah fitur",
    ]
    for (const typed of cases) {
      const h = await createHarness()
      const payload = await runFlow(h, typed)
      expect(payload.description).toBe(typed)
      expect(requestFromInstruction(payload.text)).toEqual({
        input: "tambah fitur",
        flow: ".alurai/flows/development.yaml",
        save_output: true,
      })

      const result = await h.tool.execute({ input: "ignored" }, toolContext())
      expect(result.content).toContain("[-flow] [.alurai/flows/development.yaml]")
      expect(result.content).toContain("[-save-output]")
      expect(result.content).toContain("[-input] [tambah fitur]")
      expect(result.content).toContain(
        "[run] [-parent-session] [ses_test] [-dir] [.] [-flow] [.alurai/flows/development.yaml] [-save-output] [-input] [tambah fitur]",
      )
    }
  })

  test("runs selected flow with empty input when no input is given", async () => {
    for (const typed of [
      "/run-flow --flow .alurai/flows/bugfix.yaml",
      "/run-flow --flow=.alurai/flows/bugfix.yaml",
    ]) {
      const h = await createHarness()
      const payload = await runFlow(h, typed)
      expect(payload.description).toBe(typed)
      expect(requestFromInstruction(payload.text)).toEqual({
        input: "",
        flow: ".alurai/flows/bugfix.yaml",
        save_output: false,
      })
      const result = await h.tool.execute({ input: "ignored" }, toolContext())
      expect(result.content).toContain("[-flow] [.alurai/flows/bugfix.yaml]")
      expect(result.content).not.toContain("[-input]")
      expect(result.content).not.toContain("error")
      expect(result.content).toContain("exit_code: 0")
    }
  })

  test("only parses leading flags; later flags and after -- are literal input", async () => {
    const literalCases: Array<{ typed: string; input: string }> = [
      {
        typed: "/run-flow perbaiki login --flow .alurai/flows/bugfix.yaml",
        input: "perbaiki login --flow .alurai/flows/bugfix.yaml",
      },
      {
        typed: "/run-flow -- --flow .alurai/flows/bugfix.yaml menjadi input",
        input: "--flow .alurai/flows/bugfix.yaml menjadi input",
      },
      {
        typed: "/run-flow --other riset",
        input: "--other riset",
      },
    ]
    for (const { typed, input } of literalCases) {
      const h = await createHarness()
      const payload = await runFlow(h, typed)
      expect(payload.description).toBe(typed)
      const request = requestFromInstruction(payload.text)
      expect(request.input).toBe(input)
      expect(request.flow).toBeUndefined()
      expect(request.save_output).toBe(false)
      const result = await h.tool.execute({ input: "ignored" }, toolContext())
      expect(result.content).not.toContain("[-flow]")
      expect(result.content).toContain(`[-input] [${input}]`)
    }

    const h = await createHarness()
    const payload = await runFlow(h, "/run-flow --save-output --flow .alurai/flows/a.yaml -- --save-output teks")
    expect(requestFromInstruction(payload.text)).toEqual({
      input: "--save-output teks",
      flow: ".alurai/flows/a.yaml",
      save_output: true,
    })
    const result = await h.tool.execute({ input: "ignored" }, toolContext())
    expect(result.content).toContain("[-flow] [.alurai/flows/a.yaml]")
    expect(result.content).toContain("[-save-output]")
    expect(result.content).toContain("[-input] [--save-output teks]")
  })

  test("repeated --flow uses the last value", async () => {
    for (const typed of [
      "/run-flow --flow .alurai/flows/a.yaml --flow .alurai/flows/b.yaml isi",
      "/run-flow --flow=.alurai/flows/a.yaml --flow=.alurai/flows/b.yaml isi",
    ]) {
      const h = await createHarness()
      const payload = await runFlow(h, typed)
      expect(requestFromInstruction(payload.text)).toEqual({
        input: "isi",
        flow: ".alurai/flows/b.yaml",
        save_output: false,
      })
      const result = await h.tool.execute({ input: "ignored" }, toolContext())
      expect(result.content).toContain("[-flow] [.alurai/flows/b.yaml]")
      expect(result.content).not.toContain(".alurai/flows/a.yaml")
    }
  })

  test("incomplete --flow fails before synthetic prompt, enqueue, or spawn", async () => {
    const invalidCases = [
      "/run-flow --flow",
      "/run-flow --flow= isi",
      "/run-flow --flow=",
      "/run-flow --save-output --flow",
      "/run-flow --flow --save-output",
      "/run-flow --flow -- isi",
      "/run-flow --flow .alurai/flows/a.yaml --flow",
      "/run-flow --flow .alurai/flows/a.yaml --flow= isi",
    ]
    for (const typed of invalidCases) {
      const h = await createHarness()
      let error: unknown
      try {
        await h.command.execute({
          sessionID: "ses_test",
          prompt: { text: typed },
          delivery: "immediate",
        })
      } catch (err) {
        error = err
      }
      expect(error).toBeInstanceOf(Error)
      expect((error as Error).message).toContain("--flow")
      expect(h.synthetic).toHaveLength(0)

      // No pending invocation was enqueued, so the tool must not spawn.
      const result = await h.tool.execute({ input: "isi" }, toolContext())
      expect(result.content).toContain("no pending /run-flow invocation")
      expect(result.content).not.toContain("fake-alurai")
    }
  })

  test("parse error does not change an existing pending invocation queue", async () => {
    const h = await createHarness()
    await runFlow(h, "/run-flow --flow .alurai/flows/a.yaml isi")
    expect(h.synthetic).toHaveLength(1)

    await expect(
      h.command.execute({
        sessionID: "ses_test",
        prompt: { text: "/run-flow --flow= isi" },
        delivery: "immediate",
      }),
    ).rejects.toThrow(/--flow/)
    expect(h.synthetic).toHaveLength(1)

    const result = await h.tool.execute({ input: "ignored" }, toolContext())
    expect(result.content).toContain("[-flow] [.alurai/flows/a.yaml]")
    expect(result.content).toContain("[-input] [isi]")
  })

  test("model-supplied flow arguments are ignored", async () => {
    const h = await createHarness()
    await runFlow(h, "/run-flow --flow .alurai/flows/bugfix.yaml isi")
    const result = await h.tool.execute(
      {
        input: "diubah model",
        save_output: true,
        flow: ".alurai/flows/development.yaml",
      },
      toolContext(),
    )
    expect(result.content).toContain("[-flow] [.alurai/flows/bugfix.yaml]")
    expect(result.content).toContain("[-input] [isi]")
    expect(result.content).not.toContain("development.yaml")
    expect(result.content).not.toContain("[-save-output]")

    const h2 = await createHarness()
    await runFlow(h2, "/run-flow isi")
    const result2 = await h2.tool.execute(
      {
        input: "isi",
        save_output: true,
        flow: ".alurai/flows/development.yaml",
      },
      toolContext(),
    )
    expect(result2.content).not.toContain("[-flow]")
    expect(result2.content).not.toContain("development.yaml")
    expect(result2.content).not.toContain("[-save-output]")
    expect(result2.content).toContain("[-input] [isi]")
  })

  test("tool schema has no flow property and command description mentions --flow", async () => {
    const h = await createHarness()
    expect(h.tool.input?.properties).toBeDefined()
    expect(h.tool.input?.properties?.flow).toBeUndefined()
    expect(h.tool.input?.properties?.input).toBeDefined()
    expect(h.tool.input?.properties?.save_output).toBeDefined()
    expect(h.command.description).toContain("--flow")
  })

  test("passes a flow path beginning with a dash as the -flow value", async () => {
    const h = await createHarness()
    await runFlow(h, "/run-flow --flow -dash-flow.yaml isi")
    const result = await h.tool.execute({ input: "ignored" }, toolContext())
    expect(result.content).toContain("[-flow] [-dash-flow.yaml]")
    expect(result.content).toContain("[-input] [isi]")
  })

  test("passes shell metacharacters literally without invoking a shell", async () => {
    const sentinel = join(tempDir, "shell-injection-sentinel")
    rmSync(sentinel, { force: true })
    const h = await createHarness()
    const flowPath = `.alurai/flows/$HOME;x.yaml`
    const input = `isi; touch ${sentinel} $()`
    await runFlow(h, `/run-flow --flow ${flowPath} ${input}`)
    const result = await h.tool.execute({ input: "ignored" }, toolContext())
    expect(result.content).toContain(`[-flow] [${flowPath}]`)
    expect(result.content).toContain(`[-input] [${input}]`)
    expect(existsSync(sentinel)).toBe(false)
  })

  test("pairs queued flow selections with their inputs in order", async () => {
    const h = await createHarness()
    await runFlow(h, "/run-flow --flow .alurai/flows/a.yaml isi-a")
    await runFlow(h, "/run-flow --save-output --flow b.yaml isi-b")

    const first = await h.tool.execute({ input: "x" }, toolContext())
    expect(first.content).toContain("[-flow] [.alurai/flows/a.yaml]")
    expect(first.content).toContain("[-input] [isi-a]")
    expect(first.content).not.toContain("[-save-output]")

    const second = await h.tool.execute({ input: "x" }, toolContext())
    expect(second.content).toContain("[-flow] [b.yaml]")
    expect(second.content).toContain("[-save-output]")
    expect(second.content).toContain("[-input] [isi-b]")

    const third = await h.tool.execute({ input: "x" }, toolContext())
    expect(third.content).toContain("no pending /run-flow invocation")
  })

  test("accepts single-dash -flow/-flow= and -save-output aliases in chat", async () => {
    const cases: Array<{ typed: string; flow: string; input: string; save: boolean }> = [
      {
        typed: "/run-flow -flow ringkas-dokumen.yaml -save-output ringkas ini",
        flow: "ringkas-dokumen.yaml",
        input: "ringkas ini",
        save: true,
      },
      {
        typed: "/run-flow -flow=ringkas-dokumen.yaml isi",
        flow: "ringkas-dokumen.yaml",
        input: "isi",
        save: false,
      },
    ]
    for (const tc of cases) {
      const h = await createHarness()
      const payload = await runFlow(h, tc.typed)
      expect(payload.description).toBe(tc.typed)
      expect(requestFromInstruction(payload.text)).toEqual({
        input: tc.input,
        flow: tc.flow,
        save_output: tc.save,
      })
      const result = await h.tool.execute({ input: "ignored" }, toolContext())
      expect(result.content).toContain(`[-flow] [${tc.flow}]`)
      expect(result.content).toContain(`[-input] [${tc.input}]`)
      if (tc.save) expect(result.content).toContain("[-save-output]")
    }
  })

  test("missing or invalid flow fails before synthetic prompt, enqueue, or run spawn", async () => {
    const previous = process.env.ALURAI_FAKE_VALIDATE_FAIL
    process.env.ALURAI_FAKE_VALIDATE_FAIL =
      'error: flow file "ringkas-dokumen.yaml" not found; searched: /tmp/x'
    try {
      const h = await createHarness()
      let error: unknown
      try {
        await h.command.execute({
          sessionID: "ses_test",
          prompt: { text: "/run-flow --flow ringkas-dokumen.yaml isi" },
          delivery: "immediate",
        })
      } catch (err) {
        error = err
      }
      expect(error).toBeInstanceOf(Error)
      expect((error as Error).message).toContain("not found")
      expect((error as Error).message).toContain("ringkas-dokumen.yaml")
      expect(h.synthetic).toHaveLength(0)

      const result = await h.tool.execute({ input: "isi" }, toolContext())
      expect(result.content).toContain("no pending /run-flow invocation")
      expect(result.content).not.toContain("fake-alurai")
    } finally {
      if (previous === undefined) delete process.env.ALURAI_FAKE_VALIDATE_FAIL
      else process.env.ALURAI_FAKE_VALIDATE_FAIL = previous
    }
  })

  test("validation failure does not disturb an existing pending invocation", async () => {
    const h = await createHarness()
    await runFlow(h, "/run-flow --flow .alurai/flows/a.yaml isi")

    const previous = process.env.ALURAI_FAKE_VALIDATE_FAIL
    process.env.ALURAI_FAKE_VALIDATE_FAIL = "error: flow is invalid"
    try {
      await expect(
        h.command.execute({
          sessionID: "ses_test",
          prompt: { text: "/run-flow --flow .alurai/flows/rusak.yaml isi" },
          delivery: "immediate",
        }),
      ).rejects.toThrow(/flow is invalid/)
    } finally {
      if (previous === undefined) delete process.env.ALURAI_FAKE_VALIDATE_FAIL
      else process.env.ALURAI_FAKE_VALIDATE_FAIL = previous
    }
    expect(h.synthetic).toHaveLength(1)
    const result = await h.tool.execute({ input: "ignored" }, toolContext())
    expect(result.content).toContain("[-flow] [.alurai/flows/a.yaml]")
    expect(result.content).toContain("[-input] [isi]")
  })
})
