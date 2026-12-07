import { documentLocatorFromHash } from "../pages/documents/document-links.ts"

/** A valid document address names the machine to open before a remembered choice. */
export function machineForAddress(hash: string, remembered: string | null): string | null {
  return documentLocatorFromHash(hash)?.machine ?? remembered
}
