// @vitest-environment jsdom
import { describe, expect, it } from "vitest"
import { mount } from "@vue/test-utils"
import Modal from "./Modal.vue"

const escape = () => document.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" }))

describe("the modal", () => {
    it("closes on Escape, like its Close button", () => {
        const wrapper = mount(Modal, { slots: { default: "<p>content</p>" } })

        escape()

        expect(wrapper.emitted()["close"]).toHaveLength(1)
        wrapper.unmount()
    })

    it("ignores other keys", () => {
        const wrapper = mount(Modal, { slots: { default: "<p>content</p>" } })

        document.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter" }))

        expect(wrapper.emitted()["close"]).toBeUndefined()
        wrapper.unmount()
    })
})
