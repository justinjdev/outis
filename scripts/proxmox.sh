#!/usr/bin/env bash
# Copyright the Delistd contributors.
# SPDX-License-Identifier: MIT
#
# Puts Outis in a small container of its own on a Proxmox server. Paste this in
# the shell of the Proxmox server. The same line later updates Outis:
#
#   bash -c "$(curl -fsSL https://github.com/justinjdev/outis/releases/latest/download/proxmox.sh)"
#
# It shows what it is going to make and asks first. To choose something else, put
# the setting in front, such as OUTIS_STORAGE=local-zfs bash -c ...
#   OUTIS_ID, OUTIS_NAME, OUTIS_STORAGE, OUTIS_BRIDGE, and OUTIS_YES=1 to not ask
# No grep -q behind a pipe: with pipefail it can end the pipe early and look like
# "not found".
set -euo pipefail

RELEASES=${OUTIS_RELEASES:-https://github.com/justinjdev/outis/releases/latest/download}
DISK_GB=4
MEMORY_MB=512

say() { echo "==> $*"; }
die() { echo "Outis: $*" >&2; exit 1; }

agree() {
	[ "${OUTIS_YES:-}" = 1 ] && return
	[ -t 0 ] || die "nobody is here to answer. Set OUTIS_YES=1 to go ahead without asking."
	local answer
	read -r -p "$1 [Y/n] " answer
	case $answer in "" | y | Y | yes) ;; *) die "stopped, nothing was changed." ;; esac
}

check_host() {
	[ "$(id -u)" = 0 ] || die "run this as root, in the shell of the Proxmox server."
	{ command -v pct && command -v pveam; } >/dev/null || die "this is not a Proxmox server. Open the shell of the server itself, not of a container."
	ARCH=$(dpkg --print-architecture)
	case $ARCH in amd64 | arm64) ;; *) die "there is no download for $ARCH." ;; esac
	PVE=$(pveversion | sed -n 's|^pve-manager/\([0-9]*\).*|\1|p')
	[ "${PVE:-0}" -ge 8 ] || die "this needs Proxmox VE 8 or newer."
}

# download gets the release and refuses it unless it matches its checksum.
download() {
	local file=outis_linux_$ARCH.tar.gz
	say "Downloading Outis"
	curl -fsSL -o "$WORK/$file" "$RELEASES/$file"
	curl -fsSL -o "$WORK/SHA256SUMS" "$RELEASES/SHA256SUMS"
	(cd "$WORK" && grep " $file\$" SHA256SUMS | sha256sum -c --quiet -) || die "the download is damaged. Try again."
	mv "$WORK/$file" "$WORK/outis.tar.gz"
}

# existing prints the container on this server that this script made earlier.
existing() {
	local id
	for id in $(pct list | awk 'NR > 1 {print $1}'); do
		if pct config "$id" | grep -E '^tags:(.*[ ;,])?outis([;,]|$)' >/dev/null; then
			echo "$id"
			return
		fi
	done
}

# pick prints the first wanted storage that is active, or else any active one.
pick() {
	local kind=$1 active want
	shift
	active=$(pvesm status --content "$kind" 2>/dev/null | awk 'NR > 1 && $3 == "active" {print $1}') || true
	for want in "$@"; do
		if grep -qxF -- "$want" <<<"$active"; then
			echo "$want"
			return
		fi
	done
	head -n 1 <<<"$active"
}

create() {
	local storage bridge name template template_store debian=13
	ID=${OUTIS_ID:-$(pvesh get /cluster/nextid)}
	name=${OUTIS_NAME:-outis}
	bridge=${OUTIS_BRIDGE:-vmbr0}
	storage=${OUTIS_STORAGE:-$(pick rootdir local-lvm local-zfs)}
	template_store=$(pick vztmpl local)
	[ -n "$storage" ] || die "no storage here can hold containers. Allow it under Datacenter, Storage."
	[ -n "$template_store" ] || die "no storage here can hold container templates. Allow it under Datacenter, Storage."
	[ -e "/sys/class/net/$bridge" ] || die "there is no network bridge $bridge. Set OUTIS_BRIDGE to yours."
	[ "$PVE" -ge 9 ] || debian=12

	cat <<EOF

Outis gets a container of its own:

  Number     $ID
  Name       $name
  System     Debian $debian, unprivileged
  Size       1 core, $MEMORY_MB MB memory, $DISK_GB GB disk on $storage
  Network    $bridge, address from your router
  Starts     with the server

EOF
	agree "Create it?"

	say "Getting Debian $debian"
	pveam update >/dev/null || true
	template=$(pveam available --section system | awk '{print $2}' | grep "^debian-$debian-standard_.*_$ARCH\." | sort -V | tail -n 1) || true
	[ -n "$template" ] || die "Proxmox offers no Debian $debian template for $ARCH."
	if ! pveam list "$template_store" | grep -F "$template" >/dev/null; then
		pveam download "$template_store" "$template" >/dev/null
	fi

	say "Creating container $ID"
	pct create "$ID" "$template_store:vztmpl/$template" \
		--hostname "$name" --ostype debian --unprivileged 1 --features nesting=1 \
		--cores 1 --memory "$MEMORY_MB" --swap "$MEMORY_MB" --rootfs "$storage:$DISK_GB" \
		--net0 "name=eth0,bridge=$bridge,ip=dhcp" --timezone host --onboot 1 --tags outis >/dev/null
}

# start brings the container up and waits for its address.
start() {
	pct status "$ID" | grep running >/dev/null || pct start "$ID"
	local tries=0
	until pct exec "$ID" -- hostname -I 2>/dev/null | grep '[0-9]\.[0-9]' >/dev/null; do
		tries=$((tries + 1))
		[ "$tries" -lt 60 ] || die "container $ID got no address from your router. Fix its network, then paste the same line again."
		sleep 1
	done
}

install_outis() {
	say "Installing Outis"
	pct exec "$ID" -- rm -rf /root/outis-install
	pct exec "$ID" -- mkdir /root/outis-install
	pct push "$ID" "$WORK/outis.tar.gz" /root/outis-install/outis.tar.gz
	pct exec "$ID" -- tar -xzf /root/outis-install/outis.tar.gz -C /root/outis-install --no-same-owner
	pct exec "$ID" -- /root/outis-install/outis/install.sh
	pct exec "$ID" -- rm -rf /root/outis-install
}

main() {
	check_host
	WORK=$(mktemp -d)
	trap 'rm -rf "$WORK"' EXIT
	ID=$(existing)
	if [ -n "$ID" ]; then
		agree "Outis is in container $ID. Update it? Your data stays."
		download
	else
		download # first, so a failed download leaves no empty container
		create
	fi
	start
	install_outis
	cat <<EOF

Later, in this shell:
  Update             paste the same line again
  Forgot password    pct exec $ID -- /usr/local/bin/outis reset-login
EOF
}

main
