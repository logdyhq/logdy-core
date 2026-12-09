import { rmSync } from "node:fs"

export default async function globalTeardown() {
    const pid = process.env.LOGDY_E2E_PID
    if (pid) {
        try {
            process.kill(Number(pid), "SIGKILL")
        } catch {
            // already gone
        }
    }

    const dir = process.env.LOGDY_E2E_DIR
    if (dir) {
        rmSync(dir, { recursive: true, force: true })
    }
}
