# Outis

<img src="internal/web/static/favicon.svg" alt="" width="96" height="96">

**Ask data brokers to delete you.** Free, open source, and it runs on your own computer.

*Outis* is Greek for "nobody": the name Odysseus gave the Cyclops so it could never say who got away.

## What it does

Data brokers are companies that collect, share or sell personal data: people-search sites, marketing and advertising firms, background checks, finance data. Outis knows over 1,600 of them and can write to around 800 for someone in the US, from your own email account. Home shows an eye that goes dark as they confirm you are gone.

It treats two groups differently:

| | Behind the big people-search sites | Every other data broker |
|---|---|---|
| Companies | 11, running dozens of sites | About 800 |
| What you approve | Each letter, one by one | One letter and the list of companies |
| What the letter says about you | Your full details, so they can find your listing | Name, email addresses, city, state and ZIP |
| How it is sent | At once, when you press Send | By itself, up to 50 a day |

Nobody can tell which brokers have you, so many will answer that they hold nothing.

- It has no servers and no account. Your details leave your computer only in the emails it sends for you. If you turn on AI replies, the text of companies' answers also goes to Anthropic, with the details in your profile taken out first. If you [use it from Claude](#use-it-from-claude), what Claude reads goes to Anthropic too, with your details in it.
- If you live in one of the 23 US states below, your letters cite that state's own privacy law. In any other state they ask for the same things under whichever laws apply.
  - California, Colorado, Connecticut, Delaware, Indiana, Iowa, Kentucky, Maryland, Minnesota, Montana, Nebraska, Nevada, New Hampshire, New Jersey, Oregon, Rhode Island, Tennessee, Texas, Utah and Virginia.
  - Louisiana and Oklahoma from January 1, 2027, and Alabama from May 1, 2027, when their laws start.
  - Nevada's law only lets you stop the sale of your data, so that letter asks for deletion as a favor.
- It also has letters for the EU, the UK and 19 other countries. The legal references were checked in December 2026 against the laws, or against published summaries where the official text couldn't be opened. No lawyer has reviewed them.
- It reads replies in your mailbox if you turn that on, and tells you which ones need you.
- For companies that only take a web form, the **Forms** page (in the menu) opens each form with your details beside it to copy, the 20 biggest first. You send these yourself, and it is optional. When a company answers, you can record there that it deleted your data or has none. If you save your phone's advertising ID in your profile (setup and the profile page say how to find it), it also lists 20 or so companies that know only that ID. An experimental [Firefox plugin](extension/README.md) can type your details into those forms for you. [Get it here](https://github.com/justinjdev/outis/releases/tag/forms-plugin-v0.1.1); it needs Outis 0.5.0 or later.
- When a company answers "use our web form", it can reply once and ask for the request to be handled by email. This is off until you read and approve the wording.
- If you turn on **AI replies**, Claude reads the answers for you. See below. This is off until you add your own key.

## AI replies

Hundreds of companies will answer, and most answers need nothing from you. With this on, Claude (Anthropic's AI) reads each one, and Outis then does one of these:

- **Records it**, when the company says your data is gone, that it holds nothing, or that it is working on it.
- **Sends a letter you approved**, when the company can't find you, refuses without a legal reason, or misses the legal deadline. There are three such letters, for Texas profiles. You read each one in Settings, and none goes out until you approve it.
- **Brings it to you**, for anything else: a short summary, and usually a draft you can send, edit or leave. It can also email you once a day when something new is waiting.

Claude only sorts and drafts. Outis's own rules decide what is sent: only to the company's own address, each letter once per request, three automatic replies per company at most, and never an ID or your date of birth. Every decision is listed with the sentence it was based on, so you can check and correct it.

**Cost.** You need your own [Claude API key](https://platform.claude.com/settings/keys) and pay Anthropic directly. Expect roughly $10 to $25 per 1,000 replies, depending on how long they are. It stops at a monthly limit you set, $10 at first.

**Privacy.** Anthropic receives the text and subject of each reply, the company's name, the date of your request and which kinds of details you allow, and keeps them for 30 days. Outis first replaces your name, emails, phones, addresses and birth date with labels. It can't catch something about you that is not in your profile.

In a test with 60 made-up replies Claude sorted 59 as a person would, and none of the 10 written to trick it worked. It has not been tried with real companies yet, so look through its list now and then.

## Use it from Claude

*Experimental.* If you would rather ask than click, connect Claude Code or the Claude desktop app and say "What needs me in Outis?" or "Show me the letters". Claude can help you set up, read the letters and replies to you, draft answers, and send or change things. The web pages keep working beside it, on the same data.

**Settings**, "Use Outis from Claude", has the line to paste for Claude Code and says where to get the extension for the desktop app. Outis has to be running.

- **You decide.** Outis itself asks you before anything is sent and before a change that would send more or tell companies more, in a box in the chat or on its Automation page. Claude can't answer for you. If you set Claude to answer such questions by itself, you give that up. An assistant that may run commands on your computer can also get around it.
- **Privacy.** What Claude reads goes to Anthropic under your own Claude account: your profile, the letters and the companies' replies. Unlike with AI replies, your details are not taken out first.
- **Passwords** stay out of the chat. You enter them on Outis's own pages.

[docs/mcp.md](docs/mcp.md) explains it, and [docs/ai-assistants.md](docs/ai-assistants.md) has the risks in full.

## What it does not do

- It does not solve or get around CAPTCHAs, and it does not disguise its browser. A company that still insists on its web form is listed under "Needs you" on Home, and you fill in the form yourself.
- It cannot make a company comply. A confirmation is what the company says, not proof.
- It is not made for the internet. On your own computer nobody else can reach it. On a home server it asks for a password and encrypts the connection, but do not open it to the outside.

This is early software and has not been tested against every company it lists.

## Run it on Proxmox

This is the way to leave it running by itself. In the Proxmox web page pick your server, open **Shell**, and paste:

```bash
bash -c "$(curl -fsSL https://github.com/justinjdev/outis/releases/latest/download/proxmox.sh)"
```

It shows what it will make and asks first: a small unprivileged Debian container (1 core, 512 MB of memory, 4 GB of disk) that starts with the server. At the end it prints an address and a one-time code. Open the address, or `https://outis.local`, on any device on your home network, enter the code and choose a password. The rest happens in the browser.

- **Browser warning.** The connection is encrypted with a certificate Outis makes itself, so each browser warns you once.
- **The name `outis.local`.** It follows the name of the container (`OUTIS_NAME`) and works only on the same home network, not through most VPNs or from a separate guest network. Some devices, mostly older Android phones, can't find it; the address always works. To turn it off: `pct exec NUMBER -- systemctl disable --now avahi-daemon.socket avahi-daemon.service`.
- **Update.** Outis looks once a day whether a newer version is out and says so on its pages. To get it, paste the same line again. Your data stays. Looking asks GitHub for a version number and sends nothing about you; you can turn it off in Settings.
- **Forgot the password.** In the same shell: `pct exec NUMBER -- /usr/local/bin/outis reset-login`, with the number of the container.
- **Other settings.** Put them in front of the line: `OUTIS_STORAGE=local-zfs`, `OUTIS_BRIDGE=vmbr1`, `OUTIS_ID=120`, `OUTIS_NAME=outis`.
- **Claude.** Claude on your own computer can work with this Outis too, once you turn it on: [docs/mcp.md](docs/mcp.md#outis-in-a-proxmox-container). While it is on, the container answers SSH on port 22, for that one key only.
- **Backups.** A backup of the container holds your details and your mail password, so keep it as safe as you would those.

It needs Proxmox VE 8 or 9. Each [release](https://github.com/justinjdev/outis/releases) also works on any other Debian or Ubuntu server: unpack the file for your processor and run `sudo ./outis/install.sh`. [How to check a download](docs/security.md#verify-a-download).

## Run it on your own computer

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
cd outis && go build -o outis ./cmd/outis && ./outis serve
```

Then open <http://localhost:8080>. Your data is in the `.outis` folder in your home folder. If you already have a `.delistd` folder from an earlier version, Outis keeps using that one.

## An address just for this

Writing to 800 companies brings a few weeks of automatic replies, and every one of them sees the address you write from. So it is best to make a new mail account that does nothing else. A free Gmail account works: turn on 2-Step Verification, then create an [app password](https://myaccount.google.com/apppasswords) for Outis.

- In your profile, put the new address under **Email Address**. The letters tell companies to reply there.
- Put your real address and any older ones under **Other Email Addresses**. Every letter lists them, so companies can find you by the addresses they know. (Not if you turn on "Send only the details needed to find my records".)
- Use the new account both for sending and for the mailbox Outis reads, so it never sees your personal mail.
- If you use AI replies, tell it in Settings to send its daily note to the address you read every day.
- A new account that suddenly writes a lot can be locked. Set the daily limit in Settings to about 10 at first and raise it over two weeks.
- Keep the account. Companies answer weeks later, and Outis writes again when they stay silent.

## First use

1. Follow the setup: your name and address, then the email account to send from. Most providers want an app password, not your normal one. Outlook.com, Hotmail and Live accounts do not work, because Microsoft no longer lets apps sign in with a password.
2. Connect the mailbox as well, so Outis can read the replies.
3. Open **Letters**, read the ones to the people-search companies, untick any you don't want, and send the rest.
4. Further down, read the letter to every other data broker and press **Start**. It takes a little over two weeks, while Outis is running. You can stop at any time.
5. At the bottom of the same page, approve the web form reply if you want it. For more help with answers, turn on **AI replies** in Settings.
6. Open **Replies** now and then and press **Scan Inbox**. Home shows where each company stands.

Step 4 also turns on **Automation**, which does step 6 for you if your mailbox is connected. You can turn it on by itself in Settings: without step 4 it only checks your mailbox and sends the web form reply if you approved it. The daily limit is in Settings too.

## Contributing

Corrections to the company list help most. [CONTRIBUTING.md](CONTRIBUTING.md) says how, and how to try changes without writing to anyone.

## Credits

Outis began as a fork of [Delistd](https://github.com/drumandbytes/delistd) by Drumandbytes and the Delistd contributors, which does most of the work underneath. Outis is not affiliated with or endorsed by them, so please report problems with Outis here, not there.

MIT licensed, see [LICENSE](LICENSE). Bundled work by others is listed in [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
