# Releasing Outis

A release is what the Proxmox line in the README installs, so it has to work before it is published.

1. Everything is merged and pushed to `outis`, and the full test suite passes (`go test ./...`).
2. The **Proxmox** workflow is green for that commit. It runs `scripts/proxmox-check/check.sh`: the real installer and real unprivileged Debian containers, with stand-ins for Proxmox's own commands. It starts by itself when the installer or the login changes; otherwise start it by hand.
3. Write `docs/releases/outis-VERSION.md` for the people who use it: what changed, and anything they have to do. Commit and push it.
4. `./scripts/release.sh VERSION publish` builds the files, tags the commit `outis-vVERSION` and publishes them.
5. Download `SHA256SUMS` and one archive from the release page and check that they match.

The tag starts with `outis-` because Delistd's own release workflow, still in this repository, listens for `v*`. Do not rename the files: the README line and `scripts/proxmox.sh` ask for them by name.
