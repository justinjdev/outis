# Local MCP automation

> **Experimental.** This feature is new: its
> tool names and arguments may change in a future minor release without a major
> version bump. See [stability](stability.md).

> **Risks.** This lets an AI agent work with a tool that sends real legal
> emails containing your personal data. Sent mail cannot be recalled, the agent
> can misread a reply or pick the wrong broker, profile or letter, and a reply or
> web page can carry text written to mislead it. What the tools return, including
> your profile details and broker reply text, goes to the model provider if the
> model is hosted. It sends from your mailbox under your name, and you are
> responsible for it. Don't run it unattended, review every batch, and read the
> limit on approval below. The full list and safeguards are in
> [ai-assistants.md](ai-assistants.md#risks).

Outis's MCP server lets a local agent (Codex, Claude Code or another MCP
client) work through removal follow-ups while you review batches and handle
verification. It reuses your profiles, SMTP/IMAP settings, broker list, SQLite
history, and web UI. There is no separate AI provider or API key to configure in
Outis. Setup for other clients, a safe workflow and prompts are in
[ai-assistants.md](ai-assistants.md).

## Connect Claude

Outis must be running ([why](#outis-has-to-be-running)). In its web app, **Settings**
has a card "Use Outis from Claude" with everything below filled in for your computer,
and says whether the connection is open.

### Claude Code

Paste the line from the card into a terminal. It looks like this:

```bash
claude mcp add --scope user outis -- /absolute/path/to/outis mcp
```

It has `--config` only if your Outis uses another settings file than the usual one,
and `--profile` only if there are several people in it. With Outis in Docker, run
this where Docker runs:

```bash
claude mcp add --scope user outis -- docker exec -i <container> outis mcp
```

With Outis on another computer or server that you can already log in to over SSH
with a key, and without being asked anything:

```bash
claude mcp add --scope user outis -- ssh -T <user>@<server> '/absolute/path/to/outis mcp'
```

If `install.sh` put it there, that is `root@<server> '/usr/local/bin/outis mcp'`.
Claude then uses your own login, which can do more there than run Outis. In the
Proxmox container a [key that can do nothing else](#outis-in-a-proxmox-container)
is the better way.

### The Claude desktop app

Each [release](https://github.com/justinjdev/outis/releases) has a file for your
system, `outis_SYSTEM_PROCESSOR.mcpb`. An Apple silicon Mac needs `darwin_arm64`, an
Intel Mac `darwin_amd64`, most Windows computers `windows_amd64`. Double-click it, and
Claude asks whether to install it. It holds the same program, used only to reach the
Outis on the same computer, so it doesn't work with one in a container or on a
server. Its two settings are for another settings file and for several people; leave
them empty otherwise.

The program in it is not signed by a developer Apple or Microsoft knows. Browsers
mark what they download, so your computer may refuse it at first:

- **Mac:** a message that Apple could not verify "outis". If you trust the file, open
  System Settings, Privacy & Security, and choose **Open Anyway**, then restart
  Claude. To avoid it, build Outis yourself and use Claude Code.
- **Windows:** a SmartScreen warning.

Whether you see one depends on what Claude's app does with that mark when it unpacks
the file. That was not tried yet.

## Connect Codex

1. Install Outis ([README](../README.md)), and Chrome or Chromium if you
   want to automate forms.
2. Start Outis. If it isn't set up yet, do that in the web app, or ask the assistant:
   it can save your details, and opens the page where you enter the mail account.
3. Merge [examples/codex-mcp.toml](../examples/codex-mcp.toml) into your Codex
   user config or this project's `.codex/config.toml`. Replace the executable
   path with an absolute path. Keep machine-specific configuration out of Git.
4. Check `codex mcp list`. Start a new local Codex session if Outis is not
   in the current session's tool list.

Codex supports local STDIO servers and per-tool approval settings
([Codex MCP documentation](https://developers.openai.com/codex/mcp)). Other clients work the
same way: Outis asks you itself before anything is sent, whatever the client allows.

### Outis has to be running

`outis mcp`, which your client starts, only passes messages on. The tools run in
the Outis you have open (the app, `outis serve` or its container), so they share
its history, its passphrase and the one send that runs per profile:

- Letters you approved in a chat go on when the chat closes, as long as Outis runs,
  and the web pages show them.
- Enter the passphrase on Outis's own unlock page, once, for both.
- Without a running Outis the tools are listed, and each says how to start it. Once
  it runs they work, without restarting the client.
- If Outis stops during a call, that call fails and says its result is unknown.
  It is never repeated by itself.
- Up to 16 chats can be connected. Each has its own batch and questions.
- If Outis runs but can't be reached, the tools say why and what to do. For example,
  after an update both programs must be the same version: restart Outis and the client.

They meet at `claude.sock` in Outis's data folder, a socket file that only your
user can open. No network port is opened for it. So `--config` must name the same
file for both. In a container, start `outis mcp` inside it, for example
`docker exec -i <container> outis mcp`. If Outis can't make the file (the path is
longer than about 100 characters, or the disk can't hold sockets), it says so in
one line when it starts and in Settings, and the web app works without it. Of two
Outis on one folder, the first serves the assistants. When it closes, the other
takes over within a few seconds.

### Outis in a Proxmox container

Claude on your own computer can work with the Outis in the container that
`proxmox.sh` made. It connects over SSH with a key that can only run `outis mcp`
there. This is off until you ask for it, and Claude needs no login to Proxmox.

1. On your computer, make a key only for this. It has no passphrase, because
   Claude can't type one:

   ```bash
   ssh-keygen -t ed25519 -f ~/.ssh/outis -N ""
   cat ~/.ssh/outis.pub
   ```

2. In the shell of the Proxmox server, paste the line that installs Outis with
   the line from `outis.pub` in front. It also updates Outis:

   ```bash
   OUTIS_CLAUDE_KEY='ssh-ed25519 AAAA...' bash -c "$(curl -fsSL https://github.com/justinjdev/outis/releases/latest/download/proxmox.sh)"
   ```

3. It prints two lines for your computer. Run the first one by hand, and say yes
   only if the fingerprint is the one the installer printed. Then run the second,
   which adds Outis to Claude Code.

- **Another computer or a new key.** Do the same with the other key. It replaces
  the first: there is one key at a time.
- **Turn it off.** The same line with `OUTIS_CLAUDE_KEY=off`. Open connections end.
- **Updates.** The plain line keeps the key.
- **Address.** If your router gives the container another address, Claude can't
  find it. Give it a fixed one in the router.

While it is on, the container answers SSH on port 22 in your network, only for the
user `outis` and only with this key: no password, no root, no shell, no files and no
forwarding. An SSH login you set up in that container yourself doesn't work
while this is on. If SSH was off before, turning this off turns all of it off again. Whoever has the private key can use all of Outis's tools for
assistants and read what they show, so keep it like a password. `open_page`
gives the address of the container for you to open. With several profiles in
one Outis this doesn't work yet, because the key can't say which one is meant.

### How approval works

`send_letters`, `set_everyone`, `send_reply`, `sort_reply`, `file_reply`,
`save_profile`, `change_settings`, `begin_batch` and `retry_action` only work after
you said yes to exactly what they are about to do. Stopping a send, and a changed
setting that sends or tells companies less, need none. While automatic sending is
on, a few of those ask too, such as turning off the mailbox check, because Outis
then no longer sees who answered. Outis asks you itself, in one of two places:

- **A box in the chat**, when your client can show one and the whole question
  fits in it. Claude Code shows 3 lines and hides the rest, so only short
  questions go there. Nothing is preselected.
- **The Automation page** of the web UI, for everything else. It shows who it
  goes to, which of your details it gives and the whole text. Once you approved
  it, the agent calls the tool again with the same arguments.

A yes works once, for 15 minutes, and only for what was shown: a changed
address, text or setting needs a new one. "Don't allow" ends the request. If you
close the box, nothing happens and the request waits on the page. After a no the
same question gets no box for 5 minutes, and after 6 boxes or opened pages without
a yes in 10 minutes the rest only waits on the page. Text with
characters you couldn't see is refused. No tool takes an approval as an argument (the old `approval_id` of
`retry_action` is ignored), so a client that auto-approves every tool cannot
send, or do anything else on that list, by itself.

The separation has limits. The box is answered through your client, so a client
set up to answer such boxes by itself (Claude Code's `Elicitation` hook) gives up
the approval. The page only accepts a browser's same-origin form
post, but an agent that can run commands or drive your browser can still approve its own
requests. Don't give the agent a shell or browser for the same session, or keep
those tools on a prompt in your client.

The agent never sees a profile's mobile advertising IDs (`advertising_ids`) and has no tool to answer a broker that asks for one; that reply is a person's click.

Use `--config /absolute/path/config.yaml` if the web UI uses a non-default
configuration. Use `--profile <id>` when several profiles exist; Outis refuses
to guess. The running Outis starts Chrome and uses its own `--brokers` list. Set
`OUTIS_CHROME_URL` for it to attach to an already-running Chrome's DevTools endpoint
instead. `--chrome-path` works only with `--demo`. Leave Chrome
visible for manual verification; `--headless` is intended for fixture tests or
workflows that do not need intervention. Keep stdout reserved for MCP messages;
diagnostics go to stderr.

## Try fictional data first

Set the MCP arguments to `["mcp", "--demo"]`, or add a second server named
`outis_demo` with those arguments and the same two tool approval overrides.
Restart that server to create a fresh demo.

Ask Codex:

> Use Outis's demo. List the pending tasks, prepare the simple form and
> multiple-step form as a batch, and show me the fake profile and destinations.
> After I approve, complete them and record the evidence.

The demo's tasks include a simple form, multiple steps, required-field validation,
simulated human verification, a confirmation link, and a rejected submission.
It uses a fictional Norwegian profile and a private temporary directory. No
real SMTP, IMAP, or broker connections occur. The only HTTP destination allowed
for the fixtures is the demo's own loopback listener. Outis
also has a fictional American there, whose Forms page has more local forms for the
Firefox plugin.

`get_status` returns `demo_config_path`. To view the same results in Outis, run:

```bash
./outis --config /path/returned/by/get_status/config.yaml serve --port 8081
```

Keep the MCP process running while interacting with the demo forms. The data
and screenshots remain in the printed temporary directory after it ends, so
you can review them in the web UI; remove that directory when finished. A
restarted demo has a new directory and new local URLs.

## Normal workflow

Ask **“What needs me in Outis?”** The agent calls `get_overview` and goes on from
there: missing setup, letters to send, replies to answer.

Batches are only for web forms, confirmation links and single removal emails. Ask
**“Handle my pending removal tasks.”** The agent should:

1. Read status and pending tasks. Optionally scan new replies first.
2. Prepare explicit task IDs, and explicit broker IDs only when you also want
   new removal emails. Show you the profile fields, destinations, and email
   drafts returned by `prepare_batch`.
3. Call `begin_batch`. Outis asks you, in a box or on the Automation page
   ([how approval works](#how-approval-works)). Each approval starts one batch, expires after 15 minutes, and
   covers only those tasks and email recipients in that profile. An approval cannot be spent by
   a different preview or after the profile or broker settings change.
4. Open a task, inspect its text and controls, then fill/select or click using
   references from the latest snapshot. Personal values can be filled by
   `profile_field` without the agent inventing missing information.
5. After each click, record visible evidence of progress, acceptance, or a
   problem. `get_screenshot` returns an MCP image for visual inspection.
6. End the batch after reporting completed tasks and those needing your help.

Letters in a broker's language carry the English copy when `options.english_copy` lists their kind (off by default), in the preview and in `send_email` alike; changing the setting ends an approved batch. MCP does not write complaint letters.

A batch can contain up to 100 explicit items
and have at most five browser sessions open. The approval digest covers the options, the profile, the sending account (from address, SMTP host, port, username and TLS; never a password) and the broker entries, so a change to any of them requires a new preview. Ending the batch, disconnecting the client, or restarting
Outis closes its browsers and revokes authorization. Cookies and intermediate
form state live only for the current browser session.

## Tools

| Tools | Purpose |
| --- | --- |
| `get_status`, `list_brokers`, `list_tasks`, `get_task` | Inspect the selected profile, eligible brokers, task details, source replies, and previous attempts. Lists are paginated: `offset` and `limit` (at most 100; a larger value is clamped), and `next_offset` is present only when another page exists. `list_brokers` returns `id`, `name`, `has_email`, `website`, `opt_out_url`, `region`, `category`, `countries` and `language` for each broker; the address itself and the research notes are not part of it. |
| `get_overview`, `get_progress` | How things stand: setup steps left, every company by who acts next, and how the last approved send is going. `get_overview` also says when a newer Outis is out (`new_version`); only you can install it. |
| `open_page` | Open one of Outis's own pages for what only you can do there, such as entering the passphrase. A browser opens only when Outis runs on this computer for it alone and there is a desktop; otherwise you get the address, which for a container is the one it knows itself by. |
| `get_letters`, `send_letters` | Read the letters to the companies behind the big people-search sites, in full, and after your yes send them or the ones you name. Sending goes on in the running Outis when the chat closes. `stop` ends it after the letter in hand, without asking. |
| `set_everyone` | After your yes, start writing to all other data brokers, a few each day by automatic runs. Stopping doesn't ask. |
| `prepare_batch`, `begin_batch`, `end_batch` | Preview explicit work, start it once you said yes, and revoke authorization. |
| `scan_inbox` | Read the configured inbox and classify replies for the selected owner; never archive or open links. |
| `list_unmatched_replies` | Read-only: recent mail that looks like a reply but matched no broker, newest first, at most 100 emails with long fields cut. |
| `list_replies`, `get_reply` | Read-only: the stored replies, or only those that need you, and one reply with its conversation. Long texts are cut. `sender_unconfirmed` marks an email whose sender nobody confirmed, and `sender_not_checked` one stored before Outis kept the result. |
| `send_reply` | After your yes, answer one email. The box shows the address, the whole text, whether the sender was confirmed, and whether an answer already went out. Outis picks the address; the tool has no argument for it. Refuses while a send is running, in a dry run, and for dates of birth, ID numbers and advertising IDs. |
| `sort_reply` | After your yes, correct what a reply means, or leave it unanswered with `leave`. The box says how it is sorted now and what follows, such as no more letters until a date or an approved form reply that may go out. |
| `file_reply` | After your yes, file one email from `list_unmatched_replies` under its company. The email then counts as the company's answer, so the box shows who sent it, whether the sender could be confirmed and how it starts. An unconfirmed sender stays marked. An email Outis already stored is refused. |
| `send_email` | Send one reviewed email through the existing sender, respecting manual mode, dry-run, cooldown, daily cap, and rate limit. The result always has `sent` and `outcome` (`submitted`, `unknown`, `skipped`, `dry_run`, `demo` or `needs_user`); a letter that certainly did not go out, or a missing passphrase, is an error and can be tried again; when a rule stopped it, `reason` is `cooldown`, `daily_limit` or `manual_send`; `problem` explains a `needs_user`. |
| `get_profile`, `save_profile` | Read your details, and save changed ones after your yes. They also work before setup. A field left out stays, an empty one is cleared. A saved date of birth, ID number or advertising ID is mentioned but never returned (the letters themselves can hold a date of birth; an ID number is taken out of them); ID numbers, advertising IDs and mail accounts are entered in the web app only. |
| `get_settings`, `change_settings` | Read and change limits, regions, exclusions, automation and which fixed letters are approved. A change that sends or tells companies less is saved at once. Anything else needs your yes, once for the whole call, and then all of it is saved or nothing. Mail servers, passwords, keys and your own broker list file are changed in the web app only. If a change lets automatic runs do more, the question names what they do and which protections against a second letter are off. |
| `open_task`, `observe_page`, `get_screenshot` | Open an approved form/link and inspect the persistent browser. Opening a confirmation URL can itself perform an action. |
| `browser_action` | `fill` a text field, choose a select option by value/text, set a checkbox/radio using `true`/`false`, or `click` a current control. No arbitrary JavaScript or selectors. |
| `record_result` | Save `progress`, `submitted`, `needs_user`, or `unknown` with evidence against the existing task. |
| `retry_action` | After a separate yes from you, release an uncertain attempt for retry using its action key and either an approved `task_id` or `broker_id`. Accepted submissions cannot be released. |

Every change saved through `save_profile` or `change_settings` adds a line to
`assistant-changes.log` in the configuration directory: when, which assistant,
and each setting before and after. For your details and your own letter it has
only the name of the field. It keeps the newest 300 lines.

## What the interface promises

The tool list is checked by a golden test (`internal/mcpserver/testdata/surface.golden.json`, run by `go test ./...`). It covers every tool name, argument name, type, required-ness and allowed value, every output field name and type, the tool annotations and the descriptions. A change to any of them fails the test until the golden file is updated on purpose, so the interface cannot drift by accident. Adding a tool, an optional argument, an enum value or an output field is allowed; renaming or removing one is a breaking change. One was made on purpose while this is experimental: `retry_action` no longer returns `approval_required`, `approval_id` and `approve_with`, because a call without your yes is now an error. The wording of `instructions`, `note`, `approve_with` and error messages is not covered: read them, do not parse them. Schemas stay plain so every client accepts them: no root `oneOf`/`anyOf`/`allOf` (Claude rejects the whole tool list over one), no type unions such as `["null","array"]`, only `type`, `properties`, `required` and simple keywords like `enum`, `minItems` and `maxItems`. `TestSchemasArePortable` enforces this, so rules like "exactly one of" live in descriptions and runtime checks. `outis mcp` stays experimental until it is promoted: the test makes a change visible, it does not yet promise none. [stability.md](stability.md) has not changed.

## Evidence, interruptions, and privacy

Submitting completes the task. It does not remove any data. An email send means
SMTP accepted a message. A form receipt means the request was accepted. Existing
pipeline records move to **Awaiting response** after form acceptance and to **Link opened**
after a confirmation link, never automatically to **Confirmed** from a click. The existing reply classifier still handles
brokers' later confirmation emails. Form-only work is visible in Tasks even
when there is no previous email record in Pipeline.

The action journal is written before a click, confirmation GET, or email send.
If the process crashes or the result is uncertain, the agent must inspect the
page, mailbox, and previous attempts before proposing a retry. An observation
does not release that safeguard. Native invalid forms can be corrected without
submitting them; server-side rejection or ambiguous receipts stay open for
review. The current receipt check is conservative and recognizes English
acceptance text; other languages may need manual review. The agent quotes the
receipt text from an untrusted page, so a page can phrase a fake receipt that
the check accepts. The evidence is recorded for you to read, not as proof.

For CAPTCHA, login, identity documents, or missing profile information, the
agent stops. Complete the step in the visible browser, then ask it to
`observe_page` and continue. It never solves CAPTCHA or uploads identity files.
Embedded frames, custom controls, shadow DOM, and popup-based workflows may
need manual completion; only standard visible controls in the main document
are automated.

Destinations come from that broker's trusted local `website` and `opt_out_url`:
exactly those hosts and their `www.` form, never subdomains and never domains an
agent invented or pulled from an email. A form host outside the broker's own
website domain (OneTrust, Google Forms, Smartsheet and the like) can hold other
companies' forms, so page loads there also stay on the catalog entry's form: its
path and the pages below it, with the same query IDs (`orgid`, `formid`) and the
same form in a `#/` route. Google's answer page and the other pages of a OneTrust
account that name no form stay allowed. A next step at an unrelated path on such a
host is refused, and so is a confirmation link there; do those by hand. The connected IP is checked too: a page served from a private address
stops the session and is never shown to the agent. URLs need HTTPS and a public
address. Redirects, frames, subresources and form traffic outside those hosts are
blocked, which also blocks third-party CDNs and verification services the catalog
doesn't cover; some real sites will need manual handling. An unexpected
destination pauses the session until you review the catalog, end the batch and
prepare a new one. The agent cannot widen the scope through a tool call.

SMTP/IMAP passwords, browser cookies, and password-field values are not returned
by tools. Profile details, page text, email bodies, confirmation URLs, and
screenshots can contain personal data and are provided to the MCP client/model
when requested. Treat all broker email and page content as untrusted data.
Screenshots are withheld while recognized credential or identity fields are
visible, including password and one-time-code fields.
Local history and screenshots remain sensitive files under the existing Outis
configuration directory. Use one automation workflow at a time: the journal
coordinates MCP actions, while manually submitting a form in another browser
or sending through another UI is outside its duplicate protection.

## Known limits

This feature is experimental. Known limits:

- **Tested on fixtures and the demo, not on real broker forms.** CI runs the
  MCP server tests and the demo form workflow on Linux, macOS and Windows (the
  `cross-platform` job), starts `outis mcp --demo` as a real process over stdio
  and checks that stdout carries only JSON-RPC, and runs a second client against
  it (the `mcp-interop` job: the official MCP Inspector CLI and the TypeScript SDK,
  independent of the Go SDK the server uses). Codex is also tried by hand, and
  Claude Code 2.1.358 with a running Outis and made-up data. Not
  covered: real broker forms, Claude Code and other clients in CI (clients that
  need a model are tried by hand), and the Windows and macOS runs of the second
  client (it runs on Linux only).
- **Some real sites will be blocked.** Only the catalog's exact hosts (and their
  `www.` form) are allowed. Third-party CDNs and verification services outside
  the catalog are blocked, and on a form host outside the broker's own domain,
  such as OneTrust, page loads must stay on the catalog entry's form.
- **You still handle the hard parts.** CAPTCHA, login, identity checks and
  embedded forms need you.
- **Google GenAI Python SDK crashes on the tool schemas.** `mcp_to_gemini_tool`
  in google-genai 3.12.0 (tested) raises `AttributeError: 'bool' object has no
  attribute 'items'` on any schema containing `additionalProperties: false`,
  and every Outis tool has it. The server keeps the keyword on purpose: it
  makes the server reject mistyped argument names. Upstream tracks the bug
  (googleapis/python-genai #2476). Until a release fixes it, strip the keyword
  from your client-side copy of each tool before converting; the server and its
  schemas are unchanged. Against an earlier `outis mcp --demo`, with about half of
  today's tools, this converted them all and kept `enum` and `required` (the SDK
  itself drops `minItems` and `maxItems`). Whether the Gemini API accepts the result was not tested.
  [examples/gemini_mcp_tools.py](../examples/gemini_mcp_tools.py) runs it:

  ```python
  def strip_additional_properties(node):
      if isinstance(node, dict):
          return {k: strip_additional_properties(v) for k, v in node.items() if k != "additionalProperties"}
      if isinstance(node, list):
          return [strip_additional_properties(v) for v in node]
      return node

  def to_gemini_tool(mcp_tool):
      field = "input_schema" if hasattr(mcp_tool, "input_schema") else "inputSchema"  # mcp 2.x / 1.x
      fixed = mcp_tool.model_copy(update={field: strip_additional_properties(getattr(mcp_tool, field))})
      return _mcp_utils.mcp_to_gemini_tool(fixed)  # from google.genai import _mcp_utils
  ```

  `_mcp_utils` is a private module, so pin the SDK version.
- **Receipts are judged in English only,** and a completed form means the request
  was accepted, not that the broker erased your data. Anything it can't confirm
  stays unknown for you to review.
- **Approval has limits.** The agent can't approve its own requests through the
  tools, but one that can run commands or drive your browser could.
- **The extension file was not tried in the Claude desktop app yet.** A test unpacks
  it and runs the program in it against a running Outis.
- **One of each per chat:** one batch at a time, and at most five open tasks.
- **Windows:** the connection to the running Outis builds there but was not tried.
  The file's protection relies on your user folder's permissions.

## Feedback

Tried it? Whether it worked or not, tell us through the
[MCP feedback form](https://github.com/justinjdev/outis/issues/new?template=mcp_feedback.yml).
Include the client you used, your Outis version (`outis --version`) and the
broker involved. Don't paste personal data. Report security problems privately,
following the repository's security policy.

## Contributor verification

`go test -race ./...` covers real MCP schema discovery, profile isolation, batch scope and expiry, duplicate prevention, SMTP limits and recovery, and the local forms with Chromium. No real mailbox or broker is needed. Browser tests use an installed Chrome or Chromium (set `OUTIS_TEST_CHROME` to its executable if needed) and skip when there is none; CI requires it. Check the demo's completed tasks, screenshots and pending review in the web UI before trying a small, explicitly approved real batch.
