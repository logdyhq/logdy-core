import { generateData } from "./demo"
import type { SourceAttachment, SourceDetection, SourceItem } from "./types"

/**
 * Demo mode has no Logdy process behind it, so the sources endpoints answer
 * from the table here: the picker, the columns wizard, attach and the buffer
 * controls can be walked through on demo.logdy.dev.
 *
 * The list is plausible — what `logdy service` reports on a small web host —
 * not a probe of anything. Attaching adds generated records to the demo's
 * data source (the App hands over the sink); nothing leaves the page.
 */

const KB = 1024
const MB = 1024 * KB

const file = (id: string, size: number): SourceItem => ({
    id,
    kind: "file",
    label: id.slice(id.lastIndexOf("/") + 1),
    size,
    modified: Date.now() - Math.floor(Math.random() * 3 * 24 * 3600 * 1000),
})

const unit = (id: string): SourceItem => ({ id, kind: "unit", label: id.replace(/\.service$/, "") })

const demoDetections = (): SourceDetection[] => [
    {
        source: "nginx",
        description: "nginx access logs (combined format, paths from the running config)",
        tier: "P0",
        read_type: "tail",
        matched: true,
        readable: true,
        hits: [{ kind: "file", target: "/etc/nginx/nginx.conf", found: true, readable: true }],
        candidates: ["/var/log/nginx/access.log", "/var/log/nginx/error.log"],
        items: [file("/var/log/nginx/access.log", 12 * MB + 400 * KB), file("/var/log/nginx/error.log", 1 * MB + 100 * KB)],
    },
    {
        source: "pm2",
        description: "pm2 application logs (~/.pm2/logs, app name from the file name)",
        tier: "P0",
        read_type: "tail",
        matched: true,
        readable: true,
        hits: [{ kind: "file", target: "/home/demo/.pm2/logs", found: true, readable: true }],
        candidates: ["/home/demo/.pm2/logs/api-out.log", "/home/demo/.pm2/logs/api-error.log"],
        items: [
            file("/home/demo/.pm2/logs/api-out.log", 2 * MB + 800 * KB),
            file("/home/demo/.pm2/logs/api-error.log", 340 * KB),
            file("/home/demo/.pm2/logs/worker-out.log", 1 * MB + 400 * KB),
        ],
    },
    {
        source: "journald",
        description: "systemd journal entries",
        tier: "P0",
        read_type: "journal",
        matched: true,
        readable: true,
        hits: [{ kind: "dir", target: "/run/log/journal", found: true, readable: true }],
        candidates: [],
        items: [unit("nginx.service"), unit("sshd.service"), unit("cron.service")],
    },
    {
        source: "docker",
        description: "Docker container logs (follows container lifecycle)",
        tier: "P0",
        read_type: "tail",
        matched: true,
        readable: true,
        hits: [{ kind: "socket", target: "/var/run/docker.sock", found: true, readable: true }],
        candidates: [],
        items: [
            { id: "api", kind: "container", label: "api", size: 8 * MB },
            { id: "db", kind: "container", label: "db", size: 3 * MB },
        ],
    },
    {
        source: "otlp",
        description: "OTLP/HTTP logs receiver (protobuf + JSON) for OpenTelemetry senders",
        tier: "P1",
        read_type: "push",
        matched: true,
        readable: true,
        hint: "listens on :4318 — point an OpenTelemetry exporter here",
        hits: [],
        candidates: [],
        items: [],
    },
    {
        source: "mysql",
        description: "MySQL/MariaDB error log",
        tier: "P1",
        read_type: "tail",
        matched: true,
        readable: true,
        hits: [{ kind: "file", target: "/etc/mysql/my.cnf", found: true, readable: true }],
        candidates: ["/var/log/mysql/error.log"],
        items: [file("/var/log/mysql/error.log", 64 * KB)],
    },
    {
        source: "caddy",
        description: "Caddy JSON access logs",
        tier: "P2",
        read_type: "tail",
        matched: false,
        readable: false,
        hint: "no Caddyfile found on this host",
        hits: [{ kind: "file", target: "/etc/caddy/Caddyfile", found: false, readable: false }],
        candidates: [],
        items: [],
    },
]

/** One source the demo "reads": its counters advance a little on each poll. */
type Reading = {
    source: string
    items?: string[]
    follow: boolean
    lines: number
    total: number
    done: boolean
    started_at: string
}

let readings: Reading[] = []

/** What a demo attach feeds back into the page: more records, or a reset. */
export type DemoLoadSink = {
    add: (count: number) => void
    reset: () => void
}

let sink: DemoLoadSink | null = null

/**
 * What the demo's buffer budget says it may hold. The pages are the page's own
 * array, so the number is only reported back (the Sources panel shows
 * "now: 1,883 of 1,000,000" and the Apply button changes it).
 */
let bufferRecordLimit = 1_000_000

export const demoBufferRecordLimit = () => bufferRecordLimit

export const setDemoLoadSink = (next: DemoLoadSink | null) => {
    sink = next
}

/** For tests: back to "nothing attached" and no records. */
export const resetDemoSources = () => {
    readings = []
    sink = null
    bufferRecordLimit = 1_000_000
}

const ok = <T>(json: T) => ({
    status: 200,
    headers: new Headers({ "content-type": "application/json" }),
    json,
})

const fail = (status: number, error: string) => ({
    status,
    headers: new Headers({ "content-type": "application/json" }),
    json: { error },
})

const detectionOf = (source: string): SourceDetection | undefined =>
    demoDetections().find(detection => detection.source === source)

const attachmentOf = (reading: Reading, detection: SourceDetection): SourceAttachment => ({
    source: reading.source,
    description: detection.description,
    read_type: detection.read_type,
    paths: detection.candidates,
    items: reading.items,
    started_at: reading.started_at,
    lines: reading.lines,
    total_lines: reading.total,
    follow: reading.follow,
    done: reading.done,
})

const attachments = (): SourceAttachment[] =>
    readings.flatMap(reading => {
        const detection = detectionOf(reading.source)

        return detection ? [attachmentOf(reading, detection)] : []
    })

const ISO_DATE = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}/

const kindOf = (value: unknown): string => {
    if (typeof value === "boolean") {
        return "bool"
    }
    if (typeof value === "number") {
        return "number"
    }
    if (typeof value === "string" && ISO_DATE.test(value)) {
        return "timestamp"
    }

    return "string"
}

/** The wizard's view of a sample: one row per path, a guessed kind and a value. */
const fieldsOf = (lines: string[]) => {
    const byPath = new Map<string, { path: string, kind: string, sample: string }>()

    for (const line of lines) {
        let parsed: Record<string, unknown>
        try {
            parsed = JSON.parse(line)
        } catch {
            continue
        }
        if (parsed === null || typeof parsed !== "object") {
            continue
        }
        for (const [path, value] of Object.entries(parsed)) {
            const kind = kindOf(value)
            const sample = String(value)
            const known = byPath.get(path)
            if (!known) {
                byPath.set(path, { path, kind, sample })
                continue
            }
            if (known.kind !== kind) {
                known.kind = "mixed"
            }
            if (!known.sample) {
                known.sample = sample
            }
        }
    }

    return [...byPath.values()]
}

export const demoSources = {
    list() {
        // a real reading catches up over a few polls; the demo does the same so
        // the picker's progress and "loaded" states are seen, not just described
        for (const reading of readings) {
            if (reading.done) {
                continue
            }
            reading.lines = Math.min(reading.total, reading.lines + Math.max(1, Math.ceil(reading.total / 6)))
            reading.done = reading.lines >= reading.total
        }

        return ok({ detections: demoDetections(), attachments: attachments() })
    },

    sample(source: string, items: string[], lines: number) {
        const detection = detectionOf(source)
        const count = Math.min(Math.max(1, lines), 100)

        const samples = items.map(item => {
            if (!detection || !detection.items.some(known => known.id === item)) {
                return { item, lines: [], fields: [], error: "not part of the detected sources" }
            }
            const sample = Array.from({ length: count }, () => JSON.stringify(generateData(true)))

            return { item, lines: sample, fields: fieldsOf(sample) }
        })

        return ok({ source, samples })
    },

    attach(sources: string[], items?: Record<string, string[]>, follow = true, reset = false) {
        if (reset) {
            readings = []
            sink?.reset()
        }

        const results: { source: string, attached?: SourceAttachment, error?: string }[] = []
        let added = 0

        for (const source of sources) {
            const detection = detectionOf(source)
            if (!detection) {
                results.push({ source, error: "unknown source" })
                continue
            }
            if (!detection.readable) {
                results.push({ source, error: "not readable on this host" })
                continue
            }
            if (readings.some(reading => reading.source === source)) {
                results.push({ source, error: "already attached — stop it first" })
                continue
            }

            const picked = items?.[source]
            const whole = detection.items.length === 0
            if (!whole && (!picked || picked.length === 0)) {
                results.push({ source, error: "pick at least one item" })
                continue
            }

            const chosen = whole ? detection.items : detection.items.filter(item => (picked ?? []).includes(item.id))
            const total = whole
                ? 600
                : chosen.reduce((sum, item) => sum + Math.max(200, Math.round((item.size ?? 0) / 4000)), 0)

            const reading: Reading = {
                source,
                items: whole ? undefined : picked,
                follow,
                lines: 0,
                total,
                done: false,
                started_at: new Date().toISOString(),
            }
            readings.push(reading)
            added += total
            results.push({ source, attached: attachmentOf(reading, detection) })
        }

        // the demo's buffer is the generated data source: a load is more lines
        if (added > 0) {
            sink?.add(Math.min(added, 500))
        }

        return ok({ results, attachments: attachments() })
    },

    detach(source: string) {
        const had = readings.some(reading => reading.source === source)
        readings = readings.filter(reading => reading.source !== source)

        if (!had) {
            return fail(404, `nothing is reading ${source}`)
        }

        return ok({ attachments: attachments() })
    },

    bufferLimits(records: number, bytes: number) {
        // the demo's buffer is the page's array: the number is reported back,
        // the array is never trimmed by it (0 leaves the limit as it is, like
        // the process's own endpoint)
        if (records > 0) {
            bufferRecordLimit = records
        }

        return ok({ records_limit: bufferRecordLimit, bytes_limit: bytes })
    },

    bufferReset() {
        readings = []
        sink?.reset()

        return ok({ attachments: [] })
    },
}
