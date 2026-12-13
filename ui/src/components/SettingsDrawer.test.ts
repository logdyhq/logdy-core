// @vitest-environment jsdom
import { describe, expect, it, vi, beforeEach } from "vitest"
import { mount } from "@vue/test-utils"
import { ref } from "vue"


import SettingsDrawer from "./SettingsDrawer.vue"

const layoutWith = (columns: any[]) => ({
    columns,
    settings: { entryUrl: "ws://localhost", middlewares: [] } as any,
    getColumn: (id: string) => columns.find(c => c.id === id),
} as any)

const mountDrawer = (columns: any[], sampleLine?: any) => mount(SettingsDrawer, {
    props: { layout: layoutWith(columns), sampleLine },
    global: {
        directives: { tooltip: {} },
        stubs: { VueJsonPretty: true, Sun: true, Moon: true },
    },
})

// button lookups scoped to the columns section: the drawer has other
// "Add"/"Save" buttons (middlewares, settings) before it in the DOM
const columnsHeaderButton = (wrapper: any, text: string) =>
    wrapper.findAll("h2").find((h: any) => h.text().startsWith("Columns"))!
        .findAll("button").find((b: any) => b.text() === text)!

const columnsButton = (wrapper: any, text: string) =>
    wrapper.find(".column-edit").findAll("button").find((b: any) => b.text() === text)!

const DECl = { id: "c1", name: "Duration", from: "context.duration", type: "number", width: 160 }
const CODE = { id: "c2", name: "Raw", handlerTsCode: "(line: Message): CellHandler => ({ text: line.content })", width: 160 }

describe("the column settings speak declarations", () => {
    it("shows what a column reads, and marks code columns as code", () => {
        const wrapper = mountDrawer([DECl, CODE])
        const rows = wrapper.findAll(".col-row")
        expect(rows[0].text()).toContain("context.duration → number")
        expect(rows[1].text()).toContain("code")
    })

    it("edits a declaration with fields, not a code editor", async () => {
        const wrapper = mountDrawer([DECl])
        await columnsButton(wrapper, "Edit").trigger("click")

        expect(wrapper.text()).toContain("Field path")
        expect(wrapper.find("#editor").isVisible()).toBe(false)

        await wrapper.find('input[placeholder="context.duration"]').setValue("context.ms")
        await columnsButton(wrapper, "Save").trigger("click")

        const emitted = (wrapper.emitted()["edit"] as any[])[0][0]
        expect(emitted.from).toBe("context.ms")
        expect(emitted.handlerTsCode).toBe("")
    })

    it("refuses to save a declaration without a path", async () => {
        const wrapper = mountDrawer([])
        await columnsHeaderButton(wrapper, "Add").trigger("click")
        await columnsButton(wrapper, "Save").trigger("click")

        expect(wrapper.text()).toContain("Pick the field path")
        expect(wrapper.emitted()["edit"]).toBeUndefined()
    })

    it("keeps the code editor for computed columns, behind an explicit switch", async () => {
        const wrapper = mountDrawer([DECl])
        await columnsButton(wrapper, "Edit").trigger("click")
        await columnsButton(wrapper, "edit as code").trigger("click")

        expect(wrapper.text()).toContain("Code column")
        expect(wrapper.text()).toContain("back to fields")
        expect(wrapper.find("#editor").isVisible()).toBe(true)
    })

    it("auto-generates declarations from the sample line — no code per column", async () => {
        const wrapper = mountDrawer([], {
            content: "raw",
            json_content: { level: "info", context: { duration: 4 }, ts: "2026-12-08T22:59:55.657Z" },
        })
        await columnsHeaderButton(wrapper, "Auto-generate").trigger("click")

        const emitted = (wrapper.emitted()["edit"] as any[]).map(e => e[0])
        const byName = Object.fromEntries(emitted.map(c => [c.name, c]))
        expect(byName["level"]).toMatchObject({ from: "level", type: "string", handlerTsCode: "" })
        expect(byName["context.duration"]).toMatchObject({ from: "context.duration", type: "number" })
        expect(byName["ts"]).toMatchObject({ from: "ts", type: "timestamp" })
    })
})
