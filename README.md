# Outis

<img src="internal/web/static/favicon.svg" alt="" width="96" height="96">

**Ask the companies behind people-search sites to delete you.** Free, open source, and it runs on your own computer.

*Outis* is Greek for "nobody": the name Odysseus gave the Cyclops so it could never say who got away.

## What it does

A few companies run most of the big US people-search sites. Outis writes each one a letter naming every site it runs, shows you all of them in full, and sends the ones you tick from your own email account. Home shows an eye with one part per company. Each time a company confirms you are gone, its part goes dark.

- It has no servers and no account. Your details leave your computer only in the emails it sends for you.
- It has a letter for the Texas Data Privacy and Security Act, plus Delistd's letters for California, Colorado, the EU, the UK and others.
- It reads replies in your mailbox if you turn that on, and tells you which ones need you.
- When a company answers "use our web form", it can reply once and ask for the request to be handled by email. This is off until you read and approve the wording.
- A longer list of smaller data brokers is under Settings.

## What it does not do

- It does not solve or get around CAPTCHAs, and it does not disguise its browser. A company that still insists on its web form is listed under "Needs you" on Home, and you fill in the form yourself.
- It cannot make a company comply. A confirmation is what the company says, not proof.
- The web page has no login. It answers only on your own computer unless you change that. Do not put it on a network or the internet as it is.

This is early software and has not been tested against every company it lists.

## Run it

You need [Go](https://go.dev/dl/) 1.26 or newer.

```bash
git clone https://github.com/justinjdev/outis.git
```

**On a Mac**, build an app you can double-click:

```bash
cd outis && ./scripts/mac-app.sh
```

Open `dist/Outis.app`. It starts Outis and opens it in your browser. Quit it from the Dock to stop. It is signed only for the Mac that built it, so build your own rather than copying one.

**Anywhere else:**

```bash
cd outis && go build -o delistd ./cmd/delistd && ./delistd serve
```

Then open <http://localhost:8080>. The program and its data folder (`~/.delistd`) keep Delistd's name.

## First use

1. Follow the setup: your name and address, then the email account to send from. Most providers want an app password, not your normal one.
2. Connect the mailbox as well, so Outis can read the replies.
3. Open **Letters**, read them, untick any you don't want, and send the rest.
4. At the bottom of the same page, approve the web form reply if you want it.
5. Open **Replies** now and then and press **Scan Inbox**. Home shows where each company stands.

**Before you turn on Automation in Settings:** it checks your mailbox for you, but it also emails every company on the longer broker list that is due, not only the ones on the Letters page. For someone in the US that is hundreds of companies, up to 450 emails a day unless you lower the limit. If you don't want that, leave it off and use **Scan Inbox**.

## Credits

Outis is a fork of [Delistd](https://github.com/drumandbytes/delistd) by Drumandbytes and the Delistd contributors, which does most of the work underneath. Its own README is kept in [docs/upstream-readme.md](docs/upstream-readme.md). Outis is not affiliated with or endorsed by them, so please report problems with Outis here, not there. The built-in Microsoft sign-in is still registered to Drumandbytes, and Microsoft shows their name when you use it.

MIT licensed, see [LICENSE](LICENSE). Bundled work by others is listed in [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
