import { beforeEach, describe, expect, it, vi } from "vitest"

import { demoBufferRecordLimit, demoSources, resetDemoSources, setDemoLoadSink } from "./demo-sources"

const itemIds = (source: string) =>
    demoSources.list().json.detections.find(detection => detection.source === source)!.items.map(item => item.id)

describe("the demo sources", () => {
    beforeEach(() => resetDemoSources())

    it("lists the demo sources with the items they would load", () => {
        const { status, json } = demoSources.list()

        expect(status).toBe(200)
        const names = json.detections.map((detection: any) => detection.source)
        expect(names).toContain("nginx")
        expect(names).toContain("journald")
        expect(json.attachments).toEqual([])

        // a source with nothing to pick (push) stays attachable whole
        const otlp = json.detections.find((detection: any) => detection.source === "otlp")
        expect(otlp?.items).toEqual([])
        expect(otlp?.matched).toBe(true)
    })

    it("samples the picked items and offers a timestamp field to build columns from", () => {
        const ids = itemIds("nginx")
        const { json } = demoSources.sample("nginx", [ids[0]], 10)

        expect(json.samples).toHaveLength(1)
        const sample = json.samples[0]
        expect(sample.lines).toHaveLength(10)
        expect(() => JSON.parse(sample.lines[0])).not.toThrow()

        const paths = sample.fields.map((field: any) => field.path)
        expect(paths).toContain("ts")
        const ts = sample.fields.find((field: any) => field.path === "ts")
        expect(ts?.kind).toBe("timestamp")
        const duration = sample.fields.find((field: any) => field.path === "duration")
        expect(duration?.kind).toBe("number")
    })

    it("reports an item that is not part of the source", () => {
        const { json } = demoSources.sample("nginx", ["/not/a/log.log"], 5)

        expect(json.samples[0].error).toBeTruthy()
    })

    it("attaches the picked items, feeds the buffer and advances the reading on each poll", () => {
        const add = vi.fn()
        setDemoLoadSink({ add, reset: vi.fn() })

        const ids = itemIds("nginx")
        const { json } = demoSources.attach(["nginx"], { nginx: [ids[0]] }, true)
        const reading = json.results[0].attached

        expect(reading).toBeTruthy()
        expect(reading!.source).toBe("nginx")
        expect(reading!.items).toEqual([ids[0]])
        expect(reading!.follow).toBe(true)
        expect(reading!.lines).toBe(0)
        expect(add).toHaveBeenCalled()

        const first = demoSources.list().json.attachments[0]
        expect(first.lines).toBeGreaterThan(0)
        const second = demoSources.list().json.attachments[0]
        expect(second.lines).toBeGreaterThan(first.lines)
    })

    it("refuses a second attach of the same source and an unreadable one", () => {
        const ids = itemIds("nginx")
        demoSources.attach(["nginx"], { nginx: [ids[0]] })

        const again = demoSources.attach(["nginx"], { nginx: [ids[0]] })
        expect(again.json.results[0].error).toContain("already attached")

        const unreadable = demoSources.attach(["caddy"])
        expect(unreadable.json.results[0].error).toBeTruthy()
        expect(demoSources.list().json.attachments).toHaveLength(1)
    })

    it("reports the demo buffer's limit and only changes it for a positive number", () => {
        expect(demoBufferRecordLimit()).toBe(1_000_000)

        expect(demoSources.bufferLimits(250_000, 0).json.records_limit).toBe(250_000)
        expect(demoBufferRecordLimit()).toBe(250_000)

        // 0 fields stay unchanged, like the process's own endpoint
        demoSources.bufferLimits(0, 0)
        expect(demoBufferRecordLimit()).toBe(250_000)
    })

    it("detaches a reading and resets the buffer", () => {
        const ids = itemIds("nginx")
        demoSources.attach(["nginx"], { nginx: [ids[0]] })

        const detached = demoSources.detach("nginx")
        expect(detached.status).toBe(200)
        expect(demoSources.list().json.attachments).toEqual([])
        expect(demoSources.detach("nginx").status).toBe(404)

        const reset = vi.fn()
        setDemoLoadSink({ add: vi.fn(), reset })
        demoSources.attach(["nginx"], { nginx: [ids[0]] })
        demoSources.bufferReset()
        expect(reset).toHaveBeenCalled()
        expect(demoSources.list().json.attachments).toEqual([])
    })
})
