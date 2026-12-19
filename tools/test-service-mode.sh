#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
test_bin=$(mktemp "${TMPDIR:-/tmp}/service-mode-quit-guard.XXXXXX")
trap 'rm -f "$test_bin"' EXIT
swiftc -target "$(uname -m)-apple-macos13.0" -o "$test_bin" \
  shell/darwin/NextConfig.swift \
  shell/darwin/ServiceMode.swift \
  shell/darwin/QuitGuard.swift \
  tools/swift-tests/ServiceModeAndQuitGuardTest.swift
"$test_bin"
