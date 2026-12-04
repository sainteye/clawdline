#!/bin/bash
# Retake the website's product pictures from the built console and invented
# fixtures, in English and Taiwan Traditional Chinese, and write each one
# where the website keeps it. docs/site-shots.md is the whole of it.
#
#   tools/site-shots.sh <website public directory> [group ...]
#
# Groups: console (the feature gallery and the blog's console scenes), bots,
# first-session, cloud (the Cloud guide's Settings and voice copilot pictures),
# pairing (the pairing guide's machine-side pictures), setup (the setup guide), blog (blog posts). With no group, all of them. The paths each group writes are
# SITE_FILES in web/console/src/session/site-shots.ts.
# Builds the console first through tools/heavy.sh. Exit: 0 when every picture
# of the chosen groups was written and no capture saw a loading or error
# line, 1 otherwise, 2 for a usage error.
set -euo pipefail

if [ $# -lt 1 ] || [ ! -d "$1" ]; then
  echo "usage: tools/site-shots.sh <existing website public directory> [console|bots|first-session|cloud|pairing|setup|blog ...]" >&2
  exit 2
fi
out=$(cd "$1" && pwd)
shift
groups="$*"
root=$(cd "$(dirname "$0")/.." && pwd)
console="$root/web/console"

expected=$(cd "$console" && SITE_SHOTS_GROUPS="$groups" node --no-warnings --experimental-strip-types -e '
  import("./src/session/site-shots.ts").then((m) => {
    const groups = (process.env.SITE_SHOTS_GROUPS || "").split(/\s+/).filter(Boolean)
    const known = new Set(Object.values(m.SITE_FILES).map((s) => s.group))
    const unknown = groups.filter((g) => !known.has(g))
    if (unknown.length) { console.error("site-shots: no group " + unknown.join(", ") + "; groups are " + [...known].join(", ")); process.exit(2) }
    console.log(m.expectedFiles(groups).join("\n"))
  })') || exit 2

( cd "$root/web" && "$root/tools/heavy.sh" npm run build )

while IFS= read -r file; do rm -f "$out/$file"; done <<< "$expected"

failed=0
for lang in en zh-Hant; do
  for e2e in "$console"/src/session/site-shots*.e2e.ts; do
    ( cd "$console" && SITE_SHOTS="$out" SITE_SHOTS_LANG="$lang" SITE_SHOTS_GROUPS="$groups" \
        node --test --test-concurrency=1 --experimental-strip-types "$e2e" ) || failed=1
  done
done

count=0
while IFS= read -r file; do
  if [ ! -s "$out/$file" ]; then
    echo "site-shots: $file was not written" >&2
    failed=1
  else
    count=$((count + 1))
  fi
done <<< "$expected"
[ "$failed" -eq 0 ] || { echo "site-shots: failed; see the test output above" >&2; exit 1; }
echo "site-shots: $count pictures in $out; look at every one before publishing them"
