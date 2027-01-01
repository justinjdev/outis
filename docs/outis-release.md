# Releasing Outis

A release is what the Proxmox line in the README installs, so it has to work before it is published.

1. Everything is merged and pushed to `outis`.
2. Write `docs/releases/outis-VERSION.md` for the people who use it: what changed, and anything they have to do. Commit and push it.
3. Tag that commit and push the tag: `git tag outis-vVERSION && git push origin outis-vVERSION`.
4. The tag starts the **Release** workflow. It stops if the commit is not on `outis`, the notes are missing, or a test on Linux, the Proxmox check or the build fails. Otherwise it builds the files with `scripts/build-release.sh`, attests that this repository built them, and puts them in a **draft** release that only people with write access see. The tests on macOS and Windows run only on pull requests, so the extensions for those are built but not tested here.
5. From the draft, download the extension for your computer (`outis_SYSTEM_PROCESSOR.mcpb`) in a browser, open it with the Claude desktop app and ask for `get_overview` while Outis runs. This is the one step no test covers.
6. Publish the draft on GitHub, with "Set as the latest release" ticked. From then on the Proxmox line installs it.

If the workflow fails for a tag, nothing was published. For a passing fault, run the failed jobs again. Otherwise delete the tag (`git push origin :refs/tags/outis-vVERSION` and `git tag -d outis-vVERSION`), fix it on `outis` and tag the new commit. Delete a draft that is already there first. Never move the tag of a published release: make a new version.

After a change to the workflow itself, start it by hand on `outis` first. It does the same for version 0.0.0 and stops before the draft. An ordinary release does not need that: it would only run every test twice.

A tag ruleset on GitHub ("Protect release tags") lets only repository admins create, move or delete `outis-v*` tags. Workflows can't.

The tag starts with `outis-` to keep it apart from Delistd's `v*` tags in the history. Do not rename the files: the README line and `scripts/proxmox.sh` ask for them by name, and Settings links the extension of its own version by name.

## The extension for the Claude desktop app

`scripts/build-release.sh` also builds Outis for macOS and Windows, and `scripts/mcpb.sh` packs each program as a `.mcpb` file: a zip with a manifest that starts `outis mcp`. It needs `zip`. `go test ./cmd/outis -run TestExtension` packs one, unpacks it and runs it against a running Outis.

Nothing is signed with a certificate from Apple or Microsoft. The Apple silicon program has only the mark the Go linker puts on every build, which names nobody, and the Intel one has no signature. What people may see is in [mcp.md](mcp.md#the-claude-desktop-app).
