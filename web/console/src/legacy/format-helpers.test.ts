import { describe, it } from "node:test"
import assert from "node:assert/strict"
import { accentTint, clockOf, escapeAttr, escapeHTML, fillTemplate, shortPath } from "./format-helpers.ts"

describe("format-helpers", () => {
  it("escapes HTML and attributes safely", () => {
    assert.equal(escapeHTML(`<a href="x">&'y'</a>`), "&lt;a href=&quot;x&quot;&gt;&amp;&#39;y&#39;&lt;/a&gt;")
    assert.equal(escapeHTML(null), "")
    assert.equal(escapeHTML(undefined), "")
    assert.equal(escapeAttr(`a&b<c>"d"'e'`), "a&amp;b&lt;c&gt;&quot;d&quot;'e'")
  })

  it("fills template holes and preserves unknown placeholders like legacy fill()", () => {
    assert.equal(fillTemplate("{n}m ago", { n: 5 }), "5m ago")
    assert.equal(fillTemplate("{a}-{missing}", { a: "ok" }), "ok-{missing}")
    assert.equal(fillTemplate("{a}-{b}", { a: "ok", b: null }), "ok-{b}")
    assert.equal(fillTemplate(undefined, { a: "ok" }), "")
  })

  it("shortens user home prefixes and deep directory paths", () => {
    assert.equal(shortPath(""), "")
    assert.equal(shortPath(undefined), "")
    assert.equal(shortPath("/Users/alice/code/app"), "~/code/app")
    assert.equal(shortPath("/home/bob/work/a/b/c"), "…/a/b/c")
    assert.equal(shortPath("/opt/srv"), "/opt/srv")
  })

  it("tints valid 6-digit hex colors toward ink and ignores invalid inputs", () => {
    assert.equal(accentTint(""), "")
    assert.equal(accentTint("not-hex"), "")
    assert.equal(accentTint("#123"), "")
    assert.equal(accentTint("#000000"), "rgb(74,74,73)")
    assert.equal(accentTint("#ffffff"), "rgb(248,247,246)")
  })

  it("formats clockOf using explicit copy and injectable clock", () => {
    const copy = { webJustNow: "just now", webMinutesAgo: "{n}m ago" }
    assert.equal(clockOf(0, copy, 1_700_000_000_000), "")
    assert.equal(clockOf(undefined, copy, 1_700_000_000_000), "")
    const nowSec = 1_700_000_000
    assert.equal(clockOf(nowSec - 15, copy, nowSec * 1000), "just now")
    assert.equal(clockOf(nowSec - 300, copy, nowSec * 1000), "5m ago")
    const older = nowSec - 7200
    const d = new Date(older * 1000)
    const hh = String(d.getHours()).padStart(2, "0")
    const mm = String(d.getMinutes()).padStart(2, "0")
    assert.equal(clockOf(older, copy, nowSec * 1000), `${hh}:${mm}`)
  })
})
