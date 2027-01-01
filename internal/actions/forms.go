// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package actions

import (
	"net/url"
	"strings"

	"github.com/justinjdev/outis/internal/broker"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/history"
)

// TakesForm reports whether b can only be asked through its own web form, by
// someone it may know by name.
func TakesForm(b broker.Broker, us bool) bool {
	return b.Category != broker.DeviceIDCategory && hasForm(b, us)
}

// TakesAdIDForm reports whether b knows people only by device and has a form
// that takes a phone's advertising ID.
func TakesAdIDForm(b broker.Broker, us bool) bool {
	return b.Category == broker.DeviceIDCategory && b.TakesAdID && hasForm(b, us)
}

func hasForm(b broker.Broker, us bool) bool {
	u, err := url.Parse(b.OptOutURL)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" &&
		strings.TrimSpace(b.Email) == "" && (!us || b.Region != "eu")
}

// FormRows are the companies for the Forms page. The ones a person left out by
// name are in left.
func (e *Env) FormRows(p config.NamedProfile) (rows, left []BrokerWithStatus, err error) {
	return e.formRows(p, BrokerQuery{ShowExcluded: true}, TakesForm)
}

// AdIDFormRows is FormRows for the companies TakesAdIDForm picks. Naming the
// category lifts the default skip, not a person's own excluded_categories.
func (e *Env) AdIDFormRows(p config.NamedProfile) (rows, left []BrokerWithStatus, err error) {
	return e.formRows(p, BrokerQuery{ShowExcluded: true, Category: broker.DeviceIDCategory}, TakesAdIDForm)
}

func (e *Env) formRows(p config.NamedProfile, q BrokerQuery, takes func(broker.Broker, bool) bool) (rows, left []BrokerWithStatus, err error) {
	us := InUS(p)
	var named map[string]bool
	if e.Cfg != nil {
		named = broker.Set(e.Cfg.Options.ExcludedBrokers)
	}
	all, err := e.BrokersFor(p.ID, q)
	for _, b := range all {
		switch {
		case !takes(b.Broker, us):
		case !b.Excluded:
			rows = append(rows, b)
		case named[strings.ToLower(b.ID)]:
			left = append(left, b)
		}
	}
	return rows, left, err
}

// didItsPart reports that the person did what the company asked for, its form or
// its link, and now it has to answer.
func didItsPart(s history.PipelineStatus) bool {
	return s == history.PipelineFormFilled || s == history.PipelineLinkOpened
}

// FormSettled reports whether req, a company's latest request, leaves nothing
// to do at its form: it was sent, or the company has answered already.
func FormSettled(req *history.Record) bool {
	return req != nil && (Answered(req) || didItsPart(req.PipelineStatus) || req.Template == history.MethodForm && req.Status.MayHaveGone())
}

// Answered reports that the company said it deleted the data or holds none.
func Answered(req *history.Record) bool {
	return req.PipelineStatus == history.PipelineConfirmed || req.PipelineStatus == history.PipelineNoData
}

// FormStanding says what settled a company's form (FormSettled), and whether it
// was sending the form. It is empty for a form still to do. Only a record of
// the form itself has the day it was sent; any other has the day of the letter.
func FormStanding(req *history.Record) (note string, sent bool) {
	switch {
	case !FormSettled(req):
		return "", false
	case req.PipelineStatus == history.PipelineNoData:
		return "It says it has nothing on you", false
	case req.PipelineStatus == history.PipelineConfirmed:
		return "It confirmed", false
	case req.PipelineStatus == history.PipelineLinkOpened:
		return noteLinkOpened, false
	case req.Template == history.MethodForm:
		return noteFormSent + " on " + req.SentAt.Format("Jan 2, 2006"), true
	}
	return noteFormSent, true
}

// LatestRequests is the profile's newest request per company.
func (e *Env) LatestRequests(profileID string) (map[string]*history.Record, error) {
	requests := map[string]*history.Record{}
	if e.Store == nil {
		return requests, nil
	}
	latest, err := e.Store.LatestRequests(profileID)
	for i := range latest {
		requests[latest[i].BrokerID] = &latest[i]
	}
	return requests, err
}
