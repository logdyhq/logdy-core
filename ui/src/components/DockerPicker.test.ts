// @vitest-environment jsdom
import { describe, it, expect, beforeEach, vi } from "vitest"
import { flushPromises, mount } from "@vue/test-utils"
import DockerPicker from "./DockerPicker.vue"
import type { DockerAttachment, DockerContainer } from "../types"

const { mainStore, api } = vi.hoisted(() => ({
    mainStore: {
        receiveStatus: "paused" as string,
        getPassword: vi.fn(() => "secret"),
        changeReceiveStatus: vi.fn(),
    },
    api: {
        client: {
            dockerContainers: vi.fn(),
            dockerAttach: vi.fn(),
            dockerDetach: vi.fn(),
        },
    },
}))

vi.mock("../store", () => ({
    useMainStore: () => mainStore,
}))

vi.mock("../api", () => ({
    client: api.client,
}))

const container = (overrides: Partial<DockerContainer> = {}): DockerContainer => ({
    id: "id-1",
    name: "mongo-local",
    image: "mongo:latest",
    state: "running",
    status: "Up 6 days",
    created: 1796302846,
    ...overrides,
})

const attachment = (overrides: Partial<DockerAttachment> = {}): DockerAttachment => ({
    id: "id-1",
    name: "mongo-local",
    image: "mongo:latest",
    state: "running",
    follow: true,
    tail: 1000,
    started_at: "2026-12-09T21:00:00Z",
    messages: 12,
    streaming: true,
    ...overrides,
})

const containersResponse = (containers: DockerContainer[], attachments: DockerAttachment[] = []) => ({
    status: 200,
    headers: new Headers({ "content-type": "application/json" }),
    json: { containers, attachments },
})

const mountPicker = () => mount(DockerPicker, {
    global: {
        // the component is mounted outside the app, where the tooltip directive
        // is not registered
        directives: { tooltip: {} },
    },
})

const buttonByText = (wrapper: ReturnType<typeof mountPicker>, text: string) =>
    wrapper.findAll("button").find(b => b.text().includes(text))!

describe("DockerPicker", () => {
    beforeEach(() => {
        mainStore.receiveStatus = "paused"
        mainStore.getPassword.mockClear()
        mainStore.changeReceiveStatus.mockClear()

        api.client.dockerContainers.mockReset()
        api.client.dockerAttach.mockReset()
        api.client.dockerDetach.mockReset()

        api.client.dockerContainers.mockResolvedValue(containersResponse([
            container(),
            container({ id: "id-2", name: "pgvector", image: "pgvector/pgvector:pg17", status: "Up 7 weeks" }),
        ]))
    })

    it("lists the containers the daemon reports", async () => {
        const wrapper = mountPicker()
        await flushPromises()

        expect(api.client.dockerContainers).toHaveBeenCalledWith("secret", false)
        expect(wrapper.text()).toContain("mongo-local")
        expect(wrapper.text()).toContain("mongo:latest")
        expect(wrapper.text()).toContain("pgvector")
        expect(wrapper.text()).toContain("Up 6 days")
    })

    it("explains why the container list could not be read", async () => {
        api.client.dockerContainers.mockResolvedValue({
            status: 503,
            headers: new Headers(),
            json: { error: "Docker support is not enabled" },
        })

        const wrapper = mountPicker()
        await flushPromises()

        expect(wrapper.text()).toContain("Docker support is not enabled")
        expect(wrapper.text()).toContain("No docker containers found")
    })

    it("falls back to the status code when the backend sends no error message", async () => {
        api.client.dockerContainers.mockResolvedValue({ status: 502, headers: new Headers(), json: {} })

        const wrapper = mountPicker()
        await flushPromises()

        expect(wrapper.text()).toContain("HTTP 502")
    })

    it("filters the list by name or image", async () => {
        const wrapper = mountPicker()
        await flushPromises()

        await wrapper.find("input[placeholder='Filter by name or image']").setValue("pgv")
        await flushPromises()

        expect(wrapper.text()).toContain("pgvector")
        expect(wrapper.text()).not.toContain("mongo-local")
    })

    it("reloads the list including stopped containers", async () => {
        const wrapper = mountPicker()
        await flushPromises()

        await wrapper.findAll("input[type='checkbox']")[0].setValue(true)
        await flushPromises()

        expect(api.client.dockerContainers).toHaveBeenLastCalledWith("secret", true)
    })

    it("streams the selected containers and starts receiving", async () => {
        api.client.dockerAttach.mockResolvedValue({
            status: 200,
            headers: new Headers(),
            json: { attached: [attachment()], failed: [] },
        })

        const wrapper = mountPicker()
        await flushPromises()

        await wrapper.findAll("input[type='checkbox']")[1].setValue(true)
        expect(buttonByText(wrapper, "Stream logs (1)").attributes("disabled")).toBeUndefined()

        await buttonByText(wrapper, "Stream logs").trigger("click")
        await flushPromises()

        expect(api.client.dockerAttach).toHaveBeenCalledWith("secret", ["mongo-local"], {
            tail: 1000,
            follow: true,
        })
        expect(mainStore.changeReceiveStatus).toHaveBeenCalledWith("following")
        expect(wrapper.text()).toContain("Streaming 1 container(s)")
    })

    it("stays paused when the user is already following", async () => {
        mainStore.receiveStatus = "following"
        api.client.dockerAttach.mockResolvedValue({
            status: 200,
            headers: new Headers(),
            json: { attached: [attachment()], failed: [] },
        })

        const wrapper = mountPicker()
        await flushPromises()

        await wrapper.findAll("input[type='checkbox']")[1].setValue(true)
        await buttonByText(wrapper, "Stream logs").trigger("click")
        await flushPromises()

        expect(mainStore.changeReceiveStatus).not.toHaveBeenCalled()
    })

    it("reports the containers that could not be streamed", async () => {
        api.client.dockerAttach.mockResolvedValue({
            status: 200,
            headers: new Headers(),
            json: {
                attached: [attachment()],
                failed: [{ ref: "nope", error: "No such container: nope" }],
            },
        })

        const wrapper = mountPicker()
        await flushPromises()

        await wrapper.findAll("input[type='checkbox']")[1].setValue(true)
        await buttonByText(wrapper, "Stream logs").trigger("click")
        await flushPromises()

        expect(wrapper.text()).toContain("nope (No such container: nope)")
    })

    it("does nothing when the attach request fails", async () => {
        api.client.dockerAttach.mockResolvedValue({
            status: 502,
            headers: new Headers(),
            json: { error: "cannot connect to the docker daemon" },
        })

        const wrapper = mountPicker()
        await flushPromises()

        await wrapper.findAll("input[type='checkbox']")[1].setValue(true)
        await buttonByText(wrapper, "Stream logs").trigger("click")
        await flushPromises()

        expect(wrapper.text()).toContain("cannot connect to the docker daemon")
        expect(mainStore.changeReceiveStatus).not.toHaveBeenCalled()
    })

    it("stops a stream and keeps the loaded lines", async () => {
        api.client.dockerContainers.mockResolvedValue(containersResponse([container()], [attachment()]))
        api.client.dockerDetach.mockResolvedValue({ status: 200, headers: new Headers(), json: { detached: true } })

        const wrapper = mountPicker()
        await flushPromises()

        expect(wrapper.text()).toContain("streaming, 12 lines")

        await buttonByText(wrapper, "Stop").trigger("click")
        await flushPromises()

        expect(api.client.dockerDetach).toHaveBeenCalledWith("secret", "mongo-local")
        expect(wrapper.text()).toContain("Stopped streaming mongo-local")
    })

    it("shows why a detach did not work", async () => {
        api.client.dockerContainers.mockResolvedValue(containersResponse([container()], [attachment()]))
        api.client.dockerDetach.mockResolvedValue({
            status: 404,
            headers: new Headers(),
            json: { error: "container is not being streamed: mongo-local" },
        })

        const wrapper = mountPicker()
        await flushPromises()

        await buttonByText(wrapper, "Stop").trigger("click")
        await flushPromises()

        expect(wrapper.text()).toContain("container is not being streamed: mongo-local")
    })

    it("shows streams that already finished", async () => {
        api.client.dockerContainers.mockResolvedValue(containersResponse([container()], [
            attachment({ streaming: false, messages: 5 }),
        ]))

        const wrapper = mountPicker()
        await flushPromises()

        expect(wrapper.text()).toContain("finished, 5 lines")
        expect(wrapper.findAll("button").some(b => b.text().includes("Stop"))).toBe(false)
    })

    it("keeps the button disabled until a container is picked", async () => {
        const wrapper = mountPicker()
        await flushPromises()

        expect(buttonByText(wrapper, "Stream logs (0)").attributes("disabled")).toBeDefined()
        expect(api.client.dockerAttach).not.toHaveBeenCalled()
    })
})
