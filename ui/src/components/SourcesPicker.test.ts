// @vitest-environment jsdom
import { describe, it, expect, beforeEach, vi } from "vitest"
import { flushPromises, mount } from "@vue/test-utils"
import SourcesPicker from "./SourcesPicker.vue"
import type { SourceAttachment, SourceDetection, SourceItem } from "../types"

const { mainStore, api } = vi.hoisted(() => ({
    mainStore: {
        receiveStatus: "paused" as string,
        getPassword: vi.fn(() => "secret"),
        changeReceiveStatus: vi.fn(),
        refreshBufferStats: vi.fn(),
        bufferStats: { records: 10, bytes: 0, records_limit: 100000, bytes_limit: 0, dropped_total: 0 },
        layout: undefined as any,
        sourcesOpenColumns: false,
    },
    api: {
        client: {
            sourcesList: vi.fn(),
            sourcesSample: vi.fn(),
            sourcesAttach: vi.fn(),
            sourcesDetach: vi.fn(),
            bufferLimits: vi.fn(),
            bufferReset: vi.fn(),
            configSave: vi.fn(async () => ({ status: 200, json: {} })),
        },
    },
}))

vi.mock("../store", () => ({
    useMainStore: () => mainStore,
}))

vi.mock("../api", () => ({
    client: api.client,
}))

const file = (path: string, meta: Partial<SourceItem> = {}): SourceItem => ({
    id: path,
    kind: "file",
    label: path.slice(path.lastIndexOf("/") + 1),
    ...meta,
})

const unit = (name: string): SourceItem => ({
    id: name,
    kind: "unit",
    label: name.replace(/\.service$/, ""),
})

const detection = (overrides: Partial<SourceDetection> = {}): SourceDetection => ({
    source: "nginx",
    description: "nginx access logs (combined format, paths from the running config)",
    tier: "P0",
    read_type: "tail",
    matched: true,
    readable: true,
    hits: [{ kind: "file", target: "/etc/nginx/nginx.conf", found: true, readable: true }],
    candidates: ["/var/log/nginx/access.log"],
    items: [file("/var/log/nginx/access.log"), file("/var/log/nginx/shop.access.log")],
    ...overrides,
})

const attachment = (overrides: Partial<SourceAttachment> = {}): SourceAttachment => ({
    source: "nginx",
    description: "nginx access logs (combined format, paths from the running config)",
    read_type: "tail",
    paths: ["/var/log/nginx/access.log"],
    items: ["/var/log/nginx/access.log"],
    started_at: "2026-12-11T21:00:00Z",
    lines: 12,
    ...overrides,
})

const listResponse = (detections: SourceDetection[], attachments: SourceAttachment[] = []) => ({
    status: 200,
    headers: new Headers({ "content-type": "application/json" }),
    json: { detections, attachments },
})

const attachResponse = (results: { source: string, attached?: SourceAttachment, error?: string }[]) => ({
    status: 200,
    headers: new Headers({ "content-type": "application/json" }),
    json: { results, attachments: results.filter(r => r.attached).map(r => r.attached) },
})

const mountPicker = () => mount(SourcesPicker, {
    global: {
        // the component is mounted outside the app, where the tooltip directive
        // is not registered
        directives: { tooltip: {} },
    },
})

const buttonByText = (wrapper: ReturnType<typeof mountPicker>, text: string) =>
    wrapper.findAll("button").find(b => b.text().includes(text))!

const summaryOf = (wrapper: ReturnType<typeof mountPicker>) =>
    wrapper.find(".ls-foot .summary").text()

/** The source list refreshes on its own poll: wait for the next tick. */
const waitForPoll = async () => {
    await new Promise(resolve => setTimeout(resolve, 1600))
    await flushPromises()
}

/** Goes through the columns step: the samples carry a timestamp, so the gate
 *  passes and the load button starts the load. */
const loadThroughWizard = async (wrapper: ReturnType<typeof mountPicker>) => {
    await buttonByText(wrapper, "Next: columns").trigger("click")
    await flushPromises()
    await wrapper.find(".ls-load").trigger("click")
    await flushPromises()
}

const rowOf = (wrapper: ReturnType<typeof mountPicker>, source: string) =>
    wrapper.findAll(".ls-src").find(r => r.find(`.source-row[data-source="${source}"]`).exists())!

const rowCheckbox = (wrapper: ReturnType<typeof mountPicker>, source: string) =>
    rowOf(wrapper, source).find("input[type='checkbox']")

const itemRows = (wrapper: ReturnType<typeof mountPicker>, source: string) =>
    wrapper.findAll(`.item-row[data-source="${source}"]`)

describe("SourcesPicker", () => {
    beforeEach(() => {
        mainStore.receiveStatus = "paused"
        mainStore.sourcesOpenColumns = false
        mainStore.getPassword.mockClear()
        mainStore.changeReceiveStatus.mockClear()

        api.client.sourcesList.mockReset()
        api.client.sourcesAttach.mockReset()
        api.client.sourcesDetach.mockReset()
        api.client.bufferReset.mockReset()

        // every sampled file yields a record with a timestamp by default, so
        // the wizard's mandatory timestamp gate passes unless a test says no
        api.client.sourcesSample.mockImplementation(async (_password: string, source: string, ids: string[]) => ({
            status: 200,
            json: {
                source,
                samples: ids.map(id => ({
                    item: id,
                    lines: ['{"ts":"2026-12-14T10:00:00Z","message":"x"}'],
                    fields: [
                        { path: "ts", kind: "timestamp", sample: "2026-12-14T10:00:00Z" },
                        { path: "message", kind: "text", sample: "x" },
                    ],
                })),
            },
        }))

        api.client.sourcesList.mockResolvedValue(listResponse([
            detection(),
            detection({
                source: "pm2",
                description: "pm2 application logs (~/.pm2/logs, app name from the file name)",
                candidates: [],
                items: [file("/home/u/.pm2/logs/api-out.log"), file("/home/u/.pm2/logs/api-error.log")],
            }),
            detection({
                source: "journald",
                description: "systemd journal entries",
                read_type: "journal",
                candidates: [],
                items: [unit("nginx.service"), unit("sshd.service")],
            }),
            detection({
                source: "mysql",
                description: "MySQL/MariaDB error log",
                candidates: ["/var/log/mysql/error.log"],
                items: [],
            }),
            detection({
                source: "otlp",
                description: "OTLP/HTTP logs receiver",
                read_type: "push",
                hits: [],
                candidates: [],
                items: [],
            }),
            detection({
                source: "caddy",
                description: "Caddy JSON access logs",
                matched: false,
                readable: false,
                read_type: "tail",
                hits: [{ kind: "file", target: "/etc/caddy/Caddyfile", found: false, readable: false }],
                candidates: [],
                items: [],
            }),
        ]))
    })

    it("lists the detected sources with their derived status in the row tooltip", async () => {
        const wrapper = mountPicker()
        await flushPromises()

        expect(api.client.sourcesList).toHaveBeenCalledWith("secret")
        expect(wrapper.text()).toContain("nginx access logs")
        const title = (source: string) => rowOf(wrapper, source).find(".source-row").attributes("title")
        expect(title("nginx")).toBe("readable")
        expect(title("mysql")).toBe("nothing to load")
        expect(title("otlp")).toBe("ready")
        expect(title("caddy")).toBe("not present")
    })

    it("lists matched sources before absent ones", async () => {
        const wrapper = mountPicker()
        await flushPromises()

        const text = wrapper.text()
        expect(text.indexOf("nginx")).toBeLessThan(text.indexOf("caddy"))
    })

    it("explains that native sources are not enabled on a 503", async () => {
        api.client.sourcesList.mockResolvedValue({
            status: 503,
            headers: new Headers(),
            json: { error: "Native sources are not enabled: start Logdy with `logdy service`" },
        })

        const wrapper = mountPicker()
        await flushPromises()

        expect(wrapper.text()).toContain("Native sources are not enabled")
        expect(wrapper.text()).toContain("logdy service")
    })

    it("falls back to the status code when the backend sends no error message", async () => {
        api.client.sourcesList.mockResolvedValue({ status: 502, headers: new Headers(), json: {} })

        const wrapper = mountPicker()
        await flushPromises()

        expect(wrapper.text()).toContain("HTTP 502")
    })

    it("filters the list by name or description", async () => {
        const wrapper = mountPicker()
        await flushPromises()

        await wrapper.find("input[placeholder='Search sources and files']").setValue("pm2")
        await flushPromises()

        expect(wrapper.text()).toContain("pm2")
        expect(wrapper.text()).not.toContain("nginx access logs")
    })

    it("shows the permission hint when detection has one", async () => {
        api.client.sourcesList.mockResolvedValue(listResponse([
            detection({
                source: "docker",
                description: "Docker engine container logs",
                read_type: "stream",
                readable: false,
                hint: "add the logdy user to the docker group, or mount the socket into the container",
                hits: [{ kind: "socket", target: "/var/run/docker.sock", found: true, readable: false, hint: "add the logdy user to the docker group" }],
                candidates: [],
                items: [],
            }),
        ]))

        const wrapper = mountPicker()
        await flushPromises()

        expect(wrapper.find(".source-row[data-source='docker']").attributes("title")).toBe("not readable")
        expect(wrapper.text()).toContain("add the logdy user to the docker group")
    })

    it("expands and collapses a source from anywhere on its row", async () => {
        const wrapper = mountPicker()
        await flushPromises()

        const row = rowOf(wrapper, "nginx").find(".source-row")
        expect(itemRows(wrapper, "nginx")).toHaveLength(0)

        // the name is part of the row, not only the chevron
        await row.find(".nm").trigger("click")
        await flushPromises()
        expect(itemRows(wrapper, "nginx").length).toBeGreaterThan(0)

        // and so is the description
        await rowOf(wrapper, "nginx").find(".source-row .desc").trigger("click")
        await flushPromises()
        expect(itemRows(wrapper, "nginx")).toHaveLength(0)
    })

    it("does not expand a source when its checkbox is clicked", async () => {
        const wrapper = mountPicker()
        await flushPromises()

        await rowCheckbox(wrapper, "nginx").trigger("click")
        await flushPromises()

        expect(itemRows(wrapper, "nginx")).toHaveLength(0)
    })

    it("leaves a source with nothing to list unexpanded when its row is clicked", async () => {
        const wrapper = mountPicker()
        await flushPromises()

        await rowOf(wrapper, "otlp").find(".source-row").trigger("click")
        await flushPromises()

        expect(itemRows(wrapper, "otlp")).toHaveLength(0)
    })

    it("shows the files under an expanded source, with the directory and full path", async () => {
        const wrapper = mountPicker()
        await flushPromises()

        expect(wrapper.text()).not.toContain("shop.access.log")

        await rowOf(wrapper, "nginx").find("button.chevron").trigger("click")
        await flushPromises()

        const rows = itemRows(wrapper, "nginx")
        expect(rows).toHaveLength(2)
        expect(rows[0].text()).toContain("access.log")
        expect(rows[0].text()).not.toContain("/var/log/nginx")
        expect(rows[0].find("label").attributes("title")).toContain("/var/log/nginx")
        expect(rows[0].find("label").attributes("title")).toBe("/var/log/nginx/access.log")
    })

    it("collapses the item list again on a second click", async () => {
        const wrapper = mountPicker()
        await flushPromises()

        await rowOf(wrapper, "nginx").find("button.chevron").trigger("click")
        await flushPromises()
        expect(itemRows(wrapper, "nginx")).toHaveLength(2)

        await rowOf(wrapper, "nginx").find("button.chevron").trigger("click")
        await flushPromises()
        expect(itemRows(wrapper, "nginx")).toHaveLength(0)
    })

    it("marks unit items with a service tag", async () => {
        const wrapper = mountPicker()
        await flushPromises()

        await rowOf(wrapper, "journald").find("button.chevron").trigger("click")
        await flushPromises()

        expect(itemRows(wrapper, "journald")[0].text()).toContain("nginx")
        expect(itemRows(wrapper, "journald")[0].text()).toContain("service")
    })

    it("the source checkbox selects every item, visible on expand", async () => {
        const wrapper = mountPicker()
        await flushPromises()

        // checked while collapsed: the items are picked without being seen
        await rowCheckbox(wrapper, "nginx").trigger("change")
        await flushPromises()

        await rowOf(wrapper, "nginx").find("button.chevron").trigger("click")
        await flushPromises()

        for (const row of itemRows(wrapper, "nginx")) {
            expect((row.find("input[type='checkbox']").element as HTMLInputElement).checked).toBe(true)
        }
        expect(summaryOf(wrapper)).toContain("2 files selected")
    })

    it("clears the items when the source checkbox is unticked", async () => {
        const wrapper = mountPicker()
        await flushPromises()

        await rowCheckbox(wrapper, "nginx").trigger("change")
        await rowCheckbox(wrapper, "nginx").trigger("change")
        await flushPromises()

        expect(buttonByText(wrapper, "Next: columns").attributes("disabled")).toBeDefined()
    })

    it("marks the source checkbox indeterminate when only some items are picked", async () => {
        const wrapper = mountPicker()
        await flushPromises()

        await rowOf(wrapper, "nginx").find("button.chevron").trigger("click")
        await flushPromises()
        await itemRows(wrapper, "nginx")[0].find("input[type='checkbox']").trigger("change")
        await flushPromises()

        const sourceBox = rowCheckbox(wrapper, "nginx").element as HTMLInputElement
        expect(sourceBox.checked).toBe(false)
        expect(sourceBox.indeterminate).toBe(true)

        // one more item makes it whole
        await itemRows(wrapper, "nginx")[1].find("input[type='checkbox']").trigger("change")
        await flushPromises()
        expect((rowCheckbox(wrapper, "nginx").element as HTMLInputElement).checked).toBe(true)
    })

    it("renders 'nothing to load' without a checkbox for a tail source with no files", async () => {
        const wrapper = mountPicker()
        await flushPromises()

        const row = rowOf(wrapper, "mysql")
        expect(row.find(".source-row").attributes("title")).toBe("nothing to load")
        expect(row.find("input[type='checkbox']").exists()).toBe(false)
    })

    it("gives a whole source (push) a checkbox and no expandable items", async () => {
        const wrapper = mountPicker()
        await flushPromises()

        const row = rowOf(wrapper, "otlp")
        expect(row.find(".source-row").attributes("title")).toBe("ready")
        expect(row.find("input[type='checkbox']").exists()).toBe(true)
        expect(row.find("button.chevron").exists()).toBe(false)

        await row.find("input[type='checkbox']").trigger("change")
        await flushPromises()
        expect(summaryOf(wrapper)).toContain("1 picked")
    })

    it("posts the picked items grouped by source", async () => {
        api.client.sourcesAttach.mockResolvedValue(attachResponse([
            { source: "nginx", attached: attachment() },
        ]))

        const wrapper = mountPicker()
        await flushPromises()

        await rowOf(wrapper, "nginx").find("button.chevron").trigger("click")
        await flushPromises()
        await itemRows(wrapper, "nginx")[1].find("input[type='checkbox']").trigger("change")
        await flushPromises()

        expect(buttonByText(wrapper, "Next: columns").attributes("disabled")).toBeUndefined()
        await loadThroughWizard(wrapper)

        expect(api.client.sourcesAttach).toHaveBeenCalledWith("secret", ["nginx"],
            { nginx: ["/var/log/nginx/shop.access.log"] }, false, true, 0)
    })

    it("posts a whole source without an items entry", async () => {
        api.client.sourcesAttach.mockResolvedValue(attachResponse([
            { source: "otlp", attached: attachment({ source: "otlp", read_type: "push", items: [] }) },
        ]))

        const wrapper = mountPicker()
        await flushPromises()

        await rowCheckbox(wrapper, "otlp").trigger("change")
        await loadThroughWizard(wrapper)

        expect(api.client.sourcesAttach).toHaveBeenCalledWith("secret", ["otlp"], undefined, false, true, 0)
    })

    it("attaches the selected sources and starts receiving", async () => {
        // the attachment already loaded access.log, so selecting the source
        // picks up only the one file that is still unloadable
        api.client.sourcesList.mockResolvedValue(listResponse([detection()], [attachment()]))
        api.client.sourcesAttach.mockResolvedValue(attachResponse([
            { source: "nginx", attached: attachment() },
        ]))

        const wrapper = mountPicker()
        await flushPromises()

        await rowCheckbox(wrapper, "nginx").trigger("change")
        await loadThroughWizard(wrapper)

        expect(api.client.sourcesAttach).toHaveBeenCalledWith("secret", ["nginx"],
            { nginx: ["/var/log/nginx/shop.access.log"] }, false, true, 0)
        expect(mainStore.changeReceiveStatus).toHaveBeenCalledWith("following")
        expect(wrapper.text()).toContain("Loading 1 item(s) into the buffer")
        expect(wrapper.text()).toContain("reading, 12 lines")
    })

    it("stays paused when the user is already following", async () => {
        mainStore.receiveStatus = "following"
        api.client.sourcesAttach.mockResolvedValue(attachResponse([
            { source: "nginx", attached: attachment() },
        ]))

        const wrapper = mountPicker()
        await flushPromises()

        await rowCheckbox(wrapper, "nginx").trigger("change")
        await loadThroughWizard(wrapper)

        expect(mainStore.changeReceiveStatus).not.toHaveBeenCalled()
    })

    it("shows the per-source error inline when one source cannot be attached", async () => {
        api.client.sourcesAttach.mockResolvedValue(attachResponse([
            { source: "nginx", attached: attachment() },
            { source: "pm2", error: 'source "pm2" resolved no log paths' },
        ]))

        const wrapper = mountPicker()
        await flushPromises()

        await rowCheckbox(wrapper, "nginx").trigger("change")
        await rowCheckbox(wrapper, "pm2").trigger("click")
        await loadThroughWizard(wrapper)

        expect(wrapper.text()).toContain("resolved no log paths")
    })

    it("does nothing when the attach request fails wholesale", async () => {
        api.client.sourcesAttach.mockResolvedValue({
            status: 403,
            headers: new Headers(),
            json: { error: "wrong password" },
        })

        const wrapper = mountPicker()
        await flushPromises()

        await rowCheckbox(wrapper, "nginx").trigger("change")
        await loadThroughWizard(wrapper)

        expect(wrapper.text()).toContain("wrong password")
        expect(mainStore.changeReceiveStatus).not.toHaveBeenCalled()
    })

    it("stops a source and says its lines are removed", async () => {
        api.client.sourcesList.mockResolvedValue(listResponse([detection()], [attachment()]))
        api.client.sourcesDetach.mockResolvedValue({
            status: 200,
            headers: new Headers(),
            json: { detached: true, removed: 5, attachments: [] },
        })

        const wrapper = mountPicker()
        await flushPromises()

        expect(wrapper.text()).toContain("reading, 12 lines")

        await rowOf(wrapper, "nginx").find("button.btn-sm").trigger("click")
        await flushPromises()

        expect(api.client.sourcesDetach).toHaveBeenCalledWith("secret", "nginx")
        expect(wrapper.text()).toContain("Stopped reading nginx")
        expect(wrapper.text()).toContain("removed from the buffer")
    })

    it("resets the buffer and detaches the sources from the loaded banner", async () => {
        api.client.sourcesList.mockResolvedValue(listResponse([detection()], [attachment()]))
        api.client.bufferReset.mockResolvedValue({
            status: 200,
            headers: new Headers(),
            json: { reset: true },
        })

        const wrapper = mountPicker()
        await flushPromises()

        await buttonByText(wrapper, "Reset buffer").trigger("click")
        await flushPromises()

        expect(api.client.bufferReset).toHaveBeenCalledWith("secret")
        expect(wrapper.text()).toContain("Buffer reset")
        expect(wrapper.text()).not.toContain("Stop following new lines")
        expect(wrapper.text()).not.toContain("Edit columns")
    })

    it("shows why a detach did not work", async () => {
        api.client.sourcesList.mockResolvedValue(listResponse([detection()], [attachment()]))
        api.client.sourcesDetach.mockResolvedValue({
            status: 500,
            headers: new Headers(),
            json: { error: 'unknown source "nginx"' },
        })

        const wrapper = mountPicker()
        await flushPromises()

        await rowOf(wrapper, "nginx").find("button.btn-sm").trigger("click")
        await flushPromises()

        expect(wrapper.text()).toContain("unknown source")
    })

    it("keeps the Next: columns button disabled until something is picked", async () => {
        const wrapper = mountPicker()
        await flushPromises()

        expect(buttonByText(wrapper, "Next: columns").attributes("disabled")).toBeDefined()
        expect(api.client.sourcesAttach).not.toHaveBeenCalled()
    })

    it("shows the reader type and loaded items of an attached source", async () => {
        api.client.sourcesList.mockResolvedValue(
            listResponse([detection()], [attachment({ read_type: "push", items: [] })]))

        const wrapper = mountPicker()
        await flushPromises()

        expect(wrapper.text()).toContain("push")
    })

    it("prunes stale selections when a refresh drops items", async () => {
        const wrapper = mountPicker()
        await flushPromises()

        await rowCheckbox(wrapper, "nginx").trigger("change")
        await flushPromises()

        // the next detection loses one of the two files
        api.client.sourcesList.mockResolvedValue(listResponse([
            detection({ items: [file("/var/log/nginx/access.log")] }),
        ]))
        await waitForPoll()

        expect(summaryOf(wrapper)).toContain("1 file selected")
    })

    it("shows size and age on file items, with exact dates in the tooltip", async () => {
        const modified = Date.now() - 2 * 60 * 60 * 1000
        api.client.sourcesList.mockResolvedValue(listResponse([
            detection({
                items: [file("/var/log/nginx/access.log", { size: 12.4 * 1024 * 1024, modified, created: modified })],
            }),
        ]))

        const wrapper = mountPicker()
        await flushPromises()

        await rowOf(wrapper, "nginx").find("button.chevron").trigger("click")
        await flushPromises()

        const row = itemRows(wrapper, "nginx")[0]
        expect(row.text()).toContain("12.4 MB")
        expect(row.text()).not.toContain("ago")

        const title = row.find("label").attributes("title")!
        expect(title).toContain("/var/log/nginx/access.log")
        expect(title).toContain("size: 12.4 MB")
        expect(title).toContain("2h ago")
        expect(title).toContain("modified:")
        expect(title).toContain(new Date(modified).getFullYear().toString())
    })

    it("keeps unit items free of size and date noise", async () => {
        const wrapper = mountPicker()
        await flushPromises()

        await rowOf(wrapper, "journald").find("button.chevron").trigger("click")
        await flushPromises()

        const row = itemRows(wrapper, "journald")[0]
        expect(row.text()).not.toContain("ago")
        expect(row.text()).not.toContain("MB")
    })

    it("locks loaded items with a reading badge and keeps them out of the count", async () => {
        api.client.sourcesList.mockResolvedValue(
            listResponse([detection()], [attachment({ items: ["/var/log/nginx/access.log"] })]))

        const wrapper = mountPicker()
        await flushPromises()

        await rowOf(wrapper, "nginx").find("button.chevron").trigger("click")
        await flushPromises()

        const [loaded, pickable] = itemRows(wrapper, "nginx")
        const loadedBox = loaded.find("input[type='checkbox']").element as HTMLInputElement
        expect(loadedBox.checked).toBe(true)
        expect(loadedBox.disabled).toBe(true)
        expect(loaded.text()).toContain("reading")

        const pickableBox = pickable.find("input[type='checkbox']").element as HTMLInputElement
        expect(pickableBox.checked).toBe(false)
        expect(pickableBox.disabled).toBe(false)
        expect(pickable.text()).not.toContain("reading")

        // select-all ticks only what is still loadable
        await rowCheckbox(wrapper, "nginx").trigger("change")
        await flushPromises()
        expect(summaryOf(wrapper)).toContain("1 file selected")
    })

    it("marks every item loaded when the source was attached whole", async () => {
        api.client.sourcesList.mockResolvedValue(
            listResponse([detection()], [attachment({ items: [] })]))

        const wrapper = mountPicker()
        await flushPromises()

        await rowOf(wrapper, "nginx").find("button.chevron").trigger("click")
        await flushPromises()

        for (const row of itemRows(wrapper, "nginx")) {
            const box = row.find("input[type='checkbox']").element as HTMLInputElement
            expect(box.checked).toBe(true)
            expect(box.disabled).toBe(true)
            expect(row.text()).toContain("reading")
        }
        expect(buttonByText(wrapper, "Next: columns").attributes("disabled")).toBeDefined()
    })

    it("keeps the loaded state across a refresh, because attachments say so", async () => {
        api.client.sourcesList.mockResolvedValue(
            listResponse([detection()], [attachment({ items: ["/var/log/nginx/access.log"] })]))

        const wrapper = mountPicker()
        await flushPromises()

        await rowOf(wrapper, "nginx").find("button.chevron").trigger("click")
        await waitForPoll()

        const rows = itemRows(wrapper, "nginx")
        expect((rows[0].find("input[type='checkbox']").element as HTMLInputElement).disabled).toBe(true)
        expect(rows[0].text()).toContain("reading")
        expect((rows[1].find("input[type='checkbox']").element as HTMLInputElement).disabled).toBe(false)
    })

    it("hints to stop the source first when it is already attached", async () => {
        api.client.sourcesList.mockResolvedValue(
            listResponse([detection()], [attachment({ items: ["/var/log/nginx/access.log"] })]))
        api.client.sourcesAttach.mockResolvedValue({
            status: 200,
            headers: new Headers({ "content-type": "application/json" }),
            json: {
                results: [{ source: "nginx", error: 'source "nginx" is already attached' }],
                attachments: [attachment({ items: ["/var/log/nginx/access.log"] })],
            },
        })

        const wrapper = mountPicker()
        await flushPromises()

        await rowOf(wrapper, "nginx").find("button.chevron").trigger("click")
        await flushPromises()
        await itemRows(wrapper, "nginx")[1].find("input[type='checkbox']").trigger("change")
        await loadThroughWizard(wrapper)

        expect(wrapper.text()).toContain("already attached")
        expect(wrapper.text()).toContain("Stop the source first to change its files")
    })
})

describe("the columns wizard", () => {
    const D = [{
        source: "pm2",
        description: "pm2 application logs",
        matched: true,
        readable: true,
        read_type: "tail",
        hits: [],
        candidates: [],
        items: [
            { id: "/a.log", kind: "file", label: "a.log" },
            { id: "/b.log", kind: "file", label: "b.log" },
        ],
    } as SourceDetection]

    const sampleResponse = () => ({
        status: 200,
        json: {
            source: "pm2",
            samples: [
                {
                    item: "/a.log",
                    lines: ['{"message":"hello","context":{"duration":3},"ts":"2026-12-08T22:59:55.657Z"}'],
                    fields: [
                        { path: "ts", kind: "timestamp", sample: "2026-12-08T22:59:55.657Z" },
                        { path: "message", kind: "text", sample: "hello" },
                        { path: "context.duration", kind: "number", sample: "3" },
                    ],
                },
                {
                    item: "/b.log",
                    lines: ['{"message":"bye","other":"x"}'],
                    fields: [
                        { path: "message", kind: "text", sample: "bye" },
                        { path: "other", kind: "text", sample: "x" },
                    ],
                },
            ],
        },
    })

    it("switches to the columns step from the tab and back to the sources step", async () => {
        api.client.sourcesList.mockResolvedValue(listResponse(D))
        api.client.sourcesSample.mockResolvedValue(sampleResponse())
        const wrapper = mountPicker()
        await flushPromises()

        const tab = (label: string) => wrapper.findAll(".ls-tab").find(b => b.text().includes(label))!
        expect(tab("Columns").attributes("disabled")).toBeDefined()

        await rowCheckbox(wrapper, "pm2").setValue(true)
        await flushPromises()
        expect(tab("Columns").attributes("disabled")).toBeUndefined()

        await tab("Columns").trigger("click")
        await flushPromises()
        expect(wrapper.find(".wizard-pane").exists()).toBe(true)
        expect(wrapper.find(".source-list").exists()).toBe(false)

        await tab("Sources").trigger("click")
        await flushPromises()
        expect(wrapper.find(".source-list").exists()).toBe(true)
    })

    it("reopens the loaded files' columns from the Columns tab after a load", async () => {
        api.client.sourcesList.mockResolvedValue(listResponse(D,
            [attachment({ source: "pm2", items: ["/a.log", "/b.log"] })]))
        api.client.sourcesSample.mockResolvedValue(sampleResponse())
        const wrapper = mountPicker()
        await flushPromises()

        const tab = (label: string) => wrapper.findAll(".ls-tab").find(b => b.text().includes(label))!
        expect(tab("Columns").attributes("disabled")).toBeUndefined()

        await tab("Columns").trigger("click")
        await flushPromises()

        expect(wrapper.find(".wizard-pane").exists()).toBe(true)
        expect(wrapper.find(".ls-load").text()).toContain("Apply columns & reload")
    })

    it("opens straight on the columns step from the column-picker shortcut", async () => {
        mainStore.sourcesOpenColumns = true
        api.client.sourcesList.mockResolvedValue(listResponse(D,
            [attachment({ source: "pm2", items: ["/a.log", "/b.log"] })]))
        api.client.sourcesSample.mockResolvedValue(sampleResponse())

        const wrapper = mountPicker()
        await flushPromises()

        expect(wrapper.find(".wizard-pane").exists()).toBe(true)
        expect(mainStore.sourcesOpenColumns).toBe(false)
    })

    it("stays on the sources step from the shortcut when nothing is loaded", async () => {
        mainStore.sourcesOpenColumns = true
        api.client.sourcesList.mockResolvedValue(listResponse(D))

        const wrapper = mountPicker()
        await flushPromises()

        expect(wrapper.find(".wizard-pane").exists()).toBe(false)
        expect(mainStore.sourcesOpenColumns).toBe(false)
    })

    it("previews every sampled line, not just the first few", async () => {
        api.client.sourcesList.mockResolvedValue(listResponse(D))
        api.client.sourcesSample.mockResolvedValue({
            status: 200,
            json: {
                source: "pm2",
                samples: [{
                    item: "/a.log",
                    lines: Array.from({ length: 12 }, (_, i) =>
                        `{"ts":"2026-12-14T10:00:${String(i).padStart(2, "0")}Z","message":"m${i}"}`),
                    fields: [
                        { path: "ts", kind: "timestamp", sample: "2026-12-14T10:00:00Z" },
                        { path: "message", kind: "text", sample: "m0" },
                    ],
                }],
            },
        })

        const wrapper = mountPicker()
        await flushPromises()
        await rowCheckbox(wrapper, "pm2").setValue(true)
        await flushPromises()
        // the preview fetch is debounced: give it its window
        await new Promise(resolve => setTimeout(resolve, 350))
        await flushPromises()

        expect(wrapper.findAll(".ls-pv tbody tr")).toHaveLength(12)
        expect(wrapper.find(".ls-note").text()).toContain("showing 12 sampled")
    })

    it("samples the picked files and shows the detected fields on the sources step", async () => {
        api.client.sourcesList.mockResolvedValue(listResponse(D))
        api.client.sourcesSample.mockResolvedValue(sampleResponse())
        const wrapper = mountPicker()
        await flushPromises()

        await rowCheckbox(wrapper, "pm2").setValue(true)
        await flushPromises()
        // the preview fetch is debounced: give it its window
        await new Promise(resolve => setTimeout(resolve, 350))
        await flushPromises()

        expect(api.client.sourcesSample).toHaveBeenCalledWith("secret", "pm2", ["/a.log", "/b.log"], 100)
        expect(wrapper.find(".ls-preview .ls-pv").exists()).toBe(true)
        expect(wrapper.find(".ls-preview").text()).toContain("ts")
    })

    const openWizardOnBoth = async (wrapper: ReturnType<typeof mountPicker>) => {
        await rowOf(wrapper, "pm2").find("button.chevron").trigger("click")
        await flushPromises()
        const itemBoxes = wrapper.findAll(".item-row input[type=checkbox]")
        await itemBoxes[0].setValue(true)
        await itemBoxes[1].setValue(true)
        await buttonByText(wrapper, "Next: columns").trigger("click")
        await flushPromises()
    }

    it("lets a field that is not in the samples be added by hand", async () => {
        api.client.sourcesList.mockResolvedValue(listResponse(D))
        api.client.sourcesSample.mockResolvedValue(sampleResponse())
        const wrapper = mountPicker()
        await flushPromises()
        await openWizardOnBoth(wrapper)

        const paths = () => wrapper.findAll(".wizard-field .wizard-path").map(p => p.text())
        expect(paths()).not.toContain("data.price")

        await wrapper.find(".wizard-add-input").setValue("data.price")
        await wrapper.find(".wizard-add button").trigger("click")
        await flushPromises()

        expect(paths()).toContain("data.price")
        const added = wrapper.findAll(".wizard-field")
            .find(r => r.find(".wizard-path").text() === "data.price")!
        // added picked, marked by hand, and it becomes a column of the load
        expect((added.find("input[type=checkbox]").element as HTMLInputElement).checked).toBe(true)
        expect(added.text()).toContain("by hand")
        expect(added.find(".wizard-path").attributes("title")).toContain("added by hand")

        await wrapper.find(".ls-load").trigger("click")
        await flushPromises()
        const emitted = (wrapper.emitted()["replace-columns"] as any[])[0][0]
        const byName = Object.fromEntries(emitted.specs.map((s: any) => [s.name, s]))
        expect(byName["data.price"]).toBeTruthy()
        expect(byName["data.price"].from).toBe("data.price")
    })

    it("removes a hand-added field and never duplicates a listed one", async () => {
        api.client.sourcesList.mockResolvedValue(listResponse(D))
        api.client.sourcesSample.mockResolvedValue(sampleResponse())
        const wrapper = mountPicker()
        await flushPromises()
        await openWizardOnBoth(wrapper)

        const rowsFor = (path: string) => wrapper.findAll(".wizard-field")
            .filter(r => r.find(".wizard-path").text() === path)

        // a listed path is only picked, not added a second time
        await wrapper.find(".wizard-add-input").setValue("message")
        await wrapper.find(".wizard-add button").trigger("click")
        await flushPromises()
        expect(rowsFor("message")).toHaveLength(1)

        await wrapper.find(".wizard-add-input").setValue("data.price")
        await wrapper.find(".wizard-add button").trigger("click")
        await flushPromises()
        expect(rowsFor("data.price")).toHaveLength(1)

        await rowsFor("data.price")[0].find(".wizard-remove").trigger("click")
        await flushPromises()
        expect(rowsFor("data.price")).toHaveLength(0)
    })

    it("merges the fields of every picked file and shows where each appears", async () => {
        api.client.sourcesList.mockResolvedValue(listResponse(D))
        api.client.sourcesSample.mockResolvedValue(sampleResponse())
        const wrapper = mountPicker()
        await flushPromises()
        await openWizardOnBoth(wrapper)

        expect(wrapper.find(".wizard-pane").exists()).toBe(true)
        expect(api.client.sourcesSample).toHaveBeenCalledWith("secret", "pm2", ["/a.log", "/b.log"], 100)

        const rows = wrapper.findAll(".wizard-field")
        expect(rows.length).toBeGreaterThanOrEqual(3)

        // one row per path; the shared field says both files carry it
        const paths = rows.map(r => r.find(".wizard-path").text())
        expect(paths.filter(p => p === "message")).toHaveLength(1)
        const shared = rows.find(r => r.find(".wizard-path").text() === "message")!
        expect(shared.find(".wizard-path").attributes("title")).toContain("in 2/2 files")
    })

    it("suggests likely columns and lets the type be changed", async () => {
        api.client.sourcesList.mockResolvedValue(listResponse(D))
        api.client.sourcesSample.mockResolvedValue(sampleResponse())
        const wrapper = mountPicker()
        await flushPromises()
        await openWizardOnBoth(wrapper)

        // only the mandatory timestamp is pre-picked: suggestions are marked,
        // not silently chosen
        const pickedBefore = wrapper.findAll(".wizard-field input[type=checkbox]")
            .filter(c => (c.element as HTMLInputElement).checked)
        expect(pickedBefore.length).toBe(1)
        expect(pickedBefore[0].element.closest(".wizard-field")!.textContent).toContain("ts")

        // pick the message and change its type; the preview exposes the select
        const messageRow = wrapper.findAll(".wizard-field")
            .find(r => r.find(".wizard-path").text() === "message")!
        await messageRow.trigger("click")
        await flushPromises()
        await messageRow.find("select.wizard-type").setValue("bool")
        await flushPromises()

        // the load can run: the footer button names the files
        await wrapper.find(".ls-load").trigger("click")
        await flushPromises()

        const emitted = (wrapper.emitted()["replace-columns"] as any[])[0][0]
        const byName = Object.fromEntries(emitted.specs.map((s: any) => [s.name, s]))
        expect(byName["ts"].type).toBe("timestamp")
        expect(byName["message"].type).toBe("bool")
    })

    it("marks a field as a facet and carries the flag into the layout", async () => {
        api.client.sourcesList.mockResolvedValue(listResponse(D))
        api.client.sourcesSample.mockResolvedValue(sampleResponse())
        const wrapper = mountPicker()
        await flushPromises()
        await openWizardOnBoth(wrapper)

        const messageRow = wrapper.findAll(".wizard-field")
            .find(r => r.find(".wizard-path").text() === "message")!
        await messageRow.find(".wizard-facet").trigger("click")
        await flushPromises()
        expect(messageRow.find(".wizard-facet").classes()).toContain("on")

        await wrapper.find(".ls-load").trigger("click")
        await flushPromises()

        const emitted = (wrapper.emitted()["replace-columns"] as any[])[0][0]
        const byName = Object.fromEntries(emitted.specs.map((s: any) => [s.name, s]))
        expect(byName["message"].faceted).toBe(true)
        expect(byName["ts"].faceted).toBe(false)
    })

    it("keeps the raw line column unless the columns setting is off", async () => {
        api.client.sourcesList.mockResolvedValue(listResponse(D))
        api.client.sourcesSample.mockResolvedValue(sampleResponse())
        const wrapper = mountPicker()
        await flushPromises()
        await openWizardOnBoth(wrapper)

        const raw = wrapper.find(".ls-raw input")
        expect((raw.element as HTMLInputElement).checked).toBe(true)

        await raw.setValue(false)
        await wrapper.find(".ls-load").trigger("click")
        await flushPromises()

        const emitted = (wrapper.emitted()["replace-columns"] as any[])[0][0]
        expect(emitted.raw).toBe(false)
    })

    it("filters the field list by name", async () => {
        api.client.sourcesList.mockResolvedValue(listResponse(D))
        api.client.sourcesSample.mockResolvedValue(sampleResponse())
        const wrapper = mountPicker()
        await flushPromises()
        await openWizardOnBoth(wrapper)

        await wrapper.find("input.wizard-filter").setValue("duration")
        await flushPromises()

        const rows = wrapper.findAll(".wizard-field")
        expect(rows).toHaveLength(1)
        expect(rows[0].find(".wizard-path").text()).toBe("context.duration")
    })

    it("switches to the parser step for plain text", async () => {
        api.client.sourcesList.mockResolvedValue(listResponse(D))
        api.client.sourcesSample.mockResolvedValue({
            status: 200,
            json: {
                source: "pm2",
                samples: [{ item: "/a.log", lines: ["plain text"], fields: [] }],
            },
        })
        const wrapper = mountPicker()
        await flushPromises()
        await openWizardOnBoth(wrapper)

        // no JSON fields: the per-line parser step opens with a starter
        const editor = wrapper.find("textarea.wizard-mapping")
        expect(editor.exists()).toBe(true)
        expect((editor.element as HTMLTextAreaElement).value).toContain("(line)")
        // the starter yields no timestamp here, so the gate blocks the load
        expect(wrapper.text()).toContain("Pick a timestamp column")
    })

    it("auto-detects a common timestamp shape in plain text", async () => {
        api.client.sourcesList.mockResolvedValue(listResponse(D))
        api.client.sourcesSample.mockResolvedValue({
            status: 200,
            json: {
                source: "pm2",
                samples: [{ item: "/a.log", lines: ["2026-12-14 10:04:30 error boom"], fields: [] }],
            },
        })
        const wrapper = mountPicker()
        await flushPromises()
        await openWizardOnBoth(wrapper)

        const editor = wrapper.find("textarea.wizard-mapping")
        expect((editor.element as HTMLTextAreaElement).value).toContain("timestamp")
        // the detected timestamp is picked and the load is ready
        const rows = wrapper.findAll(".wizard-field")
        expect(rows.some(r => r.find(".wizard-path").text() === "timestamp")).toBe(true)
        expect(wrapper.find(".ls-load").attributes("disabled")).toBeUndefined()
    })

    it("refuses a broken mapping instead of guessing", async () => {
        api.client.sourcesList.mockResolvedValue(listResponse(D))
        api.client.sourcesSample.mockResolvedValue(sampleResponse())
        const wrapper = mountPicker()
        await flushPromises()
        await openWizardOnBoth(wrapper)

        await buttonByText(wrapper, "JSON mapping").trigger("click")
        await wrapper.find("textarea.wizard-mapping").setValue("{not json")
        await flushPromises()

        expect(wrapper.find(".wizard-error").text()).toBeTruthy()
    })
})

describe("editing the current load's columns", () => {
    it("reopens the columns step on the loaded files and applies without a reload", async () => {
        api.client.sourcesAttach.mockClear()
        mainStore.layout = {
            columns: [
                { name: "raw", handlerTsCode: "(line) => ({ text: line.content })" },
                { from: "ts", type: "timestamp" },
                { from: "message", type: "string", faceted: true },
            ],
        }
        api.client.sourcesList.mockResolvedValue(listResponse([detection()], [attachment()]))
        api.client.sourcesSample.mockImplementation(async (_password: string, source: string, ids: string[]) => ({
            status: 200,
            json: {
                source,
                samples: ids.map(id => ({
                    item: id,
                    lines: ['{"ts":"2026-12-14T10:00:00Z","message":"x"}'],
                    fields: [
                        { path: "ts", kind: "timestamp", sample: "2026-12-14T10:00:00Z" },
                        { path: "message", kind: "text", sample: "x" },
                    ],
                })),
            },
        }))

        const wrapper = mountPicker()
        await flushPromises()

        await wrapper.findAll(".ls-tab").find(b => b.text().includes("Columns"))!.trigger("click")
        await flushPromises()

        // the loaded file is the sample scope
        expect(api.client.sourcesSample).toHaveBeenCalledWith("secret", "nginx",
            ["/var/log/nginx/access.log"], 100)

        // the current layout is the proposal: exact matches pre-ticked with
        // their own types, the timestamp required
        const picked = wrapper.findAll(".wizard-field input[type=checkbox]")
            .filter(c => (c.element as HTMLInputElement).checked)
        expect(picked).toHaveLength(2)
        const messageRow = wrapper.findAll(".wizard-field")
            .find(r => r.find(".wizard-path").text() === "message")!
        expect(messageRow.find(".wizard-facet").classes()).toContain("on")
        expect((wrapper.find(".ls-raw input").element as HTMLInputElement).checked).toBe(true)
        expect(wrapper.find(".ls-load").text()).toContain("Apply columns & reload")

        await wrapper.find(".ls-load").trigger("click")
        await flushPromises()

        expect((wrapper.emitted()["replace-columns"] as any[])[0][0].raw).toBe(true)
        // columns apply at ingest: applying them reloads the pick from scratch
        expect(api.client.sourcesAttach).toHaveBeenCalledWith("secret", ["nginx"],
            { nginx: ["/var/log/nginx/access.log"] }, false, true, 0)
        mainStore.layout = undefined
    })

    it("leaves the raw-column setting off when the layout has no raw column", async () => {
        mainStore.layout = { columns: [{ from: "ts", type: "timestamp" }] }
        api.client.sourcesList.mockResolvedValue(listResponse([detection()], [attachment()]))

        const wrapper = mountPicker()
        await flushPromises()
        await wrapper.findAll(".ls-tab").find(b => b.text().includes("Columns"))!.trigger("click")
        await flushPromises()

        expect((wrapper.find(".ls-raw input").element as HTMLInputElement).checked).toBe(false)
        mainStore.layout = undefined
    })
})

describe("the loading sources banner", () => {
    const D = [{
        source: "pm2",
        description: "pm2 application logs",
        matched: true,
        readable: true,
        read_type: "tail",
        hits: [],
        candidates: [],
        items: [],
    } as SourceDetection]

    it("says Loading sources with the aggregate progress", async () => {
        api.client.sourcesList.mockResolvedValueOnce(listResponse([{
            ...D[0],
            items: [],
        } as SourceDetection], [{
            source: "pm2", read_type: "tail", lines: 5000, total_lines: 20000, follow: true,
        } as SourceAttachment]))
        let wrapper = mountPicker()
        await flushPromises()

        expect(wrapper.find(".sources-loading").text()).toContain("Loading sources")
        expect(wrapper.find(".sources-loading").text()).toContain("5,000 of 20,000 lines")
        expect(wrapper.find(".attach-progress-fill").exists() || wrapper.find(".sources-loading").exists()).toBe(true)

        // once the load finishes the banner turns to the loaded count
        api.client.sourcesList.mockResolvedValueOnce(listResponse([{
            ...D[0],
            items: [],
        } as SourceDetection], [{
            source: "pm2", read_type: "tail", lines: 20056, total_lines: 20000, follow: false, done: true,
        } as SourceAttachment]))
        wrapper = mountPicker()
        await flushPromises()

        expect(wrapper.find(".sources-loading").text()).toContain("Loaded 20,056 lines")
    })
})

describe("load modes and label states", () => {
    const D = [{
        source: "pm2",
        description: "pm2 application logs",
        matched: true,
        readable: true,
        read_type: "tail",
        hits: [],
        candidates: [],
        items: [],
    } as SourceDetection]

    it("loads a snapshot by default and follows only when keep following is ticked", async () => {
        api.client.sourcesList.mockResolvedValue(listResponse([{
            ...D[0],
            items: [{ id: "/a.log", kind: "file", label: "a.log" }],
        } as SourceDetection]))
        api.client.sourcesAttach.mockResolvedValue({ status: 200, json: { attachments: [] } })
        const wrapper = mountPicker()
        await flushPromises()

        // the toggle is off by default: a load is a one-shot snapshot
        const toggle = wrapper.find(".follow-toggle input[type=checkbox]")
        expect((toggle.element as HTMLInputElement).checked).toBe(false)
        await rowCheckbox(wrapper, "pm2").setValue(true)
        await loadThroughWizard(wrapper)

        expect(api.client.sourcesAttach).toHaveBeenCalledWith("secret", ["pm2"],
            { pm2: ["/a.log"] }, false, true, 0)

        // tick it and the same load follows new lines
        api.client.sourcesAttach.mockClear()
        await toggle.setValue(true)
        await rowCheckbox(wrapper, "pm2").setValue(true)
        await loadThroughWizard(wrapper)
        expect(api.client.sourcesAttach).toHaveBeenCalledWith("secret", ["pm2"],
            { pm2: ["/a.log"] }, true, true, 0)
    })

    it("defaults the buffer size to a million records", async () => {
        api.client.sourcesList.mockResolvedValue(listResponse([{
            ...D[0],
            items: [{ id: "/a.log", kind: "file", label: "a.log" }],
        } as SourceDetection]))
        const wrapper = mountPicker()
        await flushPromises()

        expect((wrapper.find("select.buffer-select").element as HTMLSelectElement).value).toBe("1000000")
    })

    it("says loading, loaded and reading in the right states", async () => {
        api.client.sourcesList.mockResolvedValueOnce(listResponse([{
            ...D[0],
            items: [],
        } as SourceDetection], [{
            source: "pm2", read_type: "tail", lines: 5000, total_lines: 20000, follow: true,
        } as SourceAttachment]))
        let wrapper = mountPicker()
        await flushPromises()
        expect(wrapper.text()).toContain("loading, 5,000 of 20,000 lines")

        // the count passes the total (the file grew while loading): no
        // dishonest denominator
        api.client.sourcesList.mockResolvedValueOnce(listResponse([{
            ...D[0],
            items: [],
        } as SourceDetection], [{
            source: "pm2", read_type: "tail", lines: 20056, total_lines: 20000, follow: true,
        } as SourceAttachment]))
        wrapper = mountPicker()
        await flushPromises()
        expect(wrapper.text()).toContain("reading, 20,056 lines")

        // a finished snapshot says loaded
        api.client.sourcesList.mockResolvedValueOnce(listResponse([{
            ...D[0],
            items: [],
        } as SourceDetection], [{
            source: "pm2", read_type: "tail", lines: 20056, total_lines: 20000, follow: false, done: true,
        } as SourceAttachment]))
        wrapper = mountPicker()
        await flushPromises()
        expect(wrapper.text()).toContain("loaded 20,056 lines")
    })
})

describe("load progress and buffer size", () => {
    const D = [{
        source: "pm2",
        description: "pm2 application logs",
        matched: true,
        readable: true,
        read_type: "tail",
        hits: [],
        candidates: [],
        items: [],
    } as SourceDetection]

    it("shows how much of a file has been loaded", async () => {
        api.client.sourcesList.mockResolvedValueOnce(listResponse(D, [{
            source: "pm2",
            read_type: "tail",
            lines: 5_000,
            total_lines: 20_000,
        } as SourceAttachment]))
        const wrapper = mountPicker()
        await flushPromises()

        expect(wrapper.text()).toContain("loading, 5,000 of 20,000 lines")
        expect(wrapper.find(".attach-progress").exists()).toBe(true)
    })

    it("sets the buffer size at runtime", async () => {
        api.client.sourcesList.mockResolvedValue(listResponse(D))
        api.client.bufferLimits.mockResolvedValue({ status: 200, json: { records_limit: 250000 } })
        const wrapper = mountPicker()
        await flushPromises()

        await wrapper.find("select.buffer-select").setValue("250000")
        await buttonByText(wrapper, "Apply").trigger("click")
        await flushPromises()

        expect(api.client.bufferLimits).toHaveBeenCalledWith(expect.anything(), 250000, 0)
        expect(wrapper.text()).toContain("buffer set to 250,000 records")
    })
})
