#!/usr/bin/env bash
# Copyright the Delistd contributors.
# SPDX-License-Identifier: MIT
# Builds the web UI against fictional data, then runs the layout
# check (scripts/a11y/overflow.mjs) in every language
# (SHARD=1/2 for half of them). usage: scripts/a11y/overflow.sh [chrome-binary]
set -euo pipefail
export OUTIS_NO_BROWSER=1 # a real browser started with the HOME below would lose its logins
root=$(cd "$(dirname "$0")/../.." && pwd)
work=$(mktemp -d)
pids=()
trap 'kill "${pids[@]}" 2>/dev/null || true; rm -rf "$work"' EXIT

chrome=${1:-${CHROME:-$(command -v google-chrome || command -v chromium || echo "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome")}}

(cd "$root" && go build -o "$work/outis" ./cmd/outis && go run ./scripts/a11y/seed "$work/home")
(cd "$root/scripts/a11y" && npm ci --silent)

# a second home with two profiles (the nav gains the switcher), and an empty one for the setup wizard
(cd "$root" && go run ./scripts/a11y/seed "$work/two" two)
mkdir "$work/fresh"
HOME="$work/home" "$work/outis" serve -p 3999 >"$work/serve.log" 2>&1 & pids+=($!)
HOME="$work/two" "$work/outis" serve -p 3998 >"$work/two.log" 2>&1 & pids+=($!)
HOME="$work/fresh" "$work/outis" serve -p 3997 >"$work/fresh.log" 2>&1 & pids+=($!)
for port in 3999 3998 3997; do
  for _ in $(seq 50); do curl -fs -o /dev/null "localhost:$port/" && break; sleep 0.2; done
done

node "$root/scripts/a11y/overflow.mjs" "$chrome" http://localhost:3999 http://localhost:3998 http://localhost:3997
