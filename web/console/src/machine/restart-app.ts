import { apiClient } from "../api-client.js"

/** Only the installed Mac shell can reopen itself after the staged app swaps. */
export function canRestartStagedApp(): boolean {
  return apiClient.capabilities().supportsLocalScreen() && Boolean(window.webkit?.messageHandlers?.shellRestartApp)
}

export function restartStagedApp(version: string): boolean {
  if (!canRestartStagedApp() || !version) return false
  try {
    window.webkit!.messageHandlers!.shellRestartApp!.postMessage({ version })
    return true
  } catch {
    return false
  }
}
