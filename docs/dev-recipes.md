# Developer recipes

Checklists for the changes that come up again and again, for people and for AI assistants. Each lists the commands to run and the test that fails if you skip a step. The conventions behind them are in [code-patterns.md](code-patterns.md) and [architecture.md](architecture.md).

Rules for every recipe, and for an assistant doing them:

- Work on a branch and don't push, open a PR or trigger CI unless the person asked you to in that message.
- Never send email, submit a form or approve an MCP batch from a development session. Use `--dry-run`, `delistd draft`, `delistd mcp --demo` or a scratch `--config`. Never put `config.yaml`, `history.db` or an app password in a prompt ([ai-assistants.md](ai-assistants.md#risks)).
- Commit messages are Conventional Commits with a scope (`fix(brokers):`, `feat(template):`, `docs:`), with no `Co-Authored-By` or other attribution trailer.
- Update the tests and the docs in the same change.

Toolchain: Go 1.26 and golangci-lint 2.x, pinned in `mise.toml` and CI.

## Add or fix a broker

Entries live in `data/brokers.yaml` (and the smaller `data/brokers-verified.yaml`). Fields are in [architecture.md](architecture.md#broker).

1. Find the entry, or confirm it's new: `grep -n 'id: <id>' data/brokers.yaml`, `go run ./cmd/delistd brokers list --search <name>`.
2. Verify the channel yourself: fetch the broker's privacy page or registry entry and record the date and source in `notes:` (`notes: '<summary> (YYYY-MM-DD): <source>'`). A channel with no dated verification is unconfirmed.
3. Edit the entry, or use `go run ./cmd/delistd brokers add` for a new one (it writes `./data/brokers.yaml` in a checkout).
   - Email route: `email: privacy@example.com`.
   - Form-only: `email: ""` plus `opt_out_url:`. `send` skips it; it appears as a task.
   - One-country holder: add `countries: [XX]` (upper-case ISO code) only where the broker's own reply, policy or registry entry says so, and say where in `notes:`. Unscoped single-country bureaus get a request from every profile and complain.
   - `language: <iso639-1>` only if a `gdpr.<lang>` letter exists.
   - Category: one of `people-search`, `marketing`, `background-check`, `financial-b2b`, `data-intermediary`, `device-id-only`, `requires-id`, `ai-provider` (AI companies, opt-in through `options.ai_providers`; ChooseLetter sends them the English `ai-provider` letter, not the profile's). `financial-b2b` is credit reference, fraud prevention, identity verification and B2B data (users can exclude it via `options.excluded_categories`); put a bureau's marketing route in a separate `marketing` entry and say in `notes` what a request can achieve.
4. Put the file in canonical form, then validate:
   ```bash
   go test ./internal/broker -run TestEmbeddedListsCanonical -update
   go run ./cmd/delistd validate-brokers
   go test ./internal/broker
   ```
   `TestEmbeddedListsCanonical` fails until the YAML matches what `yaml.Marshal` writes. `TestEmbeddedBrokerDataValid` and `TestEmbeddedVerifiedDataValid` run the structure checks (ids unique, regions, emails, URLs, entry count).
5. Count claim: `grep -c '^    - id:' data/brokers.yaml`. The public "1,400+" claim must stay true ([auditing.md](auditing.md#the-public-count-claim)).
6. Commit: `fix(brokers): ...` or `chore(brokers): ...`, one entry's worth per commit where practical.

Acting on a broker's reply is the same edit, chosen by reply type: [broker-replies.md](broker-replies.md).

## Add a letter template or an authority

**A US state law** needs only a row in `StateLaws` (`internal/config/statelaw.go`), read from the statute itself, with `Since` if it has not started. `go test ./internal/config ./internal/template` checks and renders it. Then update the state list in the README and [templates.md](templates.md).

A new request letter (for example another country's law). Use an existing one as the model: `cpa` for a US law that needs its own text, `lgpd` for a local-law letter. A letter tied to a broker category rather than to a profile's country (`ai-provider`) is chosen in `email.ChooseLetter` and needs no `requestTemplates` entry or `LocalLaws` row; it still needs the subject, an evidence case and the render/guard tests.

1. Write the letter in `internal/template/templates/<name>.tmpl` with the same optional-field blocks as the others (`{{if}}` around optional fields; a local-law letter gets the identity block from `{{template "details" (details . ...labels)}}`, see `detailsBlock` in `internal/template/template.go`). State only what you have verified in the statute; phrase uncertain points as requests, never as law.
2. `internal/template/template.go`: add its subject to `subjects` (a local-law letter takes it from its `LocalLaws` row instead).
3. `internal/web/handlers_settings.go`: add the name to `requestTemplates` (the Settings dropdown).
4. `internal/evidence/evidence.go`: for a local-law letter put the citation in its `LocalLaws` row (see step 6); otherwise add a case to `legalBasisFor` with the citation and the deadline the export should use. Check the later `switch` cases there that group templates by regulator (`ccpa`, `cpa`).
5. A new authority goes in `data/authorities.yaml` (`country`, `code`, `region`, `authority`, `acronym`, `website`, `law` for non-GDPR). `internal/dpa` reads it. Run `go test ./internal/dpa` (add the new `code` to `TestForCountry` if it's a lookup you rely on).
6. A local-law letter for a country (replaces `gdpr` automatically): also one row in `LocalLaws` in `internal/config/locallaw.go` (country, language, name, authority, subject, basis) and a `complaint.<name>.tmpl` in `internal/complaint` ([architecture.md](architecture.md#templates)).
7. User-facing text naming the templates: `config.Options.Template` comment in `internal/config/options.go`, the `init` prompt in `cmd/delistd/cmd_init.go`, `config.example.yaml`, [templates.md](templates.md), [commands.md](commands.md), [configuration.md](configuration.md).
8. Tests: add the name to the loops in `internal/template/smoke_test.go` and `errors_test.go`, add a render test beside `cpa_test.go`, an evidence case in `internal/evidence/evidence_test.go`, an options case in `internal/config/options_test.go`, and a settings case in `internal/web/handlers_settings_test.go`.
9. The Settings page changed, so refresh the web snapshot and i18n keys (next recipe).
   ```bash
   go test ./internal/template ./internal/evidence ./internal/config ./internal/dpa ./internal/complaint ./internal/web
   ```

The wording of letters is outside the stability promise ([stability.md](stability.md)), but a letter that cites the wrong law does harm; a legal reviewer should read a new one. Translated `gdpr.<lang>` letters: [architecture.md](architecture.md#templates).

## Add or change web UI text, or a language

The UI is English in the templates and translated afterwards from `internal/i18n/catalogs/<lang>.json` ([architecture.md](architecture.md#web-ui-languages)).

1. Change the text in the template under `internal/web/templates/`. Give the template one whole sentence; don't assemble sentences from pieces in Go or JS. Text built by JavaScript goes in `<template id="js-strings">` with `{}` placeholders.
2. Regenerate the key list:
   ```bash
   go test ./internal/web -run TestUpdateI18nKeys -update-i18n-keys
   ```
   This rewrites `internal/i18n/catalogs/keys.json`.
3. Translate each new key into every catalog (34 languages besides English, 35 with English: the files in `internal/i18n/catalogs/`, named in `i18n.Names`). Keep the placeholders (`{}`) and any markup identical to the English key. They are AI drafts without native review; say so in the PR if you machine-translate.
4. Check: `go test ./internal/i18n` (`TestCatalogsComplete` lists every missing or malformed entry) and `go test ./internal/web -run TestKeysCoverTemplateText`.
5. The rendered pages are pinned by a snapshot. If the diff is the change you meant:
   ```bash
   go test ./internal/web -run TestPagesMatchSnapshot -update-snapshots
   ```
   It rewrites `internal/web/testdata/pages_snapshot.json.gz`; review the diff in the test output, not the binary.
6. Styling: no inline styles, no new CSS toolchain. A class used in a template needs a rule and vice versa: `go test ./internal/web -run 'TestStylesheetClasses|TestTemplateUtility'` ([architecture.md](architecture.md#web-ui-static-assets)).
7. Accessibility: `scripts/a11y/run.sh` builds the app on fictional data and runs axe-core (needs Go, Node and Chrome; pass the Chrome path as an argument if it isn't on `PATH`). Add a new page to its URL list.
8. Layout: `scripts/a11y/overflow.sh [chrome]` loads the app's pages (one and two profiles, and the setup wizard) in all 35 languages at nine widths from 320 to 1280 px and fails on sideways page scroll, text clipped by an `overflow: hidden` box, a button label wider than its button, and an unisolated `{{.Token}}` on a right-to-left page. Allow-list (in the header of `scripts/a11y/overflow.mjs`): an ellipsized element that carries a `title`. A long translated label should wrap or ellipsize in CSS, not be shortened. Add a new page to its URL list too.
9. Browser tests (`internal/browser`, `internal/mcpserver`) use Chrome or Chromium. They look for one on `PATH`, in `/Applications`, then in a Playwright download (`npx playwright install chromium`); set `DELISTD_TEST_CHROME=/path/to/chrome` to pick another, otherwise they skip. CI requires it.

A new language also needs an entry in `i18n.Names` and `docs/languages.md`.

## Act on a broker reply

Classify the reply, then make the matching `data/brokers.yaml` edit (or none). The reply types, the exact edit for each, the dated-note format and the count floor are in [broker-replies.md](broker-replies.md). Then run steps 4 and 5 of "Add or fix a broker", and commit as `fix(brokers):`. A reply the classifier got wrong is a classifier bug: add the text to the golden corpus or `classifier_i18n_test.go` and fix the rule ([code-patterns.md](code-patterns.md#reply-classifier)).

## Run the pre-merge checks

What CI runs, in the order it's cheapest to fail:

```bash
gofmt -l cmd internal scripts          # prints nothing when clean
go build ./...
go vet ./...
go test -race ./...
go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@latest run --max-issues-per-linter=0 --max-same-issues=0 ./...
go test -coverprofile=coverage.out ./... && go run ./scripts/covgate -profile coverage.out -base origin/outis
go run golang.org/x/vuln/cmd/govulncheck@latest ./...
```

`go test ./...` without `-race` is what the macOS, Windows and Linux arm64 jobs run. The coverage gate wants at least 92% overall and 80% of the statements you changed ([CONTRIBUTING.md](../CONTRIBUTING.md#commits-and-pull-requests)). More sweeps (staticcheck, deadcode) are in [auditing.md](auditing.md).

## Cut a release

See [outis-release.md](outis-release.md).
