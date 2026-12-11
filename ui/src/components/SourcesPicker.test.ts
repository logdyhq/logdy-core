// @vitest-environment jsdom
import { describe, it, expect, beforeEach, vi } from "vitest"
import { flushPromises, mount } from "@vue/test-utils"
import SourcesPicker from "./SourcesPicker.vue"
import type { SourceAttachment, SourceDetection } from "../types"

const { mainStore, api } = vi.hoisted(() => ({
    mainStore: {
        receiveStatus: "paused" as string,
        getPassword: vi.fn(() => "secret"),
        changeReceiveStatus: vi.fn(),
    },
    api: {
        client: {
            sourcesList: vi.fn(),
            sourcesAttach: vi.fn(),
            sourcesDetach: vi.fn(),
        },
    },
}))

vi.mock("../store", () => ({
    useMainStore: () => mainStore,
}))

vi.mock("../api", () => ({
    client: api.client,
}))

const detection = (overrides: Partial<SourceDetection> = {}): SourceDetection => ({
    source: "nginx",
    description: "nginx access logs (combined format, paths from the running config)",
    tier: "P0",
    matched: true,
    readable: true,
    hits: [{ kind: "file", target: "/etc/nginx/nginx.conf", found: true, readable: true }],
    candidates: ["/var/log/nginx/access.log"],
    ...overrides,
})

const attachment = (overrides: Partial<SourceAttachment> = {}): SourceAttachment => ({
    source: "nginx",
    description: "nginx access logs (combined format, paths from the running config)",
    read_type: "tail",
    paths: ["/var/log/nginx/access.log"],
    started_at: "2026-12-11T21:00:00Z",
    lines: 12,
    ...overrides,
})

const listResponse = (detections: SourceDetection[], attachments: SourceAttachment[] = []) => ({
    status: 200,
    headers: new Headers({ "content-type": "application/json" }),
    json: { detections, attachments },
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

describe("SourcesPicker", () => {
    beforeEach(() => {
        mainStore.receiveStatus = "paused"
        mainStore.getPassword.mockClear()
        mainStore.changeReceiveStatus.mockClear()

        api.client.sourcesList.mockReset()
        api.client.sourcesAttach.mockReset()
        api.client.sourcesDetach.mockReset()

        api.client.sourcesList.mockResolvedValue(listResponse([
            detection(),
            detection({
                source: "pm2",
                description: "pm2 application logs (~/.pm2/logs, app name from the file name)",
                candidates: ["/home/u/.pm2/logs/api-out.log", "/home/u/.pm2/logs/api-error.log"],
            }),
            detection({
                source: "mysql",
                description: "MySQL/MariaDB error log",
                matched: false,
                readable: false,
                hits: [{ kind: "dir", target: "/etc/mysql", found: false, readable: false }],
                candidates: [],
            }),
        ]))
    })

    it("lists the detected sources with their status and description", async () => {
        const wrapper = mountPicker()
        await flushPromises()

        expect(api.client.sourcesList).toHaveBeenCalledWith("secret")
        expect(wrapper.text()).toContain("nginx")
        expect(wrapper.text()).toContain("nginx access logs")
        expect(wrapper.text()).toContain("readable")
        expect(wrapper.text()).toContain("pm2")
        expect(wrapper.text()).toContain("mysql")
        expect(wrapper.text()).toContain("MySQL/MariaDB error log")
        expect(wrapper.text()).toContain("not present")
    })

    it("lists matched sources before absent ones", async () => {
        const wrapper = mountPicker()
        await flushPromises()

        const text = wrapper.text()
        expect(text.indexOf("nginx")).toBeLessThan(text.indexOf("mysql"))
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

        await wrapper.find("input[placeholder='Filter by name or description']").setValue("pm2")
        await flushPromises()

        expect(wrapper.text()).toContain("pm2")
        expect(wrapper.text()).not.toContain("nginx")
    })

    it("shows the permission hint when detection has one", async () => {
        api.client.sourcesList.mockResolvedValue(listResponse([
            detection({
                source: "docker",
                description: "Docker engine container logs",
                readable: false,
                hint: "add the logdy user to the docker group, or mount the socket into the container",
                hits: [{ kind: "socket", target: "/var/run/docker.sock", found: true, readable: false, hint: "add the logdy user to the docker group" }],
                candidates: [],
            }),
        ]))

        const wrapper = mountPicker()
        await flushPromises()

        expect(wrapper.text()).toContain("not readable")
        expect(wrapper.text()).toContain("add the logdy user to the docker group")
    })

    it("expands the candidate log paths on click", async () => {
        const wrapper = mountPicker()
        await flushPromises()

        expect(wrapper.text()).not.toContain("/home/u/.pm2/logs/api-out.log")

        await buttonByText(wrapper, "2 file(s)").trigger("click")
        await flushPromises()

        expect(wrapper.text()).toContain("/home/u/.pm2/logs/api-out.log")
        expect(wrapper.text()).toContain("/home/u/.pm2/logs/api-error.log")
    })

    it("attaches the selected sources and starts receiving", async () => {
        // the refresh after attaching reports the new attachment
        api.client.sourcesList.mockResolvedValue(listResponse([detection()], [attachment()]))
        api.client.sourcesAttach.mockResolvedValue({
            status: 200,
            headers: new Headers(),
            json: {
                results: [{ source: "nginx", attached: attachment() }],
                attachments: [attachment()],
            },
        })

        const wrapper = mountPicker()
        await flushPromises()

        await wrapper.findAll("input[type='checkbox']")[0].setValue(true)
        expect(buttonByText(wrapper, "Read logs (1)").attributes("disabled")).toBeUndefined()

        await buttonByText(wrapper, "Read logs").trigger("click")
        await flushPromises()

        expect(api.client.sourcesAttach).toHaveBeenCalledWith("secret", ["nginx"])
        expect(mainStore.changeReceiveStatus).toHaveBeenCalledWith("following")
        expect(wrapper.text()).toContain("Reading 1 source(s)")
        expect(wrapper.text()).toContain("reading, 12 lines")
    })

    it("stays paused when the user is already following", async () => {
        mainStore.receiveStatus = "following"
        api.client.sourcesAttach.mockResolvedValue({
            status: 200,
            headers: new Headers(),
            json: { results: [{ source: "nginx", attached: attachment() }], attachments: [] },
        })

        const wrapper = mountPicker()
        await flushPromises()

        await wrapper.findAll("input[type='checkbox']")[0].setValue(true)
        await buttonByText(wrapper, "Read logs").trigger("click")
        await flushPromises()

        expect(mainStore.changeReceiveStatus).not.toHaveBeenCalled()
    })

    it("shows the per-source error inline when one source cannot be attached", async () => {
        api.client.sourcesAttach.mockResolvedValue({
            status: 200,
            headers: new Headers(),
            json: {
                results: [
                    { source: "nginx", attached: attachment() },
                    { source: "pm2", attached: null, error: "source \"pm2\" resolved no log paths" },
                ],
                attachments: [attachment()],
            },
        })

        const wrapper = mountPicker()
        await flushPromises()

        await wrapper.findAll("input[type='checkbox']")[1].setValue(true)
        await buttonByText(wrapper, "Read logs").trigger("click")
        await flushPromises()

        expect(wrapper.text()).toContain("resolved no log paths")
    })

    it("attaches every readable source with one action", async () => {
        api.client.sourcesAttach.mockResolvedValue({
            status: 200,
            headers: new Headers(),
            json: {
                results: [
                    { source: "nginx", attached: attachment() },
                    { source: "pm2", attached: attachment({ source: "pm2" }) },
                ],
                attachments: [],
            },
        })

        const wrapper = mountPicker()
        await flushPromises()

        await buttonByText(wrapper, "Attach all readable").trigger("click")
        await flushPromises()

        expect(api.client.sourcesAttach).toHaveBeenCalledWith("secret", ["nginx", "pm2"])
    })

    it("does nothing when the attach request fails wholesale", async () => {
        api.client.sourcesAttach.mockResolvedValue({
            status: 403,
            headers: new Headers(),
            json: { error: "wrong password" },
        })

        const wrapper = mountPicker()
        await flushPromises()

        await wrapper.findAll("input[type='checkbox']")[0].setValue(true)
        await buttonByText(wrapper, "Read logs").trigger("click")
        await flushPromises()

        expect(wrapper.text()).toContain("wrong password")
        expect(mainStore.changeReceiveStatus).not.toHaveBeenCalled()
    })

    it("stops a source and keeps the loaded lines", async () => {
        api.client.sourcesList.mockResolvedValue(listResponse([detection()], [attachment()]))
        api.client.sourcesDetach.mockResolvedValue({
            status: 200,
            headers: new Headers(),
            json: { detached: true, attachments: [] },
        })

        const wrapper = mountPicker()
        await flushPromises()

        expect(wrapper.text()).toContain("reading, 12 lines")

        await buttonByText(wrapper, "Stop").trigger("click")
        await flushPromises()

        expect(api.client.sourcesDetach).toHaveBeenCalledWith("secret", "nginx")
        expect(wrapper.text()).toContain("Stopped reading nginx")
    })

    it("shows why a detach did not work", async () => {
        api.client.sourcesList.mockResolvedValue(listResponse([detection()], [attachment()]))
        api.client.sourcesDetach.mockResolvedValue({
            status: 500,
            headers: new Headers(),
            json: { error: "unknown source \"nginx\"" },
        })

        const wrapper = mountPicker()
        await flushPromises()

        await buttonByText(wrapper, "Stop").trigger("click")
        await flushPromises()

        expect(wrapper.text()).toContain("unknown source")
    })

    it("keeps the attach button disabled until a source is picked", async () => {
        const wrapper = mountPicker()
        await flushPromises()

        expect(buttonByText(wrapper, "Read logs (0)").attributes("disabled")).toBeDefined()
        expect(api.client.sourcesAttach).not.toHaveBeenCalled()
    })

    it("shows the reader type of an attached source", async () => {
        api.client.sourcesList.mockResolvedValue(
            listResponse([detection()], [attachment({ read_type: "push" })]))

        const wrapper = mountPicker()
        await flushPromises()

        expect(wrapper.text()).toContain("push")
    })
})
