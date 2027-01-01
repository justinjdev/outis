#!/bin/sh
# Copyright the Delistd contributors.
# SPDX-License-Identifier: MIT
#
# Builds the files of an Outis release into dist/release:
#   ./scripts/build-release.sh 0.2.0
# .github/workflows/release.yml builds each system on a machine of its own, puts
# the files together and finishes them: docs/outis-release.md.
#   ./scripts/build-release.sh 0.2.0 linux/amd64
#   ./scripts/build-release.sh --finish
set -eu
cd "$(dirname "$0")/.."
version=${1:?"usage: scripts/build-release.sh VERSION [OS/ARCH] | --finish"}
all="linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64"
out=dist/release

finish() {
	for target in $all; do
		name=outis_${target%/*}_${target#*/}
		[ -s "$out/$name.mcpb" ] || { echo "$name.mcpb is missing" >&2; exit 1; }
		case $target in linux/*) [ -s "$out/$name.tar.gz" ] || { echo "$name.tar.gz is missing" >&2; exit 1; } ;; esac
	done
	cp scripts/proxmox.sh "$out/"
	(cd "$out" && shasum -a 256 -- *.tar.gz *.mcpb proxmox.sh > SHA256SUMS)
	echo "Finished $out"
}
if [ "$version" = --finish ]; then finish; exit; fi

rm -rf "$out"
mkdir -p "$out"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
# root owns the files in the archive, not whoever built it
if tar --version | grep -q bsdtar; then owner="--uid 0 --gid 0 --uname root --gname root"; else owner="--owner=root --group=root"; fi
for target in ${2:-$all}; do
	os=${target%/*} arch=${target#*/}
	dir=$work/$os-$arch/outis
	mkdir -p "$dir"
	CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -ldflags "-s -w -X main.version=$version" -o "$dir/outis" ./cmd/outis
	if [ "$os" = linux ]; then
		cp scripts/install.sh LICENSE THIRD_PARTY_NOTICES.md "$dir/"
		# shellcheck disable=SC2086 # several options
		COPYFILE_DISABLE=1 tar --no-xattrs $owner -czf "$out/outis_linux_$arch.tar.gz" -C "$work/$os-$arch" outis
	fi
	# The extension for the Claude desktop app. Nobody signs the program in it:
	# docs/outis-release.md says what that means.
	./scripts/mcpb.sh "$version" "$os" "$dir/outis" "$out/outis_${os}_$arch.mcpb"
done
echo "Built $out"
[ $# -gt 1 ] || finish
