import { spawn, spawnSync } from "node:child_process"
import { createServer } from "node:net"
import { mkdtempSync, writeFileSync } from "node:fs"
import { tmpdir } from "node:os"
import { join, resolve } from "node:path"
import { fileURLToPath } from "node:url"

import { buildRecords, toJSONL } from "./fixture"

const here = fileURLToPath(new URL(".", import.meta.url))
const repoRoot = resolve(here, "..", "..")

const freePort = (): Promise<number> =>
    new Promise((resolvePort, reject) => {
        const server = createServer()
        server.listen(0, "127.0.0.1", () => {
            const address = server.address()
            if (address === null || typeof address === "string") {
                reject(new Error("could not allocate a port"))
                return
            }
            const { port } = address
            server.close(() => resolvePort(port))
        })
    })

const run = (command: string, args: string[], cwd: string) => {
    const result = spawnSync(command, args, { cwd, stdio: "inherit" })
    if (result.status !== 0) {
        throw new Error(`${command} ${args.join(" ")} failed with ${result.status}`)
    }
}

export default async function globalSetup() {
    // 1. build the UI into the Go embed directory (vite only: the type-check is
    //    part of the unit job and would just add time here)
    run("npx", ["vite", "build"], resolve(repoRoot, "ui"))

    // 2. build the binary
    const workDir = mkdtempSync(join(tmpdir(), "logdy-e2e-"))
    const binary = join(workDir, "logdy")
    run("go", ["build", "-o", binary, "."], repoRoot)

    // 3. a layout with a server-rendered column and a middleware, so the e2e
    //    suite covers those paths too
    writeFileSync(join(workDir, "logdy.config.json"), JSON.stringify({
        name: "e2e",
        columns: [
            {
                id: "content",
                name: "Content",
                handlerTsCode: "(line: Message): CellHandler => ({ text: line.content })",
            },
            {
                id: "where",
                name: "Where",
                handlerTsCode: "(line: Message): CellHandler => ({ text: typeof window === 'undefined' ? 'FROM_SERVER' : 'FROM_BROWSER' })",
            },
        ],
        settings: {
            entriesOrder: "desc",
            maxMessages: 1000,
            leftColWidth: 300,
            drawerColWidth: 900,
            middlewares: [
                {
                    id: "tag",
                    name: "Tag",
                    handlerTsCode: "(line: Message): Message => { line.content = 'MW:' + line.content; return line }",
                },
            ],
        },
    }, null, 2))

    // 4. start it on a free port and feed the fixture through stdin
    const port = await freePort()
    const server = spawn(binary, ["--port", String(port), "--no-analytics", "--no-updates"], {
        cwd: workDir,
        stdio: ["pipe", "ignore", "ignore"],
    })

    server.stdin!.write(toJSONL(buildRecords()))

    const url = `http://127.0.0.1:${port}`
    const deadline = Date.now() + 60_000
    let ready = false
    while (Date.now() < deadline) {
        try {
            const response = await fetch(`${url}/api/v1/meta`)
            const body = await response.json()
            if (response.ok && body.records > 0) {
                ready = true
                break
            }
        } catch {
            // not up yet
        }
        await new Promise(resolveWait => setTimeout(resolveWait, 250))
    }

    if (!ready) {
        server.kill("SIGKILL")
        throw new Error("logdy did not become ready for the e2e suite")
    }

    process.env.LOGDY_E2E_URL = url
    process.env.LOGDY_E2E_PID = String(server.pid)
    process.env.LOGDY_E2E_DIR = workDir
    // specs that need their own server (auth, live updates) spawn the same
    // binary with their own temp working directory
    process.env.LOGDY_E2E_BIN = binary
}
