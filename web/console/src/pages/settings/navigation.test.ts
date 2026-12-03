import assert from "node:assert/strict"
import test from "node:test"
import { COMPUTER_SETTINGS_HASH, SETTINGS_GROUPS, SETTINGS_SECTIONS, addressedSection, asksForComputerSettings, sectionScope } from "./navigation.ts"

const update = (hash: string) => hash.includes("focus=update")

test("every area sits in exactly one group, in the listed order", () => {
  assert.deepEqual(SETTINGS_GROUPS.flatMap(({ sections }) => sections), [...SETTINGS_SECTIONS])
})

test("only the appearance area stays in this browser", () => {
  assert.deepEqual(SETTINGS_SECTIONS.filter((section) => sectionScope(section) === "browser"), ["appearance"])
  assert.deepEqual(SETTINGS_GROUPS.find(({ group }) => group === "browser")?.sections, ["appearance"])
})

test("a Settings address opens the area it names", () => {
  for (const section of SETTINGS_SECTIONS) {
    assert.equal(addressedSection(`#page=settings&section=${section}`, update), section)
    assert.equal(addressedSection(`#section=${section}&page=settings`, update), section)
  }
})

test("the older focus addresses still open the update and computer areas", () => {
  assert.equal(addressedSection("#page=settings&focus=update", update), "updates")
  assert.equal(addressedSection(COMPUTER_SETTINGS_HASH, update), "computer")
})

test("an address names no area when it is not for Settings or names none it knows", () => {
  assert.equal(addressedSection("#page=settings", update), null)
  assert.equal(addressedSection("#page=settings&section=nowhere", update), null)
  assert.equal(addressedSection("#page=sessions&section=computer", update), null)
  assert.equal(addressedSection("", update), null)
})

test("only a Settings address with focus=computer opens the Computer area", () => {
  assert.equal(asksForComputerSettings(COMPUTER_SETTINGS_HASH), true)
  assert.equal(asksForComputerSettings("#focus=computer&page=settings"), true)
  assert.equal(asksForComputerSettings("#page=settings"), false)
  assert.equal(asksForComputerSettings("#page=sessions&focus=computer"), false)
})
