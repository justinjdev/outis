# Firefox Form Plugin Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A Firefox plugin that fills in a data broker's opt-out form with one press, from the open Outis page, and leaves checking and sending to the person.

**Architecture:** The company's sheet in Outis carries the details and the expected form addresses as `data-*` attributes. A content script on the sheet hands them to the plugin's background script, which opens the form and remembers them for that tab. The toolbar panel puts one script into the form page, when pressed, to fill it in. Recording goes through the sheet's own "I sent it" form.

**Tech Stack:** Go 1.26 and its templates; plain JavaScript, WebExtensions Manifest V3, Firefox 140 or later; chromedp for the tests, already in use.

**Spec:** `docs/superpowers/specs/2027-01-01-form-plugin-design.md`

## Global Constraints

- No new dependency and no build step. What is in `extension/` is what Mozilla signs.
- The plugin never presses a form's send button, ticks a box, chooses a request type, or touches a CAPTCHA.
- Never filled in and never offered: passwords, one-time codes, ID and Social Security numbers, card numbers, file uploads.
- Date of birth only after its own click, even if required. An advertising ID never reaches the plugin.
- Permissions: `activeTab`, `scripting`, `storage`, `alarms`, and the one host of the person's Outis. Nothing else, no network calls of its own, no statistics.
- Details live in `browser.storage.session` only, for at most 60 minutes. `browser.storage.local` holds only the address of Outis.
- HTTPS forms only, except when Outis and the form are both on loopback.
- No test opens a real company's page. Use the local demo and made-up people. Never read a real `config.yaml` or `history.db`.
- New Outis text is English only (`translate="no" lang="en"`). No em-dashes. Conventional Commits with a scope, no trailers.
- Build on the latest `origin/outis`, on a new branch. Run tests with `nice` and `-p 2`. Don't push or merge without the user's OK.

## Review Focus

1. A box titled "Authorized agent" holds fields labelled just "First name" and "Email": they stay empty (Task 4).
2. The page has a contact form as well as the opt-out form: only one form is filled in, the one with the most recognized fields (Task 4).
3. A phone saved as `+1 512 555 0100` meets a field that takes 10 characters: it gets `5125550100` (Task 4).
4. The site replaces the form with "thank you" without loading a new page: the next press fills in nothing (Task 6).
5. The Outis login ran out while the form was open: the panel says it isn't recorded and keeps the details (Task 6).

## Files

| File | Holds |
|---|---|
| `internal/web/formplugin.go` | Expected addresses and the person a sheet is for |
| `internal/mcpserver/demo_forms.go`, `internal/mcpserver/demoforms/*.html` | Extra local test forms |
| `extension/manifest.json` | Permissions, plugin ID, version |
| `extension/fields.js` | Recognizing and filling in fields |
| `extension/places.js` | Is this page the expected one? |
| `extension/background.js` | Connection, which tab belongs to which form, forgetting |
| `extension/outis-page.js` | Runs on Outis: hands over, records |
| `extension/panel.html`, `panel.css`, `panel.js` | The toolbar panel |
| `internal/browser/extension_test.go` | Runs the plugin's scripts in the test Chrome |
| `scripts/extension.sh` | Packs the file to sign |
| `extension/updates.json` | The list Firefox checks for updates |

---

### Task 1: Try the open questions in Firefox

Throwaway code in the session's scratchpad, not in the repository. Needs a person for the clicks: load it in `about:debugging`, "Load Temporary Add-on".

- [ ] **Step 1: Build a plugin of one popup and one background script** that (a) calls `browser.permissions.request({origins: ["http://127.0.0.1/*"]})` straight from a popup button, and logs `permissions.onAdded` in the background; (b) registers a content script for that host with `scripting.registerContentScripts`; (c) opens a tab with `tabs.create` and logs `openerTabId` in `tabs.onCreated` when that page opens another tab through a link with `target="_blank"`, with and without `rel="noopener"`.
- [ ] **Step 2: Run it against `outis mcp --demo`** and the command it prints, then against the same with `serve --https` added.
- [ ] **Step 3: Write the answers into the spec**, under "First, try four things in Firefox".

| Question | If yes | If no |
|---|---|---|
| Does the permission question work from the panel? | Keep Task 5 as written | Connecting opens `extension/connect.html` in a tab with the same button |
| Does handing over work with the self-made certificate? | Nothing changes | Stop and ask the user |
| Is `openerTabId` set without the `tabs` permission? | Keep Task 5 as written | Drop child tabs from Task 5, and say so in the panel's "nothing" text |
| Does the registered script survive a Firefox restart? | Nothing changes | Nothing changes: Task 5 registers it at every start |

The fourth question of the spec, installing from GitHub, waits for Task 8.

- [ ] **Step 4: Commit** `docs(forms): record what Firefox allows the form plugin`

---

### Task 2: The sheet carries what the plugin needs

**Files:**
- Create: `internal/web/formplugin.go`, `internal/web/formplugin_test.go`
- Modify: `internal/web/handlers_forms.go` (`formTarget`, `formDetail`, `formDetails`, `handleFormSheet`), `internal/web/templates/form-sheet.html`, `internal/web/templates/layout.html`
- Refresh: `internal/web/testdata/pages_snapshot.json.gz`

**Interfaces, produced:**

```go
// formPlace is an address where a company's form may be filled in at once.
type formPlace struct {
	Origin string            `json:"origin"`          // scheme, host and port
	Path   string            `json:"path,omitempty"`  // this path or below; "" is any
	Query  map[string]string `json:"query,omitempty"` // must all be there
	Route  string            `json:"route,omitempty"` // a "#/..." route, this one or below
}
func expectedPlaces(b broker.Broker) []formPlace
func (s *Server) formProfile(w http.ResponseWriter, r *http.Request) (config.NamedProfile, bool)
```

`formDetail` becomes `struct{ Label, Value, Field, Code string }`. Markup, format 1:

```html
<meta name="outis" content="1">  <!-- layout.html, every page -->

<div id="outis-form" hidden data-format="1" data-broker="spokeo" data-company="Spokeo"
     data-profile="default" data-person="Jane Sample" data-url="https://..."
     data-expected='[{"origin":"https://www.spokeo.com"}]' data-sent="false"></div>
<button type="button" id="outis-fill" class="btn btn-primary" hidden>Open and fill</button>
<button type="button" class="... copy-field ..." data-value="Jane" data-field="first_name">
<form id="outis-sent" method="POST" action="/forms/spokeo/sent">
  <input type="hidden" name="profile" value="default">
```

`data-field` is one of `full_name first_name middle_name last_name email other_email address city state zip_code country phone date_of_birth`. Country also has `data-code` with the two-letter code. An advertising ID gets no `data-field`.

- [ ] **Step 1: Write the failing tests**

```go
func TestExpectedPlaces(t *testing.T) {
	for _, c := range []struct{ site, form, want string }{
		{"https://www.acme.example/", "https://www.acme.example/optout", `[{"origin":"https://acme.example"},{"origin":"https://www.acme.example"}]`},
		{"https://acme.example", "https://privacy.acme.example/f", `[{"origin":"https://acme.example"},{"origin":"https://www.acme.example"},{"origin":"https://privacy.acme.example"},{"origin":"https://www.privacy.acme.example"}]`},
		{"https://acme.example", "https://docs.google.com/forms/d/e/ID1/viewform", `[{"origin":"https://docs.google.com","path":"/forms/d/e/ID1/viewform"}]`},
		{"https://acme.example", "https://portal.example/dsar/form?formid=1&orgid=2", `[{"origin":"https://portal.example","path":"/dsar/form","query":{"formid":"1","orgid":"2"}}]`},
		{"https://acme.example", "https://portal.example/#/form/A1", `[{"origin":"https://portal.example","path":"/","route":"/form/A1"}]`},
		{"", "https://acme.example/form", `[{"origin":"https://acme.example","path":"/form"}]`},
		{"http://127.0.0.1:9", "http://127.0.0.1:9/form", `[{"origin":"http://127.0.0.1:9"}]`},
		{"https://acme.example", "http://acme.example/form", `null`},
	} {
		got, _ := json.Marshal(expectedPlaces(broker.Broker{Website: c.site, OptOutURL: c.form}))
		if string(got) != c.want {
			t.Errorf("%s\n got %s\nwant %s", c.form, got, c.want)
		}
	}
}
```

Plus, on `formsServer` with a second profile `sam` (first name Sam):

| Test | Asserts |
|---|---|
| `TestNoListedFormExpectsAnothersPage` | For every A in `broker.BuiltIn()` whose form is off its own domain, and every B with another website domain and another form address (ignoring `#...` and a closing `/`, because some companies share one page), A's places don't accept B's address, by the matching rule in the struct comments. A count on 2027-01-01 over 197 such forms found no clash |
| `TestSheetCarriesTheHandover` | `/forms/spokeo` has the attributes above, `data-field="first_name"`, and `data-field="country" data-code="US"`; `id="outis-fill"` is there |
| `TestSheetKeepsAdvertisingIDsFromThePlugin` | On a `TakesAdID` company outside `device-id-only`, the ID's button has no `data-field`. On a `device-id-only` one there is no `outis-form` and no `outis-fill` |
| `TestUnencryptedFormHasNoFillButton` | With an `http://acme.example/form` address: no `outis-fill`, the plain link stays |
| `TestSheetIsForTheNamedPerson` | `GET /forms/spokeo?profile=sam` shows Sam and `data-profile="sam"`, sets no cookie; `?profile=nobody` is 400 |
| `TestSentFormIsRecordedForTheSheetsPerson` | `POST /forms/spokeo/sent` with body `profile=sam` while the cookie names `default` stores one record under `sam`, none under `default`; `profile=nobody` is 400 and stores nothing |

- [ ] **Step 2: Run** `nice go test -p 2 ./internal/web -run 'Places|ListedForm|Sheet|FillButton|SentForm'`. Expected: FAIL to compile, `undefined: expectedPlaces`.
- [ ] **Step 3: Implement.** The form is on the company's own domain when its host, without `www.`, equals `b.Domain()` or ends in `"." + b.Domain()`. Loopback `http` gives its exact origin only; any other `http` gives nil. `formProfile` reads `r.FormValue("profile")` after `limitFormBody`; empty means `activeProfile`, unknown answers 400 "No such person". `formTarget` uses it in place of `activeProfile`. Don't add `profile` to `returnQueryKeys`: switching person would then be undone by the address. The sheet names the person under the title when the config has more than one profile.
- [ ] **Step 4: Run** the same command, then `nice go test -p 2 ./internal/web -run TestPagesMatchSnapshot -update-snapshots` and read the diff: only the sheet and the `<meta>` line. Then `nice go test -p 2 ./internal/web`. Expected: ok.
- [ ] **Step 5: Commit** `feat(web): record a sent form for the person its sheet was opened for`

---

### Task 3: Local forms to try it on

**Files:**
- Create: `internal/mcpserver/demo_forms.go`, `internal/mcpserver/demoforms/*.html`, `internal/mcpserver/demo_forms_test.go`
- Modify: `internal/mcpserver/demo.go`

**Interfaces, produced:** each file is served at `/forms/<name>` and is a company `demo-<name>` with no automation task, so the tools' five demo tasks stay as they are. Names:

`required`, `unmarked`, `hidden`, `others`, `conflict`, `sensitive`, `birth`, `states`, `frame`, `elsewhere`, `steps-two`, `rebuild`, `newsletter`, `two-forms`, `limits`, `in-place`.

Contents follow the spec's test table. The ones it doesn't fix:

| Name | Content |
|---|---|
| `others` | `<fieldset><legend>Authorized agent</legend>` with First name and Email, both required; beside it "Relative's name" and "Link to your listing" |
| `frame` | An `<iframe>` of `required` from the second port |
| `elsewhere` | Only a link, `target="_blank"`, to `required` on the second port |
| `rebuild` | On `input`, a script replaces the First name field with an empty copy |
| `two-forms` | A contact form (Name, Email, Message), then an opt-out form (First name, Last name, Email, State, all required) |
| `limits` | Phone with `maxlength="10"`, State with `maxlength="2"`, First name with `maxlength="2"`, all required |
| `in-place` | Submitting replaces the form with "Your request has been received." and a field "Email me updates", without loading a page |

The demo person gets made-up US details so there is something to fill in: Demo Person, `demo@example.invalid`, 1 Sample Street, Austin, Texas, 78701, `+1 512 555 0100`, born 1990-04-05, and an advertising ID. If an existing demo test relies on Norway, add a second profile `us` with these instead, and keep the first.

- [ ] **Step 1: Write the failing test** `TestDemoFormsAreServedAndListed`: each name answers 200 from both ports, contains "This is a local test", and `demo-<name>` is in the demo's broker file with the first port's address; the demo still has five tasks.
- [ ] **Step 2: Run** `nice go test -p 2 ./internal/mcpserver -run TestDemoForms`. Expected: FAIL.
- [ ] **Step 3: Implement** with `//go:embed demoforms/*.html` and a second loopback listener with the same handler. The pages put `{{other}}` where the second port's origin goes. `cleanup` closes both.
- [ ] **Step 4: Run** `nice go test -p 2 ./internal/mcpserver`. Expected: ok.
- [ ] **Step 5: Commit** `test(mcp): add local opt-out forms with the usual traps`

---

### Task 4: Recognize and fill in fields

**Files:**
- Create: `extension/fields.js`, `internal/browser/extension_test.go`

**Interfaces, produced:** a classic script, no imports, that sets one global:

```js
// details: [{field, label, value, code?}]
// only: null for the one-press fill, or field names the person clicked
// returns Promise<{
//   filled:  [{field, label}],          // what the page really holds afterwards
//   offered: [{field, label}],          // recognized, optional or date of birth
//   left:    [{label, reason}],         // reason: unclear | other | choice | yours | has-value |
//                                       //         too-long | advertising-id | not-in-outis | did-not-stick
//   frames:  number                     // visible frames it can't look into
// }>
globalThis.outisFill = async (doc, details, only = null) => { ... }
```

The result never contains a value. `yours` is for the sensitive fields.

**Rules, in this order for each visible, enabled `input`, `select`, `textarea`:**

1. Sensitive, the same test as `observeAutomationJS` plus `autocomplete` starting with `cc-` and labels matching `/\b(ssn|social security|passport|driver'?s? licen[cs]e|national id|id number|card number|cvv)\b/i`: `yours`.
2. Checkbox, radio, and lists other than state and country: `choice`. Buttons, hidden and submit inputs: skipped without a mention.
3. Text for the words is the label, the `legend` of each enclosing `fieldset` and `aria-label` of each enclosing `role="group"`; then, as a second sign, `name`, `id` and `placeholder` with camelCase, `_` and `-` split into words.
4. Words, first match wins within one text:

| Result | Words |
|---|---|
| `advertising-id` | advertising id, ad id, maid, idfa, aaid, gaid, device id |
| `other` | agent, representative, on behalf, relative, spouse, parent, guardian, company, business, employer, organization, organisation, url, link, listing, website, reference, order, case number, request id, message, comment, comments, details, description, subject, captcha, security code, username |
| `email` | email, e mail |
| `phone` | phone, telephone, mobile, cell |
| `date_of_birth` | date of birth, birth date, birthdate, birthday, dob |
| `zip_code` | zip, zip code, zipcode, postal code, postcode |
| `first_name`, `middle_name`, `last_name` | first name, given name, fname; middle name, middle initial; last name, surname, family name, lname |
| `full_name` | full name, your name, name |
| `country`, `state`, `city`, `address` | country; state, province; city, town; address, street |

5. `autocomplete`: `name`, `given-name`, `additional-name`, `family-name`, `email`, `tel`, `tel-national`, `street-address`, `address-line1`, `address-level2` (city), `address-level1` (state), `postal-code`, `country`, `country-name`, `bday`. Type `email` and `tel` count as a sign too.
6. Signs that disagree, or a text naming two or more of address, city, state and ZIP: `unclear`. No sign: `unclear`. `other` and `advertising-id` win over every sign.
7. Visible means: a box of at least 4 by 4 pixels inside the page's scroll area, `checkVisibility({opacityProperty: true, visibilityProperty: true})`, no ancestor with `aria-hidden="true"` or clipped to under 4 pixels, and `tabIndex >= 0`. Anything else is skipped and not reported.
8. A form is skipped as `other` when it has `role="search"`, a password field, or at most two visible fields and the words subscribe, newsletter, sign up, log in or search without opt out, unsubscribe, delete or remove.
9. Of the forms left, only the one with the most recognized fields; on a tie the first. Fields outside any `<form>` count as one form.
10. Filled in on the first press: `full_name`, `first_name`, `last_name`, `email`, and any recognized field that is required. Required means `required`, `aria-required="true"`, `*` or "required" in the label. Never `date_of_birth`.

**Values.** State matches a list, or a field of 2 characters, by code or full name, from a table of the 50 states and DC. Country matches by name, `data-code`, and for `US` also "USA" and "United States of America". Phone is tried as saved, then digits only, then without a leading `1` if 11 digits. A date field gets `1990-04-05`; a text field for it only if its placeholder is `MM/DD/YYYY` or `DD/MM/YYYY`, otherwise `unclear`. What still doesn't fit `maxlength` is `too-long`. Set values through the prototype's setter, as `actAutomationJS` does, then send `input`, `change` and `blur`. After 300 ms read each field again: a changed or removed one is `did-not-stick`.

Same-origin frames are searched like the page. Others are counted in `frames`.

- [ ] **Step 1: Write the failing test**, in package `browser`, with the existing Chrome helpers. `fillDemo(t, name, only...)` loads `../mcpserver/demoforms/<name>.html`, evaluates `../../extension/fields.js`, and runs `outisFill` with the demo person's US details. It returns the report and each field's value by `name`.

```go
func TestPluginFillsOnlyWhatItShould(t *testing.T) {
	for name, want := range map[string]map[string]string{ // field name -> value; all others must be empty
		"required":   {"first_name": "Demo", "last_name": "Person", "email": "demo@example.invalid", "city": "Austin"},
		"unmarked":   {"name": "Demo Person", "email": "demo@example.invalid"},
		"hidden":     {"email": "demo@example.invalid"},
		"others":     {"email": "demo@example.invalid"},
		"conflict":   {},
		"sensitive":  {"email": "demo@example.invalid"},
		"birth":      {"email": "demo@example.invalid"},
		"states":     {"state_code": "TX", "state_name": "Texas"},
		"newsletter": {"optout_email": "demo@example.invalid"},
		"two-forms":  {"first_name": "Demo", "last_name": "Person", "email": "demo@example.invalid", "state": "Texas"},
		"limits":     {"phone": "5125550100", "state": "TX"},
	} {
		t.Run(name, func(t *testing.T) {
			_, got := fillDemo(t, name)
			if !maps.Equal(got, want) {
				t.Errorf("got %v\nwant %v", got, want)
			}
		})
	}
}
```

Make the field names in Task 3's pages match these. In `two-forms` the contact form's are `contact_name`, `contact_email`, `contact_message`.

| Test | Asserts |
|---|---|
| `TestPluginOffersTheRest` | `required`: optional phone is in `offered`; `fillDemo(..., "phone")` fills only phone. `birth`: date of birth is offered, not filled; asked for, the field holds `1990-04-05`; the advertising ID is in `left` as `advertising-id` |
| `TestPluginReportsWhatItLeft` | `sensitive`: nothing offered, every sensitive field `yours`. `limits`: First name `too-long`. `rebuild`: First name `did-not-stick`, not in `filled`. `frame`: `frames` is 1. A field with text already in it: `has-value`, unchanged |
| `TestPluginReportHoldsNoValues` | The JSON of each report contains none of the demo person's values |
| `TestPluginRefusesTheSameFieldsAsTheAssistant` | A page with one field for every kind in the sensitive test of `observeAutomationJS`: that script blanks each, and the plugin marks each `yours` |

- [ ] **Step 2: Run** `nice go test -p 2 ./internal/browser -run TestPlugin`. Expected: FAIL, `fields.js` is missing.
- [ ] **Step 3: Implement `extension/fields.js`** by the rules above.
- [ ] **Step 4: Run** the same command. Expected: ok, not skipped; if it skips, set `OUTIS_TEST_CHROME`.
- [ ] **Step 5: Commit** `feat(forms): recognize and fill in opt-out form fields`

---

### Task 5: Connect to Outis and hand a form over

**Files:**
- Create: `extension/manifest.json`, `extension/places.js`, `extension/background.js`, `extension/outis-page.js`
- Copy: `internal/web/static/favicon.svg` to `extension/icon.svg`
- Test: `internal/browser/extension_test.go`

**Interfaces, produced:**

```js
// places.js
globalThis.outisPlace = (url, expected, outisOrigin) => "expected" | "other" | "insecure"

// messages to background.js; the sender's origin is checked against the connected one
{type: "hello"}                     -> {connected: boolean}        // from outis-page.js
{type: "sheet", broker, profile, sent}                             // from outis-page.js, on each sheet load
{type: "open", form: Handover}      -> {ok: boolean, problem?}     // from outis-page.js
// from the panel
{type: "connect", origin}           -> {ok: boolean}
{type: "state", tabId}              -> {outis: string|null, form: Form|null}
{type: "filled", formId}
{type: "sent", formId}              -> {result: "recorded" | "not-recorded" | "sheet-reopened"}

// Handover = {format, sheet, broker, company, profile, person, url, expected, details}
// Form     = Handover + {id, sheetTab, filled: boolean, opened: number}
```

Storage: `local.outis` is the origin. `session` has `form:<id>` and `tab:<tabId>` (a form ID).

Manifest values: `manifest_version` 3; `name` "Outis form helper"; `version` "0.1.0"; `permissions` `["activeTab","scripting","storage","alarms"]`; `optional_host_permissions` `["http://*/*","https://*/*"]`; `background.scripts` `["places.js","background.js"]`; `action.default_popup` `panel.html`; `browser_specific_settings.gecko` with `id` `forms@outis.justinjdev.github.io`, `strict_min_version` `140.0`, `update_url` `https://raw.githubusercontent.com/justinjdev/outis/outis/extension/updates.json`, `data_collection_permissions.required` `["personallyIdentifyingInfo"]`. The ID and update address can't change after the first signed version.

- [ ] **Step 1: Write the failing tests.** They load the scripts in Chrome with a small stand-in for `browser` (storage, tabs, alarms, permissions, scripting, runtime) that records calls.

| Test | Asserts |
|---|---|
| `TestPluginPlace` | With expected `[{"origin":"https://docs.google.com","path":"/forms/d/e/A"}]`: `/forms/d/e/A/viewform` expected, `/forms/d/e/AB` other, `/forms/d/e/B` other. A missing query value, or another `#/` route than the listed one: other. `http://acme.example`: insecure. `http://127.0.0.1:9` with Outis on `http://localhost:8080`: expected if listed, other if not; with Outis on `http://192.168.1.20:8080`: insecure |
| `TestPluginHandsOverOnlyFromTheConnectedOutis` | `open` from `http://192.168.1.20:8080` when that is connected opens one tab with `url`. From port 9090 of the same host, or with format 2: no tab, nothing stored, and for format 2 `problem` is `"format"` |
| `TestPluginFollowsTabsOfTheForm` | A tab whose `openerTabId` is the form's tab gets the same form ID. One opened from the sheet or any other tab gets none |
| `TestPluginForgets` | The form is gone from `session` when its last tab closes, and after the alarm at 60 minutes, but not when one of its two tabs closes |
| `TestPluginKeepsDetailsOutOfLocalStorage` | After a full run `local` holds only `outis` |
| `TestPluginSheetNeedsARealClick` | On a sheet, `button.click()` from script sends nothing; a chromedp click sends one `open` with the sheet's details and without the advertising ID. Before `hello` answers connected, the button stays hidden |

- [ ] **Step 2: Run** `nice go test -p 2 ./internal/browser -run TestPlugin`. Expected: the new ones FAIL.
- [ ] **Step 3: Implement.** Decisions the tests don't show:
  - The panel calls `permissions.request` with `<scheme>//<host>/*`, without the port, directly in the click. It first stores `session.connecting = origin` without waiting, because the panel may close when Firefox asks. `permissions.onAdded` and the `connect` message both finish the job, and doing it twice is harmless.
  - Finishing means: drop the old host permission if the host differs, set `local.outis`, register `outis-page.js` for the host, and run it in the open Outis tab. Registration is repeated on `runtime.onStartup` and `onInstalled`.
  - `outis-page.js` does nothing on a page without `<meta name="outis">`, and nothing twice. It accepts `event.isTrusted` clicks only.
  - Writes to `session` run one after another through one promise chain.
- [ ] **Step 4: Run** the same command. Expected: ok.
- [ ] **Step 5: Commit** `feat(forms): connect the Firefox plugin to Outis and hand a form over`

---

### Task 6: The panel: fill in, check, record

**Files:**
- Create: `extension/panel.html`, `extension/panel.css`, `extension/panel.js`
- Modify: `extension/background.js`, `extension/outis-page.js`
- Test: `internal/browser/extension_test.go`

**Interfaces, consumed:** everything Task 5 produces; `outisFill` from Task 4.

**What the panel shows:**

| State | Text and buttons |
|---|---|
| Outis page, not connected | "Connect to the Outis at {origin}?" **Connect** |
| Outis page, connected | "Connected. Open a company on the Forms page and press Open and fill." |
| No form for this tab | "Start from a company's page in Outis, with Open and fill." |
| Insecure | "This page is not encrypted, so Outis won't fill it in." |
| Another address | "This page is on {host}. Outis expected {host}." **Fill in here anyway** |
| Filled in | The lists of the spec's sketch, with "For: {person}", then **Fill this page**, **I sent it** |
| Nothing found | "No fields found here. If this page only leads to the form, go there and press the button again." |
| A frame | "The form is in a frame that Firefox keeps closed to plugins. Copy your details from Outis." |
| Recorded, not recorded, sheet reopened | "Recorded in Outis." / "Not recorded. Check that you are logged in to Outis, then try again." / "Press I sent it on the Outis page that just opened." |

- [ ] **Step 1: Write the failing tests**, same stand-in:

| Test | Asserts |
|---|---|
| `TestPanelFillsOnTheFirstPressOnly` | Opening the panel on an expected page calls `outisFill` once. After a fill that filled something, opening it again doesn't; **Fill this page** does. After a press that filled nothing, the next one fills |
| `TestPanelLeavesAnInPlaceThankYouAlone` | `in-place`: fill, submit, open the panel again: "Email me updates" is empty |
| `TestPanelAsksOnAnotherAddress` | Nothing is filled until **Fill in here anyway**. The yes is not stored: after the next page load it asks again |
| `TestPanelRecordsOnlyWhatOutisShows` | `sent`, then the sheet reports `sent: true`: "recorded" and the form is forgotten. Sheet reports `false`, or nothing within 15 seconds (the login page): "not-recorded" and the form is kept |
| `TestPanelReopensAClosedSheet` | With the sheet tab gone, `sent` opens `/forms/spokeo?profile=sam` and returns "sheet-reopened" |
| `TestPanelShowsPageTextAsText` | A label `<img src=x onerror=...>` appears as text and adds no element |

- [ ] **Step 2: Run** `nice go test -p 2 ./internal/browser -run 'TestPanel|TestPlugin'`. Expected: the new ones FAIL.
- [ ] **Step 3: Implement.** To record, the background messages the sheet tab. `outis-page.js` checks that broker and profile are those of the sheet, and submits `#outis-sent` with `requestSubmit()`, so the request is the page's own. When `/forms` has loaded, the background loads the sheet address again and waits for its `sheet` message. Use `textContent` for everything that comes from a page. Colors and type come from the values in `internal/web/static/css/tokens.css`, both themes. Every button is reachable by keyboard and named.
- [ ] **Step 4: Run** the same command. Expected: ok.
- [ ] **Step 5: Commit** `feat(forms): fill in and record forms from the toolbar panel`

---

### Task 7: Pack it, describe it, try it

**Files:**
- Create: `scripts/extension.sh`, `extension/README.md`
- Modify: `README.md`, `docs/architecture.md`, `docs/security.md`, `docs/outis-release.md`
- Test: `internal/browser/extension_test.go`

- [ ] **Step 1: Write the failing test** `TestPluginPackage`: `scripts/extension.sh DIR` writes `outis-forms-0.1.0.zip` with exactly `manifest.json`, `icon.svg`, `fields.js`, `places.js`, `background.js`, `outis-page.js`, `panel.html`, `panel.css`, `panel.js`. The manifest's permissions equal the list in Global Constraints, and no script contains `fetch(`, `XMLHttpRequest`, `innerHTML`, `eval(` or an address starting with `http://` or `https://`. Skip on Windows, as the `.mcpb` test does.
- [ ] **Step 2: Run** `nice go test -p 2 ./internal/browser -run TestPluginPackage`. Expected: FAIL.
- [ ] **Step 3: Write the script** with `zip`, in the style of `scripts/mcpb.sh`; it takes the version from the manifest.
- [ ] **Step 4: Write the docs.** `security.md`: a row in "What leaves your machine" for Firefox reading `raw.githubusercontent.com` to look for a new plugin version, and a section on what the plugin may read and when. `outis-release.md`: the steps of Task 8. `architecture.md`: the handover format and where the tests are. README: what it does and how to connect, marked experimental.
- [ ] **Step 5: Run everything** `nice go vet ./... && nice go test -p 2 ./...`. Expected: ok.
- [ ] **Step 6: Try it in Firefox with the user**, in a new Firefox profile, loaded temporarily, on the demo: connect; each demo form; record; two forms at once; two people; sheet closed; login run out (`serve --listen` with a password the user makes up); Outis on another machine with and without `--https`. Note what was not tried.
- [ ] **Step 7: Commit** `docs(forms): describe the Firefox plugin and how it is packed`

---

### Task 8: The first signed version

Every step here needs the user's OK at that moment. The branch has to be merged and pushed first.

Outis 0.5.0 waits for this task (the user's decision, 2027-01-01) and ships Outis's side of the plugin. The order is: merge Tasks 2 to 7, sign and publish the plugin, link it on the Forms page, then release 0.5.0 by `docs/outis-release.md`. Publishing the plugin and releasing 0.5.0 each need their own OK.

- [ ] **Step 1: The user makes a Mozilla developer account** with two-step login and accepts the terms. No agent does this.
- [ ] **Step 2: The user uploads the zip** at addons.mozilla.org as self-distributed ("On your own") and downloads the signed `.xpi`.
- [ ] **Step 3: Publish it** with the user's OK: `gh release create forms-plugin-v0.1.0 outis-forms-0.1.0.xpi --latest=false`. Without `--latest=false` the Proxmox install line breaks. Check that `releases/latest` still names an Outis release.
- [ ] **Step 4: Fill in `extension/updates.json`**:

```json
{"addons": {"forms@outis.justinjdev.github.io": {"updates": [
  {"version": "0.1.0", "update_link": "https://github.com/justinjdev/outis/releases/download/forms-plugin-v0.1.0/outis-forms-0.1.0.xpi"}
]}}}
```

- [ ] **Step 5: Try installing** from the release link. If Firefox only downloads the file, Outis serves the signed file itself from `/static/`, and the Forms page links there.
- [ ] **Step 6: Link it on the Forms page**, one line under the introduction: "Firefox can fill these in for you: install the Outis form helper." Refresh the page snapshot.
- [ ] **Step 7: Check updating** with a signed 0.1.1: `about:addons`, "Check for Updates", installs it.
- [ ] **Step 8: Commit** `feat(web): link the signed Firefox plugin on the Forms page`

Real company forms come after this, one at a time, opened and sent by the user.
