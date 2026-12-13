/// <reference types="vitest" />
import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
import monacoEditorPluginModule from 'vite-plugin-monaco-editor';

const isObjectWithDefaultFunction = (module: unknown): module is { default: typeof monacoEditorPluginModule } => (
  module != null &&
  typeof module === 'object' &&
  'default' in module &&
  typeof module.default === 'function'
)

const monacoEditorPlugin = isObjectWithDefaultFunction(monacoEditorPluginModule)
  ? monacoEditorPluginModule.default
  : monacoEditorPluginModule

// https://vitejs.dev/config/
export default defineConfig({
  plugins: [vue(), monacoEditorPlugin({ languageWorkers: ['typescript'] })],
  base: "",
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
    alias: [
      { find: /^monaco-editor$/, replacement: new URL('./test/monaco-stub.ts', import.meta.url).pathname },
      { find: /^monaco-editor\/.*/, replacement: new URL('./test/monaco-stub.ts', import.meta.url).pathname },
    ],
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