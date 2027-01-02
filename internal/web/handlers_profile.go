// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/justinjdev/outis/internal/actions"
	"github.com/justinjdev/outis/internal/config"
)

// handleAPISwitchProfile sets the active-profile cookie (after validating
// the requested ID is actually configured) and redirects back to the page
// the switcher was submitted from, so every profile-scoped page picks up
// the new selection on next render. A page that person doesn't have gives way to
// its list (pageFor).
func (s *Server) handleAPISwitchProfile(w http.ResponseWriter, r *http.Request) {
	limitFormBody(w, r)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}

	id := r.FormValue("profile_id")
	person := s.activeProfile(r)
	if cfg := s.getConfig(); cfg != nil {
		for _, p := range cfg.GetProfiles() {
			if p.ID == id {
				person = p
				http.SetCookie(w, &http.Cookie{ //nolint:gosec // carries no secret, see activeProfileCookie
					Name:     activeProfileCookie,
					Value:    id,
					Path:     "/",
					Secure:   secureCookie(r),
					SameSite: http.SameSiteLaxMode,
					MaxAge:   365 * 24 * 60 * 60,
				})
				break
			}
		}
	}

	redirect := localPath(r.FormValue("redirect"))
	if redirect == "" {
		redirect = "/"
	}
	http.Redirect(w, r, s.pageFor(person, redirect), http.StatusSeeOther)
}

// pageFor is path, or the list it belongs to when path is about a task, a reply
// or a company's form that p doesn't have.
func (s *Server) pageFor(p config.NamedProfile, path string) string {
	u, err := url.Parse(path)
	if err != nil {
		return path
	}
	if id, ok := strings.CutPrefix(u.Path, "/forms/"); ok {
		if _, ok := s.formFor(p, id); !ok {
			return "/forms"
		}
	}
	if s.historyStore == nil {
		return path
	}
	if rest, ok := strings.CutPrefix(u.Path, "/tasks/"); ok {
		part, _, _ := strings.Cut(rest, "/")
		id, _ := strconv.ParseInt(part, 10, 64)
		if task, _ := s.historyStore.GetPendingTaskByID(id, p.ID); task == nil {
			return "/tasks"
		}
	}
	if rest, ok := strings.CutPrefix(u.Path, "/pipeline/responses/"); ok {
		part, _, _ := strings.Cut(rest, "/")
		id, _ := strconv.ParseInt(part, 10, 64)
		if reply, _ := s.historyStore.GetBrokerResponseByID(id, p.ID); reply == nil {
			return "/tasks" // where its back link leads
		}
	}
	return path
}

// buildProfileFromForm parses and validates the profile fields shared by the
// setup wizard and the "add profile" form. Returns field -> error.
func buildProfileFromForm(r *http.Request) (config.Profile, map[string]string) {
	profile := config.Profile{
		FirstName:  r.FormValue("first_name"),
		MiddleName: r.FormValue("middle_name"),
		LastName:   r.FormValue("last_name"),
		Email:      r.FormValue("email"),
		Address:    r.FormValue("address"),
		City:       r.FormValue("city"),
		State:      r.FormValue("state"),
		ZipCode:    r.FormValue("zip_code"),
		Country:    r.FormValue("country"),
		Phone:      r.FormValue("phone"),

		DateOfBirth:       r.FormValue("date_of_birth"),
		NationalID:        r.FormValue("national_id"),
		Nationality:       r.FormValue("nationality"),
		NameVariants:      formLines(r, "name_variants"),
		AdditionalEmails:  formLines(r, "additional_emails"),
		AdditionalPhones:  formLines(r, "additional_phones"),
		PreviousAddresses: formLines(r, "previous_addresses"),
	}
	var idsErr error
	// a form without this field must not erase the IDs
	if _, ok := r.Form["advertising_ids"]; ok {
		var ids []config.AdvertisingID
		ids, idsErr = config.ParseAdvertisingIDs(r.FormValue("advertising_ids"), "\n")
		profile.AdvertisingIDs = append([]config.AdvertisingID{}, ids...)
	}
	profile, errors := (&actions.Env{}).CheckProfile(profile)
	if idsErr != nil {
		errors["advertising_ids"] = idsErr.Error()
	}
	return profile, errors
}

// askPlace adds to errs what a new profile lacks about where the person lives.
// Editing an older one doesn't insist; Home asks for it instead.
func askPlace(p config.Profile, errs map[string]string) {
	missing := func(field, value, msg string) {
		if _, taken := errs[field]; !taken && value == "" {
			errs[field] = msg
		}
	}
	missing("country", p.Country, "Choose your country")
	missing("city", p.City, "City is required")
	if p.InUS() {
		missing("state", p.State, "State is required in the US")
	}
}

// formLines splits a one-entry-per-line textarea, dropping blank lines. Lines,
// not commas: previous addresses contain commas.
func formLines(r *http.Request, name string) []string {
	var out []string
	for _, line := range strings.Split(r.FormValue(name), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			out = append(out, line)
		}
	}
	return out
}

// applyProfileForm copies the fields the web profile form has inputs for onto
// p. Explicit rather than p = form, so a Profile field added later without a
// form input survives a save instead of being silently erased (#115).
func applyProfileForm(p, form config.Profile) config.Profile {
	p.FirstName, p.MiddleName, p.LastName, p.Email = form.FirstName, form.MiddleName, form.LastName, form.Email
	p.Address, p.City, p.State, p.ZipCode, p.Country, p.Phone = form.Address, form.City, form.State, form.ZipCode, form.Country, form.Phone
	p.DateOfBirth, p.NameVariants, p.AdditionalEmails = form.DateOfBirth, form.NameVariants, form.AdditionalEmails
	p.AdditionalPhones, p.PreviousAddresses = form.AdditionalPhones, form.PreviousAddresses
	p.NationalID = form.NationalID
	p.Nationality = form.Nationality
	if form.AdvertisingIDs != nil { // nil: the form had no such field
		p.AdvertisingIDs = form.AdvertisingIDs
	}
	return p
}

// buildMailOverrideFromForm parses the optional dedicated account
// (partials/mail-account.html), like promptMailOverride in the CLI. Blank
// address = no override (also how one is removed). A blank password keeps the
// stored one unless the login changed. Send-only providers (SES) get no inbox
// override, so replies fall back to the shared inbox.
func buildMailOverrideFromForm(r *http.Request, existing *config.MailConfig) (*config.MailConfig, mailFormView, map[string]string) {
	form := readMailForm(r)
	if form.Address == "" {
		errors := map[string]string{}
		if form.Password != "" {
			errors["mail_address"] = "Enter the address this password belongs to"
		}
		return nil, newMailFormView("both", form, errors), errors
	}
	if existing != nil && existing.Email != nil {
		saved := mailFormFromConfig(*existing.Email, existing.Inbox)
		if form.SMTPHost == "" { // no provider posted: keep the saved servers
			form.SMTPHost, form.SMTPPort, form.IMAPHost, form.IMAPPort = saved.SMTPHost, saved.SMTPPort, saved.IMAPHost, saved.IMAPPort
		}
		// the one secret serves both SMTP and IMAP, so both must be unchanged
		form.keepStored(existing.Email.SMTP.Username, existing.Email.SMTP.Password, existing.Email.SMTP.Auth,
			sameServer(form.SMTPHost, form.SMTPPort, saved.SMTPHost, saved.SMTPPort) && sameServer(form.IMAPHost, form.IMAPPort, saved.IMAPHost, saved.IMAPPort))
	}
	errors := form.validate("both", true)
	view := newMailFormView("both", form, errors)
	if len(errors) > 0 {
		return nil, view, errors
	}
	e := form.emailConfig()
	if existing != nil && existing.Email != nil {
		e.SMTP.UseTLS = existing.Email.SMTP.UseTLS // the dedicated-account form has no TLS switch
	}
	return &config.MailConfig{Email: &e, Inbox: form.inboxConfig()}, view, errors
}

// mailOverrideView prefills the dedicated-account fields from a saved override.
func mailOverrideView(m *config.MailConfig) mailFormView {
	if m == nil || m.Email == nil {
		return newMailFormView("both", mailForm{}, nil)
	}
	v := newMailFormView("both", mailFormFromConfig(*m.Email, m.Inbox), nil)
	v.PasswordPlaceholder = "Leave blank to keep current"
	return v
}

// handleSettingsProfileNew adds another named profile, with optional dedicated
// mail account.
func (s *Server) handleSettingsProfileNew(w http.ResponseWriter, r *http.Request) {
	if r.Method == "POST" {
		limitFormBody(w, r)
		profile, errors := buildProfileFromForm(r)
		askPlace(profile, errors)
		mail, mailView, mailErrors := buildMailOverrideFromForm(r, nil)
		for k, v := range mailErrors {
			errors[k] = v
		}

		if len(errors) > 0 {
			s.renderWithCSRF(w, r, "settings/profile-new.html", map[string]interface{}{
				"Title":    "Add Profile",
				"AskPlace": true,
				"Profile":  profile,
				"Errors":   errors,
				"Mail":     mailView,
			})
			return
		}

		err := s.act().Update(func(c *config.Config) error {
			existing := c.GetProfiles()
			c.Profiles = append(append([]config.NamedProfile{}, existing...), config.NamedProfile{
				ID:      config.SlugifyProfileID(profile.FirstName, profile.LastName, existing),
				Profile: profile,
				Mail:    mail,
			})
			return nil
		})
		if err != nil {
			s.renderWithCSRF(w, r, "settings/profile-new.html", map[string]interface{}{
				"Title":    "Add Profile",
				"AskPlace": true,
				"Profile":  profile,
				"Errors":   map[string]string{"_": "Failed to save configuration: " + err.Error()},
				"Mail":     mailView,
			})
			return
		}

		http.Redirect(w, r, "/settings", http.StatusSeeOther)
		return
	}

	s.renderWithCSRF(w, r, "settings/profile-new.html", map[string]interface{}{
		"Title":    "Add Profile",
		"AskPlace": true,
		"Profile":  config.Profile{},
		"Errors":   map[string]string{},
		"Mail":     mailOverrideView(nil),
	})
}

// handleSettingsProfileEdit edits a profile's fields. The ID never changes: it's
// stored in history.db.
func (s *Server) handleSettingsProfileEdit(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "profileID")

	cfg := s.getConfig()
	if cfg == nil {
		http.Redirect(w, r, "/settings", http.StatusSeeOther)
		return
	}
	existing, err := cfg.GetProfile(id)
	if err != nil {
		http.Error(w, "Profile not found", http.StatusNotFound)
		return
	}

	if r.Method == "POST" {
		limitFormBody(w, r)
		profile, errors := buildProfileFromForm(r)
		_, mailView, mailErrors := buildMailOverrideFromForm(r, existing.Mail)
		if existing.Mail != nil {
			mailView.PasswordPlaceholder = "Leave blank to keep current"
		}
		for k, v := range mailErrors {
			errors[k] = v
		}

		if len(errors) > 0 {
			s.renderWithCSRF(w, r, "settings/profile-edit.html", map[string]interface{}{
				"Title":     "Edit Profile",
				"ProfileID": id,
				"Profile":   profile,
				"Errors":    errors,
				"Mail":      mailView,
			})
			return
		}

		err := s.act().Update(func(c *config.Config) error {
			stored, err := c.GetProfile(existing.ID)
			if err != nil {
				return err
			}
			// a blank password keeps the one that is stored now
			mail, _, mailErrors := buildMailOverrideFromForm(r, stored.Mail)
			if len(mailErrors) > 0 {
				return actions.Refusal{Kind: actions.Changed, Text: "the mail account was changed in the meantime"}
			}
			c.Profiles = slices.Clone(c.GetProfiles())
			for i, p := range c.Profiles {
				if strings.EqualFold(p.ID, existing.ID) {
					c.Profiles[i].Profile = applyProfileForm(p.Profile, profile)
					c.Profiles[i].Mail = mail
				}
			}
			return nil
		})
		if err != nil {
			s.renderWithCSRF(w, r, "settings/profile-edit.html", map[string]interface{}{
				"Title":     "Edit Profile",
				"ProfileID": id,
				"Profile":   profile,
				"Errors":    map[string]string{"_": "Failed to save configuration: " + err.Error()},
				"Mail":      mailView,
			})
			return
		}

		http.Redirect(w, r, "/settings", http.StatusSeeOther)
		return
	}

	s.renderWithCSRF(w, r, "settings/profile-edit.html", map[string]interface{}{
		"Title":     "Edit Profile",
		"ProfileID": existing.ID,
		"Profile":   existing.Profile,
		"Errors":    map[string]string{},
		"Mail":      mailOverrideView(existing.Mail),
	})
}

// handleSettingsProfileDelete removes a profile but keeps its history (visible
// again if the ID is re-added). The last profile can't be removed.
func (s *Server) handleSettingsProfileDelete(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "profileID")

	cfg := s.getConfig()
	if cfg == nil {
		http.Redirect(w, r, "/settings", http.StatusSeeOther)
		return
	}

	refused := 0
	err := s.act().Update(func(c *config.Config) error {
		profiles := c.GetProfiles()
		if len(profiles) <= 1 {
			refused = http.StatusBadRequest
			return errors.New("Can't delete the only configured profile") //nolint:staticcheck // shown as it is
		}
		remaining := slices.DeleteFunc(slices.Clone(profiles), func(p config.NamedProfile) bool { return strings.EqualFold(p.ID, id) })
		if len(remaining) == len(profiles) {
			refused = http.StatusNotFound
			return errors.New("Profile not found") //nolint:staticcheck // shown as it is
		}
		c.Profiles = remaining
		c.Schedule.Forget(id)
		return nil
	})
	if refused != 0 {
		http.Error(w, err.Error(), refused)
		return
	}
	if err != nil {
		http.Error(w, "Failed to save configuration: "+err.Error(), http.StatusInternalServerError)
		return
	}

	// If the deleted profile was the active one, clear the cookie instead
	// of leaving it pointing at an ID that no longer resolves - activeProfile
	// falls back to the first configured profile once it's gone.
	if cookie, err := r.Cookie(activeProfileCookie); err == nil && strings.EqualFold(cookie.Value, id) {
		http.SetCookie(w, &http.Cookie{ //nolint:gosec // carries no secret, see activeProfileCookie
			Name:     activeProfileCookie,
			Value:    "",
			Path:     "/",
			Secure:   secureCookie(r),
			MaxAge:   -1,
			SameSite: http.SameSiteLaxMode,
		})
	}

	http.Redirect(w, r, "/settings", http.StatusSeeOther)
}
