import { readdirSync, readFileSync, statSync } from "node:fs"
import { join } from "node:path"
import { describe, expect, it } from "vitest"

// The theme tokens are split in two: --hl-bg* are *backgrounds* (#373737 in the
// dark theme), --font and --text-muted are text. Painting text with a background
// token puts #3f3f3f on a #373737 panel — about 1.1:1 — which looks like a
// rendering bug. The docker picker did exactly that for its hints and table
// headers, so this test keeps the classes of mistake out.

const SRC = join(__dirname)

const files = (dir: string): string[] => {
    const found: string[] = []

    for (const entry of readdirSync(dir)) {
        const path = join(dir, entry)
        if (statSync(path).isDirectory()) {
            if (entry !== "node_modules") {
                found.push(...files(path))
            }
            continue
        }
        if (entry.endsWith(".vue") || entry.endsWith(".scss") || entry.endsWith(".css")) {
            found.push(path)
        }
    }

    return found
}

// `color:`, but not `background-color:` or `border-color:`
const TEXT_COLOR = /(?<![-\w])color:\s*([^;]+);/g

describe("theme colours", () => {
    it("never paints text with a background token", () => {
        const offenders: string[] = []

        for (const path of files(SRC)) {
            const body = readFileSync(path, "utf8")

            for (const match of body.matchAll(TEXT_COLOR)) {
                const value = match[1].trim()
                if (/var\(--hl-bg\d?\b/.test(value)) {
                    const line = body.slice(0, match.index).split("\n").length
                    offenders.push(`${path.replace(SRC + "/", "")}:${line} ${value}`)
                }
            }
        }

        expect(offenders).toEqual([])
    })

    it("defines a muted text colour for both themes", () => {
        const css = readFileSync(join(SRC, "style.css"), "utf8")

        // the tokens live in the two theme blocks the theme handler switches
        // between: every theme a user can pick has to define them
        const light = css.slice(css.indexOf("body.light"), css.indexOf("body.dark"))
        const dark = css.slice(css.indexOf("body.dark"))
        expect(light).toContain("--text-muted:")
        expect(dark).toContain("--text-muted:")
        expect(light).toContain("--surface:")
        expect(dark).toContain("--surface:")
        expect(light).toContain("--line-soft:")
        expect(dark).toContain("--line-soft:")
    })
})
