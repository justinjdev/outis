// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"cmp"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/justinjdev/outis/internal/actions"
	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/country"
	"github.com/justinjdev/outis/internal/history"
)

// firstForm is a company worth doing before the others, with what a person
// meets at its form. The facts are from the notes in data/brokers.yaml and
// docs/findings-forms.md.
type firstForm struct{ ID, Why, Expect string }

const (
	needsListing = "It asks for the link to your listing, so find yourself on the site first."
	unread       = "We could not read this page ourselves, so follow what it says there."
	pickDelete   = "If it offers several requests, choose deletion. “Do not sell” is worth sending as a second one."
)

var firstForms = []firstForm{
	{"spokeo", "One of the biggest people-search sites.", needsListing},
	{"radaris", "A big people-search site.", unread + " It may be offline."},
	{"national-public-data", "People search. It had a very large data breach in 2024.", needsListing + " It then asks for your email address."},
	{"peoplewhiz", "People search.", "It asks for your full name, city, state and age."},
	{"private-records", "People search and public records.", "You look yourself up and pick your listing. Then click the link it emails you."},
	{"allpeople", "People search.", "You look yourself up and pick your listing. Then click the link it emails you."},
	{"propertyrecs", "Property records with names and addresses.", unread},
	{"publicrecords-info", "Public records search.", "The removal covers only this site."},
	{"spy-dialer", "Looks up who owns a phone number.", "Have your phone number ready."},
	{"searchbug", "People and phone search for businesses.", "It may ask you to prove who you are."},
	{"tracers", "Background data for investigators and companies.", "Its form is on the site of Enformion, which runs Tracers, and covers both. " + pickDelete + " If it emails you a link, open it within 24 hours."},
	{"liveramp", "Links people’s details across a great many advertisers.", "Its privacy page leads to the form. It may ask you to prove who you are."},
	{"epsilon", "One of the biggest marketing databases. It also answers for Lotame.", pickDelete},
	{"oracle-data-cloud", "Collected marketing data under the names BlueKai and Datalogix.", "Look for the form among the privacy choices."},
	{"neustar-transunion", "Identity and marketing data, owned by TransUnion.", pickDelete},
	{"infutor-data-solutions", "Sells consumer identity data to marketers.", "Its privacy center leads to the form."},
	{"claritas", "Sorts households into marketing groups.", "It does not answer if it cannot check who you are."},
	{"wiland", "Marketing data from shops and charities.", "It takes requests only through this page."},
	{"alliant-cooperative-data-solutions", "Pools purchase data from many companies.", "The policy page links the form. " + pickDelete},
	{"i360", "Voter and consumer data for political campaigns.", pickDelete},
}

type formCompany struct {
	ID, Name, Why, Expect string
	URL, Search           string
	Letter                string // the company whose letter already names this site
	Standing              string // what settled it
	AdIDOnly              bool   // it knows devices, not names
}

type formKind struct {
	Name      string
	Companies []formCompany
}

func (s *Server) formRows(p config.NamedProfile) (rows, left []BrokerWithStatus) {
	_ = s.read(func(e *actions.Env) (err error) { rows, left, err = e.FormRows(p); return err })
	return rows, left
}

func (s *Server) adIDFormRows(p config.NamedProfile) (rows, left []BrokerWithStatus) {
	_ = s.read(func(e *actions.Env) (err error) { rows, left, err = e.AdIDFormRows(p); return err })
	return rows, left
}

func formSettled(req *history.Record) bool { return actions.FormSettled(req) }

// latestRequests is the profile's newest request per company.
func (s *Server) latestRequests(profileID string) (map[string]*history.Record, error) {
	return s.act().LatestRequests(profileID)
}

// namedInLetters maps a site to the operator whose letter asks about it too.
func (s *Server) namedInLetters() map[string]string {
	sites := map[string]string{}
	for _, id := range broker.OperatorIDs {
		if b := s.brokers().FindByID(id); b != nil {
			for _, site := range b.AlsoCovers {
				sites[strings.ToLower(site)] = b.Name
			}
		}
	}
	return sites
}

func (s *Server) formCompany(p config.NamedProfile, b BrokerWithStatus, letters map[string]string) formCompany {
	c := formCompany{ID: b.ID, Name: b.Name, URL: b.OptOutURL, Letter: letters[b.Domain()], AdIDOnly: b.Category == broker.DeviceIDCategory}
	if i := slices.IndexFunc(firstForms, func(f firstForm) bool { return f.ID == b.ID }); i >= 0 {
		c.Why, c.Expect = firstForms[i].Why, firstForms[i].Expect
	}
	if b.HasNameSearch() {
		c.Search = b.Website
		if link, ok := b.SearchLink(p.SearchFields()); ok {
			c.Search = link
		}
	}
	return c
}

func (s *Server) handleForms(w http.ResponseWriter, r *http.Request) {
	if cfg := s.getConfig(); cfg == nil || !cfg.HasProfile() {
		http.Redirect(w, r, "/setup", http.StatusFound)
		return
	}
	p := s.activeProfile(r)
	requests, err := s.latestRequests(p.ID)
	if err != nil {
		http.Error(w, "Could not read your history: "+err.Error(), http.StatusInternalServerError)
		return
	}
	asked := 0
	if store := s.historyStore; store != nil {
		actions, err := store.GetActionItems(p.ID)
		if err != nil {
			http.Error(w, "Could not read your history: "+err.Error(), http.StatusInternalServerError)
			return
		}
		asked = actions.FormsToFill()
	}

	letters := s.namedInLetters()
	var first, sent, left []formCompany
	var rest []formKind
	open := 0
	rows, out := s.formRows(p)
	for _, b := range rows {
		c := s.formCompany(p, b, letters)
		if c.Standing, _ = actions.FormStanding(requests[b.ID]); c.Standing != "" {
			sent = append(sent, c)
			continue
		}
		open++
		if c.Why != "" {
			first = append(first, c)
			continue
		}
		kind := cmp.Or(actions.BrokerKinds[b.Category], "Other")
		i := slices.IndexFunc(rest, func(k formKind) bool { return k.Name == kind })
		if i < 0 {
			i = len(rest)
			rest = append(rest, formKind{Name: kind})
		}
		rest[i].Companies = append(rest[i].Companies, c)
	}
	var byAdID []formCompany
	adRows, adOut := s.adIDFormRows(p)
	for _, b := range adRows {
		c := s.formCompany(p, b, letters)
		if c.Standing, _ = actions.FormStanding(requests[b.ID]); c.Standing != "" {
			sent = append(sent, c)
			continue
		}
		byAdID = append(byAdID, c)
	}
	for _, b := range append(out, adOut...) {
		left = append(left, s.formCompany(p, b, letters))
	}
	place := func(c formCompany) int {
		return slices.IndexFunc(firstForms, func(f firstForm) bool { return f.ID == c.ID })
	}
	slices.SortFunc(first, func(a, b formCompany) int { return cmp.Compare(place(a), place(b)) })
	slices.SortStableFunc(rest, func(a, b formKind) int { return cmp.Compare(len(b.Companies), len(a.Companies)) })
	s.renderWithCSRF(w, r, "forms.html", map[string]any{
		"Title": "Forms", "First": first, "Rest": rest, "Sent": sent, "LeftOut": left,
		"ByAdID": byAdID, "HasAdID": len(p.AdvertisingIDs) > 0, "ProfileID": p.ID,
		"Open": open, "RestCount": open - len(first), "Asked": asked,
	})
}

// formFor is the company id names, if it has a form for p.
func (s *Server) formFor(p config.NamedProfile, id string) (BrokerWithStatus, bool) {
	b, ok := s.brokerRow(p.ID, id)
	return b, ok && (actions.TakesForm(b.Broker, inUS(p)) || actions.TakesAdIDForm(b.Broker, inUS(p)))
}

// formTarget is the company a form request is about. It answers 404 itself.
func (s *Server) formTarget(w http.ResponseWriter, r *http.Request) (config.NamedProfile, BrokerWithStatus, bool) {
	p, ok := s.formProfile(w, r)
	if !ok {
		return p, BrokerWithStatus{}, false
	}
	b, ok := s.formFor(p, chi.URLParam(r, "brokerID"))
	if !ok {
		http.Error(w, "No such form", http.StatusNotFound)
		return p, b, false
	}
	return p, b, true
}

// formDetail is one value to copy. Field is its name for the browser plugin,
// which gets no value without one; Code is a country's two letters.
type formDetail struct{ Label, Value, Field, Code string }

// formDetails are the profile's values one by one, as forms ask for them.
func formDetails(p config.Profile) []formDetail {
	all := []formDetail{
		{"Full name", p.FullName(), "full_name", ""}, {"First name", p.FirstName, "first_name", ""}, {"Middle name", p.MiddleName, "middle_name", ""},
		{"Last name", p.LastName, "last_name", ""}, {"Email", p.Email, "email", ""},
	}
	for _, e := range p.AdditionalEmails {
		all = append(all, formDetail{"Other email", e, "other_email", ""})
	}
	code, _ := country.Code(p.Country)
	all = append(all, formDetail{"Street address", p.Address, "address", ""}, formDetail{"City", p.City, "city", ""}, formDetail{"State", p.State, "state", ""},
		formDetail{"ZIP", p.ZipCode, "zip_code", ""}, formDetail{"Country", country.Display(p.Country), "country", code},
		formDetail{"Phone", p.Phone, "phone", ""}, formDetail{"Date of birth", p.DateOfBirth, "date_of_birth", ""})
	return slices.DeleteFunc(all, func(d formDetail) bool { return strings.TrimSpace(d.Value) == "" })
}

// sheetDetails are what to copy into b's form. An advertising ID is shown only
// where the form takes one, and a company that knows only devices is not
// offered a name or address to tie to it.
func sheetDetails(p config.Profile, b broker.Broker) []formDetail {
	var ids []formDetail
	if b.TakesAdID {
		for _, a := range p.AdvertisingIDs {
			ids = append(ids, formDetail{Label: "Advertising ID (" + a.Label + ")", Value: a.ID})
		}
	}
	all := formDetails(p)
	if b.Category == broker.DeviceIDCategory {
		all = slices.DeleteFunc(all, func(d formDetail) bool { return d.Label != "Email" })
	}
	return append(ids, all...)
}

func (s *Server) handleFormSheet(w http.ResponseWriter, r *http.Request) {
	p, b, ok := s.formTarget(w, r)
	if !ok {
		return
	}
	requests, err := s.latestRequests(p.ID)
	if err != nil {
		http.Error(w, "Could not read your history: "+err.Error(), http.StatusInternalServerError)
		return
	}
	person := ""
	if cfg := s.getConfig(); cfg != nil && len(cfg.GetProfiles()) > 1 {
		person = p.FullName()
	}
	expected := ""
	if places := expectedPlaces(b.Broker); places != nil && b.Category != broker.DeviceIDCategory {
		data, _ := json.Marshal(places) // strings only
		expected = string(data)
	}
	company := s.formCompany(p, b, s.namedInLetters())
	var sent bool
	company.Standing, sent = actions.FormStanding(requests[b.ID])
	s.renderWithCSRF(w, r, "form-sheet.html", map[string]any{
		"Person": person, "FullName": p.FullName(), "Expected": expected,
		"Title": "Form", "CanAnswer": canAnswerForm(requests[b.ID]), "Answered": requests[b.ID] != nil && actions.Answered(requests[b.ID]), "Company": company, "Details": sheetDetails(p.Profile, b.Broker), "Sent": sent,
		"NeedsAdID": b.Category == broker.DeviceIDCategory && len(p.AdvertisingIDs) == 0, "ProfileID": p.ID,
	})
}

// handleFormSent records that the person sent the company's own form. When the
// company is settled already it records nothing, and the sheet says why.
func (s *Server) handleFormSent(w http.ResponseWriter, r *http.Request) {
	p, b, ok := s.formTarget(w, r)
	if !ok {
		return
	}
	store := s.store(w, "Database not available")
	if store == nil {
		return
	}
	requests, err := s.latestRequests(p.ID)
	if err == nil && formSettled(requests[b.ID]) {
		http.Redirect(w, r, "/forms/"+url.PathEscape(b.ID)+"?"+url.Values{"profile": {p.ID}, "already": {"1"}}.Encode(), http.StatusSeeOther)
		return
	}
	if err == nil {
		err = store.Add(&history.Record{
			ProfileID: p.ID, BrokerID: b.ID, BrokerName: b.Name, Template: history.MethodForm, SentMethod: history.MethodForm,
			Status: history.StatusSent, SentAt: time.Now(),
		})
		if err == nil {
			err = store.UpdatePipelineStatus(p.ID, b.ID, history.PipelineFormFilled)
		}
	}
	if err != nil {
		http.Error(w, "Could not save it: "+err.Error(), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/forms", http.StatusSeeOther)
}

// formAnswers are what a person can record about a form they sent, because the
// company may answer where Outis can't read it.
var formAnswers = map[string]history.PipelineStatus{
	"deleted": history.PipelineConfirmed,
	"nothing": history.PipelineNoData,
	"none":    history.PipelineFormFilled, // takes a wrong click back
}

func (s *Server) handleFormAnswer(w http.ResponseWriter, r *http.Request) {
	p, b, ok := s.formTarget(w, r)
	if !ok {
		return
	}
	stage, ok := formAnswers[r.FormValue("answer")]
	if !ok {
		http.Error(w, "No such answer", http.StatusBadRequest)
		return
	}
	store := s.store(w, "Database not available")
	if store == nil {
		return
	}
	requests, err := s.latestRequests(p.ID)
	if err != nil {
		http.Error(w, "Could not read your history: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if !canAnswerForm(requests[b.ID]) {
		http.Error(w, "Say that you sent the form first.", http.StatusConflict)
		return
	}
	if err := store.OverridePipelineStatus(p.ID, b.ID, stage); err != nil {
		http.Error(w, "Could not save it: "+err.Error(), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/forms/"+url.PathEscape(b.ID)+"?"+url.Values{"profile": {p.ID}}.Encode(), http.StatusSeeOther)
}

// canAnswerForm reports whether req is a form that was sent, so that the person
// may record what the company said to it.
func canAnswerForm(req *history.Record) bool {
	return req != nil && req.Template == history.MethodForm && formSettled(req)
}

func (s *Server) handleFormLeave(w http.ResponseWriter, r *http.Request)  { s.leaveForm(w, r, true) }
func (s *Server) handleFormReturn(w http.ResponseWriter, r *http.Request) { s.leaveForm(w, r, false) }

// leaveForm leaves a company out of everything Outis does, or takes it back.
func (s *Server) leaveForm(w http.ResponseWriter, r *http.Request, leave bool) {
	_, b, ok := s.formTarget(w, r)
	if !ok {
		return
	}
	if err := s.excludeBroker(b.ID, leave); err != nil {
		http.Error(w, "Failed to save configuration: "+err.Error(), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/forms", http.StatusSeeOther)
}
