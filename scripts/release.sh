#!/bin/sh
# Copyright the Delistd contributors.
# SPDX-License-Identifier: MIT
#
# Builds the files of an Outis release into dist/release:
#   ./scripts/release.sh 0.2.0            only builds
#   ./scripts/release.sh 0.2.0 publish    also tags the commit and publishes it
# The steps before publishing are in docs/outis-release.md.
set -eu
cd "$(dirname "$0")/.."
version=${1:?"usage: scripts/release.sh VERSION [publish]"}
tag=outis-v$version # v* tags are Delistd's, from before the fork
out=dist/release

if [ "${2:-}" = publish ]; then
	[ -z "$(git status --porcelain)" ] || { echo "Commit your changes first." >&2; exit 1; }
	git fetch -q origin outis
	[ "$(git rev-parse HEAD)" = "$(git rev-parse FETCH_HEAD)" ] || { echo "Push this commit to outis first." >&2; exit 1; }
fi

rm -rf "$out"
mkdir -p "$out"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
# root owns the files in the archive, not whoever built it
if tar --version | grep -q bsdtar; then owner="--uid 0 --gid 0 --uname root --gname root"; else owner="--owner=root --group=root"; fi
for arch in amd64 arm64; do
	dir=$work/$arch/outis
	mkdir -p "$dir"
	CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath -ldflags "-s -w -X main.version=$version" -o "$dir/outis" ./cmd/outis
	cp scripts/install.sh LICENSE THIRD_PARTY_NOTICES.md "$dir/"
	# shellcheck disable=SC2086 # several options
	COPYFILE_DISABLE=1 tar --no-xattrs $owner -czf "$out/outis_linux_$arch.tar.gz" -C "$work/$arch" outis
done
# The extension for the Claude desktop app, one per system. Nobody signs the
# program in it: docs/outis-release.md says what that means.
for target in darwin/amd64 darwin/arm64 linux/amd64 linux/arm64 windows/amd64 windows/arm64; do
	os=${target%/*} arch=${target#*/}
	program=$work/$arch/outis/outis
	if [ "$os" != linux ]; then
		program=$work/outis_${os}_$arch
		CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -ldflags "-s -w -X main.version=$version" -o "$program" ./cmd/outis
	fi
	./scripts/mcpb.sh "$version" "$os" "$program" "$out/outis_${os}_$arch.mcpb"
done
cp scripts/proxmox.sh "$out/"
(cd "$out" && shasum -a 256 -- *.tar.gz *.mcpb proxmox.sh > SHA256SUMS)
echo "Built $out"

if [ "${2:-}" = publish ]; then
	gh release create "$tag" "$out"/* --repo justinjdev/outis --target "$(git rev-parse HEAD)" \
		--title "Outis $version" --notes-file "docs/releases/outis-$version.md" --latest
fi
