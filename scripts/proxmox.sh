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
#   OUTIS_CLAUDE_KEY='ssh-ed25519 AAAA...' lets Claude on your own computer connect
#   over SSH with that key, another key replaces it, and OUTIS_CLAUDE_KEY=off ends it
# No grep -q behind a pipe: with pipefail it can end the pipe early and look like
# "not found".
set -euo pipefail
# pct hands this on. A new container lacks the language of most servers, and its
# tools warn about that at length.
export LC_ALL=C.UTF-8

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
  Address    also https://${name%%.*}.local on your home network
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

# check_key takes the public key apart into KEY, which has no comment any more.
# What it refuses is never shown, because it may be a secret.
check_key() {
	local LC_ALL=C given=$1
	local form='^(ssh-ed25519|ssh-rsa|ecdsa-sha2-nistp(256|384|521)|sk-(ssh-ed25519|ecdsa-sha2-nistp256)@openssh\.com) ([A-Za-z0-9+/]+=*)( .*)?$'
	case $given in
	"") die "OUTIS_CLAUDE_KEY is empty. Put the line from your .pub file in it, or off." ;;
	*"PRIVATE KEY"* | *PuTTY-User-Key-File*) die "that is a private key. It is now in the history of this shell, so make a new pair, and give the line from the file that ends in .pub." ;;
	*[[:cntrl:]]*) die "OUTIS_CLAUDE_KEY must be one line, the one from your .pub file." ;;
	esac
	[[ $given =~ $form ]] || die "OUTIS_CLAUDE_KEY is not a public SSH key. Give the whole line from your .pub file, with nothing in front of it."
	KEY="${BASH_REMATCH[1]} ${BASH_REMATCH[4]}"
	KEY_PRINT=$(ssh-keygen -lf - <<<"$KEY" 2>/dev/null | awk '{print $2}') || true
	[ -n "$KEY_PRINT" ] || die "the key in OUTIS_CLAUDE_KEY is damaged. Copy the whole line from your .pub file."
}

# in_container runs one of the functions below in the container.
in_container() {
	pct exec "$ID" -- bash -c "set -euo pipefail
PATH=/usr/sbin:/usr/bin:/sbin:/bin
$(declare -f claude_on claude_off announce)
\"\$@\"" outis "$@"
}

# claude_on lets in the key $1, only as outis and only for /opt/outis/assistant.
# That program is also the login shell, as nologin would refuse it too. The
# account keeps its locked password, which UsePAM lets a key get past.
claude_on() {
	local conf=/etc/ssh/sshd_config.d/00-outis.conf keys=/etc/ssh/outis_claude_key was_off=/etc/ssh/outis_ssh_was_off
	local want user have
	trap '[ $? = 0 ] || { echo "Outis: SSH could not be set up safely, so Claude is not let in and SSH is as it was before." >&2; claude_off; }' EXIT
	install -d -m 755 /etc/ssh/sshd_config.d
	if [ ! -e "$conf" ] && ! systemctl -q is-active ssh.service && ! systemctl -q is-active ssh.socket; then
		touch "$was_off"
	fi

	# A Match block wins over the settings below for some people or addresses, and
	# sshd tells only about the ones it is asked for. Ones in files from elsewhere
	# can't be looked for, so those are refused too.
	if grep -rqiE --exclude='ssh_config' --exclude-dir='ssh_config.d' '^[[:space:]]*"?match["[:space:]=]' /etc/ssh 2>/dev/null ||
		grep -rhiE --exclude='ssh_config' --exclude-dir='ssh_config.d' '^[[:space:]]*"?include["[:space:]=]' /etc/ssh 2>/dev/null |
		grep -qvxE '[[:space:]]*[Ii]nclude[[:space:]]+/etc/ssh/sshd_config\.d/\*\.conf[[:space:]]*'; then
		echo "Outis: the SSH settings in /etc/ssh of the container have a Match or Include of their own. Remove it first." >&2
		exit 1
	fi

	# before the install, which starts SSH at once
	want="port 22
allowusers outis
permitrootlogin no
authenticationmethods publickey
pubkeyauthentication yes
passwordauthentication no
kbdinteractiveauthentication no
authorizedkeysfile $keys
authorizedkeyscommand none
trustedusercakeys none
usepam yes
forcecommand /opt/outis/assistant
disableforwarding yes
permittty no
permituserrc no
permituserenvironment no"
	printf '# Made by proxmox.sh of Outis, for Claude. OUTIS_CLAUDE_KEY=off removes it.\n%s\n' "$want" > "$conf"
	chmod 644 "$conf"
	if [ ! -x /usr/sbin/sshd ]; then
		export DEBIAN_FRONTEND=noninteractive
		apt-get -qq update
		apt-get -qq install -y openssh-server >/dev/null
	fi
	ssh-keygen -A >/dev/null
	install -d -m 755 /run/sshd

	# The first value counts, so ask sshd itself what it makes of all its files.
	# Newer ones write the names with capitals.
	for user in outis root; do
		have=$(sshd -T -C "user=$user,host=localhost,addr=127.0.0.1")
		if [ "$(grep -ci '^allowusers ' <<<"$have")" != 1 ] || grep -qiE '^(deny(users|groups)|allowgroups) ' <<<"$have" || grep -qivxF -f <(echo "$have") <<<"$want"; then
			echo "Outis: other settings in /etc/ssh of the container are in the way." >&2
			exit 1
		fi
	done

	rm -f "$keys"
	printf 'restrict,command="/opt/outis/assistant" %s outis-claude\n' "$1" > "$keys"
	chmod 644 "$keys"
	usermod --shell /opt/outis/assistant outis
	runuser -u outis -- /opt/outis/assistant < /dev/null > /dev/null 2>&1
	if systemctl -q is-active ssh.socket; then
		systemctl try-reload-or-restart ssh.service
	else
		systemctl -q enable ssh.service 2>/dev/null
		systemctl reload-or-restart ssh.service
	fi
	pkill -u outis -f '^sshd' || [ $? = 1 ] # connections of the key before
}

# claude_off puts SSH back the way it was before claude_on.
claude_off() {
	local conf=/etc/ssh/sshd_config.d/00-outis.conf was_off=/etc/ssh/outis_ssh_was_off unit
	rm -f /etc/ssh/outis_claude_key
	if [ -e "$was_off" ]; then
		for unit in ssh.socket ssh.service; do
			systemctl -q disable --now "$unit" 2>/dev/null || true
			if systemctl -q is-active "$unit"; then
				echo "Outis: $unit could not be stopped." >&2
				return 1
			fi
		done
		rm -f "$conf" "$was_off"
	elif [ -e "$conf" ]; then
		rm -f "$conf"
		systemctl try-reload-or-restart ssh.service
	fi
	pkill -u outis -f '^sshd' || [ $? = 1 ]
	usermod --shell /usr/sbin/nologin outis # last: no way in depends on it
}

# announce lets the network find the container as outis.local (mDNS, by Avahi)
# and prints the name it got, which ends in -2 if another device has it already.
# An Avahi that is there but turned off stays off.
announce() {
	local conf=/etc/avahi/avahi-daemon.conf tries=0 name
	if [ ! -x /usr/sbin/avahi-daemon ]; then
		export DEBIAN_FRONTEND=noninteractive
		apt-get -qq update
		apt-get -qq install -y --no-install-recommends avahi-daemon >/dev/null
		# Outis answers only on IPv4, so no other address is given out.
		sed -i 's/^#*use-ipv6=.*/use-ipv6=no/; s/^#*publish-aaaa-on-ipv4=.*/publish-aaaa-on-ipv4=no/' "$conf"
		systemctl restart avahi-daemon.service
	fi
	systemctl -q is-active avahi-daemon.service || return 0
	# 2: it has asked around and the name is settled
	until [ "$(busctl call org.freedesktop.Avahi / org.freedesktop.Avahi.Server GetState 2>/dev/null)" = "i 2" ]; do
		tries=$((tries + 1))
		[ "$tries" -lt 20 ] || return 1
		sleep 1
	done
	name=$(busctl call org.freedesktop.Avahi / org.freedesktop.Avahi.Server GetHostNameFqdn)
	name=${name#*\"}
	echo "${name%\"*}"
}

# show_name is a convenience, so Outis is installed even if it fails.
show_name() {
	local name
	if ! name=$(in_container announce); then
		echo "Outis: it could not be given a name on your network, so use the address above." >&2
	elif [ -n "$name" ]; then
		echo "On your home network https://$name works too. If a device can't find it, use the address above."
	fi
}

connect_claude() {
	local address host_print
	say "Letting Claude connect"
	in_container claude_on "$KEY" || die "Claude can't connect. Outis itself is installed and runs."
	address=$(pct exec "$ID" -- hostname -I | tr ' ' '\n' | awk '/^[0-9.]+$/ && !a {a = $0} END {print a}')
	host_print=$(pct exec "$ID" -- ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub | awk '{print $2}')
	cat <<EOF

Claude can connect with the key $KEY_PRINT

On your own computer, with your private key's file in place of ~/.ssh/outis:

1. Connect once by hand:
     ssh -T -i ~/.ssh/outis -o IdentitiesOnly=yes outis@$address
   It asks whether you trust the container. Say yes only if it shows
     $host_print
   Then it says that it is connecting an assistant. Press Ctrl+C.

2. Add it to Claude Code:
     claude mcp add outis -- ssh -T -o BatchMode=yes -o IdentitiesOnly=yes -i ~/.ssh/outis outis@$address

To end it, paste the line for Outis here with OUTIS_CLAUDE_KEY=off in front.
Another key in its place replaces this one.
EOF
}

disconnect_claude() {
	[ -n "$ID" ] || die "there is no container with Outis here."
	agree "Turn off Claude's connection to container $ID? Outis itself goes on."
	start
	in_container claude_off || die "Claude's connection could not be turned off completely. The lines above say why."
	say "Claude can't connect any more"
}

main() {
	check_host
	local claude=""
	if [ -n "${OUTIS_CLAUDE_KEY+set}" ]; then
		claude=$OUTIS_CLAUDE_KEY
		unset OUTIS_CLAUDE_KEY
		[ "$claude" = off ] || check_key "$claude"
	fi
	ID=$(existing)
	if [ "$claude" = off ]; then
		disconnect_claude
		return
	fi
	if [ -n "$claude" ]; then
		cat <<EOF

Claude on your own computer will be able to connect to Outis's container:

  How        over SSH, as the user outis
  With       only the key $KEY_PRINT
             (a key you gave earlier stops working)
  For        only Outis's own tools for assistants, no shell and no files
  Others     nobody else can log in to the container over SSH, not even root

EOF
		agree "Allow it?"
	fi
	WORK=$(mktemp -d)
	trap 'rm -rf "$WORK"' EXIT
	if [ -n "$ID" ]; then
		agree "Outis is in container $ID. Update it? Your data stays."
		download
	else
		download # first, so a failed download leaves no empty container
		create
	fi
	start
	install_outis
	show_name
	[ -z "$claude" ] || connect_claude
	cat <<EOF

Later, in this shell:
  Update             paste the same line again
  Forgot password    pct exec $ID -- /usr/local/bin/outis reset-login
EOF
}

main
