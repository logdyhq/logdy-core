
import { isDemoMode } from "./demo-mode"

class httpClient {

    private headers: { [key: string]: string } = {}
    public onRequestStart: (() => { [key: string]: string } | void) | null = null;
    public onRequestEnd: (() => void) | null = null;

    setHeader(key: string, val: string) {
        this.headers[key] = val;
    }

    setAuthToken(val?: string) {
        if (!val) {
            return
        }
        this.setHeader("logdy-client-id", val)
    }

    async sendGet<T = Record<string, any>>(path: string): Promise<{
        status: number,
        headers: Headers,
        json?: T,
        body?: string
    }> {

        let headers = {}
        if (this.onRequestStart) {
            headers = this.onRequestStart() || {}
        }

        let res = await fetch(window.location.pathname + "api/" + path, {
            method: "GET",
            headers: {
                // "Content-Type": "application/json",
                ...this.headers,
                ...headers
            },
        })

        this.onRequestEnd && this.onRequestEnd()
        return {
            status: res.status,
            headers: res.headers,
            json: res.headers.get('content-type') == 'application/json' ? await res.json() : {},
            body: res.bodyUsed ? "" : await res.text()
        }
    }

    async sendPost<T = Record<string, any>>(path: string, data?: object): Promise<{
        status: number,
        headers: Headers,
        json?: T,
        body?: string
    }> {

        let headers = {}
        if (this.onRequestStart) {
            headers = this.onRequestStart() || {}
        }

        let res = await fetch("api/" + path, {
            method: "POST",
            body: data ? JSON.stringify(data) : null,
            headers: {
                "Content-Type": "application/json",
                ...this.headers,
                ...headers
            },
        })

        this.onRequestEnd && this.onRequestEnd()
        return {
            status: res.status,
            headers: res.headers,
            json: res.headers.get('content-type') == 'application/json' ? await res.json() : {},
            body: res.bodyUsed ? "" : await res.text()
        }
    }

    // The layout carries the column TypeScript handlers that run in the
    // server, so it is authenticated like the docker/sources endpoints.
    async configSave(layout: string, password: string) {
        return this.sendPost(`config/save?password=${encodeURIComponent(password)}`, {
            layout
        })
    }

    async load(offset: number, count: number) {
        return this.sendGet(`client/load?start=${offset + 1}&count=${count}`)
    }

    // The docker endpoints are not scoped to a websocket client, so they are
    // authenticated with the UI password itself (query string), the same way
    // the log download endpoint is.
    async dockerContainers(password: string, all: boolean) {
        return this.sendGet(`docker/containers?all=${all ? 1 : 0}&password=${encodeURIComponent(password)}`)
    }

    async dockerAttach(password: string, containers: string[], opts: { tail: number, follow: boolean }) {
        return this.sendPost(`docker/attach?password=${encodeURIComponent(password)}`, {
            containers,
            tail: opts.tail,
            follow: opts.follow,
        })
    }

    async dockerDetach(password: string, container: string) {
        return this.sendPost(`docker/detach?password=${encodeURIComponent(password)}`, { container })
    }

    // The native sources endpoints carry the same UI-password authentication
    // as the docker ones and, like them, answer 503 when the process was not
    // started in the mode that serves them (`logdy service`).
    // In demo mode the sources endpoints answer from the in-page mock: the
    // hosted demo has no process to ask, and the picker should still work.
    async sourcesList(password: string) {
        if (isDemoMode()) {
            const { demoSources } = await import("./demo-sources")
            return demoSources.list()
        }
        return this.sendGet(`sources?password=${encodeURIComponent(password)}`)
    }

    // A source with an item list attaches restricted to those items (files,
    // units); a source without an entry in `items` attaches whole.
    async sourcesAttach(password: string, sources: string[], items?: Record<string, string[]>, follow = true, reset = false, tailLines = 0) {
        if (isDemoMode()) {
            const { demoSources } = await import("./demo-sources")
            return demoSources.attach(sources, items, follow, reset)
        }
        return this.sendPost(`sources/attach?password=${encodeURIComponent(password)}`,
            {
                sources, follow,
                ...(reset ? { reset: true } : {}),
                ...(items && Object.keys(items).length > 0 ? { items } : {}),
                // the last N lines of each existing file: 0 is the whole file
                ...(tailLines > 0 ? { tail_lines: tailLines } : {}),
            })
    }

    // The wizard's raw material: random lines from across a picked file plus
    // the field paths a column can be built from.
    async sourcesSample(password: string, source: string, items: string[], lines = 100) {
        if (isDemoMode()) {
            const { demoSources } = await import("./demo-sources")
            return demoSources.sample(source, items, lines)
        }
        const params = new URLSearchParams()
        params.set("password", password)
        params.set("source", source)
        for (const item of items) {
            params.append("item", item)
        }
        params.set("lines", String(lines))
        return this.sendGet(`sources/sample?${params.toString()}`)
    }

    async sourcesDetach(password: string, source: string) {
        if (isDemoMode()) {
            const { demoSources } = await import("./demo-sources")
            return demoSources.detach(source)
        }
        return this.sendPost(`sources/detach?password=${encodeURIComponent(password)}`, { source })
    }

    // The buffer budgets, changeable while the process runs: what it may
    // hold in memory and in record count (0 fields stay unchanged).
    async bufferLimits(password: string, records: number, bytes: number) {
        if (isDemoMode()) {
            const { demoSources } = await import("./demo-sources")
            return demoSources.bufferLimits(records, bytes)
        }
        return this.sendPost(`v1/buffer?password=${encodeURIComponent(password)}`, { records, bytes })
    }

    // Empties the buffer and detaches every source — the red "Reset buffer".
    async bufferReset(password: string) {
        if (isDemoMode()) {
            const { demoSources } = await import("./demo-sources")
            return demoSources.bufferReset()
        }
        return this.sendPost(`v1/buffer/reset?password=${encodeURIComponent(password)}`, {})
    }

}


export const client = new httpClient
