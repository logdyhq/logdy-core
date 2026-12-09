// @vitest-environment jsdom
import { describe, expect, it, beforeEach } from "vitest"
import { mount } from "@vue/test-utils"
import { createPinia, setActivePinia } from "pinia"
import DemoBar from "./DemoBar.vue"
import { globalEventBus } from "../event_bus"

describe("DemoBar", () => {
    beforeEach(() => {
        setActivePinia(createPinia())
    })

    it("shows the demo controls", () => {
        const wrapper = mount(DemoBar)

        expect(wrapper.text()).toContain("Demo mode")
        expect(wrapper.text()).toContain("Add 100 messages")
    })

    it("emits the control events", async () => {
        const wrapper = mount(DemoBar)

        const buttons = wrapper.findAll("button")
        await buttons[1].trigger("click") // Stop
        await buttons[2].trigger("click") // Add 100

        expect(wrapper.emitted("stop")).toHaveLength(1)
        expect(wrapper.emitted("add")).toHaveLength(1)
    })

    it("offers example queries that fill the search bar", async () => {
        const wrapper = mount(DemoBar)
        const received: string[] = []
        const off = globalEventBus.on("searchbar-update", value => received.push(value))

        const examples = wrapper.findAll("button.example")
        expect(examples.length).toBeGreaterThan(2)

        for (const example of examples) {
            await example.trigger("click")
        }

        off()

        // every chip carries a real query, and none of them is empty
        expect(received).toHaveLength(examples.length)
        for (const query of received) {
            expect(query.length).toBeGreaterThan(5)
        }
        expect(received).toContain('level == "error"')
    })
})
