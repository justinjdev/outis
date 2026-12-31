// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package config

import (
	"fmt"
	"strings"
	"time"

	"github.com/drumandbytes/delistd/internal/country"
)

// StateLaw is one US state's privacy law, as its letter cites it. California,
// Colorado, Texas and Nevada have letters of their own; the rest share
// us-state.tmpl, which is filled from this row.
type StateLaw struct {
	ID, Code, State string
	Name, Cite      string
	Since           string // first day in force, yyyy-mm-dd; "" when long in force

	Delete     string // section giving the right to delete
	OwnOnly    bool   // that right covers only data the person provided
	DeleteAlso string // what else the section names, for the request itself
	OptOut     string // what the person may opt out of, with its section
	Respond    string // section setting the deadline
	Days       int    // days to respond
	Extend     int    // days one extension adds
	Appeal     string // section on appeals; "" when the law has none
	Suppress   string // section letting a company keep a minimal record; "" when none
	Recipients string // section giving a list of third parties; "" when none
	Info       bool   // the law says "personal information", not "personal data"
}

const (
	optOutAll  = "the sale of my personal data, targeted advertising and profiling for decisions with legal or similarly significant effects on me (%s)"
	optOutInfo = "the sale of my personal information, targeted advertising and profiling for decisions with legal or similarly significant effects on me (%s)"
)

// StateLaws was read against each statute on 2026-12-31. A law that isn't in
// force yet is not cited before its Since day.
//
// Left out on purpose: Florida's covers only companies with over $1 billion in
// revenue, so citing it to most brokers would be wrong; Vermont's starts in
// 2028; Washington's covers only health data.
var StateLaws = []StateLaw{
	{ID: "ccpa", Code: "CA", State: "California", Name: "California Consumer Privacy Act", Cite: "Cal. Civ. Code § 1798.100 et seq.", Delete: "§ 1798.105", Respond: "§ 1798.130", Days: 45, Extend: 45},
	{ID: "cpa", Code: "CO", State: "Colorado", Name: "Colorado Privacy Act", Cite: "C.R.S. § 6-1-1301 et seq.", Delete: "§ 6-1-1306(1)(d)", Respond: "§ 6-1-1306(2)", Days: 45, Extend: 45, Appeal: "§ 6-1-1306(3)"},
	{ID: "tdpsa", Code: "TX", State: "Texas", Name: "Texas Data Privacy and Security Act", Cite: "Tex. Bus. & Com. Code chapter 541", Delete: "§ 541.051(b)(3)", Respond: "§ 541.052", Days: 45, Extend: 45, Appeal: "§ 541.053"},
	{ID: "us-nv", Code: "NV", State: "Nevada", Name: "Nevada privacy law", Cite: "NRS 603A.300 to 603A.360", Respond: "NRS 603A.346(4)", Days: 60, Extend: 30},

	{ID: "us-al", Code: "AL", State: "Alabama", Since: "2027-05-01", Name: "Alabama Personal Data Protection Act", Cite: "Act No. 2026-552", Delete: "Section 5(a)(3)", OptOut: optOut("Section 5(a)(5)"), Respond: "Section 5(d)(1)", Days: 45, Extend: 45, Suppress: "Section 5(d)(5)"},
	{ID: "us-ct", Code: "CT", State: "Connecticut", Name: "Connecticut Data Privacy Act", Cite: "Conn. Gen. Stat. § 42-515 et seq.", Delete: "§ 42-518(a)(3)", DeleteAlso: "publicly available information you have combined into a profile of me, and inferences drawn from it", OptOut: optOut("§ 42-518(a)(5)"), Respond: "§ 42-518(c)(1)", Days: 45, Extend: 45, Appeal: "§ 42-518(d)", Suppress: "§ 42-518(c)(5)", Recipients: "§ 42-518(a)(7)"},
	{ID: "us-de", Code: "DE", State: "Delaware", Name: "Delaware Personal Data Privacy Act", Cite: "6 Del. C. chapter 12D", Delete: "§ 12D-104(a)(3)", OptOut: optOut("§ 12D-104(a)(6)"), Respond: "§ 12D-104(c)(1)", Days: 45, Extend: 45, Appeal: "§ 12D-104(d)", Suppress: "§ 12D-104(c)(5)"},
	{ID: "us-ia", Code: "IA", State: "Iowa", Name: "Iowa Consumer Data Protection Act", Cite: "Iowa Code chapter 715D", Delete: "§ 715D.3(1)(b)", OwnOnly: true, OptOut: "the sale of my personal data (§ 715D.3(1)(d)) and targeted advertising (§ 715D.4(6))", Respond: "§ 715D.3(2)(a)", Days: 90, Extend: 45, Appeal: "§ 715D.3(3)"},
	{ID: "us-in", Code: "IN", State: "Indiana", Name: "Indiana Consumer Data Protection Act", Cite: "Ind. Code article 24-15", Delete: "Ind. Code § 24-15-3-1(b)(3)", OptOut: optOut("§ 24-15-3-1(b)(5)"), Respond: "§ 24-15-3-1(c)(1)", Days: 45, Extend: 45, Appeal: "§ 24-15-3-1(d)", Suppress: "§ 24-15-3-1(c)(5)"},
	{ID: "us-ky", Code: "KY", State: "Kentucky", Name: "Kentucky Consumer Data Protection Act", Cite: "KRS 367.3611 et seq.", Delete: "KRS 367.3615(2)(c)", OptOut: optOut("KRS 367.3615(2)(e)"), Respond: "KRS 367.3615(3)(a)", Days: 45, Extend: 45, Appeal: "KRS 367.3615(4)", Suppress: "KRS 367.3615(3)(e)"},
	{ID: "us-la", Code: "LA", State: "Louisiana", Since: "2027-01-01", Name: "Louisiana Data Privacy Act", Cite: "La. R.S. 51:1780.1 et seq.", Delete: "R.S. 51:1780.3(A)(2)(c)", OptOut: optOut("R.S. 51:1780.3(A)(2)(e)"), Respond: "R.S. 51:1780.3(B)(2)", Days: 45, Extend: 45, Appeal: "R.S. 51:1780.3(C)", Suppress: "R.S. 51:1780.3(B)(6)"},
	{ID: "us-md", Code: "MD", State: "Maryland", Name: "Maryland Online Data Privacy Act", Cite: "Md. Code, Com. Law § 14-4701 et seq.", Delete: "§ 14-4705(b)(4)", OptOut: optOut("§ 14-4705(b)(7)"), Respond: "§ 14-4705(e)(2)", Days: 45, Extend: 45, Appeal: "§ 14-4705(f)", Suppress: "§ 14-4705(e)(7)"},
	{ID: "us-mn", Code: "MN", State: "Minnesota", Name: "Minnesota Consumer Data Privacy Act", Cite: "Minn. Stat. § 325M.10 et seq.", Delete: "§ 325M.14, subd. 1(d)", OptOut: optOut("§ 325M.14, subd. 1(f)"), Respond: "§ 325M.14, subd. 4", Days: 45, Extend: 45, Appeal: "§ 325M.14, subd. 5", Recipients: "§ 325M.14, subd. 1(h)"},
	{ID: "us-mt", Code: "MT", State: "Montana", Name: "Montana Consumer Data Privacy Act", Cite: "Mont. Code Ann. § 30-14-2801 et seq.", Delete: "§ 30-14-2808(1)(c)", OptOut: optOut("§ 30-14-2808(1)(e)"), Respond: "§ 30-14-2808(4)(a)", Days: 45, Extend: 45, Appeal: "§ 30-14-2808(5)", Suppress: "§ 30-14-2808(4)(e)"},
	{ID: "us-ne", Code: "NE", State: "Nebraska", Name: "Nebraska Data Privacy Act", Cite: "Neb. Rev. Stat. § 87-1101 et seq.", Delete: "§ 87-1107(2)(c)", OptOut: optOut("§ 87-1107(2)(e)"), Respond: "§ 87-1108(2)", Days: 45, Extend: 45, Appeal: "§ 87-1109", Suppress: "§ 87-1108(6)"},
	{ID: "us-nh", Code: "NH", State: "New Hampshire", Name: "New Hampshire consumer data privacy law", Cite: "RSA chapter 507-H", Delete: "RSA 507-H:4, I(c)", OptOut: optOut("RSA 507-H:4, I(e)"), Respond: "RSA 507-H:4, III(a)", Days: 45, Extend: 45, Appeal: "RSA 507-H:4, IV", Suppress: "RSA 507-H:4, III(e)"},
	{ID: "us-nj", Code: "NJ", State: "New Jersey", Name: "New Jersey Data Privacy Act", Cite: "N.J.S.A. 56:8-166.4 et seq.", Delete: "N.J.S.A. 56:8-166.10(a)(3)", OptOut: optOut("N.J.S.A. 56:8-166.10(a)(5)"), Respond: "N.J.S.A. 56:8-166.7(a)", Days: 45, Extend: 45, Appeal: "N.J.S.A. 56:8-166.7(c)", Suppress: "N.J.S.A. 56:8-166.10(b)"},
	{ID: "us-ok", Code: "OK", State: "Oklahoma", Since: "2027-01-01", Name: "Oklahoma consumer data privacy law", Cite: "75A O.S. § 300 et seq.", Delete: "75A O.S. § 301(B)(3)", OptOut: optOut("§ 301(B)(5)"), Respond: "75A O.S. § 302(B)", Days: 45, Extend: 45, Appeal: "75A O.S. § 303", Suppress: "§ 302(F)"},
	{ID: "us-or", Code: "OR", State: "Oregon", Name: "Oregon Consumer Privacy Act", Cite: "ORS 646A.570 to 646A.589", Delete: "ORS 646A.574(1)(c)", DeleteAlso: "data you got from other sources and data you derived about me", OptOut: optOut("ORS 646A.574(1)(d)"), Respond: "ORS 646A.576(5)(a)", Days: 45, Extend: 45, Appeal: "ORS 646A.576(6)", Suppress: "ORS 646A.576(7)", Recipients: "ORS 646A.574(1)(a)(B)"},
	{ID: "us-ri", Code: "RI", State: "Rhode Island", Name: "Rhode Island Data Transparency and Privacy Protection Act", Cite: "R.I. Gen. Laws chapter 6-48.1", Delete: "§ 6-48.1-5(e)(2)", OptOut: optOut("§ 6-48.1-5(e)(4)"), Respond: "§ 6-48.1-6(b)(1)", Days: 45, Extend: 45, Appeal: "§ 6-48.1-6(b)(6)", Suppress: "§ 6-48.1-6(b)(5)"},
	{ID: "us-tn", Code: "TN", State: "Tennessee", Name: "Tennessee Information Protection Act", Cite: "Tenn. Code Ann. § 47-18-3301 et seq.", Info: true, Delete: "§ 47-18-3304(a)(2)(C)", OptOut: fmt.Sprintf(optOutInfo, "§ 47-18-3304(a)(2)(E)"), Respond: "§ 47-18-3304(b)(1)", Days: 45, Extend: 45, Appeal: "§ 47-18-3304(c)", Suppress: "§ 47-18-3304(a)(2)(C)"},
	{ID: "us-ut", Code: "UT", State: "Utah", Name: "Utah Consumer Privacy Act", Cite: "Utah Code § 13-61-101 et seq.", Delete: "§ 13-61-201(2)", OwnOnly: true, OptOut: "the sale of my personal data and targeted advertising (§ 13-61-201(5))", Respond: "§ 13-61-203(2)", Days: 45, Extend: 45},
	{ID: "us-va", Code: "VA", State: "Virginia", Name: "Virginia Consumer Data Protection Act", Cite: "Va. Code § 59.1-575 et seq.", Delete: "§ 59.1-577(A)(3)", OptOut: optOut("§ 59.1-577(A)(5)"), Respond: "§ 59.1-577(B)(1)", Days: 45, Extend: 45, Appeal: "§ 59.1-577(C)", Suppress: "§ 59.1-577(B)(5)"},
}

func optOut(section string) string { return fmt.Sprintf(optOutAll, section) }

// Data is what the law calls the thing to delete.
func (l StateLaw) Data() string {
	if l.Info {
		return "personal information"
	}
	return "personal data"
}

// InForce reports whether the law applies on the day of at.
func (l StateLaw) InForce(at time.Time) bool { return at.Format("2006-01-02") >= l.Since }

// Subject is the subject line of the state's letter.
func (l StateLaw) Subject() string {
	if l.Delete == "" {
		return l.Name + " Request - Do Not Sell My Information"
	}
	return l.Name + " Request - Deletion and Opt-Out of Sale"
}

// Basis is the citation and deadline for evidence reports.
func (l StateLaw) Basis() string {
	what := l.Delete + " (Right to Delete)"
	switch {
	case l.Delete == "":
		what = "NRS 603A.345 and 603A.346 (request not to sell). Nevada law gives no right to deletion, which the letter asked for as a courtesy"
	case l.OwnOnly:
		what += ", which covers data the person provided; deletion of the rest was asked for as a courtesy"
	}
	return fmt.Sprintf("%s, %s. The company must respond within %d days, extendable once by %d days with notice (%s).", l.Name, what, l.Days, l.Extend, l.Respond)
}

// LookupStateLaw returns the state-law entry for a template id.
func LookupStateLaw(id string) (StateLaw, bool) {
	for _, l := range StateLaws {
		if l.ID == id {
			return l, true
		}
	}
	return StateLaw{}, false
}

// StateLaw is the privacy law of the US state the profile is in, in force or
// not. Setup leaves the country optional, so the state alone counts too.
func (p Profile) StateLaw() (StateLaw, bool) {
	if strings.TrimSpace(p.Country) != "" {
		if code, _ := country.Code(p.Country); code != "US" {
			return StateLaw{}, false
		}
	}
	state := strings.TrimSpace(p.State)
	for _, l := range StateLaws {
		if strings.EqualFold(state, l.Code) || strings.EqualFold(state, l.State) {
			return l, true
		}
	}
	return StateLaw{}, false
}

// StateTemplate is the letter for the profile's state law on the day of at,
// "" when no law with a letter is in force there.
func (p Profile) StateTemplate(at time.Time) string {
	if l, ok := p.StateLaw(); ok && l.InForce(at) {
		return l.ID
	}
	return ""
}
