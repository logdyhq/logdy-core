// @vitest-environment jsdom
import { describe, expect, it } from "vitest"
import { mount } from "@vue/test-utils"

import SettingsDrawer from "./SettingsDrawer.vue"

const layoutWith = (columns: any[]) => ({
    columns,
    settings: { entryUrl: "ws://localhost", middlewares: [], entriesOrder: "desc", maxMessages: 1000 } as any,
    getColumn: (id: string) => columns.find(c => c.id === id),
} as any)

const mountDrawer = (columns: any[]) => mount(SettingsDrawer, {
    props: { layout: layoutWith(columns) },
    global: {
        directives: { tooltip: {} },
        stubs: { Sun: true, Moon: true },
    },
})

const buttonByText = (wrapper: any, text: string) =>
    wrapper.findAll("button").find((b: any) => b.text() === text)!

describe("the preferences modal", () => {
    it("keeps no column editor: columns belong to the load wizard", () => {
        const wrapper = mountDrawer([{ id: "c1", name: "Duration", from: "context.duration", type: "number" }])

        expect(wrapper.text()).toContain("Preferences")
        expect(wrapper.text()).not.toContain("Auto-generate")
        expect(wrapper.find(".column-edit").exists()).toBe(false)
        expect(wrapper.find(".col-row").exists()).toBe(false)
    })

    it("still saves the settings it keeps", async () => {
        const wrapper = mountDrawer([])
        await buttonByText(wrapper, "Newest at the bottom").trigger("click")
        await buttonByText(wrapper, "Save").trigger("click")

        const emitted = (wrapper.emitted()["settings-update"] as any[])[0][0]
        expect(emitted.entriesOrder).toBe("asc")
    })
})
