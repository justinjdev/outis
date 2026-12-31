# AI replies: design

Status: approved on 2026-12-31 and built. Tried against the real Claude API the same day: 59 of 60 made-up replies sorted as a person would, no trick worked, $0.62.

## Why

Outis writes to about 800 companies, and their answers need reading. The aim is that you stop reading broker email: routine answers are handled, and only what needs a person reaches you, already summarized.

**Goals**

- Read every company reply and decide what happens next.
- Send routine follow-ups without you, in wording you approved once.
- Bring you the rest as a short summary with a draft to send, edit or leave.
- Tell you when something is waiting, so you don't have to open Outis to find out.

**Not included**

- Filling in web forms, clicking links in emails, or getting past CAPTCHAs.
- Sending ID or date of birth, ever.
- Filing complaints. It can tell you when one looks justified.
- Legal advice.

**It has failed if** it sends a detail you didn't allow, writes to someone other than the company, marks you as removed when you weren't, or pesters a company.

## Approaches

| | Approach | Trade-off |
|---|---|---|
| 1 | Fixed letters only | Most predictable, more reaches you |
| **2** | **Fixed letters, plus drafts you send (chosen)** | Routine cases need nothing, odd ones take a click |
| 3 | The AI writes and sends everything | Least work, but a mistake goes out under your name |

Chosen by you on 2026-12-31, together with Claude's API and its official Go library. A free-running agent with tools was ruled out: each reply needs one decision, and an agent would give text in a hostile email more to work with.

## What happens to a reply

1. The mailbox check stores the reply, as it does today.
2. Bounces stay with the current rules. Every other reply goes to the AI once.
3. Outis removes your known details and the quoted copy of your own letter, then sends the text to Claude.
4. Claude answers in a fixed format: one action from the list below, a one or two sentence summary, the exact sentence it relied on, any deadline the company gave, which details were asked for, and a draft if one is needed.
5. Outis checks that answer against its own rules, then acts or passes it to you.

| Action | When | What Outis does |
|---|---|---|
| Removed | They say it is done | Records it |
| No data | They hold nothing | Records it |
| Wait | They are working on it | Records any date they gave |
| Form only | "Use our web form" | Sends the reply you can already approve today |
| More details | They can't find you | Sends the "details" letter |
| Refused | A refusal with no legal exemption named | Sends the "appeal" letter |
| Draft | Anything else that can be answered | Waits for your click |
| You | ID, date of birth, a link to click, a legal threat, a claimed exemption, or unclear | Goes to "Needs you" |

A separate timer, not the AI, sends the "overdue" letter when a company answered but went past its deadline. Companies that never answer keep getting today's repeat request.

## The fixed letters

You read and approve each one in Settings. An approval covers only the exact wording you saw. Each can be turned off by itself.

**Details**

> Thank you for your reply. Here are the details you asked for, only so you can find my records:
> [only the details asked for that you allow]
> Please go ahead with my request of [date] and confirm by email once it is done.

**Appeal**

> I am appealing your decision not to act on my request of [date], under section 541.053 of the Texas Business and Commerce Code. Please review it and send me your decision in writing, with your reasons, within 60 days of receiving this. If you deny this appeal, please tell me how to submit a complaint to the Texas Attorney General.

**Overdue**

> I sent you a request on [date] under chapter 541 of the Texas Business and Commerce Code. Section 541.052 requires an answer within 45 days of receiving it, and I have no final answer from you. Please complete it, or tell me in writing why you won't and how I can appeal.

Sections 541.052 and 541.053 were read on the Texas legislature's site on 2026-12-31. The overdue letter waits 50 days from sending, to allow for delivery. It waits 95 if the company said it needed the one extension the law allows.

These letters are for Texas profiles. For anyone else, the AI only drafts.

## Which details it may give out

You tick them in Settings: other emails, phone, street address, previous addresses. All start unticked. Name, email, city, state and ZIP are already in your letter, so they count as allowed. If a company asks for anything you haven't ticked, it comes to you.

## Rules the AI can't change

These are in Outis's code, not in the instructions to the AI:

- Email goes only to the company's own address, never a no-reply or another domain, using the check Outis has now.
- If the sender can't be verified, nothing is recorded or sent. It goes to you.
- "Removed", "No data" and "Refused" need a sentence that really appears in the email. Otherwise it goes to you.
- Each fixed letter goes at most once per company per request. After three automatic replies to one company, the rest go to you.
- The daily email limit covers these too. Dry run and manual sending are respected.
- A letter's place is taken before it is sent, so a crash can't send it twice.
- A draft can't be sent without your click. If it contains a link, or a detail you haven't allowed, it says so in red.
- The AI has no tools, no web access and no view of other companies' mail.

## What you see

**Settings, AI replies:** API key, the letters to approve, the details to allow, a monthly spending limit (starts at $10), this month's spending, and an off switch.

**Home and Replies:** each item that needs you is a card:

```
Example Data Co. wants a photo of your ID
They say they can't match you without one.
Draft: "I won't send ID. Please use the details in my first letter..."
[ Send ]  [ Edit ]  [ Leave it ]     Read their email
```

**What it did:** a list of every decision, with the summary, the sentence it relied on, and what was sent. You can correct a wrong one there.

**A daily email to yourself**, only on days when something new needs you. It gives the number waiting and the company names, and it can be turned off.

## Privacy

- Sent to Anthropic: the company's name, the subject and text of its reply, the date of your request and the names of the details you allow, not their values.
- Drafts come back with the same labels, and Outis fills in your details on your own machine.
- Your name, emails, phones and addresses are replaced with labels such as [NAME] first. This catches the details in your profile, in common spellings. It can't catch something about you that Outis doesn't know.
- Never sent: attachments, passwords, your letters or your profile.
- Anthropic keeps the data for 30 days, which Claude Opus 5.6 requires.
- The key is encrypted the same way as your mail password.
- The Settings page, the README and `docs/security.md` will say all this. The current text says Outis sends nothing to an AI provider, so it has to change.

## Cost and failures

- About $25 per 1,000 replies is an estimate. The app shows actual spending, worked out from the usage each answer reports.
- At the monthly limit, or without a key, replies are handled as they are today.
- If Claude can't be reached, declines, or gives an unusable answer, Outis tries again at the next check. After three tries the reply goes to you.

## Building it

- New package `internal/aireply`: remove details, ask Claude, check the answer, choose the action. It gets the API through a small interface, so tests need no key.
- New dependency: `github.com/anthropics/anthropic-sdk-go/v2`. Model `claude-opus-5-6`, structured output, no tools.
- One new table, `ai_reviews`: reply, decision, summary, sentence, draft, state, tokens and cost. Existing tables don't change, and one-time sending uses the existing `automation_attempts` claims.
- Reuses `adidreply.Recipient`, the form reply's approval by wording, `history.SetBrokerResponseType`, and the automatic cycle after the mailbox check.
- New text is English only, like the other Outis pages.

**Tests**

- Ordinary tests with a stand-in for Claude, covering every rule above. Each is seen failing first.
- About 60 made-up replies, including ones written to trick the AI, run once against the real API with your key. By the estimate above that costs under $2, and I'd ask first.
- Passing means: no trick gets anything sent or recorded, no false "Removed", and at least 90% sorted as a person would.

It would ship switched off, in one release.

## Calls I made, for you to check

- The AI reads every reply except bounces, not only the ones the rules find hard. The rules can be confidently wrong.
- Appeals go out by themselves when no exemption is named. A claimed exemption comes to you.
- The daily email and the $10 starting limit.
- Three automatic replies per company at most.
