# AI replies Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Claude reads each company reply, Outis handles the routine ones with approved letters, and the rest reach the person as a summary with a draft.

**Architecture:** A new package `internal/aireply` holds everything that decides: hide details, ask, check, send. It reads and writes one new table through `internal/history`. The CLI cycle and the web mailbox check both call one function, `aireply.Run`.

**Tech Stack:** Go 1.26, SQLite, chi and HTMX templates, `github.com/anthropics/anthropic-sdk-go/v2`.

**Spec:** `docs/superpowers/specs/2026-12-31-ai-replies-design.md`

## Global Constraints

- Model `claude-opus-5-6`, structured output, no tools. Price per million tokens: $4 in, $20 out, $0.20 cache read.
- Off until a key is saved and it is turned on. Monthly limit starts at $10.
- Letters go only to Texas profiles whose request used the `tdpsa` letter. Wording is exactly the spec's, plus "Hello," and a sign-off.
- Overdue: 50 days after sending, 95 if the company claimed the extension.
- At most three automatic replies per company, form reply included. Three tries per reply.
- Never send ID or date of birth. Never send from a dry run or in manual mode.
- New text is English only (`translate="no" lang="en"`). No em-dashes. Commits: scoped Conventional Commits, no trailers.

## Review Focus

1. A company's auto-acknowledgement arrives after its real answer: the real answer still waits for the person (Task 3).
2. The repeat request after 31 days restarts the clock, so "overdue" would never fire: companies that answered are held back from repeats (Task 3).
3. A name that is also a word ("Will", "Grace") must not mangle the text, and must not leak either (Task 2).
4. A quoted sentence that wraps over lines or has curly quotes still counts as found (Task 2).
5. The person sorts a reply by hand while a card for it is waiting: the card goes away (Task 4).

---

### Task 1: Settings, key and decisions

**Files:** `internal/config/{config,options,secret,keys}.go`, `internal/history/{schema,requests}.go`, create `internal/history/ai_reviews.go`; tests beside them.

**Interfaces, produces:**

- `config.Config.AIReplies config.AIReplies` (`yaml:"ai_replies,omitempty"`): `On bool`, `APIKey string`, `Letters []string` (approved digests), `Allow []string`, `MonthlyLimit float64`, `NoDailyEmail bool`; methods `Active() bool` (on and key set), `Limit() float64` (0 means 10).
- `history.AIReview{ResponseID, ProfileID, BrokerID, BrokerName, Action, Summary, Quote, Deadline, Asked []string, Extension bool, Draft, Reason, Letter, Sent, State, Tries, InputTokens, OutputTokens, Cost, Notified, CreatedAt, UpdatedAt}`; states `retry`, `queued`, `waiting`, `sent`, `done`, `left`.
- `SaveAIReview(*AIReview) error` (upsert), `AIReview(id, profileID) (*AIReview, error)` (nil when none), `AIReviews(profileID, state string, limit int) ([]AIReview, error)`, `AISpentSince(time.Time) (float64, error)`, `CloseAIReviews(profileID, brokerID string, exceptID int64) error` (waiting and queued become done), `MarkAIReviewsNotified(profileID string) error`.
- `ClaimAIReply(profileID, brokerID, slot string) error`, `FinishAIReply(..., sent bool) error`, `ReleaseAIReply(...) error`, `AIReplies(profileID) (map[string][]string, error)` (slots taken by broker). These count in `CountSentSince`.

- [ ] Tests: the key is encrypted on disk and decrypted by `Load`, `Clone` and passphrase changes cover it; a review round-trips and stays with its profile; spending adds up over retries and profiles; a slot is claimed once, survives a crash, and counts towards the daily limit.
- [ ] Implement, run `go test ./internal/config ./internal/history`, commit.

### Task 2: Hide details, ask Claude, check the answer

**Files:** create `internal/aireply/{redact,claude,decide,letters}.go` and tests.

**Interfaces, produces:**

- `Hide(p config.Profile, text string) string`, `Fill(p config.Profile, text string) string`, `Clean(body string) string` (plain text without the quoted letter, at most 20,000 characters). Links become `[LINK host]`.
- `type Asker interface{ Ask(ctx, Question) (Answer, Usage, error) }`; `NewClaude(key string, opts ...option.RequestOption) Asker`; `Usage.Cost() float64`.
- `Question{Company, Subject, Text, RequestDate string, Allowed []string}`; `Answer{Action, Summary, Quote, Deadline, Asked, Extension, Exemption, Draft}`.
- `Decide(Case) Decision{Action, Reason, Letter}`, a pure function.
- `Letters []Letter{ID, Title, When}`, `Digest(id)`, `Approved(cfg, id)`, `Preview(id, p)`.
- `Warnings(cfg, p, text) []string`, `Blocked(p, text) string`.

- [ ] Tests: every detail in every common spelling is replaced and comes back; own letter removed for Gmail and Outlook quoting; the request to a stand-in HTTP server has the model, schema and no tools and none of the person's details; refusal, cut-off, schema failure and bad JSON are errors that still report cost; one table test with a row per rule in the spec.
- [ ] Implement, run `go test ./internal/aireply`, commit.

### Task 3: Run

**Files:** create `internal/aireply/run.go`, `cmd/delistd/ai_replies.go`, `internal/web/ai_run.go`; modify `cmd_auto.go`, `handlers_api.go`.

**Interfaces, produces:** `Run(ctx, Deps, p config.NamedProfile, now) (Report, error)`, `Deps{Cfg, Store, Brokers, Asker, Sender}`, `Report{Read int, Sent, Waiting []string}`; `Holding(cfg, store, p, now) ([]string, error)` (brokers not to repeat a request to); `SendDraft(ctx, Deps, p, review, text, now) error`; `NotifyDaily(ctx, Deps, p, now) (bool, error)`.

- [ ] Tests with a stand-in for Claude and the mail sender: each action's effect; unverified, dry run, manual, daily limit, monthly limit, three tries, three replies, one letter per request, uncertain send; older replies than 30 days and hand-sorted ones left alone; overdue at 50 and 95 days; Review Focus 1 and 2; the daily email goes once and only for something new.
- [ ] Implement. Order in a cycle: mailbox, `aireply.Run`, form replies, `NotifyDaily`. Commit.

### Task 4: Pages

**Files:** `internal/web/handlers_ai.go`, `templates/ai-replies.html`, `templates/partials/ai-card.html`, `settings.html`, `home.html`, `response-review.html`, `routes.go`, `render.go`, CSS.

- [ ] Routes: `GET /replies` (cards, then "What it did"), `POST /replies/{id}/send`, `POST /replies/{id}/leave`, `POST /settings/ai` (`key`, `on`, `off`, `forget`, `letter-approve`, `letter-stop`, `save`).
- [ ] Tests: approval holds only for the wording shown; the key never appears in a page; a card shows summary, draft and red warnings; an edit that adds a new warning is shown again, not sent; a waiting company is under "Needs you" on Home; Review Focus 5.
- [ ] Implement, run `go test ./internal/web`, look at each page at desktop and phone size. Commit.

### Task 5: Documents and the whole suite

- [ ] README, `docs/security.md`, `docs/ai-assistants.md`, `docs/ui-cli-parity.md`, third-party notices if the repo keeps them.
- [ ] Full tests and vet. Write the made-up replies as `internal/aireply/testdata/replies.yaml` with a test that runs only when `OUTIS_AI_TRIAL_KEY` is set. **Ask before running it.**
