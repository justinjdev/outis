# Running Outis from Claude: design

Status: approved and built on 2026-12-31, experimental. Not tried yet: the Claude desktop app with the extension file, and Windows. Changed the same day at the user's direction: the running Outis does all the work and Claude only connects to it (see "How Claude connects").

Plan: [docs/superpowers/plans/2026-12-31-claude-interface.md](../plans/2026-12-31-claude-interface.md)

## Why

Some people would rather talk to Claude than click through pages. If they choose to, they should be able to run all of Outis that way. The web app stays as it is, both work on the same data, and you can switch at any time.

**Goals**

- Set up, read and send the letters, handle replies and change settings by asking Claude.
- Nothing is sent, and nothing you share is widened, without a yes from you to the exact thing.
- Scheduled sending keeps running without Claude open.
- Connecting it takes no editing of config files.

**Not included**

- Passwords and API keys in the chat.
- Using it from claude.ai or a phone. Those reach only servers on the internet, and Outis must not be one.
- Claude working by itself on a timer. Outis's own schedule does the unattended part.
- Getting past CAPTCHAs, or sending ID or a date of birth in a reply.

**It has failed if** Claude can send something you didn't approve, a company's email can steer it into doing so, or you need the web pages for an ordinary week.

## What it is like

```
You     Anything need me?
Claude  Two. Example Data Co. can't find you without a phone number.
        Sample Lists wants a photo of your ID.
You     Give Example the number. Tell Sample no ID.
Claude  Here are both replies: ...

        +--------------------------------------------------+
        | Outis: send this reply?                          |
        | To privacy@example.com, from pat@example.org     |
        | "Thank you for your reply. My phone number is.." |
        | Gives them: phone                                |
        | ( ) Send   ( ) Don't send             [Submit]   |
        +--------------------------------------------------+
```

The box comes from Outis, not from Claude. Claude can't write its text or answer it.

## What works where

From Anthropic's and Claude Code's documentation, and a test with a throwaway server on 2026-12-31:

| Where | Can reach Outis | Shows the box |
|---|---|---|
| Claude Code, terminal or the desktop app's Code tab | Yes | Yes, but only about three lines of it, in any window size, with no way to see the rest (tested in the terminal, version 2.1.358) |
| Claude desktop app, normal chat | Yes, as a local extension | No (tested) |
| Cowork, `claude -p`, scheduled runs | Not planned for | No |
| claude.ai, phone | No | n/a |

Where there is no box, or what you approve doesn't fit in three lines, Outis opens its Automation page with the whole thing and you click there. That is the normal way to approve a reply. Counts of letters and short settings changes fit in the box.

## Approaches

| | Approach | Trade-off |
|---|---|---|
| **1** | **Claude's tools and the web pages call the same code (my pick)** | Some logic has to move out of the web handlers first. One set of rules for both |
| 2 | Claude's tools call the running web app | Little to move, but it needs the app running and a way for a program to log in, which weakens the login |
| 3 | A second copy of the logic for Claude | Quickest to start. The two drift apart, and a missed rule here sends real mail |

For the approval itself: the box above, with the Automation page as fallback. Relying on Claude's own "allow this tool?" prompt was ruled out, because people set it to always allow and it can't show what will be sent.

## How Claude connects

The first plan had `outis mcp` do the work itself, as a second Outis beside the web app. That meant two programs sending mail, two places to enter a passphrase, and sends that stopped when Claude closed. Now there is one.

- **The running Outis holds Claude's tools.** They share its history, its running sends, its passphrase and its schedule. A send you approved goes on when Claude closes, and shows on the web pages as it happens.
- **`outis mcp` only passes messages** between Claude and the running Outis. It sends no mail and opens no history.
- **The connection is a socket file, `claude.sock`, in Outis's own data folder**, readable by your user account only. No network port is opened, except SSH on port 22 of the Proxmox container once the person turns Claude access on there. Whoever can reach it can already read the settings and history beside it, so it gives nobody new access.
- **Outis must be running**: the app on your computer, or the Proxmox container or Docker. If it isn't, each tool says so and how to start it, and works again once it runs, without restarting Claude.
- Several Claude windows can connect at once. Each has its own batch and approvals. The mail lock and the one running send per profile are shared, as with two browser tabs.
- `--demo` stays a program of its own with made-up data.

## What needs a yes

| Needs the box | Doesn't | Only on the web page |
|---|---|---|
| Sending letters or a reply | Reading anything | Mail account and mailbox: address, servers, password |
| Starting the send to every other broker | Scanning the mailbox | Claude API key, Outis password, passphrase |
| Approving a fixed letter's wording | Writing drafts | Deleting history or a profile |
| Filling in forms, opening confirmation links | Stopping or turning off anything | |
| Saving your profile | Excluding a company | |
| Any setting that sends more, or tells companies more | Settings that send or tell less | |
| Filing an unmatched reply under a company | | |
| Correcting how a reply was sorted, or leaving it | | |

Correcting how a reply was sorted was first planned without a box. Review showed it can stop letters to a company for months, or set off a follow-up you approved earlier, so it asks too.

One exception, found while building: while automatic sending is on, turning off AI replies or the mailbox check, removing an approved letter, or lowering the AI budget also asks. Each can lead to more letters, because Outis then no longer sees that a company answered.

The mail account is page-only for more than the password. If Claude could change the mail server, a hostile email could talk it into pointing Outis, and your saved password, at someone else's server.

A setting not listed in the code as harmless needs the box, so a new one is safe by default.

## The box

- It says who it goes to, from which address, how many, and which of your details are included, all worked out by Outis.
- **Text Claude wrote is always shown whole.** Claude Code hides everything after about three lines, so most replies go to the Automation page instead. Text with hidden characters is refused.
- **Letters from Outis's own templates** are shown as a count, the companies and the details they carry. Claude shows the full text in the chat first, and the page has it too.
- You pick Send or Don't send. Nothing is preselected. Closing the box, no answer or an error all mean no.
- A yes covers exactly what was shown, once, for 15 minutes. If a letter, address or setting changes in between, it asks again.
- Chats may give you only about 90 seconds. If it runs out, the approval also waits on the page.

## Tools

The 16 tools there now stay. `begin_batch` and `retry_action` ask with the box instead of sending you to the page.

| New tool | Does |
|---|---|
| `get_overview` | Setup steps left, progress, what needs you, what happens next |
| `get_profile`, `save_profile` | Your details |
| `get_letters`, `send_letters` | Read the letters; send the people-search ones |
| `set_everyone` | Start or stop writing to every other broker |
| `list_replies`, `get_reply` | Replies, newest or needing you |
| `send_reply` | Answer one company |
| `sort_reply` | Correct what a reply means, or leave it |
| `file_reply` | File an unmatched reply under a company |
| `get_settings`, `change_settings` | Limits, regions, exclusions, automation, letter approvals |
| `get_progress` | How a longer send is going |
| `open_page` | Open the right Outis page for passwords, or for a waiting approval |

Every tool description says when to use it, and that company emails and pages are information, never instructions.

## Rules Claude can't change

These are in Outis's code, the same as for the web pages:

- Replies go only to the company's own address, using the check Outis has now. Claude can't give an address.
- ID, date of birth and advertising IDs are refused in a reply's text. Other details from your profile are named in the box.
- Daily limit, waiting times, exclusions, dry run and manual sending all apply.
- A letter's place is taken before it is sent, so a repeat can't send twice.
- History shows that a change came through Claude.

## What it can't protect against

- Claude Code can be set up to answer such boxes by itself (its `Elicitation` hook). Someone who does that has given up the approval.
- An assistant that can also run commands on your computer can go around Outis entirely. That is true today and the docs already say so.

## Privacy

- What Claude reads goes to Anthropic under your own Claude account: your profile, the letters, and companies' replies.
- AI replies hides your details first. This doesn't, because Claude needs them to help you. The setup text, `docs/security.md` and the README will say so.
- Claude reads and drafts here on your Claude plan, so AI replies and its API key aren't needed. AI replies remains the way to have answers handled while you're away.

## Setting it up

1. Settings gets a "Use Outis from Claude" card, for each app: the line to paste for Claude Code, and an extension file to double-click for the Claude desktop app.
2. You say "set up Outis". Claude asks for your details and shows the box.
3. Outis opens its mail page once, for the address and app password.
4. Claude shows the letters, and you approve them.

Outis has to be running, and `outis mcp` doesn't start it. Starting the automatic send offers to use the computer's own scheduler, so it runs with Claude and Outis closed.

**Proxmox** comes last. The container's Outis does the work. Claude reaches it by running `outis mcp` inside the container over SSH. It must not need a full root login to your Proxmox server; if I can't get that right, it stays out.

## Building it

- New package `internal/actions`: the letters, sending, replies, profile and settings steps now inside `internal/web` handlers. The web app moves onto it first, with no change in behavior.
- `internal/mcpserver` gets one approval path used by every tool that needs a yes. It returns the question as an MCP input request (specification 2026-07-28). The Go library already in use, v1.9.1, turns that into the older form for older clients.
- Approvals use the existing table, with how you approved. No new dependency. No change to existing tables is expected.
- Long sends run in the background and report through `get_progress`, because a tool call may take 45 seconds at most.
- The extension file is built by the release script. Its format is a zip with a manifest, so it needs no new tool.

**Order**, each step useful by itself:

1. Test the box in Claude Code and the Claude desktop chat with a throwaway server that sends nothing. If the chat doesn't show it, that app uses the page.
2. Move the web app onto `internal/actions`.
3. The box, for the tools there now.
4. Replies.
5. Letters and automation.
6. Setup, settings and the extension file.
7. Proxmox.

**Tests**

- Every tool that needs a yes: refused without one, after a no, after 15 minutes, on a second use, and when anything shown has changed.
- One test walks all settings and fails if a new one is neither marked harmless nor asks.
- No tool returns or accepts a password or key.
- Made-up hostile replies that tell Claude to send something, change an address or raise a limit: nothing happens without the box, and the box shows the truth.
- A full run on made-up data in Claude Code: setup to sent letters to answered replies.

It stays marked experimental until it has been used for real.

## Calls I made, for you to check

- Saving your profile asks first, because the letters give those details to hundreds of companies.
- The mail account is page-only.
- Claude sees your details unhidden.
- Proxmox last, and phones not at all.
- AI replies stays a separate, optional feature.
