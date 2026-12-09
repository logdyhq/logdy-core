import { defineConfig } from "@playwright/test"

// The suite runs against the real binary with the built UI embedded, so it
// covers the shipping path: Go process + embedded assets + wasm + browser.
//
// `channel: "chrome"` uses the Chrome already installed on the machine (macOS
// and the GitHub runners both have it), so `npx playwright install` is not
// needed.
export default defineConfig({
    testDir: "./e2e",
    timeout: 90_000,
    expect: { timeout: 15_000 },
    fullyParallel: false,
    workers: 1,
    retries: process.env.CI ? 1 : 0,
    reporter: process.env.CI ? [["list"], ["github"]] : [["list"]],
    use: {
        baseURL: process.env.LOGDY_E2E_URL || "http://127.0.0.1:8123",
        channel: "chrome",
        headless: true,
        trace: "retain-on-failure",
    },
    globalSetup: "./e2e/global-setup.ts",
    globalTeardown: "./e2e/global-teardown.ts",
})
