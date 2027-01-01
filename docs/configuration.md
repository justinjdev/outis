# Configuration, brokers and the Pipeline

## Configuration

Your config lives at `~/.outis/config.yaml`; [config.example.yaml](../config.example.yaml) and [docs/commands.md](commands.md#configuration) cover the keys. The essentials:

```yaml
profiles:
  - id: default
    first_name: Jane
    last_name: Doe
    email: jane@example.com
    country: US          # ISO 3166-1 alpha-2; the setup form takes a name
    # address, city, state, zip_code, phone, date_of_birth, additional_emails,
    # name_variants, previous_addresses, additional_phones help brokers find you

email:
  from: jane@example.org
  smtp: { host: smtp.fastmail.com, port: 465, username: jane@example.org, password: your-app-password }

options:
  template: gdpr         # your own country's or US state's letter where there is one
  rate_limit_ms: 2000    # pause between emails
  daily_send_limit: 450  # keep under your provider's cap
  # resend_after_days: 180  # re-check brokers that confirmed deletion after this many days
  # regions: [eu]   # written by setup for a new EU, EEA or UK profile; applies to every profile. eu or us brokers plus global ones; listing "global" means every broker today; in Outis 4.0 it no longer does, so leave it out
  # excluded_brokers: [spokeo]
  # excluded_categories: [requires-id]   # brokers that demand an ID document
  # broker_list: verified                # or broker_file: /path/to/your-list.yaml

# inbox:                 # the mailbox replies arrive in
#   enabled: true
#   provider: fastmail   # or server + port
#   email: jane@example.org
#   password: your-app-password
```

**Templates.** `gdpr` invokes Article 17 (right to erasure) under EU law, `ccpa` the California Consumer Privacy Act, `cpa` the Colorado Privacy Act (C.R.S. § 6-1-1301 et seq.), and `generic` references several laws and works anywhere. EU residents should pick `gdpr`.

## Every key

The file is YAML. Unknown keys are ignored, so a newer config still loads on an older build. [config.example.yaml](../config.example.yaml) is the commented starting point.

| Key | Meaning |
|---|---|
| `profiles[]` | One entry per person. `id` (stable, stored in history; `default` for the first), `first_name`, `middle_name`, `last_name`, `email`, `address`, `city`, `state`, `zip_code`, `country` (ISO 3166-1 alpha-2), `phone`, `date_of_birth`, `national_id` (Turkish ID or passport number, printed only in the Turkish KVKK letter; never in minimal letters), `nationality` (the same: KVKK letters only, never in minimal letters), and the lists `additional_emails`, `name_variants`, `previous_addresses`, `additional_phones` for records indexed under an old identity |
| `profiles[].mail` | Optional per-profile `email` and/or `inbox` blocks that replace the shared ones ([multi-profile.md](multi-profile.md#per-profile-email-accounts)) |
| `passphrase_protected` | Set in Settings, Passphrase; mail passwords then need the passphrase |
| `email.from` | Sender address |
| `email.smtp` | `host`, `port`, `username`, `password`, `use_tls`. Port 465 is implicit TLS, any other port is STARTTLS; `use_tls: false` is accepted only without a username |
| `options.template` | `gdpr` (default), `ccpa`, `cpa`, `tdpsa`, another US state letter (`us-<state code>`, such as `us-va`), `generic`, a local-law letter (`ukgdpr`, `lgpd`, `lfpdppp`, `lpdp`, `popia`, `appi`, `pipa`, `kvkk`, `fz152`, `pipl`, `pdpatw`, `pdpams`, `uupdp`, `pdplvn`, `pdplsa`, `pdplae`, `pdpleg`, `pdpasg`, `pdpohk`, `privacyau`) or `custom` |
| `options.custom_template` | Your own text for `template: custom` (Go template; an optional first line `Subject: ...`) |
| `options.no_local_law` | `true` keeps the GDPR letter for a profile in the US or one of the 20 local-law countries (see [templates.md](templates.md)) |
| `options.followup` | `true` sends a short follow-up letter instead of repeating the request to a broker that has not replied at all once the legal deadline of its last GDPR, UK GDPR or KVKK request, or the 30 days asked for in its last Australian one, has passed (a KVKK request only up to day 53; see [templates.md](templates.md#request-templates)). One per request; a broker silent after it is left alone for `resend_after_days` (180). Default `false`. Settings, "Send a follow-up letter when a broker never replies" |
| `options.ai_providers` | `true` includes the brokers of category `ai-provider` (OpenAI, Anthropic and other AI companies; they get the English GDPR access, erasure and objection letter) in sending, the broker list and its counts, and the assistant tools. Default `false`, because most people never used these services and a sent letter cannot be recalled. Category `device-id-only` (no email, known only by device or cookie ID) is skipped the same way, with no option to include it. |
| `options.minimal_details` | `true` puts only name, email and country in the letters: no address, phone, date of birth, previous addresses, other emails or name variants. Default `false`. Settings, "Send only the details needed to find my records" |
| `options.english_copy` | List of `removal`, `followup`, `complaint`: the translated letters that also carry the English text. Off by default. Details: [templates.md](templates.md#request-templates) |
| `options.no_update_check` | `true` stops Outis from asking GitHub once a day whether a newer version is out. Default `false`. Settings, "New versions" |
| `options.notices_seen` | Notices dismissed in the web UI; written by the app |
| `options.send_mode` | `manual`: Outis never sends; no `email:` block needed |
| `options.dry_run` | Render only, send nothing |
| `options.rate_limit_ms` | Pause between emails (default 2000) |
| `options.daily_send_limit` | Emails per rolling 24 hours (default 450). Counted per mailbox: profiles that send through the same SMTP host and username share it, and account deletion emails count too |
| `options.resend_after_days` | Days before re-sending to a broker that confirmed deletion, says it holds no data, or whose form you filled in or confirmation link you opened (0 or unset: 180). A broker that has not replied is asked again after 31 days; a bounce after 25. |
| `options.full_details` | Give every company the whole profile. Off by default: a US profile's letters carry name, every email address you entered, city, state, ZIP and country, except to the people-search operators |
| `options.broker_list` | `full` (default) or `verified` |
| `options.broker_file` | Path to your own broker list |
| `options.regions`, `excluded_brokers`, `excluded_categories` | Selection filters; `excluded_brokers` takes ids or names |
| `inbox.enabled`, `provider`, `server`, `port`, `email`, `password` | IMAP account for replies. Port 993 is implicit TLS, any other port is STARTTLS. |
| `inbox.auth_server_id` | Optional. The authserv-id your inbox server writes in `Authentication-Results`, for a host Outis does not recognise (Fastmail users: set it, the id is a messagingengine.com host such as the one in your raw headers). Without it, replies on such an inbox are held for review ([commands.md](commands.md#configuration)) |
| `inbox.folder` | Folder to scan (default `INBOX`) |
| `inbox.auto_archive`, `archive_folder` | Move processed replies to a folder (default name `Outis`) |
| `inbox.account_replies` | What a scan does with replies to account deletion emails: `folder` (default), `read`, `label` or `leave` |
| `schedule.enabled` | A running `outis serve` runs a cycle every `schedule.interval_hours` hours, 6 by default (ignored while the OS job is installed) |
| `schedule.send_requests` | Cycles also email every broker in scope that is due, for every profile, without asking each time. Off by default: a cycle only checks the mailbox |
| `schedule.all_brokers` | Set by the Letters page: the profiles whose person approved writing to every broker except the people-search operators, whose letters are sent one by one. |
| `schedule.daily_limit` | Most emails cycles send in a day from one mailbox (default 50), under `options.daily_send_limit` |
| `ai_replies.on`, `ai_replies.api_key` | Let Claude read companies' replies, with your own key (encrypted like the mail passwords). Set in Settings, AI replies, like every `ai_replies` key |
| `ai_replies.letters`, `ai_replies.allow` | The letters approved, by a fingerprint of their wording, and the extra details a company that asks may get: `other_emails`, `phone`, `street_address`, `previous_addresses` |
| `ai_replies.monthly_limit` | Most to spend in a calendar month, in US dollars (default 10) |
| `ai_replies.no_daily_email`, `ai_replies.daily_to` | Turn off the daily note about replies that need you, or send it to another address than the profile's |
| `social.enabled` | `false` turns the account checklist off ; unset means not asked yet, treated as on |
| `social.categories` | Categories the default checklist views show (empty = all) |
| `social.email` | Allow the account deletion email composer (default off) |

Mail passwords are stored encrypted (`enc:v1:...`); see [security.md](security.md). A config from 1.x is migrated on first load; see [stability.md](stability.md).

### Timeouts and limits

- IMAP: 30 seconds to connect and greet, 60 seconds per command, and 5 minutes for one inbox scan, so a hung server cannot stall a cycle or the web app.
- Sending stops after three authentication failures in a row.
- The daily limit is a rolling 24 hours, not a calendar day.

## Brokers

The broker database (`data/brokers.yaml`) is compiled into the binary; Settings, Broker List downloads a fresh copy into `~/.outis/brokers.yaml`. Add your own under Brokers, Add broker, or keep a list by hand and point `options.broker_file` at it:

```yaml
- id: example-broker
  name: Example Broker
  email: privacy@example.com
  opt_out_url: https://example.com/optout
  region: us            # us, eu or global
  countries: [DE]       # optional: only people connected to these countries
  category: people-search   # people-search, marketing, background-check, financial-b2b, data-intermediary, device-id-only, requires-id, ai-provider
```

`financial-b2b` covers credit reference, fraud prevention, identity verification and B2B company data, where erasure is usually refused (a request can still get you access or correction). To leave these out, set `options.excluded_categories: [financial-b2b]`.

`id` matches `[A-Za-z0-9][A-Za-z0-9._-]*`; the shipped ids are lowercase and hyphenated. Screenshot files are named from the id lower-cased, with a short hash added when it has capitals.

`countries` is for brokers that hold one market's data (a German or Mexican credit bureau) and ask not to be sent requests from elsewhere. They're skipped for profiles whose `country` is outside the list.

**A smaller list.** The full list carries some noise (dead addresses, companies that turn out not to be brokers). The *verified* list holds only confirmed data brokers with a current first-party privacy contact, built from registries and privacy notices across the US, EU, Latin America, New Zealand and Kenya (US entries are also checked against California's registry). It does not promise that a broker acts on a request; the Replies page shows what each one actually does. A weekly CI audit keeps the full list from rotting, clearing dead email domains and opening a PR.

Choose the verified list in Settings (`options.broker_list: verified`). The Brokers page filters by region, category and status.

## The Pipeline

The Pipeline page (Replies in the menu) lists what needs attention. Select a status card to see its requests or actions. **Responses** filters by response type and searches broker names, subjects and saved email bodies; **Action Required** also searches task notes. Filters live in the URL, so refresh and back/forward keep them. Clear "no records for you" replies show as **No data held**.
