/// <reference types="vitest" />
import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'

// https://vitejs.dev/config/
export default defineConfig({
  plugins: [vue()],
  base: "",
  // assistant-ui's shared runtime imports React hook names; the Vue path
  // resolves them through tap's standalone shim, so React is never installed.
  resolve: {
    alias: [
      { find: /^react\/compiler-runtime$/, replacement: "@assistant-ui/tap/standalone-shim/compiler-runtime" },
      { find: /^react\/jsx-runtime$/, replacement: "@assistant-ui/tap/standalone-shim/jsx-runtime" },
      { find: /^react$/, replacement: "@assistant-ui/tap/standalone-shim" },
    ],
  },
  // The UI is embedded into the Go binary from http/assets, so the build writes
  // there directly. This replaces the old "build here, rsync into logdy-core"
  // step that could leave the committed assets and the source out of sync.
  build: {
    outDir: "../http/assets",
    emptyOutDir: true,
  },
  define: {
    '__APP_VERSION__': JSON.stringify(process.env.npm_package_version),
  },
  test: {
    // the end-to-end suite runs under Playwright, not vitest
    exclude: ["e2e/**", "node_modules/**"],
  },
  server: {
    host: "0.0.0.0",
    port: 1001,
    proxy: {
      '/api': {
        target: "http://127.0.0.1:8080"
      },
      '/ws': {
        target: 'ws://127.0.0.1:8080',
        ws: true,
      },
    }
  }
})