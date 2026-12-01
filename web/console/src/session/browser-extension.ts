import type { BrowserProfileReadiness } from "../pages/settings/api.js"

/**
 * The Clawdline Chrome extension a connected profile reports (its host's
 * `version`) against the one this console needs: 0.3.0 opens phone tabs in
 * the phone layout and reloads pages. A loaded unpacked extension does not
 * update itself (docs/browser.md), so an older one is shown as needing an
 * update, with the way into its setup guide.
 */
export const WANTED_EXTENSION = "0.3.0"

export function extensionCurrent(version: string | undefined, minimum = WANTED_EXTENSION): boolean {
  if (!version) return false
  const have = version.split(".").map((part) => Number.parseInt(part, 10) || 0)
  const want = minimum.split(".").map((part) => Number.parseInt(part, 10))
  for (let i = 0; i < want.length; i++) {
    if ((have[i] ?? 0) !== want[i]) return (have[i] ?? 0) > want[i]
  }
  return true
}

function validChromeVersion(version: string | undefined): version is string {
  if (!version || !/^(?:0|[1-9][0-9]{0,4})(?:\.(?:0|[1-9][0-9]{0,4})){0,3}$/.test(version)) return false
  const parts = version.split(".").map(Number)
  return parts.some(Boolean) && parts.every((part) => part <= 65535)
}

/** Also compares versions from older daemons that omit extension_outdated. */
export function chromeExtensionOutdated(profile: BrowserProfileReadiness | undefined, bundled: string | undefined): boolean | undefined {
  const running = profile?.host?.version
  if (!profile?.connected || !validChromeVersion(running) || !validChromeVersion(bundled)) return
  return profile.extension_outdated ?? !extensionCurrent(running, bundled)
}
