The first release of Outis. It asks data brokers to delete you, from your own email account.

## Install it on Proxmox

Open the shell of your Proxmox server and paste:

```bash
bash -c "$(curl -fsSL https://github.com/justinjdev/outis/releases/latest/download/proxmox.sh)"
```

It asks before it makes anything. At the end it prints an address and a one-time code for choosing a password.

The installer was tested from start to end in real unprivileged Debian 12 and 13 containers, but not yet on a Proxmox server itself. If something goes wrong there, please open an issue.

## Other Debian or Ubuntu servers

Unpack `outis_linux_amd64.tar.gz` (or `arm64`) and run `sudo ./outis/install.sh`.

## On a Mac

There is no ready-made Mac app. The README shows how to build one.
