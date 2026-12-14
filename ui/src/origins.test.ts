import { describe, it, expect } from "vitest"
import {
    formatGroupValue, formatOriginLabel,
    originLabel, ORIGIN_GROUP,
} from "./origins"
import type { Message } from "./types"

const msg = (origin?: Message["origin"]): Message => ({
    id: "m1",
    seq: 1,
    log_type: 1,
    content: "hello",
    is_json: false,
    ts: 1700000000000,
    origin,
})

describe("origin labels", () => {
    it("prefers the native source label and names the file it read", () => {
        expect(originLabel(msg({ source: "pm2", file: "/root/.pm2/logs/api-out.log" })))
            .toBe("origin_source_pm2|api-out.log")
        expect(originLabel(msg({ source: "pm2" }))).toBe("origin_source_pm2")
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
        expect(formatOriginLabel("origin_source_pm2|api-out.log")).toBe("Source: pm2 · api-out.log")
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
