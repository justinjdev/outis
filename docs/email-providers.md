# Email account and sending

How Outis sends your requests and reads replies, which providers work, and the sending limits.

Outis sends from your own account over SMTP and can read replies over IMAP. Pick your provider in setup; it fills in the servers. You enter your address and an **app password**, a separate password your provider generates for apps. Never use your main password.

| Provider | What you need | Notes |
|---|---|---|
| Gmail | [App password](https://myaccount.google.com/apppasswords) (needs 2-Step Verification) | ~500 emails/day |
| Proton Mail | [Proton Mail Bridge](https://proton.me/mail/bridge) on the same machine, paid plan | Use the password Bridge shows; its self-signed certificate is accepted because it only listens on localhost. Proton has hourly and daily sending limits that depend on your account ([details](https://proton.me/support/email-sending-limits)); lower `daily_send_limit` if you hit them |
| Fastmail | App password with IMAP + SMTP | |
| mailbox.org | Application password | |
| Posteo | Your address and password | |
| iCloud Mail | App-specific password | SMTP on port 587 (STARTTLS) |
| Amazon SES | SES SMTP credentials, From address/domain verified in SES | Send-only: monitor replies on a separate mailbox; change the region in the host if yours isn't `eu-west-1` |
| Outlook.com / Hotmail / Live | Not supported | Microsoft ended password sign-in for apps on personal accounts |
| Anything else | Choose "Other" and enter the SMTP (and optionally IMAP) server | |

Ports 465 (SMTP) and 993 (IMAP) use TLS from the start; any other port must support STARTTLS. Outis never sends your password unencrypted. Provider missing or broken? [Open a mail provider issue](https://github.com/justinjdev/outis/issues/new?template=mail_provider.yml) or [add it](../CONTRIBUTING.md#adding-a-mail-provider).

**Limits.** Outis caps itself at 450 emails per rolling 24 hours (`options.daily_send_limit`), under Gmail's ~500. Check your provider's cap and lower it if needed; if the provider refuses a send because a cap was hit, Outis says so (and names the provider) instead of blaming your settings. The limit belongs to the mailbox: profiles that send through the same SMTP host and username share one count, and account deletion emails count too ([multi-profile.md](multi-profile.md#history-scoping)). Sending stops after three authentication failures in a row.

**Reading replies.** IMAP connections give up after 30 seconds to connect and 60 seconds per command, and one inbox scan after 5 minutes, so a hung server cannot stall a cycle or the web app. Replies from a sender no receiving server vouched for are stored for review but do not change a request's status ([broker-replies.md](broker-replies.md)).

**Automation.** Settings, Automation has your system run Outis every `schedule.interval_hours` hours (6 by default), or only while the app is open. A run checks the mailbox and, if you approved it, emails the brokers that are due ([commands.md](commands.md#how-it-behaves)).

**No credentials at all.** Choose "I'll send the emails myself" in setup (or `options.send_mode: manual`). Outis then never sends anything: the Brokers page offers each ready-to-send email with an "Open in mail app" button and a **Mark sent** button.
