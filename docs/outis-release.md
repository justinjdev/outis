# Releasing Outis

A release is what the Proxmox line in the README installs, so it has to work before it is published.

1. Everything is merged and pushed to `outis`, and the full test suite passes (`go test ./...`).
2. The **Proxmox** workflow is green for that commit. It runs `scripts/proxmox-check/check.sh`: the real installer and real unprivileged Debian containers, with stand-ins for Proxmox's own commands. It starts by itself when the installer or the login changes; otherwise start it by hand.
3. Write `docs/releases/outis-VERSION.md` for the people who use it: what changed, and anything they have to do. Commit and push it.
4. `./scripts/release.sh VERSION publish` builds the files, tags the commit `outis-vVERSION` and publishes them.
5. Download `SHA256SUMS` and one archive from the release page and check that they match.
6. Download the extension for your computer (`outis_SYSTEM_PROCESSOR.mcpb`) in a browser, open it with the Claude desktop app and ask for `get_overview` while Outis runs. This is the one step no test covers.

The tag starts with `outis-` to keep it apart from Delistd's `v*` tags in the history. Do not rename the files: the README line and `scripts/proxmox.sh` ask for them by name, and Settings links the extension of its own version by name.

## The extension for the Claude desktop app

`scripts/release.sh` also builds Outis for macOS and Windows, and `scripts/mcpb.sh` packs each program as a `.mcpb` file: a zip with a manifest that starts `outis mcp`. It needs `zip`. `go test ./cmd/outis -run TestExtension` packs one, unpacks it and runs it against a running Outis.

Nothing is signed with a certificate from Apple or Microsoft. The Apple silicon program has only the mark the Go linker puts on every build, which names nobody, and the Intel one has no signature. What people may see is in [mcp.md](mcp.md#the-claude-desktop-app).
