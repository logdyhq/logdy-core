import { describe, it, expect } from "vitest"
import {
    countOrigins, countRowStates, formatGroupValue, formatOriginLabel,
    originLabel, rowMatchesFilters, ORIGIN_GROUP,
} from "./origins"
import type { Message, Row } from "./types"

const msg = (origin?: Message["origin"]): Message => ({
    id: "m1",
    seq: 1,
    log_type: 1,
    content: "hello",
    is_json: false,
    ts: 1700000000000,
    origin,
})

const row = (origin?: Message["origin"], marks: Partial<Row> = {}): Row => ({
    id: "m1",
    msg: msg(origin),
    cells: [],
    fields: [],
    facets: [],
    ...marks,
})

describe("origin labels", () => {
    it("prefers the native source label", () => {
        expect(originLabel(msg({ source: "pm2", file: "/root/.pm2/logs/api-out.log" })))
            .toBe("origin_source_pm2")
    })

    it("falls back to container, file, port, then N/A", () => {
        expect(originLabel(msg({ container: "api" }))).toBe("origin_container_api")
        expect(originLabel(msg({ file: "/var/log/syslog" }))).toBe("origin_file_/var/log/syslog")
        expect(originLabel(msg({ port: "8123" }))).toBe("origin_port_8123")
        expect(originLabel(msg({}))).toBe("origin_na")
        expect(originLabel(msg())).toBe("origin_na")
    })

    it("formats human labels", () => {
        expect(formatOriginLabel("origin_source_nginx")).toBe("Source: nginx")
        expect(formatOriginLabel("origin_container_api")).toBe("Container: api")
        expect(formatOriginLabel("origin_file_/x.log")).toBe("File: /x.log")
        expect(formatOriginLabel("origin_port_8123")).toBe("Port: 8123")
        expect(formatOriginLabel("origin_na")).toBe("N/A")
    })

    it("formats grouped-histogram series values for origins only", () => {
        expect(formatGroupValue(ORIGIN_GROUP, "origin_source_nginx")).toBe("Source: nginx")
        expect(formatGroupValue("Level", "error")).toBe("error")
        expect(formatGroupValue(null, "origin_source_nginx")).toBe("origin_source_nginx")
    })
})

describe("counts over the loaded window", () => {
    const rows = [
        row({ source: "pm2" }),
        row({ source: "pm2" }),
        row({ file: "/var/log/auth.log" }),
        row({}),
    ]

    it("counts origins with N/A first and the rest alphabetically", () => {
        expect(countOrigins(rows)).toEqual([
            ["origin_na", 1],
            ["origin_file_/var/log/auth.log", 1],
            ["origin_source_pm2", 2],
        ])
    })

    it("counts read, unread and starred rows", () => {
        expect(countRowStates([
            row({}, { opened: true }),
            row({}, { opened: true, starred: true }),
            row({}),
        ])).toEqual({ read: 2, unread: 1, starred: 1 })
    })
})

describe("browser-side row matching", () => {
    it("keeps everything when nothing is enabled", () => {
        expect(rowMatchesFilters(row({ source: "pm2" }), [])).toBe(true)
    })

    it("filters by origin source", () => {
        const enabled = ["origin_source_pm2"]
        expect(rowMatchesFilters(row({ source: "pm2" }), enabled)).toBe(true)
        expect(rowMatchesFilters(row({ source: "mongodb" }), enabled)).toBe(false)
    })

    it("OR-s origins within the group", () => {
        const enabled = ["origin_source_pm2", "origin_na"]
        expect(rowMatchesFilters(row({ source: "pm2" }), enabled)).toBe(true)
        expect(rowMatchesFilters(row({}), enabled)).toBe(true)
        expect(rowMatchesFilters(row({ source: "mongodb" }), enabled)).toBe(false)
    })

    it("filters by read, unread and starred state", () => {
        expect(rowMatchesFilters(row({}, { starred: true }), ["starred"])).toBe(true)
        expect(rowMatchesFilters(row({}, { starred: false }), ["starred"])).toBe(false)
        expect(rowMatchesFilters(row({}, { opened: true }), ["read"])).toBe(true)
        expect(rowMatchesFilters(row({}, { opened: true }), ["unread"])).toBe(false)
        expect(rowMatchesFilters(row({}, {}), ["unread"])).toBe(true)
    })

    it("AND-s the state group with the origin group", () => {
        const enabled = ["starred", "origin_source_pm2"]
        expect(rowMatchesFilters(row({ source: "pm2" }, { starred: true }), enabled)).toBe(true)
        expect(rowMatchesFilters(row({ source: "pm2" }, { starred: false }), enabled)).toBe(false)
        expect(rowMatchesFilters(row({ source: "mongodb" }, { starred: true }), enabled)).toBe(false)
    })
})
