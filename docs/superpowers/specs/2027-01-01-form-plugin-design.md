# A browser plugin that fills in opt-out forms: design

Status: approved on 2027-01-01 and built, not signed or released yet.

Plan: [docs/superpowers/plans/2027-01-01-form-plugin.md](../plans/2027-01-01-form-plugin.md)

## Why

Outis emails about 830 US-relevant companies by itself. About 263 more take only a web form, and today each one means copying your details across field by field. The plugin does the typing. You still look at each form and send it.

**Goals**

- One press fills in what a form needs, in the browser you already use.
- It works the same whether Outis runs on this computer or in a Proxmox container.
- You see what goes to a company before it goes.
- Installing and using it takes no commands.

**Not included**

- Pressing a form's own send button, ticking its boxes, or sending anything by itself.
- CAPTCHAs, bot checks, or making the browser look like something else. Those stay with the person.
- Logins, ID numbers, ID photos, file uploads and card details.
- Finding your listing on a people-search site. You paste that link yourself.
- Safari, and phones.

**It has failed if** it gives a company something you didn't see, fills in a page that isn't the company's without telling you, or needs more clicks than copying would.

## What exists and what is new

| Exists | The plugin |
|---|---|
| Forms page and a sheet per company (`internal/web/handlers_forms.go`, `form-sheet.html`), with "I sent it" and "Leave it out" | Starts from the sheet and records through the same "I sent it" |
| `actions.TakesForm`, `FormRows`, `FormSettled`: who needs a form, and when it is done | Unchanged. They decide which companies have a sheet |
| `browser.NewURLPolicy`: which hosts belong to a company, and which path on platforms shared by many companies | The same idea with a stricter rule, see "Which pages it may fill in". Its path check is too wide on Google Forms and ignores the part after `?` |
| `observeAutomationJS`, `actAutomationJS`: visible fields, sensitive fields, setting a value so the page notices | The same rules, written again in the plugin. This is a duplicate; both must keep refusing the same sensitive fields |
| Claude's form filling (`internal/mcpserver/browser.go`), in a Chrome that Outis starts | Stays. It doesn't help with Proxmox, where nobody can see that Chrome or solve a CAPTCHA in it |
| The task helper page (`/tasks/{id}/helper`), for companies that answered "use our form" | Not in the first version |

Nothing recognizes fields today: Claude picks each one itself. That part is new.

## What it is like

```
Outis, Forms > Example People Search        The company's form, after one press

[ Open with the plugin ] [ Open the form ]  +-- Outis ------------------------+
                                            | Example People Search           |
Your details                                | For: Pat Example                |
Full name   Pat Example                     |                                 |
Email       pat@example.org                 | Filled in: name, email, state   |
...                                         | You do: request type, CAPTCHA   |
                                            |                                 |
                                            | It also has room for:           |
                                            |   Phone          [ Fill in ]    |
                                            |   Date of birth  [ Fill in ]    |
                                            |                                 |
                                            | Check it, then press the site's |
                                            | own send button.                |
                                            |                                 |
                                            | [ Fill this page ] [ I sent it ]|
                                            +---------------------------------+
```

1. On a company's sheet you press **Open with the plugin**. The form opens in a new tab, and the toolbar button shows a "!".
2. On the form you press the Outis button in the toolbar. It fills in the page and shows the panel above. Once it has filled in something, later presses only show the panel, so a "thank you" page is never filled in by itself. A press that filled in nothing doesn't count, for example on a privacy page that only leads to the form.
3. You do the rest: the kind of request, tick boxes, CAPTCHA, listing link. Then you press the site's own send button.
4. If the form has a next page, you press the Outis button again and then **Fill this page**. Firefox ends the plugin's access whenever a new page loads.
5. You press **I sent it** in the panel. Outis records it, as its own button does.

The toolbar button shows how many fields were filled in. With the option below turned on, step 2 happens by itself and the button on the sheet is called **Open and fill**.

The panel is Firefox's own popup under the toolbar button, not something put into the company's page, so the page can't read, cover or change it. It closes when you click on the page. Press the button again and it shows the same state.

Without the plugin the sheet looks and works as it does now.

## Approaches

| | How it gets your details | Trade-off |
|---|---|---|
| **1** | **Through the open Outis page (chosen)** | No new login, key or network access. Outis must be open in the same browser |
| 2 | The plugin calls Outis itself, paired with a code | No Outis tab needed. Adds a stored key that can read your details over the network, and Outis's self-made certificate can block it |
| 3 | No plugin, more of Claude's form filling | Nothing to install. No help on Proxmox, and your details and the pages go to Anthropic |

## Decisions

| Question | Decision | By |
|---|---|---|
| Connection | Through the open Outis page | User |
| Who sends | The plugin fills in; the person checks and sends | User |
| Browsers | Firefox first. Chrome and its relatives can follow | User |
| What is filled in | Name, email and what the form marks as required. The rest is one click each | User |
| Date of birth, advertising ID | Never without their own click, even if required | User |
| Recognizing fields | General rules first, corrections per site later | User |
| Getting it | A file signed by Mozilla, which updates itself. The add-on store later | User |
| First version | The Forms page only | User |
| Filling in without the press | An option, off at first. The user tried the plugin, saw an empty form and took it for broken | User |
| How a form is recorded | The person presses "I sent it". The plugin doesn't guess from the page | My call |
| Several people in one Outis | The person whose sheet was opened | My call |
| Advertising ID in the first version | Not handled at all, see below | My call |

## How it reaches Outis

**Connecting, once.** You open Outis, press the plugin's button, and it asks "Connect to the Outis at http://192.168.1.20:8080?". Firefox then asks you to allow that one address. That is the whole pairing: no code and no key. Being logged in to Outis is what proves who you are, as for any other page.

- The plugin keeps one address. Connecting to another replaces it and gives up the old permission.
- Firefox permissions can't name a port, so Firefox allows every port of that host. The plugin compares the full address, port included, and does nothing on any other.
- A login that ran out, or a locked passphrase, shows Outis's own page for it. The plugin never sees either password.
- It works over plain HTTP, and with Outis's self-made certificate once you have accepted that in Firefox, because it makes no connection of its own.

**Handing over.** The sheet carries what the plugin needs as `data-*` attributes. Your details are on that page already; each one gets a name such as `first_name` next to its value. Country is missing there today and is added, so you see everything that is handed over. Other names, previous addresses and a second phone number aren't on the sheet, so fields for them are left to you. New on the page are the company's ID and name, the person's profile ID, the form's address, the allowed addresses, and a version number for this format. If the plugin doesn't know the version, it says which of the two needs updating and fills in nothing.

Only a real click on the sheet's button hands anything over, not one made by a script. The plugin then opens the tab itself and remembers the details for that tab and for tabs opened from it, so several forms can be open at once.

**Recording.** "I sent it" makes the open sheet post to `/forms/{id}/sent`, as its button does, so the login and the cross-site check apply unchanged. The plugin then reads the sheet again and says "recorded" only if Outis shows the form as sent. If not, it says so and keeps the details, so you can log in and try again. If Outis had nothing to record, because the form was sent before or you already confirmed the request by email, it says "Nothing new was recorded" and why. If the sheet was closed, the plugin opens it again and you press the button there.

The sheet must post the profile it was opened for, and Outis must record it under that one. Today it uses whichever profile the browser chose last, so switching person in another tab would file it under the wrong one. An unknown profile is refused. The sheet's address can name the profile too (`/forms/{id}?profile=...`), so a reopened sheet is for the right person. That doesn't change who is chosen on the other pages. The sheet shows whose it is when Outis has more than one person.

## Which pages it may fill in

Without the option below, the plugin has no standing access to any company's site. Pressing its button lets it into that one page until the next page loads (Firefox's `activeTab`).

- **Address expected:** it fills in at once. Outis works out what is expected and puts it on the sheet as full addresses, port included:
  - If the form is on the company's own domain: that website's host and the form's host, each with and without `www.`.
  - If it is anywhere else, such as Google Forms, OneTrust or Smartsheet: only that form. The host must match, the path must be the listed one or below it, and everything after `?` in the listed address must be there. So must a `#/...` part, which some one-page sites use to name the company. Other companies have forms on the same host. This needs no list of such platforms.
- **Another address:** it fills in nothing and shows "This page is on forms.example.net. Outis expected example.com." with **Fill in here anyway**. Some companies' privacy pages lead to a form elsewhere, so refusing outright would make those useless. The yes counts for that page only.
- **Not HTTPS:** never, and the sheet shows no button for the plugin for such an address. The one exception is for testing: Outis itself is open at a loopback address (`127.0.0.1` or `localhost`), and the form's listed address is loopback too, on exactly that port. No setting turns this on for anything else.
- **A form inside a frame from another site:** Firefox doesn't let the plugin in. It says so, and you copy from the sheet.

### Filling in as the form opens

Off until you press **Turn on** in the panel. Firefox then asks for access to all websites. Asking for one company's site at a time would mean a question for each of about 263 forms, and some lead on to another host.

- **The access is the setting.** It is on exactly while Firefox gives the access, so taking it back in Firefox's own settings also turns it off. Turning it off in the panel gives the access back and keeps the one for Outis. One exception: Firefox notes no separate access for an Outis you connect while it is on, so turning it off then asks you to connect again.
- **Where:** only the tab the sheet opened, in the first minute, on a page that is "expected" above. The address is read before anything runs in the page, and checked again inside it. Tabs the form opens wait for a press.
- **When:** it looks a second after the page has loaded and then once a second, eight times in all. That covers late forms and redirects.
- **Once:** after it filled in something, or found a page with fields but none it could fill in, it never acts by itself on that form again. The next page may be a "thank you" that asks for an email address.
- **Nothing else changes:** the same fields, no send, no boxes, no CAPTCHA.
- **The mark:** a number on the toolbar button says how many fields were filled in, "!" that it waits for a press. The button starts in the toolbar, not under the puzzle piece, so that the mark can be seen.

The price is in [security.md](../../security.md#the-firefox-plugin): with it on, the plugin's own code keeps it out of other pages, not Firefox.

## Recognizing fields

It looks at each visible, empty field, in this order:

1. what the page declares for autofill (`autocomplete`) and the field type (email, phone);
2. the label, then the field's name, ID and placeholder, against a fixed list of English words.

- **If two signs disagree, or a label fits nothing, it leaves the field alone** and lists it under "You do".
- **Fields about something else are left alone:** an authorized agent, a relative, a listing link, a reference number, a message. So are fields in a search box, a login or a newsletter sign-up, which often sit on the same page.
- **Required** means the page's own marking (`required`, `aria-required`) or a star or "required" in the label. A form that marks nothing gets name and email only; the rest is offered in the panel.
- **State and country lists** match on the code or the full name. Any other list, and every tick box and choice of request, is left to you.
- **Never touched:** passwords, one-time codes, ID and Social Security numbers, card numbers, file uploads. It doesn't offer them either.
- **Invisible fields are never filled in.** That includes ones moved off the page or made see-through. Hidden fields are a way to collect more than a person meant to give.
- It doesn't overwrite what is already there, and doesn't shorten a value that is too long.
- A date of birth split over several fields is left to you in the first version.

**Advertising ID.** The first version recognizes such a field only to leave it alone, and says "copy it from Outis if you want to give it". The sheet never hands the ID to the plugin. The Forms page has a section for companies that know people only by that ID, where you copy it by hand, and their sheets show no button for the plugin. If the plugin supports those later, it gets its own button there, and warns before putting an ID on a form that already has your name.

**Corrections per site** come in the second version, as an optional field in `data/brokers.yaml`: which field is which, and which to leave alone. Each is written only after someone has read that page. They are data, not code, and travel with the company list.

## Security

| Risk | What stops it |
|---|---|
| A company's page reads more than it should | It gets only what is typed into it. The other details stay in the plugin, where pages can't reach them |
| A page tricks it into filling in extra fields | Visible fields only, required ones only, and the panel lists everything filled in. A page can still label a field misleadingly or mark everything required, so you check before sending. Scripts on a page can read a field before you send it, as when you type yourself |
| A page says it is Outis | You connect to one address yourself. Others can't hand anything over |
| The company's address was taken over or now leads elsewhere | The address check above. If the company's own site is taken over, neither this nor copying by hand protects you |
| Your details stay behind in the browser | Kept in memory only (`storage.session`), for the tabs of that form, and gone once Outis has recorded the form, when those tabs close, after an hour, or when Firefox closes. Only the address of Outis is stored |
| A bad version of the plugin | With filling in by itself turned on it could read every page, so that is off at first and the panel says what is asked. It can't load code from elsewhere. Mozilla signs each version. Whoever holds the Mozilla account can publish one, so that account needs two-step login |
| Someone on the home network reads Outis's pages | Nothing new, but without `--https` the sheet crosses the network readable, as it does today |

It asks Firefox for `activeTab`, `scripting`, `storage`, `alarms` (to forget details after an hour), and the one address of your Outis. No history and no list of tabs. Access to all sites only if you turn on filling in by itself; Firefox then also tells it the addresses of your tabs, which it doesn't look at. It makes no connections of its own and has no statistics.

If the plugin is ever extended to press send, open forms in bulk or fill in one you didn't just open, that is a new decision for the user.

## Getting it and updates

- **Signing.** Release Firefox installs only plugins signed by Mozilla. You upload each version to addons.mozilla.org as self-distributed, which means signed but not listed in the store. Mozilla checks it automatically, may also review it by hand later, and returns the signed `.xpi` file.
- **Installing.** The signed file is attached to a GitHub release, and the Forms page in Outis links to it. You click it and say yes to Firefox.
- **Updating.** The plugin names an update address (`update_url`) that holds a small list of versions. That is `extension/updates.json` on the `main` branch, read from `raw.githubusercontent.com`. GitHub's "latest release" address can't be used: the Proxmox line needs that one for Outis itself, so plugin releases are never marked as latest. Firefox checks it by itself and installs a newer signed file. Both must be on HTTPS. An installed plugin can't learn of a new update address by itself, so this one has to be right in the first signed version.
- That check is a new row for "What leaves your machine" in [security.md](../../security.md): GitHub sees your IP address. It holds nothing about you.
- It has its own version number, because most Outis releases won't change it.
- **Only the user can do this:** make the Mozilla developer account and accept its terms. Each version is uploaded by hand at first. Signing from the release workflow comes later and would need a secret there.
- Mozilla requires a plugin to declare what it transmits. Its pages don't say whether filling in a form at the person's request counts. We declare personal details (`personallyIdentifyingInfo`) rather than "none", which makes Firefox ask at installation. This needs Firefox 140 or later.
- Mozilla's [policies](https://extensionworkshop.com/documentation/publish/add-on-policies/), read on 2027-01-01, also hold for self-distributed plugins. They want no more access than a plugin needs, and say nothing of an extra step or review for access to all sites. Their [advice](https://extensionworkshop.com/documentation/develop/request-the-right-permissions/) is to ask for it only after a click, explain it, and keep working without it, which is what the option does. The declared data stays the same. Mention the option in the notes for the reviewer when uploading.

## Other browsers, later

| Browser | What would change |
|---|---|
| Chrome, Edge, Brave | The same code for the most part. The background script runs in another form (a service worker), the permission can name the port, and the Chrome Web Store replaces Mozilla's signing and update file. It charges a one-time fee |
| Safari | A Mac app around the plugin, built with Xcode, and a paid Apple account. Not planned |

## Building it

- New folder `extension/`, in plain JavaScript with no build step and no dependency, so what Mozilla signs is what is in the repository.
- Three parts: a script on the Outis page (handing over and recording), a background script (which tab belongs to which form), and the panel with the filling script. Recognizing fields is a function of its own that takes a page and returns a list, so it can be tested alone.
- In Outis: the attributes and the country on `form-sheet.html`, the profile in `/forms/{id}` and `/forms/{id}/sent`, the expected addresses, and the button, which the plugin reveals. Forms pages are English only, so no translations.
- Docs: README, `docs/security.md`, `docs/architecture.md`, and the line in `docs/code-patterns.md` that keeps advertising IDs out of form filling stays true.

**First, try four things in Firefox with a throwaway plugin**, because the docs leave them open:

1. Firefox's permission question works from the panel. If not, connecting gets a small page of its own.
2. Handing over works with Outis's self-made certificate.
3. A signed file on a GitHub release installs with a click. If not, Outis serves the file itself. This one needs the Mozilla account, so it waits for the first signed version.
4. A tab opened from the form's tab can be told apart without permission to read all tabs. If not, the details count only for the first tab, and a form that opens another one is filled in by copying.

**What Firefox allowed** (Firefox 162, 2027-01-01, a new profile driven by its test tools, on the demo):

| Question | Answer |
|---|---|
| The permission question from the panel | Works. The panel stays open behind it, and the sheet's button appears without loading Outis again |
| Handing over with Outis's self-made certificate | Works, once the certificate is accepted |
| Telling apart a tab opened from the form's tab, without permission to read all tabs | Works, also for links with `rel="noopener noreferrer"` |
| Recording from the panel through the sheet's own button | Works: Outis accepts it and shows the form as sent |
| A signed file on a GitHub release installs with a click | Not tried, it waits for the Mozilla account |

Firefox gives scripts an empty `autocomplete` for values it doesn't fill in itself, such as `one-time-code`. The plugin reads the attribute instead.

**Order**

1. The four tries.
2. Outis's side: the sheet and the profile. Useful by itself, because it fixes the wrong-person case.
3. Connecting, handing over and recording.
4. Recognizing and filling in, against the local forms.
5. Signed file, updates and docs.

**Later, each on its own:** corrections per site; companies that answered "use our form", whose links come from emails and need stricter checks; Chrome; the add-on store; languages other than English; split dates of birth.

## Testing

No test opens a real company's form.

**Local forms.** `outis mcp --demo` starts a made-up company site on this computer and prints the command that opens Outis on the same made-up data. Checked on 2027-01-01: its five forms appear on the Forms page. Pages to add there:

| Page | Expected |
|---|---|
| Required and optional fields together | Only name, email and the required ones |
| Nothing marked as required | Name and email only |
| Hidden, off-page and see-through fields | Left empty |
| Authorized agent's name, a relative's name, listing link | Left empty |
| Newsletter sign-up, site search or login beside the form | Left empty |
| Label says phone, `autocomplete` says email | Left empty |
| Social Security number, password, file upload, all required | Left empty, not offered |
| Required date of birth, required advertising ID | Left empty; only the date of birth is offered |
| State as a list of codes, and of names | Right one picked |
| A form in a frame from another port | Says why it can't |
| A form on another port, and another company's form on the same host | Asks first |
| A page that only links to the form, then the form | The press on the form still fills it in |
| Two pages in a row, then "thank you" | Filled in once per press; never the last page |
| A page that empties or rebuilds its fields | The panel reports what is really in the fields |

**Automatic**

- Recognizing and filling run on these pages in the Chrome that `OUTIS_TEST_CHROME` names, with the test tools Outis has. The code uses nothing that only Firefox has, and this also prepares for Chrome.
- Go tests: the sheet's attributes, expected addresses with every form in the company list (none may accept another company's), no advertising ID on the sheet, opening and recording under the sheet's profile, and refusing an unknown one.
- One test checks that the plugin and `internal/browser` refuse the same sensitive fields.

**By hand in Firefox**, before each signed version, with a new Firefox profile and the plugin loaded temporarily: connect, fill in, record, two forms at once, two people, sheet closed, login run out, Outis on another machine with and without `--https`.

**Real forms** come last, and only with the user: they open one, look at what was filled in, and decide whether to send it.

## Found on the way, not part of this

- Claude's form filling let one company's Google Form open any other, and the same on PrivacyPillar and Smartsheet. Fixed on the branch `claude/shared-form-address-c39e02`, not merged yet.
- At least two listed forms have an `http:` address (`zipstorm`, `countshark`), and two go through the short links of `forms.gle` (`growbots`, `revenuebase`). The plugin won't fill in the first two and asks on the others until someone has checked and corrected the list.

## Calls I made, for you to check

- "I sent it" stays your click, even when a page says "thank you".
- On an unexpected address it asks instead of refusing.
- The advertising ID stays out of the first version completely.
- It declares personal details to Mozilla, so Firefox shows a question at installation.
- Details are forgotten after an hour. A form you return to later has to be opened from Outis again.
