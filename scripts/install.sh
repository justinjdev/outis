#!/bin/sh
# Copyright the Delistd contributors.
# SPDX-License-Identifier: MIT
#
# Installs or updates Outis on this Debian or Ubuntu server and starts it. It is
# part of the release download and expects the outis program next to it. Run it
# as root. scripts/proxmox.sh does that inside a new container.
set -eu
PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
export PATH

here=$(cd "$(dirname "$0")" && pwd)
home=/var/lib/outis
settings=/etc/outis.env

die() { echo "Outis: $*" >&2; exit 1; }

[ "$(id -u)" = 0 ] || die "run this as root."
[ -d /run/systemd/system ] || die "this needs a server that runs systemd."
[ -x "$here/outis" ] || die "the outis program is not next to install.sh."
"$here/outis" --version >/dev/null || die "this download is for another kind of processor."

# Without the list of certificate authorities no mail server can be checked.
if [ ! -s /etc/ssl/certs/ca-certificates.crt ]; then
	export DEBIAN_FRONTEND=noninteractive
	apt-get -qq update
	apt-get -qq install -y ca-certificates >/dev/null
fi

id outis >/dev/null 2>&1 || useradd --system --user-group --home-dir "$home" --shell /usr/sbin/nologin outis
install -d -m 700 -o outis -g outis "$home"

# An install from before the rename keeps its data folder and its settings file.
data=$home/.outis
[ ! -d "$home/.delistd" ] || [ -d "$data" ] || data=$home/.delistd

# Kept on an update, so your own changes stay.
[ -e "$settings" ] || cat > "$settings" <<EOF
HOME=$home
OUTIS_CONTAINER=1
OUTIS_MACHINE_ID_FILE=$data/machine-id
OUTIS_ALLOWED_HOSTS=lan,local
EOF

install -d -m 755 /opt/outis
install -m 755 "$here/outis" /opt/outis/outis.new
mv -f /opt/outis/outis.new /opt/outis/outis

# "outis reset-login" and the like, always as the user that owns the data.
cat > /usr/local/bin/outis <<EOF
#!/bin/sh
set -a
. $settings
set +a
cd $home
exec runuser -u outis -- /opt/outis/outis "\$@"
EOF
chmod 755 /usr/local/bin/outis

# All that Claude's SSH key can run, and the login shell of outis while there is
# one (proxmox.sh, OUTIS_CLAUDE_KEY). It must never look at its arguments or at
# SSH_ORIGINAL_COMMAND: they are what the other side asked for.
cat > /opt/outis/assistant <<EOF
#!/bin/sh
set -a
. $settings
set +a
cd $home
exec /opt/outis/outis mcp
EOF
chmod 755 /opt/outis/assistant

cat > /etc/systemd/system/outis.service <<EOF
[Unit]
Description=Outis, asks data brokers to delete you
Wants=network-online.target
After=network-online.target

[Service]
User=outis
EnvironmentFile=$settings
WorkingDirectory=$home
ExecStart=/opt/outis/outis serve --listen 0.0.0.0 --https --port 443 --redirect-port 80
AmbientCapabilities=CAP_NET_BIND_SERVICE
CapabilityBoundingSet=CAP_NET_BIND_SERVICE
NoNewPrivileges=yes
UMask=0077
Restart=on-failure
RestartSec=5

[Install]
WantedBy=multi-user.target
EOF
systemctl daemon-reload
systemctl -q enable outis
systemctl restart outis
rm -f /opt/outis/delistd /usr/local/bin/delistd # the names before the rename

tries=0
until outis healthcheck --https --port 443 >/dev/null 2>&1; do
	tries=$((tries + 1))
	if [ "$tries" -ge 30 ]; then
		journalctl -u outis -n 20 --no-pager >&2 || true
		die "it was installed but does not answer. The lines above say why."
	fi
	sleep 1
done

address=$(hostname -I | tr ' ' '\n' | grep -m1 '^[0-9.][0-9.]*$' || hostname)
echo
echo "Outis is running. Open https://$address"
echo "Your browser warns once, because Outis made its own certificate. Choose to go on."
if [ -s "$data/setup-code" ]; then
	echo "One-time code for choosing a password: $(cat "$data/setup-code")"
fi
