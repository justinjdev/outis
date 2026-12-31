# Outis

<img src="internal/web/static/favicon.svg" alt="" width="96" height="96">

**Ask the companies behind people-search sites to delete you.** Free, open source, and it runs on your own computer.

*Outis* is Greek for "nobody": the name Odysseus gave the Cyclops so it could never say who got away.

## What it does

A few companies run most of the big US people-search sites. Outis writes each one a letter naming every site it runs, shows you all of them in full, and sends the ones you tick from your own email account. Home shows an eye with one part per company. Each time a company confirms you are gone, its part goes dark.

- It has no servers and no account. Your details leave your computer only in the emails you send.
- It has a letter for the Texas Data Privacy and Security Act, plus Delistd's letters for California, Colorado, the EU, the UK and others.
- It reads replies in your mailbox if you turn that on, and tells you which ones need you.
- A longer list of smaller data brokers is under Settings.

## What it does not do

- It does not solve or get around CAPTCHAs, and it does not disguise its browser. A site that insists on a web form is shown to you as "needs you".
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

## Credits

Outis is a fork of [Delistd](https://github.com/drumandbytes/delistd) by Drumandbytes and the Delistd contributors, which does most of the work underneath. Its own README is kept in [docs/upstream-readme.md](docs/upstream-readme.md). Outis is not affiliated with or endorsed by them, so please report problems with Outis here, not there. The built-in Microsoft sign-in is still registered to Drumandbytes, and Microsoft shows their name when you use it.

MIT licensed, see [LICENSE](LICENSE). Bundled work by others is listed in [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
