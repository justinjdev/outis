# Releasing Outis

A release is what the Proxmox line in the README installs. The tag publishes it, with no step in between.

1. Everything is merged into `main` by pull request. Each merge runs the tests (`ci.yml`), and `proxmox.yml` when the installer changed.
2. Write `docs/releases/outis-VERSION.md` for the people who use it: what changed, and anything they have to do. Merge it by pull request too.
3. Fetch `main`, tag the merged commit and push the tag: `git tag outis-vVERSION && git push origin outis-vVERSION`.

The **Release** workflow then builds the files with `scripts/build-release.sh`, attests that this repository built them, and publishes them as the latest release. It refuses when the commit is not on `main`, the notes are missing, the tests of that commit did not pass, or the newest Proxmox check did not. It waits for tests that are still running.

- **The workflow failed.** Nothing was published. For a passing fault, run the failed jobs again. Otherwise delete the tag (`git push origin :refs/tags/outis-vVERSION` and `git tag -d outis-vVERSION`), and a draft if it left one, fix it on `main` and tag the new commit.
- **The release is bad.** Never move its tag: make a new version. Until then, mark the one before as the latest release on GitHub, and the Proxmox line installs that one again.
- **The workflow changed.** Start it by hand on `main` first. It does everything for version 0.0.0 except publishing.

The tests on macOS and Windows run only on pull requests, and the Proxmox check only when the files listed in `proxmox.yml` change. Start that one by hand when another change could affect the install. No test opens the extension in the real Claude desktop app.

A tag ruleset on GitHub ("Protect release tags") lets only repository admins create, move or delete `outis-v*` tags. Workflows can't.

The tag starts with `outis-` to keep it apart from Delistd's `v*` tags in the history. Do not rename the files: the README line and `scripts/proxmox.sh` ask for them by name, and Settings links the extension of its own version by name.

## The extension for the Claude desktop app

`scripts/build-release.sh` also builds Outis for macOS and Windows, and `scripts/mcpb.sh` packs each program as a `.mcpb` file: a zip with a manifest that starts `outis mcp`. It needs `zip`. `go test ./cmd/outis -run TestExtension` packs one, unpacks it and runs it against a running Outis.

Nothing is signed with a certificate from Apple or Microsoft. The Apple silicon program has only the mark the Go linker puts on every build, which names nobody, and the Intel one has no signature. What people may see is in [mcp.md](mcp.md#the-claude-desktop-app).
