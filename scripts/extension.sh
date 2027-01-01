#!/bin/sh
# Copyright the Delistd contributors.
# SPDX-License-Identifier: MIT
#
# Packs the Firefox plugin in extension/ for Mozilla to sign:
#   ./scripts/extension.sh dist
# writes dist/outis-forms-VERSION.zip, with the version from its manifest.
set -eu
[ $# = 1 ] || { echo "usage: scripts/extension.sh FOLDER" >&2; exit 1; }
root=$(cd "$(dirname "$0")/.." && pwd)
version=$(sed -n 's/^  "version": "\(.*\)",$/\1/p' "$root/extension/manifest.json")
[ -n "$version" ] || { echo "No version in extension/manifest.json." >&2; exit 1; }
mkdir -p "$1"
file=$(cd "$1" && pwd)/outis-forms-$version.zip
rm -f "$file"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
set -- manifest.json icon.svg fields.js places.js background.js outis-page.js panel.html panel.css panel.js
(cd "$root/extension" && cp "$@" "$work/")
# One fixed time and order, so that the same plugin always makes the same file.
export TZ=UTC
find "$work" -exec touch -t 202601010000 {} +
(cd "$work" && zip -q -X "$file" "$@")
echo "$file"
