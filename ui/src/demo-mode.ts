/**
 * Whether the UI runs against generated data instead of a Logdy process.
 *
 * `?demo` is what the readme documents, `?demo_mode` the older spelling, and
 * the hosted demo lives on its own host. The store keeps the flag reactive for
 * the views; the API client asks here so the demo's endpoints can answer from
 * the mock instead of a server that is not there.
 */
export const isDemoMode = (location: Location = document.location): boolean => {
    const params = new URLSearchParams(location.search)

    return location.host.indexOf("demo.logdy.dev") >= 0 || params.has("demo_mode") || params.has("demo")
}
