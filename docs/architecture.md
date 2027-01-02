# Architecture

## Tech stack

Go 1.26+ with Cobra for the commands, SMTP for sending (`internal/email`; SendGrid and Resend were removed, see [auditing.md](auditing.md#dead-code)), SQLite for history (`modernc.org/sqlite`, pure Go), YAML config (`gopkg.in/yaml.v3`), chromedp for the browser the MCP server drives, the official Go MCP SDK over STDIO for `outis mcp`, and chi + html/template + HTMX for the web UI.

## Project structure

```
cmd/outis/       main.go wires the root command; one file per command; auto.go, send.go and inbox.go are the automatic cycle
internal/
  actions/         what the web pages and the assistant tools share: the broker list with its history, which
                   letter goes out, the send job, the mail lock (no HTTP, no MCP)
  broker/          Broker struct, YAML loading, filtering, add/remove
  browser/         chromedp: the assistant's form sessions, CAPTCHA detection, confirmation links, the MCP
                   automation session, and the broker-domain allowlist (domain.go)
  config/          config.go (schema, Load/Save, validation), profiles.go, mail.go (email,
                   inbox, SMTP), providers.go (mail presets), secret.go (password encryption)
  email/           SMTP sender; removal.go renders + sends + builds the history record;
                   batch.go runs a list of them (used by automatic cycles and the web job)
  history/         SQLite: requests, replies, tasks, pipeline status, per-profile scoping
  inbox/           IMAP scan + reply classification (rules.go, classify.go, response.go)
  aireply/         AI replies: hides details, asks Claude, checks the answer (decide.go), sends approved letters (run.go)
  evidence/        the export report (requests, replies, deadlines, authority)
  i18n/            web UI translation: rendered HTML is translated against per-language catalogs (catalogs/<lang>.json)
  social/          the account deletion checklist: embedded social.yaml, country scoping, draft.go for the email composer
  accountmail/     account deletion emails: compose, send, 25-day cooldown, reply matching to the account
  complaint/       Art. 77 complaint letters, one embedded template per language (authority code -> language map in complaint.go)
  schedule/        unattended cycles: shared lock, state file, launchd/systemd install
  mcpserver/       the assistant's tools by area (tools_*.go), the one approval path (approve.go, box.go),
                   batches and their browser sessions
  release/         asks GitHub once a day for the newest version number (the web server runs it; nothing is downloaded)
  env/             environment variables, under the new and the old name
  template/        email template rendering (templates/: gdpr, ukgdpr, ccpa, cpa, generic, gdpr.<lang>, lgpd, lfpdppp, lpdp, popia, appi, pipa, kvkk, fz152, pipl, pdpatw, pdpams, uupdp, pdplvn, pdplsa, pdplae)
  web/             server.go + routes.go; handlers_*.go by resource; pages*.go build page
                   data; templates/ and static/ are embedded
  bounces, country, dpa, datadir, fsutil, reclassify   small helpers
  imaptest, smtptest, testenv                          test-only servers and helpers
data/              brokers.yaml (1,657 entries on 2027-01-01: 1,096 with an email, 561 without, 352 scoped
                   by country; embedded via embed.go), brokers-verified.yaml (344), authorities.yaml (82),
                   social.yaml (account deletion checklist, 1,589 services)
scripts/           brokercheck (checks the broker lists), covgate (CI coverage gate), import-registries, build-release.sh,
                   mcpb.sh (the extension for the Claude desktop app),
                   extension.sh (packs the Firefox plugin), a11y/ (axe scan)
extension/         the Firefox plugin that fills in forms; see its README
docs/              reference docs
```

## CI and releases

`ci.yml` runs on every pull request and every push to `main`: `gofmt`, `go build`, `go vet`, `golangci-lint` (`.golangci.yml`), the tests under the race detector and on macOS, Windows and Linux arm64, coverage (`scripts/covgate`), fuzzing, `govulncheck`, an MCP check and an accessibility scan. A change to only `data/` or `scripts/` skips the other platforms, the fuzzing and the MCP check in a pull request. A push runs everything except macOS and Windows. `broker-audit.yml` checks the broker list weekly, `vulncheck.yml` looks for new advisories, and `proxmox.yml` runs the installer in real containers. For a tag `outis-v*`, `release.yml` checks that those tests passed, builds with `scripts/build-release.sh` and publishes: see [outis-release.md](outis-release.md). `main.version` is set by `-ldflags`; it is `dev` otherwise.

## Key concepts

### MCP automation

`internal/mcpserver` holds the tools, served through the official Go MCP SDK. They
run inside `outis serve`: `cmd/outis/link.go` listens on `claude.sock` beside the
config and gives each connection an `mcpserver.Service` of its own, with its own
lock, batch and browser pages, on the web server's history store and `JobManager`.
It holds `claude.lock` meanwhile; a second Outis on the folder waits for that lock.
`link_pace.go` keeps a chat to 32 open requests.
So a send belongs to Outis and outlives the connection that started it. On closing,
the connections end first, then the web requests, then the sends after the letter in
hand, and the history last. `outis mcp` is `cmd/outis/bridge.go`, which passes lines between the
client and the socket. It repeats the client's opening messages when Outis comes
back, answers from `mcpserver.NewAbsent` while there is none, and never sends a
request twice. Only `--demo` runs the tools in its own process. The client supplies the AI.
Every tool that sends, or that changes something beyond making Outis send or tell
less, goes through `approveAndRun` in `approve.go`. The tool's `plan` works out what
would happen; a person says yes to exactly that, in a box the client shows (when it
can, and the question fits in 3 lines) or on the web UI's Automation page; and only
then the function `plan` returned runs. Approvals are rows in `batch_approvals`:
single use, 15 minutes, bound to a digest of everything shown and of what it depends
on. `send_email` and the browser tools work only inside a batch started that way, and
changing settings ends the batch. Changes that send or tell less are free:
`config.RuleFor` decides, and a setting it doesn't know asks. The Settings card that
says how to connect is `internal/web/handlers_claude.go`; `Server.ClaudeLink` tells it
whether the socket is open.

Browser tools use `internal/browser/automation.go`, retaining Chrome between
calls and referencing controls from fresh snapshots in an isolated JavaScript
world. Destinations are the selected broker's catalog hosts and their `www.`
form, nothing broader; on a form host outside the broker's own domain (and on the
platforms in `sharedPlatforms`) page loads also stay on the catalog entry's form
(`pagePin` in `automation.go`: its path, and the query ID or `#/` route that names
it), and a response from a non-public address stops the session. Request interception checks redirects and
form traffic; a cumulative document CSP blocks popups, workers, and out-of-scope
connections. This deliberately limits
compatibility with embedded forms and external dependencies.

`internal/history/automation.go` adds an action journal. An action is claimed
before external work; interrupted submissions remain unknown and cannot be
automatically replayed. Notes, screenshots, and completion use `pending_tasks`,
which gains `actor` (`human` or `mcp:<client>`) and `review_reason`;
`removal_requests` gains `pipeline_actor`. Accepted requests remain awaiting a
response in the pipeline. Email uses `email.SendRemoval` and the existing
profile-scoped limits; inbox replies use the existing classifier with an
explicitly resolved owner. See [mcp.md](mcp.md) for operational limits.

### Broker
`data/brokers.yaml` is compiled into the binary (`data/embed.go`, `//go:embed`).
`broker.Load(override)` resolves it from `--brokers`, then `~/.outis/brokers.yaml`
(written by Settings, Broker List, a conditional download), then the embedded
copy; no implicit `./data` scanning.
Brokers added in the web app go to `~/.outis/brokers.local.yaml`. `withLocal`
(`internal/broker/local.go`) merges `~/.outis/brokers.local.yaml` over the list
and then clears every email listed in `~/.outis/dead-emails.yaml`
(`internal/broker/dead.go`, written by `bounces.Clear`); it also migrates the
whole-entry copies older versions pinned into the local file.

**Update safety.** `broker.Update` (`internal/broker/update.go`) validates the download, then compares it with the copy now in use. `emailsChanged` counts entries whose email, `opt_out_url` or website domains (`Domains`, which links may be opened) changed, plus every id added or removed. If that is more than `MaxEmailChangeShare` (20%) of the current entries it refuses, and Settings shows the refusal: the list decides where personal data is mailed. After a successful write it saves `brokers.stamp`, the hash of the embedded list it was fetched next to (`internal/broker/load.go`); a stamp that cannot be written is an error (the stamp is removed so the file is judged by its age). When the binary is upgraded the stamp no longer matches and the embedded list wins, with a one-line stderr hint, until the next update. A file with no stamp (fetched by an older version) is stale when its mtime is older than the newest `researched` date in the embedded list, else kept.

`data/brokers-verified.yaml` is a second embedded list: a smaller set built from
public registries and authoritative privacy notices, where every entry is a
confirmed data broker with a current first-party privacy email or rights portal.
`serve` and `auto` call
`broker.LoadList(flag, cfg.Options.BrokerFile, cfg.Options.BrokerList)` instead of
`broker.Load`, adding two steps ahead of the `~/.outis` fallback: an
`options.broker_file` path, then the verified list when `options.broker_list`
is `verified`. Everything else stays on the full list. Grow
the verified list with `scripts/import-registries`; see
[auditing.md](auditing.md).

Each broker in `data/brokers.yaml` (top-level key `brokers:`) has:
- `id`: Unique identifier matching `[A-Za-z0-9][A-Za-z0-9._-]*` (`internal/broker/validate.go`); the shipped ids are lowercase and hyphenated (e.g., `spokeo`, `been-verified`). Screenshot file names come from `broker.FileName`: the id lower-cased, with a short hash suffix when it had capitals, so ids differing only by case cannot overwrite each other
- `name`: Display name
- `email`: Privacy/removal contact email (may be empty string; see below)
- `website`: Company website (optional)
- `opt_out_url`: Direct opt-out link (optional)
- `region`: `us`, `eu`, or `global`. It says whose data the broker holds, not where it is incorporated: a `us` entry can hold EU and UK people (Acxiom, LiveRamp, B2B contact databases), so tag by the dataset and use `countries` for single-market bureaus. `options.regions` keeps brokers whose region is listed plus every `global` one; listing `global` in `regions` matches every broker, so `[eu, global]` filters nothing (use `[eu]`). Empty means all
- `category`: `people-search`, `marketing`, `background-check`, `financial-b2b`, `data-intermediary`, `ai-provider` (an AI company holding your account, chat and training data; always gets the English `ai-provider` letter), `device-id-only` (knows people by cookie, device or hashed IDs and does not say it stores names or email addresses, so a name-and-email request has nothing to match; never has an email and is left out of default lists), or `requires-id` (won't act on a request without a government-issued ID document or similar heavyweight identity verification; this tool won't supply one on your behalf). `financial-b2b` covers credit reference agencies, fraud-prevention databases, identity verification and B2B company data. Erasure there is usually refused (legal basis, fraud prevention), so a request mostly yields access or correction; a bureau's marketing side belongs in its own `marketing` entry. Users can skip the category with `options.excluded_categories`
- `countries`: Optional list of upper-case ISO 3166-1 alpha-2 codes (e.g. `[DE]`). When set, the selection in automatic cycles, the web UI and the MCP server only includes the broker for profiles whose `country` is one of them. An empty or unrecognised profile country never hides a broker. The web list marks scoped brokers and says how many are hidden. For brokers that only hold one market's data and ask not to be sent requests from elsewhere.
- `language`: Optional lower-case ISO 639-1 code (e.g. `de`) of the language the broker works in. `gdpr` requests to it go out in that language when a `gdpr.<code>` template exists, otherwise in English. Set it from the broker's own country and site, not from the profile; the template test fails if a tagged code has no template.
- `takes_ad_id`: Optional. `true` when the `opt_out_url` form has a field for a phone's advertising ID. The Forms page lists such a `device-id-only` broker and shows the saved ID to copy. Set it only after reading the form. Older versions ignore it.
- `search_url`: Optional https template for the broker's own name-search page, used only for the "still listed?" check. Placeholders `{first}` `{last}` `{city}` `{state}` `{country}`, each path-escaped (query-escaped after a `?`). The host must be the broker's website domain or a subdomain; no credentials; unknown placeholders are a validation error, and the loader drops an invalid one. Add it only for a pattern read on the broker's own public pages, and record the page and date in `sources` and `researched`. A value left empty in the profile makes the link fall back to the website. Outis never fetches it; the person opens it in their own browser. Older 3.x loaders ignore the field.
- `notes`: Free-text, optional, used to record why an entry looks unusual (e.g. "use the form, not email")

**Brokers with `email: ""`** can't be written to at all; they only take requests through a web form/DSR portal, or the address bounced and was cleared after a bounce. The Forms page opens their forms.

### Templates
Built-in email templates (`internal/template/templates/`):
- **GDPR**: Invokes EU Article 17 "Right to Erasure", the correct default for EU users
- **CCPA**: Invokes California Consumer Privacy Act
- **CPA**: Invokes Colorado Privacy Act (C.R.S. § 6-1-1301 et seq.) and the Colorado Attorney General's rules (4 CCR 904-3); the evidence report names the Colorado Attorney General as the authority for a Colorado profile or a `cpa` request
- **Generic**: General privacy request referencing multiple laws

Counts: 25 base letters (`gdpr`, `ukgdpr`, `ccpa`, `cpa`, `generic`, `lgpd`, `lfpdppp`, `lpdp`, `popia`, `appi`, `pipa`, `kvkk`, `fz152`, `pipl`, `pdpatw`, `pdpams`, `uupdp`, `pdplvn`, `pdplsa`, `pdplae`, `pdpleg`, `pdpasg`, `pdpohk`, `privacyau`, `ai-provider`), 23 `gdpr.<lang>` translations, 4 follow-up letters (`gdpr-followup`, `ukgdpr-followup`, `kvkk-followup`, `privacyau-followup`) with 23 `gdpr-followup.<lang>` translations, `custom`, and 39 complaint letters (24 languages plus 15 local-law). [templates.md](templates.md) is the user-facing overview.

**US state letters.** `config.StateLaws` in `internal/config/statelaw.go` has one row per state law: citations, deadline, start date and what the right covers. `us-state.tmpl` is filled from that row; `ccpa`, `cpa`, `tdpsa` and `us-nv` have their own text. `RequestTemplate` picks the letter, and the subject, the evidence citation and the deadlines read the same row. A law is never cited before its `Since` day.

**Local-law letters.** `ukgdpr`, `lgpd`, `lfpdppp`, `lpdp`, `popia`, `appi`, `pipa`, `kvkk`, `fz152`, `pipl`, `pdpatw`, `pdpams`, `uupdp`, `pdplvn`, `pdplsa`, `pdplae`, `pdpleg`, `pdpasg`, `pdpohk` and `privacyau` are written for the United Kingdom, Brazil, Mexico, Argentina, South Africa, Japan, South Korea, Turkey, Russia, mainland China, Taiwan, Malaysia, Indonesia, Vietnam, Saudi Arabia, the United Arab Emirates, Egypt, Singapore, Hong Kong and Australia (each its own text, not a GDPR translation; `ukgdpr` and `privacyau` are English, dates as "2 January 2006"; a GB complaint already uses the UK GDPR complaint letter, so its `Authority` is empty). `config.RequestTemplate(profile)` turns the default `gdpr` into the profile country's letter unless `options.no_local_law`; every send, draft and manual path calls it, and history records the resolved name. `internal/complaint` finds the authority from the template a request used (`Authority` in `config.LocalLaws`; `complaint.<template>.tmpl`). To add a country: write both letters from a verified reading of the law, add one row to `LocalLaws` in `internal/config/locallaw.go` (country, letter language, display name, subject, deadline citation, and the complaint authority; leave the authority empty, and skip the complaint letter, where none is confirmed: Taiwan, Indonesia). `BuiltinTemplates`, the subject, the web notice and the evidence citation all read that row. Unverified legal points are phrased as requests, never as law.

**Follow-up letters.** `gdpr-followup[.<lang>]`, `ukgdpr-followup`, `privacyau-followup` (English, the complaint to the company that Privacy Act s 40(1A) asks for before the OAIC; 30 days to answer; `complaint.NewData` cites it) and `kvkk-followup` (Turkish, 7 days to answer, ID number and nationality printed only when the profile has `national_id` and `nationality`, postal address when it has one) are not selectable as `options.template`. `email.ChooseLetter` is the single place that swaps one in for the configured letter (every send, preview, draft and manual path calls it): it needs `options.followup`, `history.Store.FollowUpOriginal` (latest request sent, not a follow-up, stage email_sent/awaiting_response, no stored reply since) and `evidence.DeadlineFor` past; for `kvkk` also no later than day 53 after the original (`kvkkFollowUpMaxAge`: the art. 14 complaint window closes at day 60 and the follow-up gives 7 days, so later sends are a plain `kvkk` request). `Engine.RenderFollowUp` takes the original request's date (`EmailData.OriginalDate`); history records `gdpr-followup.de`, and `history.IsFollowUp`, `evidence.baseTemplate` and `complaint.localLaw` all treat the `-followup` suffix as "the original's law". Follow-ups are excluded from the evidence deadline anchor. To add a language, add `gdpr-followup.<lang>.tmpl` next to the `gdpr.<lang>` one (`TestLocalizedFollowUp` checks the pair).

**Localized GDPR letters.** `gdpr.<lang>.tmpl` (bg, cs, da, de, el, es, et, fi, fr, hr, hu, is, it, lt, lv, nl, no, pl, pt, ro, sk, sl, sv) are translations of `gdpr.tmpl` with the same optional fields and a line inviting a reply in that language or English. `Engine.Render("gdpr", ...)` swaps one in when `broker.language` matches, uses an ISO date and the country name in that language, and history records the template actually used (`gdpr.de`; `template.ResolveName` for the manual paths), so evidence reconstruction shows the language that was sent. A plain `gdpr` record is rebuilt in English (it predates localization). `ccpa`, `generic` and custom templates are never localized. To add a language: write `gdpr.<lang>.tmpl` (keep the field blocks identical to English), add its subject to `subjects` in `internal/template/template.go`, then tag brokers with `language: <lang>`. The translations were drafted without native review; fix wording in the template, it is not covered by [stability.md](stability.md).

### Web UI languages
The UI is written in English and translated at response time, so templates and snapshots stay English. `translate` middleware (`internal/web/lang.go`) picks the language (`outis_lang` cookie, else `Accept-Language`, else English), buffers HTML responses and passes them through `i18n.Translate`, which walks the HTML tokens and swaps text nodes and `title`/`placeholder`/`aria-label`/`alt`/button values for the catalog entry whose key is the English text (whitespace-collapsed; dates, numbers, emails and URLs become `{}` so "Showing 1–4 of 4" is one entry). `script`, `style`, `code`, `pre`, `textarea` and `translate="no"` are skipped; country names come from the CLDR display names, not the catalogs; English dates are rewritten per language (`dates.go`). Text assembled by JavaScript lives in `<template id="js-strings">` in `layout.html` and is read through `t()` in `app.js`. The footer picker posts to `/api/lang`. 35 languages (English plus 34 catalogs, listed in [languages.md](languages.md)): `internal/i18n/catalogs/<lang>.json`; a string missing from a catalog just shows in English. After changing UI text run `go test ./internal/web -run TestUpdateI18nKeys -update-i18n-keys` to refresh `catalogs/keys.json`, then translate the new keys into every catalog (`TestCatalogsComplete` fails until you do). Handler error text sent as plain text, and JSON messages shown by scripts, stay English.

### Web UI static assets
`internal/web/static/` (embedded via `//go:embed static/*`) holds:
- `js/htmx.min.js`: vendored as-is.
- `css/tokens.css`: design tokens for both themes: colour and elevation, the type scale
  (`--fs-*`, in rem) and the corner radii (`--radius-*`). The only place raw colour values
  and font sizes are named. Linked first in `layout.html`.
- `css/app.css`: the component classes (`.btn`, `.card`, `.badge`, `.nav-link`, ...), the
  status tints (`.tint-*`, `.bg-*`, `.border-*`) and the page layouts, written against the tokens.
- `css/utilities.css`: a small, hand-written reset plus the layout / spacing / sizing /
  flex / grid utilities the templates use (`.p-4`, `.flex`, `.gap-2`, ...). There is no
  Tailwind or any other CSS toolchain: add a rule by hand when a template needs one, and
  size it from the scale in `tokens.css`. No inline `style=` attributes: name a class.

`css_utilities_test.go` keeps the three in step: it fails on a utility class a template
uses without a rule, and on a rule nothing uses. `utilities.css` is linked *after*
`app.css` on purpose: same-specificity rules are decided by source order, and a utility
like `.w-auto` has to win over a component class like `.input { width: 100% }`.


### The Firefox plugin
`extension/` fills in the forms of the Forms page. Outis has no API for it: a company's sheet (`form-sheet.html`) carries what it needs, and it records through the sheet's own "I sent it".

- **The sheet, format 1**: `#outis-form` with `data-format`, `data-broker`, `data-company`, `data-profile`, `data-person`, `data-url`, `data-expected`, `data-sent` and `data-standing` (what settled the company, empty while the form is still to do); the hidden button `#outis-fill`, which the plugin shows and names after what it will do; `data-field` (and `data-code` for the country) on the details; the form `#outis-sent`. `<meta name="outis">` in `layout.html` says that a page is Outis. Raise the format number, here and in `outis-page.js` and `background.js`, when an older plugin would misread the sheet.
- **The Forms page**: `#plugin-note` says where to get the plugin and how to connect it. A connected plugin hides it.
- **Where it may fill in**: `expectedPlaces` (`internal/web/formplugin.go`) works it out and `extension/places.js` applies it. On the company's own domain that is the whole site, anywhere else only that one form.
- **Filling in by itself** (`fillAlone` in `background.js`): on exactly while Firefox gives the plugin access to all sites, so nothing else stores the setting. It acts only in the tab the sheet opened (`form.tab`), within a minute, on a page `outisPlace` accepts, and once (`filled`, `tried`). Any other page of a form gets a "!" on the toolbar button.
- **Never on the sheet's list**: advertising IDs have no `data-field`, so the plugin never gets them.
- **Sensitive fields**: `fields.js` has its own copy of the rule in `internal/browser/automation.go`; a test holds the two together.
- **Tests**: `internal/browser/extension_test.go` runs the plugin's scripts in the test Chrome, with a stand-in for Firefox (`testdata/plugin-browser.js`), on the made-up forms in `internal/mcpserver/demoforms/`. The sheet's side is in `internal/web/formplugin_test.go`.

### Authorities
`data/authorities.yaml` (82 entries, `internal/dpa`): 30 EU/EEA supervisory authorities, the UK Information Commission (ICO), 26 North America entries (FTC, one for each of the 23 states in `config.StateLaws`, other states, Canada) and 25 elsewhere. `dpa.ForCountry` accepts an ISO code or a country name; `evidence.Build` and `complaint` use it.

### Account deletion checklist
`data/social.yaml` is embedded and read by `internal/social` (1,589 services in 13 categories; 865 carry `countries:`; `popular` / `popular_in` choose the default view; 10 carry a verified `email:` route). `social.Partition(country)` puts a profile's services first and the rest after, never hiding any. The marks ("have", "deleted"), logins, sent emails and matched replies live in `history.db` per profile. `internal/accountmail` composes and sends the optional deletion email: off unless `social.email: true`, only for an account marked "have", recipient fixed from the checklist, 25-day cooldown per service, counted in the same rolling `daily_send_limit` as broker emails (so profiles sharing one SMTP account share it), never sent by an automatic cycle. Replies are matched by `In-Reply-To`/`References`, then address, then domain; a domain-only match is kept only if it reads like a reply. `inbox.account_replies` (`folder`, `read`, `label`, `leave`) decides what a scan does with them. See [account-checklist.md](account-checklist.md).

### Reply handling
The inbox scan (`internal/inbox/scan.go`) picks out broker mail and calls `RecordReplyForProfile`. The owner comes from `history.ResolveProfileForReply` (the `Message-ID` a reply quotes, else the last profile that emailed that broker). Before a verdict is stored, `markUnverified` (`internal/inbox/verify.go`) checks `Authentication-Results` and whether the reply quotes a recorded `Message-ID`. The header counts only when `trustedAuthResults` accepts its authserv-id: the inbox host's own registrable domain, a known provider for that host, or `inbox.auth_server_id`. Only the topmost header is read, because a sender can supply the ones below it; iCloud writes one header per check, so `receiverAuthResults` reads down to the SPF header and accepts the block only when DMARC, DKIM (one or more) and SPF are all there in that order, with BIMI and ARC optional above them. Then `dmarc=pass` passes, or `dkim=pass` whose `header.d` (`header.i` only when there is no `header.d`) equals the From domain or a parent of it (DMARC relaxed alignment). A success or no-data reply failing both tests is stored `needs_review` and `unverified` with confidence capped at 0.5 and changes no status. "Mark Reviewed" (`MarkBrokerResponseReviewed`) clears the flags, sets `reviewed` and applies the status for a success or no-data reply; a reviewed reply is not re-flagged by a rescan or Reclassify. `internal/bounces` applies the same test, also counts a bounce as verified when it quotes a `Message-ID` we sent, and reports an `Unverified` kind that is cleared only if the person ticks it.

IMAP timeouts (`internal/inbox/monitor.go`): 30 seconds to dial, TLS and read the greeting, 60 seconds per command, 5 minutes per FETCH batch and 5 minutes per inbox scan (`Watch` lifts the command limit for IDLE). When the context ends the connection is closed.

### Confirmation links
Opening one is a plain HTTPS request, not Chrome: `browser.ConfirmationHandler.Confirm` does the check, the click and the verdict for `internal/web/handlers_confirm.go` (one reply's link, or all waiting ones, a second apart). Links come from email, so only `https` pages on the broker's own domains are opened, with at most 10 redirects and a check on every hop. A page that says it worked moves the request to `link_opened`: the company has its confirmation, and its answer is still to come. Only a reply makes a request `confirmed`.

### Send flow
1. Load `~/.outis/config.yaml` and resolve the active profile ([multi-profile.md](multi-profile.md)).
2. Load the broker list, then narrow it by region, category, exclusions and the profile's country (`broker.Select`, `broker.ForCountry`).
3. Keep the brokers that are due (`history.MatchesFilter`, shared with the web Brokers page) and order them never-sent first, then oldest send (`history.SortBySendPriority`).
4. Cap the list at `options.daily_send_limit` per rolling 24h, counting sends from every profile that shares the SMTP account (`Config.MailboxProfileIDs`).
5. `email.Batch` renders each email, sends it over SMTP, stores the result in SQLite tagged with the profile, paces the sends, and stops after three authentication failures in a row. Automatic cycles and the web "Send all" job both run on it.

Brokers still inside their resend wait are skipped, per profile. The wait follows the latest request's pipeline stage (`history.MatchesFilter`): 31 days (`AwaitingWait`) when awaiting a reply or rejected, 180 days (`ConfirmedRecheck`, or `options.resend_after_days`) once `confirmed`, `no_data_held`, `form_filled` or `link_opened`, and the 25-day `ResendCooldown` after a bounce. `ResendCooldown` itself still guards the paths with no pipeline to consult: account mail, the unrecorded-send journal, batch and MCP sends.
