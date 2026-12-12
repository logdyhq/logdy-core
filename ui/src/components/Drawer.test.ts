// @vitest-environment jsdom
import { describe, it, expect, beforeEach, vi } from "vitest"
import { flushPromises, mount } from "@vue/test-utils"
import VueJsonPretty from "vue-json-pretty"
import Drawer from "./Drawer.vue"
import type { Column, Message, Row } from "../types"

const { mainStore } = vi.hoisted(() => ({
    mainStore: {
        layout: { settings: { drawerColWidth: 900 } },
        correlationFilter: undefined as string | undefined,
        filterCorrelated: vi.fn(),
        resetCorrelationFilter: vi.fn(),
    },
}))

vi.mock("../store", () => ({
    useMainStore: () => mainStore,
}))

const message = (overrides: Partial<Message> = {}): Message => ({
    id: "m1",
    log_type: 1,
    content: '{"level":"info"}',
    is_json: true,
    json_content: { level: "info" },
    ts: 1700000000000,
    ...overrides,
})

const column = (name: string, hidden = false): Column => ({
    id: `col-${name}`,
    name,
    hidden,
})

const row = (overrides: Partial<Row> = {}): Row => ({
    id: "m1",
    msg: message(),
    cells: [],
    fields: [],
    facets: [],
    ...overrides,
})

const mountDrawer = (props: { row?: Row, layout?: any }) => mount(Drawer, {
    props: {
        row: row(),
        ...props,
    },
    global: {
        // the component is mounted outside the app, where the tooltip directive
        // and the monaco based editor are not registered
        directives: { tooltip: {} },
    },
})

const layoutWith = (columns: Column[]) => ({
    name: "main",
    columns,
    settings: { correlationIdField: undefined, drawerColWidth: 900 },
})

const jsonRow = (json: unknown) =>
    row({ msg: message({ content: JSON.stringify(json), is_json: true, json_content: json }) })

const fieldRow = (wrapper: ReturnType<typeof mountDrawer>, path: string) =>
    wrapper.findAll(".json-field").find(r => r.text().includes(path))!

const fieldMenuItems = (wrapper: ReturnType<typeof mountDrawer>) =>
    wrapper.findAll(".field-menu-item")

describe("Drawer", () => {
    beforeEach(() => {
        Object.defineProperty(navigator, "clipboard", {
            configurable: true,
            value: { writeText: vi.fn().mockResolvedValue(undefined) },
        })
        mainStore.correlationFilter = undefined
    })

    it("renders the values of the visible table columns", () => {
        const wrapper = mountDrawer({
            row: row({ cells: [{ text: "info" }] }),
            layout: layoutWith([column("level")]),
        })

        expect(wrapper.text()).toContain("Table columns")
        expect(wrapper.text()).toContain("level")
        expect(wrapper.text()).toContain("info")
    })

    it("renders hidden columns under Non-table fields", () => {
        const wrapper = mountDrawer({
            row: row({ fields: [{ text: "piotr" }] }),
            layout: layoutWith([column("user", true)]),
        })

        expect(wrapper.text()).toContain("Non-table fields")
        expect(wrapper.text()).toContain("user")
        expect(wrapper.text()).toContain("piotr")
    })

    it("pretty prints JSON fields coming from hidden columns (#94)", () => {
        const wrapper = mountDrawer({
            row: row({ fields: [{ text: '{"a":1}', isJson: true }] }),
            layout: layoutWith([column("payload", true)]),
        })

        const pretty = wrapper.findComponent(VueJsonPretty)
        expect(pretty.exists()).toBe(true)
        expect(pretty.props("data")).toEqual({ a: 1 })

        // the raw json string must not be printed as a single line of text
        const preTexts = wrapper.findAll("pre").map(p => p.text())
        expect(preTexts).not.toContain('{"a":1}')
    })

    it("pretty prints JSON fields coming from table columns", () => {
        const wrapper = mountDrawer({
            row: row({ cells: [{ text: '{"b":2}', isJson: true }] }),
            layout: layoutWith([column("payload")]),
        })

        const pretty = wrapper.findComponent(VueJsonPretty)
        expect(pretty.exists()).toBe(true)
        expect(pretty.props("data")).toEqual({ b: 2 })
    })

    it("falls back to plain text when a field is marked as json but is not", () => {
        const wrapper = mountDrawer({
            row: row({ fields: [{ text: "not json", isJson: true }] }),
            layout: layoutWith([column("payload", true)]),
        })

        expect(wrapper.findComponent(VueJsonPretty).exists()).toBe(false)
        expect(wrapper.text()).toContain("not json")
    })

    it("shows the error text of a broken cell", () => {
        const wrapper = mountDrawer({
            row: row({ cells: [{ error: "Error: boom" }] }),
            layout: layoutWith([column("payload")]),
        })

        expect(wrapper.text()).toContain("Error: boom")
    })

    it("hides the raw message until it is requested", async () => {
        const wrapper = mountDrawer({ layout: layoutWith([]) })

        expect(wrapper.text()).not.toContain("Raw message")

        const toggle = wrapper.findAll("button").find(b => b.text().includes("Show/hide raw message"))
        await toggle!.trigger("click")

        expect(wrapper.text()).toContain("Raw message")
        expect(wrapper.text()).toContain("level")
    })

    it("copies a column value to the clipboard", async () => {
        const wrapper = mountDrawer({
            row: row({ cells: [{ text: "info" }] }),
            layout: layoutWith([column("level")]),
        })

        await wrapper.find("h4").trigger("click")

        expect(navigator.clipboard.writeText).toHaveBeenCalledWith("info")
    })

    it("does not copy when the column has no value", async () => {
        const wrapper = mountDrawer({
            row: row({ cells: [{}] }),
            layout: layoutWith([column("level")]),
        })

        await wrapper.find("h4").trigger("click")

        expect(navigator.clipboard.writeText).not.toHaveBeenCalled()
    })

    it("disables correlation when the row has no correlation id", () => {
        const wrapper = mountDrawer({
            row: row({ msg: message({ correlation_id: undefined }) }),
            layout: layoutWith([]),
        })

        const correlate = wrapper.findAll("button").find(b => b.text().includes("Display correlated lines"))
        expect(correlate!.attributes("disabled")).toBeDefined()
    })

    it("enables correlation when the row carries a correlation id", async () => {
        const wrapper = mountDrawer({
            row: row({ msg: message({ correlation_id: "req-1" }) }),
            layout: layoutWith([]),
        })

        const correlate = wrapper.findAll("button").find(b => b.text().includes("Display correlated lines"))
        expect(correlate!.attributes("disabled")).toBeUndefined()

        await correlate!.trigger("click")
        expect(mainStore.filterCorrelated).toHaveBeenCalled()
    })

    it("offers to reset an active correlation filter", () => {
        mainStore.correlationFilter = "req-1"

        const wrapper = mountDrawer({ layout: layoutWith([]) })

        expect(wrapper.text()).toContain("Reset correlation filter")
    })

    it("lists the JSON fields of the row with their value previews", () => {
        const wrapper = mountDrawer({
            row: jsonRow({
                timestamp: 1700000000,
                level: "debug",
                message: "updateOne",
                context: { operationName: "updateOne", duration: 2 },
            }),
            layout: layoutWith([]),
        })

        expect(wrapper.text()).toContain("JSON fields")
        expect(fieldRow(wrapper, "message").text()).toContain("updateOne")
        expect(fieldRow(wrapper, "context.operationName").text()).toContain("updateOne")
        expect(fieldRow(wrapper, "context.duration").text()).toContain("2")
    })

    it("truncates long value previews", () => {
        const wrapper = mountDrawer({
            row: jsonRow({ note: "x".repeat(80) }),
            layout: layoutWith([]),
        })

        const preview = fieldRow(wrapper, "note").find(".field-preview").text()
        expect(preview.length).toBeLessThanOrEqual(60)
        expect(preview).toContain("…")
    })

    it("opens the field menu on right click with the two actions", async () => {
        const wrapper = mountDrawer({
            row: jsonRow({ context: { duration: 2 } }),
            layout: layoutWith([]),
        })

        await fieldRow(wrapper, "context.duration").trigger("contextmenu")

        const items = fieldMenuItems(wrapper).map(b => b.text())
        expect(items).toContain("Add as column")
        expect(items).toContain("Copy field name")
    })

    it("emits add-column with the path from the field menu", async () => {
        const wrapper = mountDrawer({
            row: jsonRow({ context: { duration: 2 } }),
            layout: layoutWith([]),
        })

        await fieldRow(wrapper, "context.duration").trigger("contextmenu")
        await fieldMenuItems(wrapper).find(b => b.text() === "Add as column")!.trigger("click")

        expect(wrapper.emitted("add-column")).toEqual([["context.duration", "number"]])
    })

    it("emits add-column from the hover + button", async () => {
        const wrapper = mountDrawer({
            row: jsonRow({ message: "updateOne" }),
            layout: layoutWith([]),
        })

        await fieldRow(wrapper, "message").find("button.field-add").trigger("click")

        expect(wrapper.emitted("add-column")).toEqual([["message", "string"]])
    })

    it("copies the field name from the field menu", async () => {
        const wrapper = mountDrawer({
            row: jsonRow({ context: { duration: 2 } }),
            layout: layoutWith([]),
        })

        await fieldRow(wrapper, "context.duration").trigger("contextmenu")
        await fieldMenuItems(wrapper).find(b => b.text() === "Copy field name")!.trigger("click")

        expect(navigator.clipboard.writeText).toHaveBeenCalledWith("context.duration")
    })

    it("closes the field menu on Escape and on a click away", async () => {
        const wrapper = mountDrawer({
            row: jsonRow({ context: { duration: 2 } }),
            layout: layoutWith([]),
        })

        await fieldRow(wrapper, "context.duration").trigger("contextmenu")
        expect(fieldMenuItems(wrapper)).toHaveLength(2)

        document.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" }))
        await flushPromises()
        expect(fieldMenuItems(wrapper)).toHaveLength(0)

        await fieldRow(wrapper, "context.duration").trigger("contextmenu")
        document.body.dispatchEvent(new MouseEvent("click", { bubbles: true }))
        await flushPromises()
        expect(fieldMenuItems(wrapper)).toHaveLength(0)
    })

    it("marks fields a column already covers as in table", async () => {
        const wrapper = mountDrawer({
            row: jsonRow({ level: "debug", context: { duration: 2 } }),
            layout: layoutWith([column("level")]),
        })

        const coveredRow = fieldRow(wrapper, "level")
        expect(coveredRow.text()).toContain("in table")
        expect(coveredRow.find("button.field-add").exists()).toBe(false)

        const openRow = fieldRow(wrapper, "context.duration")
        expect(openRow.text()).not.toContain("in table")
        expect(openRow.find("button.field-add").exists()).toBe(true)
    })
})
