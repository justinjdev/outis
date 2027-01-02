#!/usr/bin/env bash
# Copyright the Delistd contributors.
# SPDX-License-Identifier: MIT
#
# Runs proxmox.sh from start to end on a Linux machine with LXD, as root, with
# stand-ins for Proxmox's own commands. The containers are real unprivileged
# Debian ones. Needs a built dist/release, avahi-daemon and avahi-utils. Used by .github/workflows/proxmox.yml.
set -euo pipefail
cd "$(dirname "$0")/../.."
export PCT_STATE
PCT_STATE=$(mktemp -d)
export PATH=$PWD/scripts/proxmox-check/bin:$PATH
export OUTIS_RELEASES=file://$PWD/dist/release OUTIS_BRIDGE=lxdbr0
# A language the server has and the container does not. LXD's Debian has
# en_US.UTF-8, the usual one, which Proxmox's own Debian lacks.
export LANG=nl_NL.UTF-8
unset LC_ALL
script=$PWD/dist/release/proxmox.sh
log=$PCT_STATE.log

fail() { echo "FAIL: $*" >&2; cat "$log" >&2 || true; exit 1; }
ok() { echo "ok: $*"; }
run() { OUTIS_YES=1 bash "$script" > "$log" 2>&1; }
in_ct() { lxc exec -T ct105 -- "$@"; }
no_language_warning() { ! grep -i "locale" "$log" > /dev/null || fail "warns about the language"; }
page() { curl -sk -o /dev/null -w '%{http_code}' "$@"; }

# Nobody to ask: nothing is made.
if bash "$script" < /dev/null > "$log" 2>&1; then fail "went ahead without an answer"; fi
[ -z "$(ls "$PCT_STATE")" ] || fail "made a container without an answer"
ok "asks first"

# A damaged download makes no container either.
bad=$(mktemp -d)
cp dist/release/* "$bad"
for f in "$bad"/*.tar.gz; do echo x >> "$f"; done
if OUTIS_RELEASES=file://$bad OUTIS_YES=1 bash "$script" > "$log" 2>&1; then fail "installed a damaged download"; fi
[ -z "$(ls "$PCT_STATE")" ] || fail "made a container for a damaged download"
ok "refuses a damaged download"

run || fail "install"
cat "$log"
no_language_warning
url=$(grep -o 'https://[0-9][0-9.]*' "$log")
code=$(sed -n 's/^One-time code.*: //p' "$log")
[ -n "$url" ] || fail "no address"
[ -n "$code" ] || fail "no code"
[ "$(page "$url/login")" = 200 ] || fail "login page"
[ "$(page "$url/letters")" = 303 ] || fail "open without a login"
[ "$(page -L "${url/https/http}/healthz")" = 200 ] || fail "redirect from plain HTTP"
ok "installed, and it answers over HTTPS"

# The stand-in names the container ct105. The machine asks its network for it.
local_name=$(sed -n 's|.* https://\(.*\.local\) works too.*|\1|p' "$log")
[ "$local_name" = ct105.local ] || fail "announced as '$local_name'"
found() {
	local tries=0
	until [ "$(avahi-resolve-host-name -4 "$local_name" 2>/dev/null | awk '{print $2}')" = "${url#https://}" ]; do
		tries=$((tries + 1)); [ "$tries" -lt 6 ] || return 1
		sleep 1
	done
}
by_name() { page --resolve "$local_name:443:${url#https://}" "https://$local_name/login"; }
found || fail "$local_name is not found on the network"
[ -z "$(avahi-resolve-host-name -6 "$local_name" 2>/dev/null)" ] || fail "gives out an IPv6 address, where Outis does not answer"
[ "$(by_name)" = 200 ] || fail "does not answer as $local_name"
openssl s_client -connect "${url#https://}:443" -servername "$local_name" </dev/null 2>/dev/null | openssl x509 -noout -checkhost "$local_name" | grep "does match" >/dev/null || fail "the certificate lacks $local_name"
ok "found as $local_name"

[ "$(in_ct ps -o user= -C outis | tr -d ' ' | sort -u)" = outis ] || fail "not running as outis"
[ "$(in_ct stat -c '%U %a' /var/lib/outis)" = "outis 700" ] || fail "data folder"
ok "runs as its own user"

pass=$(head -c 12 /dev/urandom | base64)
jar=$(mktemp)
curl -sk -c "$jar" -o /dev/null --data-urlencode "code=$code" --data-urlencode "new=$pass" --data-urlencode "confirm=$pass" "$url/login"
[ "$(page -b "$jar" "$url/setup/")" = 200 ] || fail "could not log in"
ok "a password can be chosen with the code"

lxc restart ct105
tries=0
until [ "$(page "$url/login" || true)" = 200 ]; do
	tries=$((tries + 1)); [ "$tries" -lt 60 ] || fail "not back after a restart"
	sleep 1
done
found || fail "$local_name is gone after a restart"
ok "comes back after a restart"

run || fail "update"
grep -q "One-time code" "$log" && fail "the update forgot the password"
[ "$(ls "$PCT_STATE")" = 105 ] || fail "the update made another container"
[ "$(page --data-urlencode "password=$pass" "$url/login")" = 303 ] || fail "the password stopped working"
ok "updates in place and keeps the password"

# A name that was turned off stays off, and a container without it gets it.
in_ct systemctl -q disable --now avahi-daemon.socket avahi-daemon.service 2>/dev/null
run || fail "update with the name off"
if grep "works too" "$log" > /dev/null || in_ct systemctl -q is-active avahi-daemon.service; then fail "the update turned the name on again"; fi
if in_ct locale -a | grep -i "^${LANG%%.*}" > /dev/null; then fail "the container has $LANG, so nothing would warn"; fi
# Proxmox's own Debian has apt-listchanges, which complains about the language.
in_ct sh -c 'apt-get -qq purge -y avahi-daemon && apt-get -qq install -y apt-listchanges' > /dev/null 2>&1
run || fail "update of a container without the name"
grep "https://$local_name works too" "$log" > /dev/null || fail "the update did not add the name"
no_language_warning
ok "an update adds the name, unless it was turned off"

# Put it back the way version 0.2.0 left it, from before the rename.
in_ct sh -c 'set -e
	systemctl stop outis
	mv /var/lib/outis/.outis /var/lib/outis/.delistd
	mv /opt/outis/outis /opt/outis/delistd
	sed -i "s/^OUTIS_/DELISTD_/; s|/\.outis/|/.delistd/|" /etc/outis.env
	sed -i "s|/opt/outis/outis|/opt/outis/delistd|" /usr/local/bin/outis /etc/systemd/system/outis.service
	ln -s outis /usr/local/bin/delistd
	systemctl daemon-reload
	systemctl start outis'
run || fail "update from before the rename"
grep -q "One-time code" "$log" && fail "the update from before the rename forgot the password"
[ "$(page --data-urlencode "password=$pass" "$url/login")" = 303 ] || fail "the password from before the rename stopped working"
[ "$(in_ct sh -c 'ls -d /var/lib/outis/.outis /opt/outis/delistd 2>/dev/null || true')" = "" ] || fail "a second data folder, or the old program, is left"
ok "updates a container from before the rename"

in_ct /usr/local/bin/outis reset-login | grep "One-time code" > /dev/null || fail "reset-login"
[ "$(page --data-urlencode "password=$pass" "$url/login")" = 401 ] || fail "the old password still works"
[ -z "$(in_ct find /var/lib/outis ! -user outis)" ] || fail "files that are not outis's"
ok "a forgotten password can be reset"

# Claude over SSH, with a key that can only run "outis mcp".
ct_ip=${url#https://}
keys=$(mktemp -d)
for k in one two rsa; do
	type=ed25519
	[ "$k" != rsa ] || type=rsa
	ssh-keygen -q -t "$type" -N '' -C "made-up $k" -f "$keys/$k"
done
one=$(cat "$keys/one.pub")
blob=$(cut -d' ' -f2 "$keys/one.pub")
run_key() { OUTIS_CLAUDE_KEY=$1 OUTIS_YES=1 bash "$script" > "$log" 2>&1; }
ssh_opts=(-F none -o "UserKnownHostsFile=$keys/known" -o BatchMode=yes -o IdentitiesOnly=yes)
# connect KEY [ssh options and command]: as Claude does, with no more input
connect() { local k=$1; shift; timeout 20 ssh "${ssh_opts[@]}" -T -i "$keys/$k" "${who:-outis}@$ct_ip" "$@" < /dev/null 2>&1 || true; }
connects() { connect "$1" | grep "Connecting an assistant" > /dev/null; }
# overview KEY [command]: asks for get_overview the way Claude does
overview() {
	local k=$1
	shift
	{
		echo '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"check","version":"1"}}}'
		echo '{"jsonrpc":"2.0","method":"notifications/initialized"}'
		echo '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"get_overview","arguments":{}}}'
		sleep 4
	} | timeout 20 ssh "${ssh_opts[@]}" -T -i "$keys/$k" "outis@$ct_ip" "$@" 2>&1
}
is_overview() { [[ $1 == *approvals_waiting* ]] && [[ $1 != *"isn't running"* ]] && [[ $1 != *uid=* ]]; }

refuse() {
	if run_key "$2"; then fail "took a key with $1"; fi
	! grep -F -e "${blob:20:30}" -e "$(sed -n 2p "$keys/one")" "$log" > /dev/null || fail "printed a key with $1"
	in_ct test ! -e /etc/ssh/outis_claude_key || fail "a key with $1 was installed"
}
refuse "nothing in it" ""
refuse "a private key" "$(cat "$keys/one")"
refuse "a private key without its first line" "$(sed -n 2p "$keys/one")"
refuse "two lines" "$(cat "$keys/one.pub" "$keys/two.pub")"
refuse "a second line of options" "$one"$'\n'"command=\"id\" $one"
refuse "a carriage return" "$one"$'\r'
refuse "options in front" "command=\"id\" $one"
refuse "an old type" "ssh-dss $blob"
refuse "a certificate's type" "ssh-ed25519-cert-v01@openssh.com $blob"
refuse "the wrong type" "ssh-rsa $blob"
refuse "its end missing" "ssh-ed25519 ${blob:0:40}"
refuse "a quote in it" "ssh-ed25519 $blob\" x"
ok "refuses anything but one public key, and does not repeat it"

in_ct install -d /etc/ssh/sshd_config.d
for other in 'Match Address 192.168.0.0/16\n  AllowUsers root' '  match=user justin' 'Include /root/more.conf' 'DenyUsers outis'; do
	in_ct sh -c "printf '$other\n' > /etc/ssh/sshd_config.d/50-other.conf"
	if run_key "$one"; then fail "went on beside: $other"; fi
	in_ct sh -c '! ls /etc/ssh/outis_* /etc/ssh/sshd_config.d/00-outis.conf 2>/dev/null' || fail "left files behind beside: $other"
	if in_ct systemctl -q is-active ssh.service || in_ct systemctl -q is-active ssh.socket; then fail "SSH stays on beside: $other"; fi
done
in_ct rm /etc/ssh/sshd_config.d/50-other.conf
ok "refuses to go on beside SSH settings it can't vouch for"

run_key "$one" || fail "turning Claude on"
cat "$log"
no_language_warning
ssh-keyscan -t ed25519 "$ct_ip" 2>/dev/null > "$keys/known"
host_print=$(ssh-keygen -lf "$keys/known" | awk '{print $2}')
grep -F "$host_print" "$log" > /dev/null || fail "printed another fingerprint than the container has"
grep -F "claude mcp add outis -- ssh -T -o BatchMode=yes -o IdentitiesOnly=yes -i ~/.ssh/outis outis@$ct_ip" "$log" > /dev/null || fail "no line for Claude Code"
is_overview "$(overview one)" || fail "the key does not reach the running Outis"
ok "the key runs get_overview"

is_overview "$(overview one id)" || fail "a command changed what runs"
is_overview "$(overview one /bin/sh -i)" || fail "a shell changed what runs"
connect one -tt | grep "PTY allocation request failed" > /dev/null || fail "got a terminal"
for mode in -O -s; do
	timeout 10 scp "$mode" -q "${ssh_opts[@]}" -i "$keys/one" "$keys/two.pub" "outis@$ct_ip:/var/lib/outis/copied" < /dev/null > /dev/null 2>&1 || true
done
in_ct test ! -e /var/lib/outis/copied || fail "copied a file"
connect one -W 127.0.0.1:443 | grep "administratively prohibited" > /dev/null || fail "forwarded a port"
connect one -N -o ExitOnForwardFailure=yes -R 0:127.0.0.1:443 | grep "remote port forwarding failed" > /dev/null || fail "forwarded a port back"
who=root connect one | grep "Permission denied" > /dev/null || fail "root can log in"
connect one -o PubkeyAuthentication=no | grep "Permission denied (publickey)" > /dev/null || fail "offers a login without a key"
connect two | grep "Permission denied" > /dev/null || fail "another key can log in"
ok "no shell, terminal, files, forwarding, root or password"

[ "$(in_ct stat -c '%U %a' /etc/ssh/outis_claude_key /opt/outis/assistant | sort -u)" = "$(printf 'root 644\nroot 755')" ] || fail "who owns the key's files"
if in_ct runuser -u outis -- sh -c ': >> /etc/ssh/outis_claude_key' 2>/dev/null; then fail "outis can change the key"; fi
[ "$(in_ct sh -c 'getent shadow outis | cut -d: -f2 | cut -c1')" = "!" ] || fail "the account is not locked any more"
ok "only root can change the key, and the account stays locked"

run || fail "update with a key"
is_overview "$(overview one)" || fail "the update broke the key"
lxc restart ct105
tries=0
until connects one; do
	tries=$((tries + 1)); [ "$tries" -lt 60 ] || fail "the key does not work after a restart"
	sleep 1
done
ok "an update and a restart keep the key"

run_key "$(cat "$keys/two.pub")" || fail "replacing the key"
connects two || fail "the new key does not work"
if connects one; then fail "the replaced key still works"; fi
run_key "$(cat "$keys/rsa.pub")" || fail "an RSA key"
connects rsa || fail "the RSA key does not work"
ok "another key replaces it"

sleep 60 | timeout 60 ssh "${ssh_opts[@]}" -T -i "$keys/rsa" "outis@$ct_ip" > /dev/null 2>&1 &
sleep 3
in_ct pgrep -u outis -f 'outis mcp' > /dev/null || fail "no open connection to end"
run_key off || fail "turning Claude off"
if connects rsa; then fail "the key still works after turning it off"; fi
sleep 2
if in_ct pgrep -u outis -f 'outis mcp' > /dev/null; then fail "an open connection goes on"; fi
in_ct sh -c '! ls /etc/ssh/outis_* /etc/ssh/sshd_config.d/00-outis.conf 2>/dev/null' || fail "left files behind"
[ "$(in_ct sh -c 'getent passwd outis | cut -d: -f7')" = /usr/sbin/nologin ] || fail "outis still has a login shell"
[ "$(page "$url/login")" = 200 ] || fail "Outis stopped as well"
ok "it can be turned off, which ends open connections"
