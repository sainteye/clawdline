#!/bin/bash
set -euo pipefail

if [ "$#" -ne 2 ] && { [ "$#" -ne 3 ] || [ "$3" != --dev ]; }; then
  echo "usage: tools/build-linux-user-release.sh <release-dir> <commit> [--dev]" >&2
  exit 2
fi

release=$1
commit=$2
dev=no
[ "${3:-}" != --dev ] || dev=yes
case "$commit" in
  *[!0-9a-f]* | "") echo "release commit must be a lowercase hexadecimal Git object" >&2; exit 2 ;;
esac
[ "${#commit}" -eq 40 ] || { echo "release commit must be a full 40-character Git object" >&2; exit 2; }

actual=$(git rev-parse HEAD)
[ "$actual" = "$commit" ] || { echo "checkout is $actual, not requested release $commit" >&2; exit 2; }
case $(uname -m) in
  x86_64 | amd64) arch=amd64 ;;
  aarch64 | arm64) arch=arm64 ;;
  *) echo "unsupported Linux architecture: $(uname -m)" >&2; exit 2 ;;
esac

parent=$(dirname "$release")
mkdir -p "$parent"
stage=$(mktemp -d "$parent/.build-$commit.XXXXXX")
trap 'rm -rf -- "$stage"' EXIT HUP INT TERM
umask 077

# A session opened by the daemon inherits its production switches. They are
# inputs to a running service, not to its test/build process: its port and state
# directory, for example, would point the tests at the person's daemon.
while IFS='=' read -r name _; do
  case "$name" in
    CLAWDLINE_NEXT_*) unset "$name" ;;
  esac
done < <(env)
unset VITE_HOSTED_CONSOLE || true

# Several filesystem tests assert the requested public mode exactly. Keep the
# private release umask out of their process; the release artifacts below stay
# owner-only.
if [ "$dev" = no ]; then
  ( umask 022; go test ./... )
  go vet ./...
fi
build_args=(-ldflags "-X main.releaseCommit=$commit")
if [ "$dev" = yes ]; then build_args=(-ldflags "-X main.releaseVersion=v0.0.0-dev.${commit:0:7} -X main.releaseCommit=$commit"); fi
CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build ${build_args[@]+"${build_args[@]}"} -buildvcs=true -o "$stage/clawdline" ./cmd/clawdline
( cd web && npm ci --ignore-scripts && { [ "$dev" = yes ] || npm run check; } && npm run build )
cp LICENSE "$stage/LICENSE"
cp -R web/console/dist "$stage/dist"
# The tmux a release carries (docs/design-decisions.md D72), when one was
# built for this machine with tools/release/tmux/build.sh and named in
# CLAWDLINE_TMUX_DIR. A source deploy without it uses the machine's own tmux.
if [ -n "${CLAWDLINE_TMUX_DIR:-}" ]; then
  [ -x "$CLAWDLINE_TMUX_DIR/tmux" ] || { echo "no tmux in $CLAWDLINE_TMUX_DIR" >&2; exit 1; }
  mkdir -p "$stage/libexec" "$stage/licenses"
  cp "$CLAWDLINE_TMUX_DIR/tmux" "$CLAWDLINE_TMUX_DIR/tmux.json" "$stage/libexec/"
  cp "$CLAWDLINE_TMUX_DIR"/licenses/*.txt "$stage/licenses/"
else
  echo "note: no CLAWDLINE_TMUX_DIR; this deploy carries no tmux and uses the machine's own"
fi
# committed_at lets a daemon say whether the cloud's build is later than its
# own (docs/updates.md). Readers accept a BUILD.json without it.
committed_at=$(TZ=UTC git show -s --format=%cd --date=format-local:%Y-%m-%dT%H:%M:%SZ "$commit")
printf '{"stamp":"%s","committed_at":"%s"}\n' "$commit" "$committed_at" >"$stage/dist/BUILD.json"

main=$(find "$stage/dist/assets" -maxdepth 1 -type f -name 'main-*.js' -print)
[ "$(printf '%s\n' "$main" | sed '/^$/d' | wc -l)" -eq 1 ] || {
  echo "local console does not contain exactly one main bundle" >&2
  exit 1
}
if grep -q 'CloudGate' "$main"; then
  echo "local console contains CloudGate; refusing to install a hosted build" >&2
  exit 1
fi

if [ -e "$release" ]; then
  [ -x "$release/clawdline" ] && [ "$(sed -n 's/.*"stamp":"\([0-9a-f]*\)".*/\1/p' "$release/dist/BUILD.json")" = "$commit" ] || {
    echo "existing release is incomplete: $release" >&2
    exit 1
  }
  echo "release already built: $release"
  exit 0
fi
mv "$stage" "$release"
trap - EXIT HUP INT TERM
echo "release built: $release"
