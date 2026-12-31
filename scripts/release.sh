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
tag=outis-v$version # upstream's release workflow listens for v*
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
	CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath -ldflags "-s -w -X main.version=$version" -o "$dir/delistd" ./cmd/delistd
	cp scripts/install.sh LICENSE THIRD_PARTY_NOTICES.md "$dir/"
	# shellcheck disable=SC2086 # several options
	COPYFILE_DISABLE=1 tar --no-xattrs $owner -czf "$out/outis_linux_$arch.tar.gz" -C "$work/$arch" outis
done
cp scripts/proxmox.sh "$out/"
(cd "$out" && shasum -a 256 -- *.tar.gz proxmox.sh > SHA256SUMS)
echo "Built $out"

if [ "${2:-}" = publish ]; then
	gh release create "$tag" "$out"/* --repo justinjdev/outis --target "$(git rev-parse HEAD)" \
		--title "Outis $version" --notes-file "docs/releases/outis-$version.md" --latest
fi
