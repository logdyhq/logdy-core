// @vitest-environment jsdom
import { describe, it, expect, beforeEach, afterEach, vi } from "vitest"

type ApiModule = typeof import("./api")

let api: ApiModule

const jsonResponse = (body: unknown, status = 200) =>
    new Response(JSON.stringify(body), {
        status,
        headers: { "content-type": "application/json" },
    })

const textResponse = (body: string, status = 200) =>
    new Response(body, { status, headers: { "content-type": "text/plain" } })

type FetchArgs = [input: RequestInfo | URL, init?: RequestInit]

// each call needs a fresh Response: a body can only be read once
const mockFetch = (factory: () => Response) => {
    const fn = vi.fn<(...args: FetchArgs) => Promise<Response>>(() => Promise.resolve(factory()))
    vi.stubGlobal("fetch", fn)
    return fn
}

const headersOf = (call: FetchArgs): Record<string, string> => call[1]!.headers as Record<string, string>

describe("api client", () => {
    beforeEach(async () => {
        // fresh module per test: the client is a singleton that accumulates headers
        vi.resetModules()
        api = await import("./api")
    })

    afterEach(() => {
        vi.unstubAllGlobals()
        vi.restoreAllMocks()
    })

    it("calls GET on the api path relative to the current page", async () => {
        const fetchMock = mockFetch(() => jsonResponse({ ok: true }))

        const res = await api.client.sendGet("status")

        expect(fetchMock).toHaveBeenCalledTimes(1)
        const [url, init] = fetchMock.mock.calls[0]
        expect(url).toBe(window.location.pathname + "api/status")
        expect(init!.method).toBe("GET")
        expect(res.status).toBe(200)
        expect(res.json).toEqual({ ok: true })
    })

    it("parses json only for json content types", async () => {
        mockFetch(() => jsonResponse({ a: 1 }))

        const res = await api.client.sendGet("status")

        expect(res.json).toEqual({ a: 1 })
        expect(res.body).toBe("")
    })

    it("returns the raw body for non json responses", async () => {
        mockFetch(() => textResponse("plain"))

        const res = await api.client.sendGet("status")

        expect(res.json).toEqual({})
        expect(res.body).toBe("plain")
    })

    it("posts json bodies with the json content type", async () => {
        const fetchMock = mockFetch(() => jsonResponse({}, 202))

        await api.client.sendPost("client/peek-log", { idxs: [1, 2] })

        const [url, init] = fetchMock.mock.calls[0]
        expect(url).toBe("api/client/peek-log")
        expect(init!.method).toBe("POST")
        expect(init!.body).toBe(JSON.stringify({ idxs: [1, 2] }))
        expect(headersOf(fetchMock.mock.calls[0])["Content-Type"]).toBe("application/json")
    })

    it("sends no body when none is provided", async () => {
        const fetchMock = mockFetch(() => jsonResponse({}))

        await api.client.sendPost("client/set-status")

        expect(fetchMock.mock.calls[0][1]!.body).toBeNull()
    })

    it("registers the auth token as a header and ignores empty tokens", async () => {
        const fetchMock = mockFetch(() => jsonResponse({}))

        api.client.setAuthToken("client-1")
        await api.client.sendGet("status")

        expect(headersOf(fetchMock.mock.calls[0])["logdy-client-id"]).toBe("client-1")

        api.client.setAuthToken("")
        await api.client.sendGet("status")

        expect(headersOf(fetchMock.mock.calls[1])["logdy-client-id"]).toBe("client-1")
    })

    it("lists docker containers with the ui password and the all flag", async () => {
        const fetchMock = mockFetch(() => jsonResponse({ containers: [], attachments: [] }))

        await api.client.dockerContainers("p@ss word", true)

        const [url, init] = fetchMock.mock.calls[0]
        expect(url).toBe(window.location.pathname + "api/docker/containers?all=1&password=p%40ss%20word")
        expect(init!.method).toBe("GET")
    })

    it("posts the picked docker containers and the log options", async () => {
        const fetchMock = mockFetch(() => jsonResponse({ attached: [], failed: [] }))

        await api.client.dockerAttach("secret", ["api", "db"], { tail: 50, follow: false })

        const [url, init] = fetchMock.mock.calls[0]
        expect(url).toBe("api/docker/attach?password=secret")
        expect(init!.body).toBe(JSON.stringify({ containers: ["api", "db"], tail: 50, follow: false }))
    })

    it("detaches a docker container by name", async () => {
        const fetchMock = mockFetch(() => jsonResponse({ detached: true }))

        await api.client.dockerDetach("secret", "api")

        const [url, init] = fetchMock.mock.calls[0]
        expect(url).toBe("api/docker/detach?password=secret")
        expect(init!.body).toBe(JSON.stringify({ container: "api" }))
    })

    it("merges extra headers from onRequestStart and reports completion", async () => {
        const fetchMock = mockFetch(() => jsonResponse({}))

        const end = vi.fn()
        api.client.onRequestStart = () => ({ "X-Custom": "1" })
        api.client.onRequestEnd = end

        await api.client.sendGet("status")

        expect(headersOf(fetchMock.mock.calls[0])["X-Custom"]).toBe("1")
        expect(end).toHaveBeenCalledTimes(1)

        api.client.onRequestStart = null
        api.client.onRequestEnd = null
    })

    it("surfaces non 2xx statuses without throwing", async () => {
        mockFetch(() => textResponse("forbidden", 403))

        const res = await api.client.sendGet("status")

        expect(res.status).toBe(403)
        expect(res.body).toBe("forbidden")
    })

    it("builds the follow/pause status requests", async () => {
        const fetchMock = mockFetch(() => jsonResponse({}))

        await api.client.resume()
        await api.client.resumeFromCursor()
        await api.client.pause()

        const urls = fetchMock.mock.calls.map(c => c[0])
        expect(urls[0]).toContain("api/client/set-status?status=following")
        expect(urls[1]).toContain("status=following&from_cursor=true")
        expect(urls[2]).toContain("status=stopped")
    })
})
