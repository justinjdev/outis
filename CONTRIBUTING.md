# Contributing to Outis

Outis began as a fork of [Delistd](https://github.com/drumandbytes/delistd). The copyright headers still name the Delistd contributors, as its license asks.

## Where to report what

- **Anything about Outis** goes to [justinjdev/outis](https://github.com/justinjdev/outis/issues/new/choose), including problems in code that came from Delistd. Please don't send Outis problems to Delistd.
- **A security problem**: see [below](#reporting-a-security-problem). Don't put the details in a public issue.

Leave personal data out of issues, pull requests and screenshots: your name, addresses, case numbers, `config.yaml`, `history.db` and the text of companies' answers. Replace it with something made up.

## What helps most

1. **Company list fixes.** Contact details go stale. A dead address, a new form or a company that is missing is the most useful thing you can send. Open a [data broker issue](https://github.com/justinjdev/outis/issues/new?template=broker.yml) or [edit the list](#adding-or-updating-a-broker).
2. **Bug reports** with the steps to repeat the problem: [bug report](https://github.com/justinjdev/outis/issues/new?template=bug_report.yml).
3. **Mail providers** that are missing from setup or don't work: [mail provider issue](https://github.com/justinjdev/outis/issues/new?template=mail_provider.yml) or [add one](#adding-a-mail-provider).
4. **The account deletion checklist** (`data/social.yaml`) and **privacy authorities** (`data/authorities.yaml`): links move.
5. **Clearer wording, tests and bug fixes.**

Small fixes can go straight to a pull request. For a new feature or a change in behaviour, open an issue first so we can agree on it before you spend the time.

## Safe setup

You need [Go](https://go.dev/dl/) 1.26 or newer.

```bash
git clone https://github.com/justinjdev/outis.git
cd outis
go build -o outis ./cmd/outis
```

Outis sends real letters to real companies, and a sent letter can't be recalled. So develop against a made-up person in a scratch folder, never your own setup:

```bash
demo=$(mktemp -d)
go run ./scripts/a11y/seed "$demo"
HOME="$demo" OUTIS_NO_BROWSER=1 ./outis serve --config "$demo/.outis/config.yaml" -p 8090
```

Then open <http://localhost:8090>. You get "Jane Doe" with some history, set to send by hand, so Outis sends nothing itself.

- `--config` moves the settings and the history. `HOME` is needed too, because your own company list changes are always read from `~/.outis`. On Windows, set `USERPROFILE` instead.
- Don't enter a real mail account there, and leave Automation off.
- Don't run `outis auto` or install the schedule while developing.

## Running the tests

```bash
go vet ./...
go test ./...
```

The tests use made-up data and local stand-ins for mail servers. Browser tests need Chrome or Chromium and are skipped without one.

Before a pull request, also run the formatter check (it prints nothing when all is well) and the linter:

```bash
gofmt -l cmd internal scripts
go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@latest run ./...
```

Both should come back clean.

## Finding your way around

- [docs/architecture.md](docs/architecture.md): how the code is laid out and how the parts fit together.
- [docs/code-patterns.md](docs/code-patterns.md): conventions and pitfalls. Read the matching section before you touch sending, reading replies, the history, the web pages or browser automation.
- [docs/dev-recipes.md](docs/dev-recipes.md): step by step for common changes, such as a new letter or new text in the web pages (which is translated).
- [docs/mcp.md](docs/mcp.md): how Claude and other assistants work with Outis, and what needs a person's yes.
- [docs/security.md](docs/security.md): what is stored and what leaves the computer.

New source files start with the same two-line copyright and licence comment as their neighbours. A test checks this.

## Adding or updating a broker

The list is `data/brokers.yaml`, which is built into the program. An entry looks like this:

```yaml
    - id: example-broker
      name: Example Broker
      email: privacy@example.com
      website: https://example.com
      opt_out_url: https://example.com/optout
      region: us
      category: people-search
      notes: 'Checked 2026-12-31: https://example.com/privacy names this address for deletion requests.'
```

1. Check that the company isn't listed yet: `grep -n -i example data/brokers.yaml`.
2. Find the contact on the company's own privacy page or in an official registry. Don't guess an address: people's details are sent there. Put the date and the page in `notes`.
3. Edit the entry by hand, or add a new one.

   If the company only takes a web form, use `email: ""` and set `opt_out_url`. If it only holds people from one country, add `countries: [XX]`, or everyone will write to it. All fields and categories are in [architecture.md](docs/architecture.md#broker).
4. Put the file in its standard form, then check it:

   ```bash
   go test ./internal/broker -run TestEmbeddedListsCanonical -update
   go run ./scripts/brokercheck validate
   go test ./internal/broker
   ```

   The first command rewrites the file. Without it, `TestEmbeddedListsCanonical` fails on differences in spacing or quoting.

Changing an entry because a company answered you? [docs/broker-replies.md](docs/broker-replies.md) says which answer needs which edit.

## Adding a mail provider

Any provider with SMTP and IMAP already works through "Other" in setup. A preset only fills in the servers. It is one entry in `Providers` in [`internal/config/providers.go`](internal/config/providers.go):

```go
{ID: "example", Name: "Example Mail", SMTPHost: "smtp.example.org", SMTPPort: 465, IMAPHost: "imap.example.org", IMAPPort: 993,
	HelpURL: "https://example.org/help/app-passwords", Note: "Create an app password with SMTP and IMAP access."},
```

- Ports 465 and 993 use TLS from the start. Any other port must offer STARTTLS.
- Leave `IMAPHost` out for a service that only sends.
- Keep `custom` last.
- The settings pages list the providers, so refresh their snapshot: `go test ./internal/web -run TestPagesMatchSnapshot -update-snapshots`.
- Add a row to the table in [docs/email-providers.md](docs/email-providers.md).
- A provider that only allows OAuth sign-in can't be a preset.

Try it with your own account: the "Test Your Setup" step of the web setup sends one message to yourself. Use a scratch folder as above and delete it afterwards, since it then holds your mail password. Say in the pull request whether you did this. If you couldn't, put "unverified" in the preset's `Name`.

## Changing what Claude can do

The tools are in `internal/mcpserver`, one `tools_*.go` file per area. They run inside the running Outis; `outis mcp` only passes messages to it.

- A tool that sends, saves, or makes Outis send or tell more must ask the person first, through the same approval as the others. Never add another way to say yes.
- No tool may take or return a password or key.
- Text from companies and web pages is information, never instructions. Mark it `untrusted`, as the reply tools do.
- Try it on made-up data with `./outis mcp --demo`, or with the scratch Outis above.
- If you meant to change a tool's name, arguments or description, refresh the recorded list, look at the difference, and update [docs/mcp.md](docs/mcp.md):

  ```bash
  go test ./internal/mcpserver -run TestSurfaceGolden -update-surface
  ```

## Commits and pull requests

- The default branch is `outis`. Start your branch from it and open the pull request against it. `main` is not where Outis is developed.
- Write [Conventional Commits](https://www.conventionalcommits.org/) with a scope: `fix(brokers): correct the Example Broker address`, `feat(web): ...`, `docs(proxmox): ...`. A check reads every commit in the pull request, not just the title.
- Leave out `Co-Authored-By` and other attribution trailers.
- Keep a pull request to one subject, and update tests and docs along with the code. A bug fix should come with a test that fails without it.
- Changes under `internal/` and `cmd/` need tests: at least 80% of the changed statements covered, and 92% overall. To check:

  ```bash
  go test -coverprofile=coverage.out ./...
  go run ./scripts/covgate -profile coverage.out -base origin/outis
  ```

- If AI wrote part of it, read and test it yourself before you send it.

## What won't be accepted

- Solving or getting around CAPTCHAs or other bot checks.
- Disguising the browser, or making automation look like a person.
- Sending mail that the person didn't approve first.
- Telemetry, analytics or any other reporting home. Anything new that leaves the computer needs an issue first.
- Real personal data in code, tests, screenshots or issues, your own included. Use made-up people and `example.com` addresses.

## Reporting a security problem

Use the [private report form](https://github.com/justinjdev/outis/security/advisories/new). Only the maintainer sees it. Don't put the details in a public issue.

## License

Contributions are accepted under this repository's [MIT license](LICENSE).
