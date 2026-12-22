// @vitest-environment jsdom
import { describe, expect, it, vi } from "vitest"
import { mount } from "@vue/test-utils"
import DateModal from "./DateModal.vue"

const { mainStore } = vi.hoisted(() => ({
    mainStore: { datepicker: { from: 0, to: 0 } },
}))

vi.mock("../store", () => ({
    useMainStore: () => mainStore,
}))

// local time, like the datetime-local inputs and moment() read it
const localUnix = (y: number, mo: number, d: number, h: number, mi: number, s: number) =>
    Math.floor(new Date(y, mo, d, h, mi, s).getTime() / 1000)

const button = (wrapper: ReturnType<typeof mount>, text: string) =>
    wrapper.findAll("button").find(b => b.text() === text)!

describe("the date picker", () => {
    it("emits an open start when only the end is picked", async () => {
        const wrapper = mount(DateModal)
        await wrapper.findAll(".date-input")[1].setValue("2026-12-22T14:19:10")
        await button(wrapper, "Submit").trigger("click")

        const changes = wrapper.emitted("change") as any[]
        expect(changes[0][0]).toEqual({ from: 0, to: localUnix(2026, 11, 22, 14, 19, 10) })
    })

    it("emits an open end when Pick to is left empty, and closes with Submit and close", async () => {
        const wrapper = mount(DateModal)
        await wrapper.findAll(".date-input")[0].setValue("2026-12-22T14:19:00")
        await button(wrapper, "Submit and close").trigger("click")

        const changes = wrapper.emitted("change") as any[]
        expect(changes[0][0]).toEqual({ from: localUnix(2026, 11, 22, 14, 19, 0), to: 0 })
        expect(wrapper.emitted("close")).toBeTruthy()
    })

    it("closes on Escape", async () => {
        const wrapper = mount(DateModal)
        document.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" }))
        expect(wrapper.emitted("close")).toBeTruthy()
        wrapper.unmount()
    })

    it("refuses a window whose start is after its end", async () => {
        const wrapper = mount(DateModal)
        const inputs = wrapper.findAll(".date-input")
        await inputs[0].setValue("2026-12-22T14:20:00")
        await inputs[1].setValue("2026-12-22T14:19:00")

        expect(wrapper.text()).toContain("Pick from is after Pick to")
        expect(button(wrapper, "Submit").attributes("disabled")).toBeDefined()
        await button(wrapper, "Submit").trigger("click")
        expect(wrapper.emitted("change")).toBeFalsy()
    })
})
