import { spawn } from "node:child_process"
import { createServer } from "node:net"
import { mkdtempSync } from "node:fs"
import { tmpdir } from "node:os"
import { join } from "node:path"

const freePort = (): Promise<number> => new Promise((resolve, reject) => {
    const server = createServer()
    server.once("error", reject)
    server.listen(0, "127.0.0.1", () => {
        const address = server.address()
        if (typeof address === "string" || address === null) {
            reject(new Error("no port"))
            return
        }
        const { port } = address
        server.close(() => resolve(port))
    })
})

export type RunningLogdy = {
    url: string
    write: (lines: string[]) => void
    stop: () => void
}

/**
 * Spawns a logdy instance from the binary the global setup built. Every spec
 * that needs its own server (auth, live updates, buffer limits) gets an
 * isolated temp working directory and content store.
 */
export const startLogdy = async (args: string[], stdinLines: string[] = []): Promise<RunningLogdy> => {
    const binary = process.env.LOGDY_E2E_BIN
    if (!binary) {
        throw new Error("LOGDY_E2E_BIN is not set (the global setup did not run)")
    }

    const dir = mkdtempSync(join(tmpdir(), "logdy-e2e-app-"))
    const port = await freePort()
    const child = spawn(binary, [
        "--port", String(port), "--no-analytics", "--no-updates",
        "--content-dir", join(dir, "content"), ...args,
    ], { cwd: dir, stdio: ["pipe", "ignore", "ignore"] })

    if (stdinLines.length > 0) {
        child.stdin!.write(stdinLines.join("\n") + "\n")
    }

    const url = `http://127.0.0.1:${port}`
    const deadline = Date.now() + 30_000
    let ready = false
    while (Date.now() < deadline) {
        try {
            const response = await fetch(`${url}/api/status`)
            if (response.ok) {
                ready = true
                break
            }
        } catch {
            // not up yet
        }
        await new Promise(resolveWait => setTimeout(resolveWait, 100))
    }
    if (!ready) {
        child.kill("SIGKILL")
        throw new Error("logdy did not become ready")
    }

    return {
        url,
        write: (lines: string[]) => { child.stdin!.write(lines.join("\n") + "\n") },
        stop: () => { child.kill("SIGKILL") },
    }
}
