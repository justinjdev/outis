// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package aireply

import (
	"fmt"
	"slices"
	"strings"

	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/history"
)

// maxAutomatic is how many replies one company gets without the person.
const maxAutomatic = 3

// Case is one reply with everything the rules look at.
type Case struct {
	Cfg        *config.Config
	Profile    config.Profile
	Answer     Answer
	Text       string // what Claude read
	Unverified bool   // the sender could not be verified
	MayWait    bool   // though Unverified, "we are working on it" changes nothing
	Request    *history.Record
	Taken      []string // slots of the letters this company got
	Automatic  int      // replies it got without the person
}

// Decision is what Outis does. Letter is set when a fixed letter goes out.
type Decision struct {
	Action, Letter, Reason, Draft string
}

func slot(letter string, request *history.Record) string {
	return fmt.Sprintf("%s:%d", letter, request.ID)
}

// texasLetters reports whether the letters that cite Texas law are true of
// this request.
func texasLetters(p config.Profile, request *history.Record) bool {
	return p.InTexas() && request != nil && request.Template == "tdpsa"
}

// Decide applies the rules to what Claude said. Whatever it can't stand behind
// goes to the person.
func Decide(c Case) Decision {
	a := c.Answer
	you := func(reason string) Decision {
		return Decision{Action: ActionYou, Reason: reason, Draft: Fill(c.Profile, strings.TrimSpace(a.Draft))}
	}
	if c.Unverified && !(c.MayWait && a.Action == ActionWait && len(a.Asked) == 0) {
		return you("Outis could not verify who sent this, so it recorded nothing.")
	}
	for _, kind := range a.Asked {
		if kind == kindAdID {
			return you("It asks for your advertising ID. You can send that from the page with its email.")
		}
		if neverSent(kind) {
			return you("It asks for an ID or a date of birth, which Outis never sends.")
		}
	}
	switch a.Action {
	case ActionRemoved, ActionNoData, ActionRefused:
		if !found(c.Text, a.Quote) {
			return you("The sentence behind this reading is not in the email, so please read it yourself.")
		}
		if a.Action != ActionRefused && len(a.Asked) > 0 {
			return you("It says it is done, but it also asks for something.")
		}
	}
	switch a.Action {
	case ActionRemoved, ActionNoData, ActionWait:
		return Decision{Action: a.Action}
	case ActionFormOnly:
		if c.Automatic >= maxAutomatic {
			return you("It wants you to use its web form, and it already had three replies.")
		}
		return Decision{Action: a.Action}
	case ActionRefused:
		if a.Exemption {
			return you("It gives a legal reason for saying no.")
		}
		return c.letter(LetterAppeal, texasLetters(c.Profile, c.Request), you)
	case ActionDetails:
		if len(a.Asked) == 0 {
			return you("It needs something more from you, but not clearly what.")
		}
		for _, kind := range a.Asked {
			i := slices.IndexFunc(detailKinds, func(k detailKind) bool { return k.id == kind })
			if i < 0 {
				return you("It asks for something Outis does not hold.")
			}
			if !allowed(c.Cfg, kind) {
				return you("It asks for " + detailKinds[i].choice + ", which you have not allowed.")
			}
			if len(detailKinds[i].values(c.Profile)) == 0 {
				return you("It asks for a detail that your profile does not have: " + strings.ToLower(detailKinds[i].title) + ".")
			}
		}
		return c.letter(LetterDetails, c.Profile.InTexas() && c.Request != nil, you)
	case ActionDraft:
		if strings.TrimSpace(a.Draft) != "" {
			return Decision{Action: ActionDraft, Draft: Fill(c.Profile, strings.TrimSpace(a.Draft))}
		}
		return you("It needs an answer from you.")
	}
	return you(a.reasonForYou())
}

func (a Answer) reasonForYou() string {
	if a.Exemption {
		return "It gives a legal reason for saying no."
	}
	return ""
}

// letter sends a fixed letter if it may go, and otherwise offers it, or
// Claude's draft where the letter does not apply, for the person to send.
func (c Case) letter(id string, applies bool, you func(string) Decision) Decision {
	if !applies {
		if strings.TrimSpace(c.Answer.Draft) == "" {
			return you("It needs an answer from you.")
		}
		return Decision{Action: ActionDraft, Draft: Fill(c.Profile, strings.TrimSpace(c.Answer.Draft))}
	}
	if slices.Contains(c.Taken, slot(id, c.Request)) {
		return you("It already got the letter for this, and has not changed its answer.")
	}
	if c.Automatic >= maxAutomatic {
		return you("It already had three replies from Outis.")
	}
	if !Approved(c.Cfg, id) || c.Cfg.IsManualSend() {
		return Decision{Action: ActionDraft, Draft: c.text(id)}
	}
	return Decision{Action: c.Answer.Action, Letter: id}
}

func (c Case) text(id string) string {
	return letterText(id, c.Profile, c.Request.SentAt.Format("January 2, 2006"), c.Answer.Asked)
}
