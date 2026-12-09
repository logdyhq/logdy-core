// @vitest-environment node
//
// Boots the WebAssembly module that actually ships in the UI (public/main.wasm,
// built from the breser repo) and runs real queries through it. The rest of the
// filtering tests mock the wasm boundary; this one makes sure the boundary is
// real: if the module is stale, missing an export, or the payload shape drifts,
// these tests fail.
import { beforeAll, describe, expect, it } from "vitest"
import { readFileSync } from "node:fs"
import { resolve } from "node:path"
import vm from "node:vm"

import { buildFilterPayload } from "./breser"

const publicDir = resolve(__dirname, "../public")

type GoRuntime = { importObject: WebAssembly.Imports; run: (instance: WebAssembly.Instance) => Promise<void> }

const globalScope = globalThis as typeof globalThis & {
    Go: new () => GoRuntime
    GO_EXPR_setExpression?: (query: string) => { error?: string } | null
    GO_EXPR_runQuery?: (payload: string) => { result?: boolean[]; error?: string }
    GO_EXPR_version?: () => { version: string; built: string }
}

const waitFor = async (predicate: () => boolean, timeoutMs = 15000) => {
    const deadline = Date.now() + timeoutMs

    while (Date.now() < deadline) {
        if (predicate()) {
            return
        }
        await new Promise(resolve => setTimeout(resolve, 50))
    }

    throw new Error("wasm module did not expose its globals in time")
}

beforeAll(async () => {
    const wasmExec = readFileSync(resolve(publicDir, "wasm_exec.js"), "utf8")
    const wasmBytes = readFileSync(resolve(publicDir, "main.wasm"))

    vm.runInThisContext(wasmExec)

    const go = new globalScope.Go()
    const { instance } = await WebAssembly.instantiate(wasmBytes, go.importObject)

    // main() blocks forever, so this promise never settles: that is the point,
    // the module stays alive for every query below.
    void go.run(instance)

    await waitFor(() => typeof globalScope.GO_EXPR_runQuery === "function")
}, 30000)

const runQuery = (query: string, messages: Parameters<typeof buildFilterPayload>[0]) => {
    const setResult = globalScope.GO_EXPR_setExpression!(query)
    if (setResult && setResult.error) {
        return { error: setResult.error }
    }

    return globalScope.GO_EXPR_runQuery!(JSON.stringify(buildFilterPayload(messages)))
}

const errorRecord = { content: '{"level":"error","duration":320}', json_content: { level: "error", duration: 320 }, ts: 1 }
const infoRecord = { content: '{"level":"info","duration":10}', json_content: { level: "info", duration: 10 }, ts: 2 }

describe("the shipped wasm module", () => {
    it("reports its version", () => {
        const version = globalScope.GO_EXPR_version!()

        expect(version.version).toBeTruthy()
        expect(version.built).toBeTruthy()
    })

    it("filters on a bare field name", () => {
        const result = runQuery('level == "error"', [errorRecord, infoRecord])

        expect(result.error).toBeUndefined()
        expect(result.result).toEqual([true, false])
    })

    it("filters on the documented data root", () => {
        const result = runQuery('data.level == "error"', [errorRecord, infoRecord])

        expect(result.result).toEqual([true, false])
    })

    it("supports functions and arithmetic", () => {
        const result = runQuery('duration > 100 and @contains(raw, "error")', [errorRecord, infoRecord])

        expect(result.result).toEqual([true, false])
    })

    it("supports the raw fallback", () => {
        const result = runQuery('raw includes "info"', [errorRecord, infoRecord])

        expect(result.result).toEqual([false, true])
    })

    it("reports syntax errors instead of evaluating", () => {
        const result = runQuery('level = "error"', [errorRecord])

        expect(result.error).toContain("parsing errors")
    })

    it("reports evaluation errors", () => {
        const result = runQuery("@length(missing) > 0", [{ content: "text", ts: 3 }])

        expect(result.error).toContain("length expects")
    })

    it("returns one entry per record", () => {
        const many = Array.from({ length: 200 }, (_, index) => ({
            content: `{"level":"info","n":${index}}`,
            json_content: { level: "info", n: index },
            ts: index,
        }))

        const result = runQuery("n >= 100", many)

        expect(result.result).toHaveLength(200)
        expect(result.result!.filter(Boolean)).toHaveLength(100)
    })
})
