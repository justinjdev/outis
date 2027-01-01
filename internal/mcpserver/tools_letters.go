// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/justinjdev/outis/internal/actions"
	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/schedule"
	"github.com/justinjdev/outis/internal/template"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// closeWait is how long a service with sends of its own waits, when it closes,
// for the letter in hand, which has 30 seconds to go out.
const closeWait = 40 * time.Second

// Replaced in tests: a test binary can't be scheduled.
var (
	newOSJob    = schedule.NewJob
	osSupported = schedule.Supported
)

var lettersArea = toolArea{
	outputs: map[string]any{"get_letters": lettersOut{}, "send_letters": sendLettersOut{}, "set_everyone": setEveryoneOut{}},
	outputEnums: map[string]map[string][]string{
		"get_letters": {"sending.status": sendStatuses},
	},
}

const stopping = "stopping" // cancelled, with a letter still in hand

var sendStatuses = []string{stopping, string(actions.JobStatusRunning), string(actions.JobStatusCompleted), string(actions.JobStatusCancelled), string(actions.JobStatusPaused)}

type lettersOut struct {
	ProfileID  string        `json:"profile_id"`
	From       string        `json:"from"`
	Blocked    string        `json:"blocked,omitempty" jsonschema:"Why no letter can go out now"`
	Letters    []letterOut   `json:"letters" jsonschema:"The letters send_letters can send now, in full"`
	Others     []otherLetter `json:"others" jsonschema:"Companies that get no letter now, and why"`
	Details    []string      `json:"details" jsonschema:"Which of the user's details the letters carry"`
	Everyone   *everyoneOut  `json:"everyone,omitempty" jsonschema:"All other data brokers, which set_everyone writes to; absent when the list has none"`
	DailyLimit int           `json:"daily_limit"`
	SentToday  int           `json:"sent_today" jsonschema:"Emails sent from this account in the last 24 hours"`
	Sending    *sendingOut   `json:"sending,omitempty" jsonschema:"The latest send for this profile, running or not. The web page or another chat may have started it"`
}

type letterOut struct {
	BrokerID   string   `json:"broker_id"`
	Name       string   `json:"name"`
	To         string   `json:"to"`
	AlsoCovers []string `json:"also_covers,omitempty" jsonschema:"Sites the same letter covers"`
	Subject    string   `json:"subject"`
	Body       string   `json:"body"`
	LastFailed bool     `json:"last_failed,omitempty" jsonschema:"The last letter did not arrive"`
}

type otherLetter struct {
	BrokerID string `json:"broker_id"`
	Name     string `json:"name"`
	Why      string `json:"why"`
}

type everyoneOut struct {
	Total      int              `json:"total"`
	Written    int              `json:"written"`
	Left       int              `json:"left"`
	MayBeGone  []string         `json:"may_have_gone,omitempty" jsonschema:"Companies left out because a letter may have been sent. The user should check their Sent folder"`
	On         bool             `json:"on" jsonschema:"The user approved writing to them"`
	Automatic  bool             `json:"automatic" jsonschema:"Automatic runs are turned on; without them nothing goes out"`
	DailyLimit int              `json:"daily_limit"`
	Days       int              `json:"days" jsonschema:"About how many days the rest takes"`
	Next       string           `json:"next,omitempty" jsonschema:"When the next run is expected"`
	Kinds      []everyoneKind   `json:"kinds"`
	Details    []string         `json:"details"`
	Letters    []everyoneLetter `json:"letters" jsonschema:"Every different letter, the most common first; companies with the same one differ only in the name"`
}

type everyoneKind struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

type everyoneLetter struct {
	Name      string   `json:"name" jsonschema:"The company this one is written to"`
	Count     int      `json:"count" jsonschema:"How many companies get it"`
	Companies []string `json:"companies,omitempty" jsonschema:"Which ones; left out for the most common letter, which every other company gets"`
	Subject   string   `json:"subject"`
	Body      string   `json:"body"`
}

type sendingOut struct {
	Status      string `json:"status"`
	Total       int    `json:"total"`
	Sent        int    `json:"sent"`
	Failed      int    `json:"failed"`
	Unconfirmed int    `json:"unconfirmed" jsonschema:"The part of failed that may have arrived"`
	Problem     string `json:"problem,omitempty"`

	Skipped []actions.SkippedCompany `json:"skipped,omitempty" jsonschema:"Companies that got no letter, and why. Tell the user"`
}

type sendLettersOut struct {
	Started    bool `json:"started"`
	Total      int  `json:"total,omitempty"`
	DailyLimit int  `json:"daily_limit,omitempty"`
	SentToday  int  `json:"sent_today,omitempty"`
	Stopped    bool `json:"stopped,omitempty"`
}

type setEveryoneOut struct {
	On             bool `json:"on"`
	Left           int  `json:"left,omitempty"`
	DailyLimit     int  `json:"daily_limit,omitempty"`
	Days           int  `json:"days,omitempty"`
	Scheduled      bool `json:"scheduled,omitempty" jsonschema:"The computer's own scheduler does the runs"`
	OfferScheduler bool `json:"offer_scheduler,omitempty" jsonschema:"Ask the user whether the computer's own scheduler should do the runs"`
}

type sendLettersInput struct {
	BrokerIDs []string `json:"broker_ids,omitempty" jsonschema:"Companies from get_letters; leave out for all that can be written to now"`
	Stop      bool     `json:"stop,omitempty" jsonschema:"Stop the send under way instead. Needs no approval"`
}

type setEveryoneInput struct {
	On           bool `json:"on" jsonschema:"true starts writing to them, false stops. Stopping needs no approval"`
	UseScheduler bool `json:"use_scheduler,omitempty" jsonschema:"Also let this computer's own scheduler do the runs, so Outis itself need not be running. Only when the user wants it"`
}

func registerLetters(s *Service) {
	register(s, "get_letters", "Read the deletion letters to the companies behind the big people-search sites, in full, and where the letters to all other data brokers stand. Sends nothing.", true, false, s.getLetters)
	registerAskOrStop(s, "send_letters", "Send the letters from get_letters. Outis asks the user first, in a box or on its Automation page. Sending then goes on in the background, one letter at a time within the daily limit, also when this app closes. With stop, ends the running send, whoever started it, after the letter in hand and takes back an approval that was not used yet.", true,
		func(in sendLettersInput) bool { return in.Stop }, s.stopLetters, s.planLetters)
	registerAskOrStop(s, "set_everyone", "Start or stop writing to all other data brokers, a few each day by automatic runs. Outis asks the user before a start, in a box or on its Automation page.", true,
		func(in setEveryoneInput) bool { return !in.On }, s.stopEveryone, s.planEveryone)
}

// registerAskOrStop is registerAsk for a tool that can also stop what it
// started. Stopping needs no approval: nothing must be in the way of it.
func registerAskOrStop[I any](s *Service, name, description string, external bool, stops func(I) bool, stop func() (map[string]any, error), plan func(context.Context, I) (ask, func(context.Context) (map[string]any, error), error)) {
	s.askTools = append(s.askTools, name)
	out := outputSchema(name, outputTypes[name])
	addWaiting(out)
	addTool(s, name, description, out, false, external, func(ctx context.Context, req *mcp.CallToolRequest, in I) (*mcp.CallToolResult, map[string]any, error) {
		if stops(in) {
			result, err := stop()
			return nil, result, err
		}
		res, result, err := approveAndRun(ctx, s, name, in, in, boxCallOf(req), plan)
		if r, ok := errors.AsType[*refusal](err); ok {
			return nil, r.result(), nil
		}
		return res, result, err
	})
}

// refused words a refusal for the assistant: the reason the pages give, and
// what to do next.
func refused(e *actions.Env, p config.NamedProfile, tool string, err error) error {
	var r actions.Refusal
	if !errors.As(err, &r) {
		return err
	}
	next := ""
	switch {
	case r.Kind == actions.Changed:
		r.Text, next = "Nothing was done. The letters changed since the user saw them.", fmt.Sprintf("Call %s again so Outis can ask about them as they are now.", tool)
	case r.Kind == actions.Busy:
		r.Text, next = strings.TrimSuffix(r.Text, ".")+".", fmt.Sprintf("Nothing was done. Once it finishes, call %s again so Outis can ask the user.", tool)
	case r.Kind == actions.Locked:
		next = `Nothing was done. Call open_page with page "unlock", and try again once the user has entered it.`
	case r.Kind != actions.Blocked:
	case r.Text == actions.HistoryUnreadable:
		next = "Try again in a minute. If it stays like this, the user should open Outis and look there."
	case e.Cfg == nil || !e.Cfg.HasProfile():
		next = "The user has to set up Outis first."
	default:
		switch actions.LettersBlock(e.Cfg, p) {
		case "law":
			next = "The user can choose their own state's letter under Default Template in Outis's Settings."
		case "manual", "email":
			next = "The user can connect an email account in Outis, or send the letters by hand from its Letters page."
		case "dryrun":
			next = "The user can turn that off in Outis's config file."
		}
	}
	if next != "" {
		r.Text += " " + next
	}
	return r
}

func (s *Service) getLetters(_ context.Context, _ emptyInput) (map[string]any, error) {
	const tool = "get_letters"
	e, p, err := s.env()
	if err != nil {
		return nil, err
	}
	list, err := e.Letters(p)
	if err != nil {
		return nil, refused(e, p, tool, err)
	}
	everyone, err := e.Everyone(p)
	if err != nil {
		return nil, refused(e, p, tool, err)
	}
	today, err := e.SentToday(p)
	if err != nil {
		return nil, refused(e, p, tool, err)
	}
	letters, others := []letterOut{}, []otherLetter{}
	for _, l := range list.Ready {
		letters = append(letters, letterOut{l.ID, l.Name, l.Email, l.AlsoCovers, l.Subject, l.Body, l.Status == "failed"})
	}
	for _, l := range list.Others {
		others = append(others, otherLetter{l.ID, l.Name, whyNot(l)})
	}
	out := map[string]any{
		"profile_id": p.ID, "from": e.Cfg.EmailForProfile(p).From, "letters": letters, "others": others, "details": letterDetails(e, p, list.Ready),
		"daily_limit": actions.EffectiveDailyLimit(e.Cfg), "sent_today": today,
	}
	if err := s.canSend(e, p, tool); err != nil {
		out["blocked"] = err.Error()
	}
	if everyone != nil {
		out["everyone"] = everyoneResult(everyone)
	}
	if job := s.jobs.Latest(p.ID); job != nil {
		job.Locked(func() { out["sending"] = sendingResult(job) })
	}
	return out, nil
}

// sendingResult is for a locked job.
func sendingResult(j *actions.Job) sendingOut {
	out := sendingOut{Status: string(j.Status), Total: j.Total, Sent: j.Sent, Failed: j.Failed, Unconfirmed: j.Unconfirmed, Problem: j.Error, Skipped: j.Skipped}
	switch {
	case j.Stopping:
		out.Status = stopping
	case j.Status == actions.JobStatusPaused: // the job's own text is about the web page's button
		out.Problem = fmt.Sprintf("Daily limit of %d emails reached. Once it frees up, the rest need send_letters and a new yes from the user.", j.DailyLimit)
	}
	return out
}

func whyNot(l actions.Letter) string {
	switch {
	case l.Excluded:
		return "excluded in Settings"
	case strings.TrimSpace(l.Email) == "":
		return "no email address is known"
	case l.Sending:
		return "its letter is being sent now"
	case l.Held:
		return "it answered, and that reply is being handled"
	case l.Interrupted:
		return "a letter may have been sent, the user should check their Sent folder"
	}
	return "written to on " + l.LastSent
}

func everyoneResult(v *actions.EveryoneView) everyoneOut {
	out := everyoneOut{Total: v.Total, Written: v.Written, Left: v.Left, MayBeGone: v.MayHaveGone, On: v.On, Automatic: v.Automatic, DailyLimit: v.Limit, Days: v.Days, Kinds: []everyoneKind{}, Letters: []everyoneLetter{}, Details: append([]string{}, v.Fields...)}
	if v.On && v.Automatic && v.Left > 0 && !v.Next.IsZero() {
		out.Next = v.Next.Format(time.RFC3339)
	}
	for _, k := range v.Kinds {
		out.Kinds = append(out.Kinds, everyoneKind{k.Name, len(k.Brokers)})
	}
	for i, l := range v.Letters {
		x := everyoneLetter{Name: l.Name, Count: len(l.Brokers), Subject: l.Subject, Body: l.Body}
		if i > 0 {
			x.Companies = brokerNames(l.Brokers)
		}
		out.Letters = append(out.Letters, x)
	}
	return out
}

func brokerNames(rows []actions.BrokerWithStatus) []string {
	names := make([]string, len(rows))
	for i, b := range rows {
		names[i] = b.Name
	}
	return names
}

func letterDetails(e *actions.Env, p config.NamedProfile, letters []actions.Letter) []string {
	to := make([]broker.Broker, len(letters))
	for i, l := range letters {
		to[i] = l.Broker
	}
	return append([]string{}, template.WidestFields(e.Cfg.Options, p.Profile, e.RequestTemplate(p.Profile), to)...)
}

// canSend is Env.CanSend, and never in the demo.
func (s *Service) canSend(e *actions.Env, p config.NamedProfile, tool string) error {
	if s.demo != nil {
		return actions.Refusal{Kind: actions.Blocked, Text: "The demo does not send email. Nothing was sent."}
	}
	return refused(e, p, tool, e.CanSend(p))
}

func (s *Service) stopLetters() (map[string]any, error) {
	id, err := s.askProfile()
	if err != nil {
		return nil, fmt.Errorf("it can't be told whose send to stop: %w. Nothing was stopped. Name the profile with --profile where outis mcp is set up, or ask the user to press Stop on the Letters page in Outis", err)
	}
	job := s.jobs.GetActive(id) // maybe started on the web page or in another chat
	if job != nil {
		job.Cancel()
	}
	if err := s.store.TakeBackOpen(id, "letters"); err != nil {
		return nil, err
	}
	if job == nil {
		return map[string]any{"started": false, "note": "No send is running for this profile. This does not stop an automatic run."}, nil
	}
	return map[string]any{"started": false, "stopped": true, "note": "The letter being sent still goes out, and no other after it. What was sent cannot be recalled. Sending the rest needs send_letters and a new yes from the user."}, nil
}

func (s *Service) planLetters(_ context.Context, in sendLettersInput) (ask, func(context.Context) (map[string]any, error), error) {
	const tool = "send_letters"
	fail := func(err error) (ask, func(context.Context) (map[string]any, error), error) { return ask{}, nil, err }
	blocked := func(text string) (ask, func(context.Context) (map[string]any, error), error) {
		return fail(actions.Refusal{Kind: actions.Blocked, Text: text})
	}
	e, p, err := s.env()
	if err != nil {
		return fail(err)
	}
	if err := s.canSend(e, p, tool); err != nil {
		return fail(err)
	}
	if !actions.InUS(p) {
		return blocked("These companies mostly hold records on people in the United States. Nothing was sent. set_everyone writes to the data brokers that fit the user's country.")
	}
	list, err := e.Letters(p)
	if err != nil {
		return fail(refused(e, p, tool, err))
	}
	picked := list.Ready
	if len(in.BrokerIDs) > 0 {
		picked = slices.DeleteFunc(slices.Clone(list.Ready), func(l actions.Letter) bool { return !slices.Contains(in.BrokerIDs, l.ID) })
		for _, id := range in.BrokerIDs {
			if !slices.ContainsFunc(picked, func(l actions.Letter) bool { return l.ID == id }) {
				return fail(actions.Refusal{Kind: actions.Invalid, Text: fmt.Sprintf("No letter can go to %s now. Nothing was sent. get_letters lists the companies that can be written to, and why others can't.", quoted(id))})
			}
		}
	}
	if len(picked) == 0 {
		return blocked("No company is due a letter now. Nothing was sent. get_letters says why.")
	}
	today, err := e.SentToday(p)
	if err != nil {
		return fail(refused(e, p, tool, err))
	}
	limit := actions.EffectiveDailyLimit(e.Cfg)
	if today >= limit {
		return blocked(fmt.Sprintf("Daily limit of %d emails reached. Nothing was sent. Try again later.", limit))
	}
	// Another process's send only shows when acting, and then costs the yes: the
	// one way to see its lock is to take it, which could make an automatic run
	// starting just then give up.
	if s.jobs.GetActive(p.ID) != nil {
		return fail(refused(e, p, tool, actions.Refusal{Kind: actions.Busy, Text: "A send is already running, maybe started on the web page or in another chat. get_letters shows how far it is."}))
	}

	from := e.Cfg.EmailForProfile(p).From
	var ids, names []string
	var emails []emailDraft
	for _, l := range picked {
		ids, names = append(ids, l.ID), append(names, l.Name)
		emails = append(emails, emailDraft{BrokerID: l.ID, To: l.Email, From: from, Subject: l.Subject, Body: l.Body})
	}
	a := ask{
		Kind: "letters", Title: "Outis: send these letters?", From: from, Count: len(picked), Companies: names, Details: letterDetails(e, p, picked),
		Notes: []string{"Sent mail cannot be recalled."},
		State: digest([]string{configDigest(e.Cfg, p, e.Brokers), list.Shown}),
		page:  map[string]any{"emails": emails},
	}
	if left := limit - today; left < len(picked) {
		a.Notes = append(a.Notes, fmt.Sprintf("The daily limit lets %d go out now. The rest need a new yes.", left))
	}
	return a, func(context.Context) (map[string]any, error) {
		job, err := e.StartSend(p, ids, list.Shown, s.jobs)
		if err != nil {
			return nil, refused(e, p, tool, err)
		}
		return map[string]any{
			"started": true, "total": job.Total, "daily_limit": limit, "sent_today": today,
			"note": "Sending goes on in the background, also when this app closes, as long as Outis itself is running. get_letters and the Letters page in Outis show how far it is.",
		}, nil
	}, nil
}

func (s *Service) stopEveryone() (map[string]any, error) {
	// not through env: a broker list that can't be read must not keep it going
	id, err := s.askProfile()
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(s.opts.ConfigPath); errors.Is(err, fs.ErrNotExist) {
		return nil, refused(&actions.Env{}, config.NamedProfile{}, "set_everyone", actions.Refusal{Kind: actions.Blocked, Text: "Finish setup first."})
	}
	if err := config.Update(s.opts.ConfigPath, func(c *config.Config) error { actions.StopEveryone(c, id); return nil }); err != nil {
		return nil, err
	}
	if err := s.store.TakeBackOpen(id, "everyone"); err != nil {
		return nil, err
	}
	return map[string]any{"on": false, "note": "No automatic run writes to them any more, except that one under way may finish. What was sent cannot be recalled."}, nil
}

func (s *Service) planEveryone(_ context.Context, in setEveryoneInput) (ask, func(context.Context) (map[string]any, error), error) {
	e, p, err := s.env()
	if err != nil {
		return ask{}, nil, err
	}
	return s.planEveryoneIn(e, p, in)
}

func (s *Service) planEveryoneIn(e *actions.Env, p config.NamedProfile, in setEveryoneInput) (ask, func(context.Context) (map[string]any, error), error) {
	const tool = "set_everyone"
	fail := func(err error) (ask, func(context.Context) (map[string]any, error), error) { return ask{}, nil, err }
	blocked := func(text string) (ask, func(context.Context) (map[string]any, error), error) {
		return fail(actions.Refusal{Kind: actions.Blocked, Text: text})
	}
	if err := s.canSend(e, p, tool); err != nil {
		return fail(err)
	}
	v, err := e.Everyone(p)
	if err != nil {
		return fail(refused(e, p, tool, err))
	}
	if v != nil && v.Left == 0 && len(v.MayHaveGone) > 0 {
		return blocked(fmt.Sprintf("There is no other data broker left to write to. To these a letter may have been sent, check your Sent folder: %s. Nothing was changed.", quotedList(v.MayHaveGone)))
	}
	if v == nil || v.Left == 0 {
		return blocked("There is no other data broker left to write to. Nothing was changed.")
	}
	installed := e.OS.Installed()
	schedules := in.UseScheduler && !installed
	if v.On && v.Automatic && !schedules {
		return blocked("Outis already writes to them by itself. Nothing was changed. get_letters shows how far it is.")
	}
	also, err := e.OnlyStarts(e.Cfg, p.ID)
	if err != nil {
		return fail(err)
	}
	if schedules {
		if !osSupported() {
			return blocked("Outis can't use this computer's own scheduler here. Nothing was changed. Leave out use_scheduler: the runs then happen while Outis is running.")
		}
		if _, err := newOSJob(actions.WithEveryone(e.Cfg, p.ID), e.ConfigPath); err != nil {
			return blocked(fmt.Sprintf("Nothing was changed. This computer's own scheduler can't be used: %v. Leave out use_scheduler: the runs then happen while Outis is running.", err))
		}
	}

	from := e.Cfg.EmailForProfile(p).From
	var names []string
	var emails []emailDraft
	for _, l := range v.Letters {
		names = append(names, brokerNames(l.Brokers)...)
		emails = append(emails, emailDraft{BrokerID: l.ID, To: l.Email, From: from, Subject: l.Subject, Body: l.Body})
	}
	a := ask{
		Kind: "everyone", Title: "Outis: write to all other data brokers?", From: from, Count: v.Left, Companies: names, Details: v.Fields,
		Notes: []string{
			fmt.Sprintf("Outis sends up to %d a day by itself, about %s in all.", v.Limit, days(v.Days)),
			"It asks again after a month if a company stays silent, and it includes companies added to the list later.",
			"You can stop at any time, but sent mail cannot be recalled.",
		},
		State: digest([]any{configDigest(e.Cfg, p, e.Brokers), v.Token, e.Cfg.Schedule, installed}),
		page:  map[string]any{"emails": emails},
	}
	a.Notes = append(a.Notes, whoGetsWhich(v.Letters)...)
	if len(v.MayHaveGone) > 0 {
		a.Notes = append(a.Notes, fmt.Sprintf("Left out, because a letter may have been sent, check your Sent folder: %s.", quotedList(v.MayHaveGone)))
	}
	if also.Mailbox {
		a.Notes = append(a.Notes, "Starting turns on automatic runs for every profile. "+strings.Join(workNote(also), " "))
	}
	if schedules {
		a.Notes = append(a.Notes, "This computer's own scheduler will start the runs, also when Outis is closed.")
	}
	return a, func(context.Context) (map[string]any, error) {
		if err := e.SetEveryone(p, true, v.Token); err != nil {
			return nil, refused(e, p, tool, err)
		}
		out := map[string]any{"on": true, "left": v.Left, "daily_limit": v.Limit, "days": v.Days, "scheduled": installed}
		if schedules {
			job, err := newOSJob(e.Cfg, e.ConfigPath)
			if err == nil {
				err = e.OS.Install(job)
			}
			if err != nil {
				out["note"] = fmt.Sprintf("Writing to them is on, but this computer's own scheduler could not be set up: %v. Until it is, the runs only happen while Outis is running.", err)
				return out, nil
			}
			out["scheduled"] = true
		}
		switch {
		case out["scheduled"] == true:
			out["note"] = "This computer's own scheduler does the runs, also when Outis is closed."
		case osSupported():
			out["offer_scheduler"] = true
			out["note"] = "The runs only happen while Outis itself is running. This app may be closed. Ask the user whether this computer's own scheduler should do them instead. If they want that, call set_everyone again with use_scheduler."
		default:
			out["note"] = "The runs only happen while Outis itself is running. This app may be closed."
		}
		return out, nil
	}, nil
}

// whoGetsWhich explains the letters shown, which are one of each different one.
func whoGetsWhich(letters []actions.SharedLetter) []string {
	if len(letters) == 1 {
		return []string{fmt.Sprintf("The letter shown in Outis is to %s. Each company gets this one, with its own name.", quoted(letters[0].Name))}
	}
	notes := []string{fmt.Sprintf("There are %d different letters, all shown in Outis. The first is to %s, and every company not named below gets it, with its own name.", len(letters), quoted(letters[0].Name))}
	for i, l := range letters[1:] {
		notes = append(notes, fmt.Sprintf("Letter %d goes to: %s.", i+2, quotedList(brokerNames(l.Brokers))))
	}
	return notes
}

func quotedList(names []string) string {
	out := make([]string, len(names))
	for i, name := range names {
		out[i] = quoted(name)
	}
	return strings.Join(out, ", ")
}

func days(n int) string {
	if n == 1 {
		return "1 day"
	}
	return fmt.Sprintf("%d days", n)
}
