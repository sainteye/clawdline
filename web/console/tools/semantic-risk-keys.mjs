// The English keys whose polarity or action state requires manual review.
// The classification is derived from public/catalogs/en.json every time it
// is needed and is not committed: a committed copy changed with every copy
// edit and was the most frequently conflicted file in merges.
// `--out <file>` writes the full inventory for a reviewer to read.
import fs from "node:fs"
import path from "node:path"
import { fileURLToPath, pathToFileURL } from "node:url"

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..")
export const readEnglish = () => JSON.parse(fs.readFileSync(path.join(root, "public/catalogs/en.json"), "utf8"))
const patterns = {
  negation: /\b(?:not|no|never|cannot|can't|without|nothing|none|lack(?:s|ed|ing)?|absent)\b/iu,
  state: /\b(?:pending|done|completed?|finished?|failed?|acknowledged?|accepted|rejected|refused|delivered|sent|unsent|observed|executed|applied|saved|lost|dropped|expired|cancelled|canceled|running|stopped|waiting|closed|open)\b/iu,
  permission: /\b(?:permission|allow(?:ed)?|deny|denied|forbidden|authorized|authorization|access|read.only|write|revoke|revoked|pair(?:ed|ing)?|sign.?in|signed.?out|credential|only\b[^.;!?]{0,80}\bowner|owner\b[^.;!?]{0,80}\bonly)\b/iu,
  deletion: /\b(?:delet(?:e|ed|ion|ing)?|remov(?:e|ed|al|ing)?|undo|revert|restore|erase|discard|throw(?:s|n)? away|irrecoverable|permanent)\b/iu,
  uncertainty: /\b(?:unconfirmed|unknown|unavailable|unreadable|unreachable|incomplete|uncertain|ambiguous|missing|not found)\b/iu,
}
export function semanticRiskInventory(english) {
  const entries = Object.entries(english).filter(([key]) => key !== "lang" && key !== "dir")
  const categories = Object.fromEntries(Object.entries(patterns).map(([name, pattern]) => [name,
    entries.filter(([, value]) => pattern.test(value)).map(([key]) => key).sort(),
  ]))
  const union = [...new Set(Object.values(categories).flat())].sort()
  const result = {
    version: 1,
    englishKeys: entries.length,
    counts: Object.fromEntries(Object.entries(categories).map(([name, keys]) => [name, keys.length])),
    unionCount: union.length,
    categories,
    union,
  }
  return result
}

if (process.argv[1] && import.meta.url === pathToFileURL(path.resolve(process.argv[1])).href) {
  const result = semanticRiskInventory(readEnglish())
  const out = process.argv.indexOf("--out")
  if (out > 0) fs.writeFileSync(process.argv[out + 1], JSON.stringify(result, null, 2) + "\n")
  console.log(JSON.stringify({ englishKeys: result.englishKeys, ...result.counts, union: result.unionCount }))
}
