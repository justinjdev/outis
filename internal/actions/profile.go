// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package actions

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/country"
	"github.com/justinjdev/outis/internal/dpa"
	"github.com/justinjdev/outis/internal/email"
)

// CheckProfile tidies what a person entered and says what is wrong with it,
// by field name.
func (e *Env) CheckProfile(p config.Profile) (config.Profile, map[string]string) {
	for _, v := range []*string{&p.FirstName, &p.MiddleName, &p.LastName, &p.Email, &p.Address, &p.City, &p.State, &p.ZipCode, &p.Country, &p.Phone, &p.DateOfBirth, &p.NationalID, &p.Nationality} {
		*v = strings.TrimSpace(*v)
	}
	for _, v := range []*[]string{&p.NameVariants, &p.AdditionalEmails, &p.AdditionalPhones, &p.PreviousAddresses} {
		*v = filled(*v)
	}

	errs := map[string]string{}
	if p.FirstName == "" {
		errs["first_name"] = "First name is required"
	}
	if p.LastName == "" {
		errs["last_name"] = "Last name is required"
	}
	if p.Email == "" {
		errs["email"] = "Email is required"
	} else if email.ValidateEmail(p.Email) != nil {
		errs["email"] = "Please enter a valid email address"
	}
	if p.Country != "" {
		if code, ok := country.Code(p.Country); ok {
			p.Country = code
		} else {
			errs["country"] = "Choose a country from the list"
		}
	}
	p.FillCountry()
	for field, msg := range config.ValidateProfileFields(p, time.Now()) {
		if _, taken := errs[field]; !taken {
			errs[field] = msg
		}
	}
	for _, a := range p.AdditionalEmails {
		if email.ValidateEmail(a) != nil {
			errs["additional_emails"] = fmt.Sprintf("%q isn't a valid email address", a)
			break
		}
	}
	return p, errs
}

// ProfileRefusal puts what CheckProfile found into one Invalid refusal.
func ProfileRefusal(errs map[string]string) Refusal {
	var all []string
	for _, field := range slices.Sorted(maps.Keys(errs)) {
		all = append(all, field+": "+errs[field])
	}
	return Refusal{Invalid, strings.Join(all, ". ") + ". Nothing was saved."}
}

// filled is the entries that aren't blank, trimmed, in a new slice.
func filled(in []string) []string {
	var out []string
	for _, v := range in {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// SaveProfile saves p as the profile with this id, and leaves that profile's
// own mail account alone. The first profile gets the setup defaults. When the
// saved profile is no longer the one in e.Cfg, nothing is saved and it is a
// Changed refusal.
func (e *Env) SaveProfile(id string, p config.Profile) error {
	p, errs := e.CheckProfile(p)
	if len(errs) > 0 {
		return ProfileRefusal(errs)
	}
	seen, seenFirst, err := savedProfile(e.Cfg, id)
	if err != nil {
		return err
	}
	return e.Update(func(c *config.Config) error {
		now, first, err := savedProfile(c, id)
		if err != nil {
			return err
		}
		if first != seenFirst || !reflect.DeepEqual(now, seen) {
			return Refusal{Changed, "The profile was changed in the meantime. Nothing was saved."}
		}
		if first {
			if config.SlugifyID(id) != strings.ToLower(id) {
				return Refusal{Invalid, fmt.Sprintf("A profile ID can only have letters, digits and hyphens, like %q.", config.SlugifyID(id))}
			}
			blank, _ := c.GetProfile(id) // may have a mail account already
			c.Profiles = []config.NamedProfile{{ID: strings.ToLower(id), Profile: p, Mail: blank.Mail}}
			SetupDefaults(c, p)
			return nil
		}
		c.Profiles = slices.Clone(c.GetProfiles())
		for i := range c.Profiles {
			if strings.EqualFold(c.Profiles[i].ID, id) {
				c.Profiles[i].Profile = p
			}
		}
		return nil
	})
}

// savedProfile is the stored profile with this id. first is true when nobody's
// details are saved yet.
func savedProfile(c *config.Config, id string) (p config.Profile, first bool, err error) {
	if c == nil || !c.HasProfile() {
		return p, true, nil
	}
	found, err := c.GetProfile(id)
	if err != nil {
		return p, false, Refusal{Invalid, err.Error()}
	}
	return found.Profile, false, nil
}

// SetupDefaults fills the choices a new setup starts with for p, and leaves the
// ones already made.
func SetupDefaults(c *config.Config, p config.Profile) {
	if c.Options.Template == "" || c.Options.Template == "gdpr" { // what loading fills in
		c.Options.Template = "gdpr"
		if p.InTexas() {
			c.Options.Template = "tdpsa"
		}
	}
	if c.Options.RateLimitMs == 0 {
		c.Options.RateLimitMs = config.DefaultRateLimitMs
	}
	if c.Social.Enabled == nil { // the "New: account deletion checklist" question is for upgrades
		c.Social.Enabled = new(true)
	}
	// A new European setup starts with European and worldwide brokers; the
	// first-send card offers the rest.
	if len(c.Options.Regions) == 0 && dpa.InGDPRArea(p.Country) {
		c.Options.Regions = []string{"eu"}
	}
}
