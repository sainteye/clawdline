import assert from "node:assert/strict"
import { test } from "node:test"
import { createRequire } from "node:module"
import { fileURLToPath } from "node:url"
import { build } from "esbuild"
import React from "react"
import { renderToStaticMarkup } from "react-dom/server"

// Render the real banner and model, with only the machine transport and native
// shell replaced. The fixture cannot contact a release host or install anything.
const { outputFiles } = await build({
  stdin: { contents: `export { UpdateBanner } from "./UpdateBanner.tsx";
    export { readingThrough } from "../cloud/machine-switch.ts";`,
  resolveDir: fileURLToPath(new URL(".", import.meta.url)) },
  bundle: true, platform: "node", format: "cjs", packages: "external", write: false,
  jsx: "automatic", loader: { ".css": "empty" },
  plugins: [{ name: "update-banner-machine-fixture", setup(builder) {
    builder.onResolve({ filter: /^(\.\/update\.js|\.\.\/api-client\.js|\.\/restart-app\.js|\.{1,2}\/(?:(?:legacy\/js\/)?core\/|lib\/)?util\.js)$/ }, ({ path }) => ({ path, namespace: "fixture" }))
    builder.onLoad({ filter: /.*/, namespace: "fixture" }, ({ path }) => ({ contents:
      path.includes("util") ? "export const toast = () => {}" : path.includes("api-client") ? "export const apiClient = { isCloud: () => false }"
        : path.includes("restart-app") ? "export const canRestartStagedApp = () => false; export const restartStagedApp = () => false"
          : `export const currentUpdateRead = () => globalThis.updateBannerFixture.read;
             export const subscribeUpdate = () => () => {};
             export const applyUpdate = () => { throw new Error('Unexpected install') };
             export const checkUpdateNow = () => { throw new Error('Unexpected network check') };
             export const publishUpdateRead = () => {}; export const refreshUpdate = () => {};
             export const requestDevRelease = () => { throw new Error('Unexpected release') };`,
    }))
  } }],
})
const compiled = { exports: {} }
new Function("require", "module", "exports", outputFiles[0].text)(createRequire(import.meta.url), compiled, compiled.exports)
const { UpdateBanner, readingThrough } = compiled.exports

function render({ latest = "v2.2.0", dismissed = null, machine, stored, apply = { state: "healthy", from: "v2.1.1", to: "v2.1.2" } } = {}) {
  const prior = ["updateBannerFixture", "localStorage"].map(key => [key, Object.getOwnPropertyDescriptor(globalThis, key)])
  try {
    globalThis.updateBannerFixture = { read: { kind: "status", status: {
      install_kind: "release", state: latest === "v2.1.2" ? "current" : "update_available",
      running: { stamp: "running", version: "v2.1.2" }, latest: { stamp: "latest", version: latest }, apply,
    } } }
    readingThrough(machine ? { machine } : {})
    Object.defineProperty(globalThis, "localStorage", { configurable: true,
      value: { getItem: (key) => stored ? stored[key] ?? null : dismissed } })
    return renderToStaticMarkup(React.createElement(UpdateBanner))
  } finally {
    for (const [key, descriptor] of prior) {
      if (descriptor) Object.defineProperty(globalThis, key, descriptor)
      else delete globalThis[key]
    }
  }
}

test("a newer release replaces the previous completion with its install action", () => {
  for (const dismissed of [null, "v2.1.2"]) {
    const html = render({ dismissed })
    assert.match(html, /Clawdline v2\.2\.0 is available/)
    assert.match(html, />Review update<\/button>/)
    assert.doesNotMatch(html, /v2\.1\.2 is ready/, "a completed older update must not obscure a newer release")
  }
})

test("dismissing the new release does not resurrect the older completion on reload", () => {
  assert.equal(render({ dismissed: "v2.2.0" }), "")
  assert.match(render({ latest: "v2.3.0", dismissed: "v2.2.0" }), /Clawdline v2\.3\.0 is available/)
})

test("a current release keeps its completion until that result is dismissed", () => {
  assert.match(render({ latest: "v2.1.2" }), /v2\.1\.2 is ready/)
  assert.equal(render({ latest: "v2.1.2", dismissed: "v2.1.2" }), "")
})

test("a moving update keeps its progress and hides a second install action", () => {
  const html = render({ apply: { state: "downloading", from: "v2.1.2", to: "v2.2.0" } })
  assert.match(html, /Downloading v2\.2\.0/)
  assert.doesNotMatch(html, />Review update<\/button>/, "an update already moving cannot be started again")
})

test("closing an update offer on one Cloud machine leaves the same update visible on another", () => {
  const stored = {
    "clawdline.update-banner.dismissed": "v2.2.0",
    "clawdline.update-banner.dismissed.machine-a": "v2.2.0",
  }
  const available = { stored, apply: { state: "idle" } }
  assert.match(render({ ...available, machine: "machine-b" }), />Review update<\/button>/)
  assert.equal(render({ ...available, machine: "machine-a" }), "")
  assert.equal(render(available), "", "the local console keeps its previous dismissal")
})
