// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package config

// DefaultAIMonthlyLimit is in US dollars.
const DefaultAIMonthlyLimit = 10

// AIReplies are the choices about letting Claude read companies' replies.
type AIReplies struct {
	On bool `yaml:"on,omitempty"`
	// APIKey is the person's own key for the Claude API, encrypted on disk like
	// the mail passwords.
	APIKey string `yaml:"api_key,omitempty"`
	// Letters identifies the wordings of the follow-up letters that the person
	// read and approved; another wording is never sent by itself.
	Letters []string `yaml:"letters,omitempty"`
	// Allow lists the details a company that asks may be given, besides the
	// ones every letter carries.
	Allow []string `yaml:"allow,omitempty"`
	// MonthlyLimit is the most to spend in a calendar month, in US dollars;
	// 0 means DefaultAIMonthlyLimit.
	MonthlyLimit float64 `yaml:"monthly_limit,omitempty"`
	// NoDailyEmail turns off the note to yourself about what is waiting.
	NoDailyEmail bool `yaml:"no_daily_email,omitempty"`
	// DailyTo is where that note goes; empty means the profile's own address.
	DailyTo string `yaml:"daily_to,omitempty"`
}

// Active reports whether replies go to Claude.
func (a AIReplies) Active() bool { return a.On && a.APIKey != "" }

// Limit is the monthly limit in effect.
func (a AIReplies) Limit() float64 {
	if a.MonthlyLimit <= 0 {
		return DefaultAIMonthlyLimit
	}
	return a.MonthlyLimit
}
