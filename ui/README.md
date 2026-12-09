## Logdy Web UI

The Vue.js application that is the Web UI of [logdy.dev](https://logdy.dev). It
lives in the [logdy-core](https://github.com/logdyhq/logdy-core) repository under
`ui/`, because the UI, the record model and the column/middleware execution in
the Go process are one product: the process renders the cells, the UI draws them.

Build it from this directory; it writes straight into the Go embed directory
(`http/assets`), so there is no copy step:

```bash
npm ci
npm run build          # -> ../http/assets
cd .. && go build .
```

## Demo
Visit [demo.logdy.dev](https://demo.logdy.dev)

## Development
```bash
npm install
npm run dev
```

By default the UI will be served under `http://localhost:5173`. There are two ways to develop going further.

#### Use the Go process
Run Logdy from the repository root: `go run . demo 1` (or any other mode). The
Vite dev server proxies `/api` and `/ws` to `http://127.0.0.1:8080`. Read more
about [`demo` mode](https://logdy.dev/docs/explanation/command-modes#demo).

#### Use UI demo mode
Just append `?demo` to the address, like `http://localhost:5173?demo`, the UI will enter demo mode (which you can preview at [demo.logdy.dev](https://demo.logdy.dev))


## Building
```bash
npm ci
npm run build
```

The build writes into `../http/assets`, which is what the Go binary embeds, and
CI fails if the committed assets do not match the sources. Build before
committing whenever you change anything under `ui/`.

### Query engine (WebAssembly)

`public/main.wasm` and `public/wasm_exec.js` are a pair and come from a
[breser](https://github.com/logdyhq/breser) release — grab both from the same
tag, because the JS shim has to match the Go toolchain that built the module:

```bash
VERSION=v0.1.0
gh release download $VERSION --repo logdyhq/breser -p breser.wasm -p wasm_exec.js
mv breser.wasm public/main.wasm
mv wasm_exec.js public/wasm_exec.js
```

The module registers `GO_EXPR_setExpression`, `GO_EXPR_runQuery` and
`GO_EXPR_version` (the last one reports which engine the UI is running).

## Testing

Use Node.js 22.12+ LTS for the test runner.

```bash
npm test          # unit tests (vitest + jsdom), includes real wasm queries
npm run test:e2e  # end-to-end (Playwright against the built app and the Go binary)
```

The unit suite covers the filter pipeline, the wasm bridge (it boots
`public/main.wasm` and runs real queries), server-rendered columns and the demo
bar. The e2e suite builds the UI and the Go binary, starts the binary with a
fixture, and drives a browser through the real app: filtering, query errors,
server-rendered cells, the middleware being applied once, and the demo example
chips.

`npx playwright test` uses the Chrome already installed on the machine
(`channel: "chrome"`), so `npx playwright install` is not needed.
