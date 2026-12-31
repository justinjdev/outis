#!/usr/bin/env bash
# Copyright the Delistd contributors.
# SPDX-License-Identifier: MIT
#
# Runs proxmox.sh from start to end on a Linux machine with LXD, as root, with
# stand-ins for Proxmox's own commands. The containers are real unprivileged
# Debian ones. Needs a built dist/release. Used by .github/workflows/proxmox.yml.
set -euo pipefail
cd "$(dirname "$0")/../.."
export PCT_STATE
PCT_STATE=$(mktemp -d)
export PATH=$PWD/scripts/proxmox-check/bin:$PATH
export OUTIS_RELEASES=file://$PWD/dist/release OUTIS_BRIDGE=lxdbr0
script=$PWD/dist/release/proxmox.sh
log=$PCT_STATE.log

fail() { echo "FAIL: $*" >&2; cat "$log" >&2 || true; exit 1; }
ok() { echo "ok: $*"; }
run() { OUTIS_YES=1 bash "$script" > "$log" 2>&1; }
in_ct() { lxc exec -T ct105 -- "$@"; }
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
url=$(grep -o 'https://[0-9.]*' "$log")
code=$(sed -n 's/^One-time code.*: //p' "$log")
[ -n "$url" ] || fail "no address"
[ -n "$code" ] || fail "no code"
[ "$(page "$url/login")" = 200 ] || fail "login page"
[ "$(page "$url/letters")" = 303 ] || fail "open without a login"
[ "$(page -L "${url/https/http}/healthz")" = 200 ] || fail "redirect from plain HTTP"
ok "installed, and it answers over HTTPS"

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
ok "comes back after a restart"

run || fail "update"
grep -q "One-time code" "$log" && fail "the update forgot the password"
[ "$(ls "$PCT_STATE")" = 105 ] || fail "the update made another container"
[ "$(page --data-urlencode "password=$pass" "$url/login")" = 303 ] || fail "the password stopped working"
ok "updates in place and keeps the password"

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
