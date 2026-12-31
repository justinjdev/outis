# Design: Outis, a hands-off fork of Delistd

One Go service that runs unattended in a Proxmox container. It began as a fork of Delistd v3.10.3 (MIT). The earlier plan for a separate TypeScript browser worker is dropped; `worker/` holds the read-only page checker that led to that decision.

## How a site is handled

| Route | Used when |
|---|---|
| Email | The broker takes requests by email. Outis already does this |
| Covered elsewhere | An opt-out at another broker is expected to clear it (`also_covers`) |
| Not covered | None of the above. Shown plainly, never nagged about |

## Rules

1. Nothing needs a person after setup.
2. No CAPTCHA solving or bypassing, and no disguising the browser. A form with a CAPTCHA is left to the person.
3. A form counts as submitted only when the page confirms it. A click alone does not.
4. A block is reported and not retried in a loop.
5. "Covered elsewhere" is an expectation until a removal is seen.
6. No real request goes out until the user has approved the first one.

## Order of work

1. Done: fork, Texas letter (`tdpsa`), `also_covers`.
2. Send the operator letters (findings-forms.md, "Who runs which site") and see what each company does. The web UI's Letters page shows them all and sends the ticked ones once approved. Setup picks the Texas letter for a Texas address.
   When a company answers "use our web form", `internal/formreply` asks once, in the same thread, to have it handled by email. It is off until the person approves the wording on the Letters page, and a changed wording needs a new approval. Companies that insist go under "Needs you".
3. Tried and removed: running the 411.com form from the command line. The live site answered headless Chrome with a Cloudflare check.
4. Not started: finding a listing first, for the forms that need one.
5. Login for the web UI, then the Proxmox installer. Done: `internal/web/login.go`, `scripts/proxmox.sh`.

## Name and look

The interface is called Outis. So are the command, the data folder and the code; changes from Delistd are no longer merged. The look is a Greek eye amulet: the ring counts every company in scope, at most 60 parts, and goes dark as they confirm. Yellow is used only for "this needs you". Home, Letters, Replies and Settings are the whole menu; the broker list, history and accounts sit under Settings.

## Known gaps

On 2026-12-31 the live 411.com/Whitepages form served a Cloudflare check to headless Chrome with its own user agent, and the check did not clear within 15 seconds. The same page had opened in a visible Chrome window earlier that day.  Whitepages now goes by email instead: its Consumer Privacy Rights page names privacyrequest@whitepages.com. No letter has been sent yet, so whether email alone is enough is unknown.

What each form needs is in [findings-forms.md](findings-forms.md).
