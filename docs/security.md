# Security and privacy model

What Outis stores, what leaves your machine, and which checks stand between untrusted input (broker replies, the downloaded broker list, a web page) and your personal data. Everything here is enforced in code; the packages are named so you can check.

## What leaves your machine

| To | What | When |
|---|---|---|
| Your mail provider | The removal emails (SMTP); a read-only login for replies (IMAP) | Sending and scanning |
| The brokers | The request: your name and the details you entered. Forms and confirmation links open on the broker's own site | Sending, and when you or an approved assistant batch open a form or link |
| GitHub | A conditional download of the public `brokers.yaml`; none of your details | Only when you press the update button in Settings, Broker List |
| GitHub (`api.github.com`) | A question for the newest version number of Outis. It names neither you nor the version you have; GitHub sees your IP address, as any website does | Once a day by itself while the web app runs, after setup. Off in Settings, New versions. A build you made yourself never asks |
| GitHub (`raw.githubusercontent.com`) | Firefox asks for the newest version of the Outis plugin. The question names nothing about you; GitHub sees your IP address | Only with the Firefox plugin installed: now and then, by Firefox itself |
| Anthropic (`api.anthropic.com`) | The subject and text of a company's reply, with the details in your profile replaced by labels and the quoted copy of your letter cut off; the company's name; the date of your request; which kinds of details you allow. Never attachments, passwords or your profile. Anthropic keeps it for 30 days | Only with AI replies turned on (Settings) and your own API key saved: once per new reply, after a mailbox check |
| The company behind your AI assistant: Anthropic for Claude, under your own Claude account | What the assistant reads through `outis mcp`, with your details in it: your profile, the letters in full, settings, companies' replies and the conversation, mail that matched no company, and the pages and screenshots of forms it opens. Never passwords, keys or advertising IDs. The list is in [ai-assistants.md](ai-assistants.md#what-leaves-your-machine) | Only when you connected an assistant, and only what it asks for |

There is no account, sync or telemetry. The project never receives anything.

### What each company receives

The letter carries your name, email address and the date, and each of these when your profile has it: other names, other email addresses, phone numbers, street address, city, state or province, postal code, country, previous addresses and date of birth. Only the Turkish KVKK letter also carries a national ID or passport number and nationality. Advertising IDs are never part of a request; you copy one yourself into a form that takes it. With `options.minimal_details: true` the letter carries only your name, email address and country. A follow-up letter carries your names, email addresses and country.

## Verify a download

Each [release](https://github.com/justinjdev/outis/releases) has a `SHA256SUMS` file. Download it next to the archive and run `shasum -a 256 -c SHA256SUMS --ignore-missing`. It shows that the file arrived intact, not who built it. For releases after 0.3.0, `gh attestation verify FILE --repo justinjdev/outis` (with the [GitHub CLI](https://cli.github.com)) also shows that this repository's release workflow built it, and from which commit. The programs in the `.mcpb` files are not signed by a known developer either, so macOS and Windows may warn about them ([mcp.md](mcp.md#the-claude-desktop-app)).

## What is stored

Everything is under `~/.outis` (or the directory in `--config`):

- `config.yaml`, mode 0600 in a 0700 directory: your profiles, options and mail settings. Loading it warns and corrects looser permissions.
- `history.db` (SQLite): requests, replies, tasks, pipeline stage, account checklist marks, the account emails you sent and your "still listed?" checks, and what Claude made of each reply (summary, quoted sentence, draft, cost), per profile. Account marks and listing checks live here and never in the config, because they show where you have accounts or where your data is.
- `brokers.yaml`, `brokers.local.yaml`, `dead-emails.yaml`, `brokers.stamp`, `brokers.etag`: the downloaded list, your own entries, cleared addresses and update bookkeeping.
- `release-check.json`, mode 0600: the newest version of Outis and when it last asked.
- `auto.lock`, `auto-state.json`, `auto.log`: unattended cycles.
- `claude.sock`: where AI assistants reach the running Outis, mode 0600. Outis makes it when it starts and removes it when it closes. `claude.lock` beside it is empty and shows which Outis answers there.
- `assistant-changes.log`, mode 0600: the newest 300 saves an assistant made, with the time, its name and each setting before and after. For your details and your own letter only the name of the field.

Windows has no such modes. There the files get the permissions of the folder they are in; by default other ordinary accounts can't open your user folder. If you put the files elsewhere with `--config`, check who can read that folder.

Settings, Danger Zone, "Clear selected data" deletes history and checklist data.

## Mail passwords

`smtp.password`, `inbox.password` and the Claude API key (`ai_replies.api_key`) are saved as `enc:v1:...`, AES-256-GCM under a key derived from the machine ID and your user. A config copied to another machine does not decrypt there, so re-enter the passwords after moving. Anyone logged in as you can still run Outis. Settings, Passphrase adds a second gate: the passwords then cannot be decrypted without it. With a passphrase set, the system schedule cannot be installed, and the web app asks for it once after each start. Runs the web app starts get it from there over a pipe, never in a file, an argument or the environment; a run without it stops before the first letter. There is no recovery for a forgotten passphrase. SMTP and IMAP use TLS: port 465 or 993 is implicit TLS, other ports require STARTTLS, and `use_tls: false` is accepted only for a local relay without a username. Loopback hosts such as Proton Mail Bridge skip certificate verification.

## The web UI

- It binds to `127.0.0.1` by default, and there it has no login: whoever can use your computer account can use it.
- With any other `--listen` address it does not start without a login. `serve` prints a one-time code, which is also in the `setup-code` file in the data folder; the first visitor who enters it chooses the password. Only a PBKDF2 hash is kept (`web-login.json`, 600,000 rounds). A login lasts 30 days, or until the server restarts, the password changes or you log out. Wrong passwords and codes are limited per minute, for one address and for everyone together, so a guesser on your network can also slow you down.
- Forgot the password? `outis reset-login` on the server prints a new code and logs every device out.
- `--https` encrypts with a certificate Outis makes for itself (`web-cert.pem`, renewed by itself). Nobody vouches for it, so each browser warns once; that first visit is the moment to be on a network you trust. `--redirect-port` also answers plain HTTP and only sends visitors on to HTTPS. Without `--https` the password crosses the network readable, and `serve` says so.
- On Proxmox the container tells your home network its name and address (`outis.local`), with Avahi on UDP port 5353. Anyone on that network can see that it is there; they still need the password.
- The login is made for a home network. Do not open the port to the internet.
- The `Host` header must be loopback or listed in `--allowed-hosts` (or `OUTIS_ALLOWED_HOSTS`), which blocks DNS rebinding.
- State-changing requests are checked with `Sec-Fetch-Site`, so a page on another site cannot post to it.
- Saying yes to an assistant's request on the Automation page (`/automation/approve`) only works as a same-origin browser request.
- Cookies (the language, the active profile and the setup session) carry no credentials. They get the `Secure` flag when the page is served over TLS, directly or through a proxy that sends `X-Forwarded-Proto: https`; on plain loopback HTTP a `Secure` cookie would never be sent back, so it is left off there.

## The Firefox plugin

An experimental plugin (`extension/`) types your details into the companies' web forms. It is not needed for anything else.

- It makes no connection of its own. Your details reach it only from the Outis page you have open, when you press the button on a company's page there yourself, and only from the one address you connected. Being logged in to Outis is what protects them, as for the page itself. It never sees a password.
- Firefox permissions can't name a port, so Firefox lets it into every port of that host. It compares the full address and does nothing on the others.
- As installed, it can read a company's page only after you press its button there, and only until the next page loads. It has no access to your other tabs or your history.
- You can let it fill in a form as soon as it opens. This is off until you press **Turn on** in its panel, and Firefox then asks you to allow access to **all websites**, because the forms are on hundreds of them. From then on Firefox would let the plugin read and change any page, and tells it the address of every page you open. What keeps it to the form is the plugin's own code, no longer Firefox:
  - It looks only at the tab your click in Outis opened, in the first minute, and only when the address is the form Outis expects. It runs nothing on any other page and doesn't look at the other addresses.
  - It fills in once. A page that comes after the form waits for your press.
  - A harmful version of the plugin, or someone who got hold of the Mozilla account it is released with, could misuse that access. If you don't want that risk, leave it off.
  - **Turn off** in the panel gives the access back, and so does Firefox's own add-on settings. The plugin then needs the press again and stays connected to your Outis.
- It fills in your name, your email address and the fields marked as required, only where you can see them. Everything else, and your date of birth always, takes a click of its own. Passwords, codes, ID and card numbers and files it never fills in or offers. It never gets your advertising IDs.
- On a page other than the form Outis expects it never fills in by itself, and asks first when you press its button. On a page without encryption it does nothing.
- It never presses send, ticks a box or touches a CAPTCHA.
- Scripts on a company's page can read a field as soon as it is filled in, before you send it, just as when you type.
- Your details stay in the browser's memory, at most an hour, and go when the form is recorded or its tabs are closed. Only the address of your Outis is saved.

## Replies are untrusted

A reply is mail from the internet and the `From` header is free to forge.

- **AI replies.** With these on, a hostile email can try to instruct Claude. Claude has no tools and returns only a fixed set of fields; `internal/aireply` decides. A reply from an unverified sender records and sends nothing. "Removed", "no data" and "refused" count only if the sentence Claude cites is in the email. Mail goes only to the broker's own address (`adidreply.Recipient`), in wording approved by digest, once per request and at most three times per broker. A draft needs a click, and a link or a detail you have not allowed is shown in red first. A date of birth, an ID number or an advertising ID in a draft is refused, also one that is not in your profile when it is labelled or has the usual shape. So is text with characters that can't be seen. Hiding your details covers what is in your profile, in common spellings; it cannot catch anything else about you.
- **Unverified senders.** A reply that reads as "success" or "no data held" is held: stored with Needs review, confidence capped at 0.5, and no change to the request's status, unless the receiving server vouched for the sender or the reply quotes the `Message-ID` of an email you sent that broker. The vouching is `dmarc=pass`, or `dkim=pass` signed by the sender's domain (`header.d`, relaxed alignment), from an `Authentication-Results` header that is believed only when its authserv-id matches the inbox host's domain, a known provider or `inbox.auth_server_id`; otherwise a sender could have written the header. "Mark Reviewed" is your decision: it applies the status and the reply is not flagged again ([broker-replies.md](broker-replies.md)).
- **Bounces.** A bounce for a real broker address counts only with a DMARC or DKIM pass or when it quotes a `Message-ID` Outis sent. Any other is reported as unverified and not cleared unless you tick it, so a forged bounce cannot dead-list a working address.
- **Profile attribution.** With several profiles on one mailbox, a reply is assigned to the profile whose email carried the `Message-ID` it quotes, and only otherwise to the profile that last emailed that broker.
- **Links.** Outis opens only `https` links, only on the sending broker's own domain, follows at most 10 redirects, checks every hop, refuses private and localhost addresses and never counts a page that reports a failure.
- **Account emails.** The recipient is always the address in the checklist, never typed or taken from a reply. Outis shows confirmation links from those replies and never opens them. Automation never sends them.

## The broker list

The list decides where your personal data is mailed, so updates are guarded:

- A downloaded list is validated (structure, ids, a minimum entry count, plausible addresses and URLs) before it replaces anything, and is capped at 8 MiB.
- Settings refuses an update in which more than 20% of the existing entries changed their email, `opt_out_url` or website domains, counting every id added or removed. A new version of Outis brings such a list with it.
- A downloaded `brokers.yaml` is stamped with the embedded list it was fetched next to. After you upgrade the binary, a stamp that no longer matches means the newer embedded list wins (with a one-line hint on stderr) until the next update, so an old download cannot pin the list. A file with no stamp loses when it is older than the newest `researched` date in the embedded list. A stamp that cannot be written is an error.
- Clearing bounces and `brokercheck audit --fix` clear dead addresses only; they never add one.

## Sending limits

`daily_send_limit` is a rolling 24 hours counted per mailbox: profiles that send through the same SMTP host and username share it, and account deletion emails, advertising ID replies and sends that went out, or may have, but could not be recorded (kept in `unrecorded-sends.jsonl` next to `history.db`, which also blocks a second send to that broker for the cooldown) count too. Brokers still inside their resend wait (31 days without a reply, 180 once confirmed or no data held) are skipped. Sending stops after three authentication failures in a row so a wrong password does not lock the account.

## Agent access

`outis mcp` is experimental. An assistant can read freely, and can stop sends or make Outis send and tell companies less. Anything that sends, saves your details, files or re-sorts a reply, or makes Outis send or tell more works only after you said yes to exactly that, once and within 15 minutes, in a box in the chat or on the Automation page. If anything you were shown changes, it asks again. No tool takes an email address to send to, a password or a key. Mail accounts, passwords and keys are changed only on the web pages. Browser actions are limited to the selected broker's own hosts.

The box is shown and answered by the chat app. A chat app set up to answer such questions by itself (Claude Code's `Elicitation` hook) gives your yes for you, and an assistant that can run commands or drive your browser can go around Outis altogether.

The tools run in the Outis you have open, which listens for them on `claude.sock` in its data folder and on no network port. Any program running as your user can connect to it and answer its questions as a chat app does, just as it could read your files. See [mcp.md](mcp.md).

The Proxmox container is the one exception, and only if you turn it on: it then answers SSH on port 22 in your network, for one key that can only run `outis mcp`. Whoever has that private key can use every tool, so keep it like a password ([mcp.md](mcp.md#outis-in-a-proxmox-container)).

## Reporting a problem

Open a GitHub issue. Never paste a password or token.

### A security vulnerability

Don't describe it in a public issue. Use the [private report form](https://github.com/justinjdev/outis/security/advisories/new), which only the maintainer sees.
