#!/bin/sh
# Copyright the Delistd contributors.
# SPDX-License-Identifier: MIT
#
# Packs a built outis program as an extension for the Claude desktop app, a
# file people install with a double-click:
#   ./scripts/mcpb.sh 0.2.0 darwin dist/outis dist/outis_darwin_arm64.mcpb
# The second argument is the system the program is for, as Go names it. The
# file is a zip with a manifest: github.com/modelcontextprotocol/mcpb.
set -eu
[ $# = 4 ] || { echo "usage: scripts/mcpb.sh VERSION darwin|linux|windows PROGRAM FILE.mcpb" >&2; exit 1; }
version=$1 program=$3 file=$4
name=outis
case $2 in
	darwin | linux) platform=$2 ;;
	windows) platform=win32 name=outis.exe ;;
	*) echo "No Claude desktop app for $2." >&2; exit 1 ;;
esac
root=$(cd "$(dirname "$0")/.." && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
mkdir "$work/server"
cp "$program" "$work/server/$name"
chmod 755 "$work/server/$name"
cp "$root/LICENSE" "$root/THIRD_PARTY_NOTICES.md" "$work/"

# The settings have an empty default, so that one left out reaches outis as
# an empty argument, which it takes as not given.
cat > "$work/manifest.json" <<JSON
{
  "manifest_version": "0.3",
  "name": "outis",
  "display_name": "Outis (experimental)",
  "version": "$version",
  "description": "Use the Outis that runs on this computer: read letters and replies, and send or change something once you say yes.",
  "long_description": "Outis asks data brokers to delete what they hold about you. This extension connects Claude to the Outis on this computer, which must be running. What Claude reads there, such as your profile, the letters and the companies' replies, goes to Anthropic under your own Claude account. Outis itself asks you before anything is sent.",
  "author": { "name": "The Outis project", "url": "https://github.com/justinjdev/outis" },
  "homepage": "https://github.com/justinjdev/outis",
  "documentation": "https://github.com/justinjdev/outis/blob/outis/docs/mcp.md",
  "license": "MIT",
  "server": {
    "type": "binary",
    "entry_point": "server/$name",
    "mcp_config": {
      "command": "\${__dirname}/server/$name",
      "args": ["--config", "\${user_config.config}", "mcp", "--profile", "\${user_config.profile}"]
    }
  },
  "tools_generated": true,
  "user_config": {
    "config": {
      "type": "string",
      "title": "Settings file",
      "description": "Only if your Outis uses another config.yaml than the usual one: its full path. Outis shows it in Settings, Use Outis from Claude.",
      "required": false,
      "default": ""
    },
    "profile": {
      "type": "string",
      "title": "Profile",
      "description": "Only if your Outis has several people: whose letters Claude works on. Outis shows the name in Settings, Use Outis from Claude.",
      "required": false,
      "default": ""
    }
  },
  "compatibility": { "platforms": ["$platform"] }
}
JSON
mkdir -p "$(dirname "$file")"
file=$(cd "$(dirname "$file")" && pwd)/$(basename "$file")
rm -f "$file"
# One fixed time and order, so that the same program always makes the same file.
export TZ=UTC
find "$work" -exec touch -t 202601010000 {} +
(cd "$work" && zip -q -X "$file" manifest.json LICENSE THIRD_PARTY_NOTICES.md "server/$name")
