// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { createPinia, setActivePinia } from "pinia";

import { useMainStore } from "./store";
import { initKeyEventListeners, isControlTarget, isTextEntryTarget } from "./key_events";
import { globalEventBus } from "./event_bus";

const press = (target: EventTarget, init: KeyboardEventInit) =>
    target.dispatchEvent(new KeyboardEvent("keydown", { bubbles: true, cancelable: true, ...init }));

describe("keyboard shortcuts", () => {
    let stop: (() => void) | undefined;

    beforeEach(() => {
        setActivePinia(createPinia());
        document.body.innerHTML = "";
    });

    afterEach(() => {
        stop?.();
        stop = undefined;
    });

    it("recognises every kind of text entry", () => {
        const input = document.createElement("input");
        const textarea = document.createElement("textarea");
        const select = document.createElement("select");
        const editable = document.createElement("div");
        editable.setAttribute("contenteditable", "true");
        const nestedEditable = document.createElement("span");
        editable.appendChild(nestedEditable);
        const button = document.createElement("button");
        const nested = document.createElement("span");
        button.appendChild(nested);

        expect(isTextEntryTarget(input)).toBe(true);
        expect(isTextEntryTarget(textarea)).toBe(true);
        expect(isTextEntryTarget(select)).toBe(true);
        expect(isTextEntryTarget(editable)).toBe(true);
        expect(isTextEntryTarget(nestedEditable)).toBe(true);
        expect(isTextEntryTarget(button)).toBe(false);
        expect(isTextEntryTarget(nested)).toBe(false);
        expect(isTextEntryTarget(null)).toBe(false);
    });

    it("does not pause the stream when space is typed in a field", () => {
        const store = useMainStore();
        store.receiveStatus = "following";
        stop = initKeyEventListeners();

        const composer = document.createElement("textarea");
        document.body.appendChild(composer);

        press(composer, { code: "Space", key: " " });
        expect(store.receiveStatus).toBe("following");

        // the shortcut still works when the focus is not in a field
        press(document.body, { code: "Space", key: " " });
        expect(store.receiveStatus).toBe("paused");
    });

    it("leaves space to a focused control", () => {
        const store = useMainStore();
        store.receiveStatus = "following";
        stop = initKeyEventListeners();

        const button = document.createElement("button");
        const label = document.createElement("span");
        button.appendChild(label);
        const chip = document.createElement("div");
        chip.setAttribute("role", "button");
        document.body.append(button, chip);

        expect(isControlTarget(button)).toBe(true);
        expect(isControlTarget(label)).toBe(true);
        expect(isControlTarget(chip)).toBe(true);
        expect(isControlTarget(document.body)).toBe(false);

        press(button, { code: "Space", key: " " });
        press(chip, { code: "Space", key: " " });
        expect(store.receiveStatus).toBe("following");

        press(document.body, { code: "Space", key: " " });
        expect(store.receiveStatus).toBe("paused");
    });

    it("does not jump marked lines when n or p is typed in a field", () => {
        useMainStore();
        const jumps: number[] = [];
        const off = globalEventBus.on("jump-marked", (direction) => jumps.push(direction));
        stop = initKeyEventListeners();

        const composer = document.createElement("textarea");
        document.body.appendChild(composer);

        press(composer, { code: "KeyN", key: "n" });
        press(composer, { code: "KeyP", key: "p" });
        expect(jumps).toEqual([]);

        press(document.body, { code: "KeyN", key: "n" });
        press(document.body, { code: "KeyP", key: "p" });
        expect(jumps).toEqual([1, -1]);
        off();
    });

    it("leaves browser and OS shortcuts alone", () => {
        const store = useMainStore();
        store.receiveStatus = "following";
        stop = initKeyEventListeners();

        press(document.body, { code: "Space", key: " ", metaKey: true });
        press(document.body, { code: "Space", key: " ", ctrlKey: true });
        press(document.body, { code: "Space", key: " ", altKey: true });
        expect(store.receiveStatus).toBe("following");

        // an event another handler already took (an IME composition, the composer)
        const handled = new KeyboardEvent("keydown", { code: "Space", key: " ", bubbles: true, cancelable: true });
        handled.preventDefault();
        document.body.dispatchEvent(handled);
        expect(store.receiveStatus).toBe("following");
    });
});
