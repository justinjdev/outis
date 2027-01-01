// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package mcpserver

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/country"
	"github.com/justinjdev/outis/internal/email"
	"github.com/justinjdev/outis/internal/template"
)

type batchPlan struct {
	ID            string
	Profile       config.NamedProfile
	Config        *config.Config
	ConfigDigest  string
	Tasks         map[string]Task
	Brokers       map[string]broker.Broker
	Created       time.Time
	LastSend      time.Time
	PreviewDigest string
	Ask           ask
}

func profileFields(p config.Profile) map[string]string {
	return map[string]string{"first_name": p.FirstName, "last_name": p.LastName, "full_name": p.FullName(), "email": p.Email, "phone": p.Phone, "address": p.Address, "city": p.City, "state": p.State, "zip_code": p.ZipCode, "country": country.Display(p.Country), "date_of_birth": p.DateOfBirth}
}

func (s *Service) prepare(_ context.Context, in prepareInput) (map[string]any, error) {
	if len(in.TaskIDs)+len(in.BrokerIDs) == 0 || len(in.TaskIDs)+len(in.BrokerIDs) > 100 {
		return nil, fmt.Errorf("select between 1 and 100 explicit tasks/brokers")
	}
	cfg, p, db, err := s.load()
	if err != nil {
		return nil, err
	}
	plan := &batchPlan{ID: rand.Text(), Profile: p, Config: cfg, ConfigDigest: configDigest(cfg, p, db), Tasks: map[string]Task{}, Brokers: map[string]broker.Broker{}, Created: time.Now()}
	tasks := []Task{}
	for _, id := range in.TaskIDs {
		t, err := s.resolveTask(p, db, id)
		if err != nil {
			return nil, err
		}
		if !eligible(cfg, db, t.BrokerID, p.Country) {
			return nil, fmt.Errorf("broker %s is excluded by current settings", t.BrokerID)
		}
		if t.Status != "pending" || t.Kind == "review" || t.URL == "" {
			return nil, fmt.Errorf("task %s needs review in Outis before automation", id)
		}
		if _, ok := plan.Tasks[id]; ok {
			continue
		}
		plan.Tasks[id] = t
		tasks = append(tasks, t)
	}
	engine, err := template.NewEngine()
	if err != nil {
		return nil, err
	}
	if err := engine.UseConfig(cfg); err != nil {
		return nil, err
	}
	drafts := []map[string]any{}
	for _, id := range in.BrokerIDs {
		b := db.FindByID(id)
		if b == nil || !eligible(cfg, db, id, p.Country) {
			return nil, fmt.Errorf("unknown or excluded broker %s", id)
		}
		local := b.For(p.Country)
		b = &local
		if b.Email == "" {
			return nil, fmt.Errorf("broker %s requires its web form", id)
		}
		if _, ok := plan.Brokers[id]; ok {
			continue
		}
		mail, err := email.ChooseLetter(s.store, cfg.Options.FollowUp, cfg.RequestTemplate(p.Profile), p.ID, *b, time.Now()).Render(engine, p.Profile, *b)
		if err != nil {
			return nil, err
		}
		plan.Brokers[id] = *b
		drafts = append(drafts, map[string]any{"broker_id": id, "to": b.Email, "from": cfg.EmailForProfile(p).From, "subject": mail.Subject, "body": mail.Body})
	}
	// previews hold profile data and this process is long-lived: expire and cap them
	for id, old := range s.plans {
		if time.Since(old.Created) > approvalTTL {
			delete(s.plans, id)
		}
	}
	if len(s.plans) >= 20 {
		return nil, fmt.Errorf("too many unused previews; end the batch or restart the MCP server")
	}
	out := map[string]any{"batch_id": plan.ID, "profile_id": p.ID, "profile_fields": profileFields(p.Profile), "tasks": tasks, "emails": drafts, "expires_in_minutes": 15, "requires_user_approval": true, "approve_with": "Call begin_batch. Outis asks the user itself, in a box in the chat or on its Automation page."}
	plan.PreviewDigest = digest(out)
	plan.Ask = batchAsk(plan, tasks, cfg.EmailForProfile(p).From, out)
	// stored now, so it can also be approved on the page before begin_batch
	if _, err := s.storeAsk(p.ID, askDigest(p.ID, "begin_batch", beginCovered(beginInput{plan.ID}), plan.Ask), plan.Ask, plan.Created.Add(approvalTTL)); err != nil {
		return nil, fmt.Errorf("store batch preview: %w", err)
	}
	s.plans[plan.ID] = plan
	return out, nil
}

func beginCovered(in beginInput) any { return in }

// batchAsk sums up the preview: every company, form link and address. The
// letters themselves are on the page.
func batchAsk(plan *batchPlan, tasks []Task, from string, preview map[string]any) ask {
	a := ask{Kind: "batch", Title: "Outis: allow this removal work?", State: digest([]string{plan.ConfigDigest, plan.PreviewDigest}), page: preview}
	confirms := false
	for _, t := range tasks {
		what := "form"
		if t.Kind == "confirmation" {
			what, confirms = "confirmation link", true
		}
		a.Companies = append(a.Companies, fmt.Sprintf("%s, %s %s", t.BrokerName, what, t.URL))
	}
	for _, id := range slices.Sorted(maps.Keys(plan.Brokers)) {
		b := plan.Brokers[id]
		a.Companies = append(a.Companies, fmt.Sprintf("%s, email to %s", b.Name, b.Email))
	}
	fields := profileFields(plan.Profile.Profile)
	for _, name := range profileFieldNames() {
		if name == "first_name" || name == "last_name" {
			continue // the full name says it
		}
		if fields[name] != "" {
			a.Details = append(a.Details, strings.ReplaceAll(name, "_", " "))
		}
	}
	if confirms {
		a.Notes = append(a.Notes, "Opening a confirmation link can confirm the request straight away.")
	}
	if len(plan.Brokers) > 0 {
		a.From = from
		a.Notes = append(a.Notes, "The Automation page shows the letters.")
	}
	return a
}

func (s *Service) planBegin(_ context.Context, in beginInput) (ask, func(context.Context) (map[string]any, error), error) {
	if s.active != nil {
		return ask{}, nil, fmt.Errorf("end the current batch first")
	}
	p := s.plans[in.BatchID]
	if p == nil || time.Since(p.Created) > approvalTTL {
		return ask{}, nil, fmt.Errorf("preview expired; prepare a new batch")
	}
	if _, err := s.checkConfig(p); err != nil {
		return ask{}, nil, err
	}
	return p.Ask, func(context.Context) (map[string]any, error) {
		s.active = p
		delete(s.plans, in.BatchID)
		return map[string]any{"batch_id": p.ID, "profile_id": p.Profile.ID, "task_count": len(p.Tasks), "email_count": len(p.Brokers)}, nil
	}, nil
}

// configDigest covers what decides where mail goes, from which account, and what it says. Secrets
// and bookkeeping that change on their own (notices_seen)
// stay out, or an approved batch would die for nothing.
func configDigest(cfg *config.Config, p config.NamedProfile, db *broker.BrokerDatabase) string {
	opts := cfg.Options
	opts.NoticesSeen = nil
	opts.FormReplyApproved = "" // no batch sends that reply
	// the sending account: who mails and through which server, never the password or token
	mail := cfg.EmailForProfile(p)
	acct := []any{mail.From, mail.SMTP.Host, mail.SMTP.Port, mail.SMTP.Username, mail.SMTP.Auth, mail.SMTP.TLS()}
	p.AdvertisingIDs = nil // not part of any batch; editing one must not kill an approved batch
	p.Mail = nil           // its password would rotate the digest; the account fields above cover it
	return digest(struct {
		O config.Options
		P config.NamedProfile
		A []any
		B *broker.BrokerDatabase
	}{opts, p, acct, db})
}

// checkConfig also returns the broker list it loaded, so callers don't parse it again.
func (s *Service) checkConfig(p *batchPlan) (*broker.BrokerDatabase, error) {
	cfg, prof, db, err := s.load()
	if err != nil {
		return nil, err
	}
	if configDigest(cfg, prof, db) != p.ConfigDigest {
		return nil, fmt.Errorf("settings or broker destinations changed; end this batch and review a new preview")
	}
	return db, nil
}

func (s *Service) authorize(id string) (*batchPlan, error) {
	p, _, err := s.authorizeDB(id)
	return p, err
}

func (s *Service) authorizeDB(id string) (*batchPlan, *broker.BrokerDatabase, error) {
	if s.active == nil || id == "" || id != s.active.ID {
		return nil, nil, fmt.Errorf("no matching approved batch; prepare_batch and begin_batch first")
	}
	db, err := s.checkConfig(s.active)
	if err != nil {
		return nil, nil, err
	}
	return s.active, db, nil
}

func (s *Service) endBatch() {
	for _, p := range s.pages {
		p.browser.Close()
	}
	s.pages = map[string]*taskPage{}
	s.active = nil
	s.plans = map[string]*batchPlan{}
}

func digestPreview(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
