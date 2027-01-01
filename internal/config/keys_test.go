// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package config

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// yamlLeaves lists the dotted yaml path of every setting in Config. A slice of
// structs (profiles) counts as one leaf.
func yamlLeaves(t reflect.Type, prefix string, out *[]string) {
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("yaml"), ",")
		if name == "" || name == "-" {
			continue
		}
		path := prefix + name
		if f.Type.Kind() == reflect.Struct {
			yamlLeaves(f.Type, path+".", out)
			continue
		}
		*out = append(*out, path)
	}
}

// A config.yaml key that is neither in Keys nor on
// the exempt list fails here, so new settings can't ship from one surface only.
func TestEveryConfigKeyIsRegisteredOrExempt(t *testing.T) {
	var leaves []string
	yamlLeaves(reflect.TypeOf(Config{}), "", &leaves)
	known := map[string]bool{}
	for _, k := range Keys {
		if known[k.Name] {
			t.Errorf("key %s is registered twice", k.Name)
		}
		known[k.Name] = true
	}
	for _, e := range exemptKeys {
		if known[e] {
			t.Errorf("%s is both registered and exempt", e)
		}
		known[e] = true
	}
	for _, l := range leaves {
		if !known[l] {
			t.Errorf("config.yaml key %s is not in Keys or exemptKeys (keys.go): add it so Settings can edit it, or exempt it with a reason", l)
		}
	}
	for name := range known {
		if !slices.Contains(leaves, name) {
			t.Errorf("%s is registered or exempt but is not a config.yaml key", name)
		}
	}
}

func TestKeysSetAndGet(t *testing.T) {
	own := filepath.Join(t.TempDir(), "brokers.yaml")
	if err := os.WriteFile(own, []byte("brokers: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fingerprint := strings.Repeat("0a", 32)
	samples := map[string][2]string{ // key: value to set, value read back
		"options.template":            {"ccpa", "ccpa"},
		"options.custom_template":     {"Subject: x\r\n\r\nHi {{.FullName}}", "Subject: x\n\nHi {{.FullName}}"},
		"options.send_mode":           {"Manual", "manual"},
		"options.dry_run":             {"yes", "true"},
		"options.rate_limit_ms":       {"1500", "1500"},
		"options.daily_send_limit":    {"100", "100"},
		"options.resend_after_days":   {"90", "90"},
		"options.broker_list":         {"verified", "verified"},
		"options.broker_file":         {own, own},
		"options.regions":             {"EU, global", "eu,global"},
		"options.excluded_brokers":    {"Acme, Foo Bar", "Acme,Foo Bar"},
		"options.excluded_categories": {" Requires-ID,, foo", "requires-id,foo"},
		"schedule.enabled":            {"on", "true"},
		"schedule.interval_hours":     {"12", "12"},
		"schedule.send_requests":      {"on", "true"},
		"email.from":                  {"me@example.org", "me@example.org"},
		"email.smtp.host":             {"smtp.example.org", "smtp.example.org"},
		"email.smtp.port":             {"587", "587"},
		"email.smtp.username":         {"me", "me"},
		"email.smtp.use_tls":          {"false", "false"},
		"inbox.enabled":               {"true", "true"},
		"inbox.provider":              {"gmail", "gmail"},
		"inbox.server":                {"imap.example.org", "imap.example.org"},
		"inbox.port":                  {"993", "993"},
		"inbox.email":                 {"me@example.org", "me@example.org"},
		"inbox.folder":                {"Brokers", "Brokers"},
		"inbox.auto_archive":          {"true", "true"},
		"inbox.archive_folder":        {"Done", "Done"},
		"inbox.auth_server_id":        {"mx.example.org", "mx.example.org"},
		"inbox.account_replies":       {"Label", "label"},
		"options.no_local_law":        {"true", "true"},
		"options.full_details":        {"true", "true"},
		"schedule.daily_limit":        {"80", "80"},
		"options.minimal_details":     {"true", "true"},
		"options.followup":            {"true", "true"},
		"options.ai_providers":        {"true", "true"},
		"options.no_update_check":     {"true", "true"},
		"options.english_copy":        {"Complaint, removal", "removal,complaint"},
		"social.enabled":              {"no", "false"},
		"social.categories":           {"Dating, shopping", "dating,shopping"},
		"social.email":                {"on", "true"},
		"options.form_reply_approved": {fingerprint, fingerprint},
		"ai_replies.on":               {"on", "true"},
		"ai_replies.letters":          {fingerprint, fingerprint},
		"ai_replies.allow":            {"Phone, other_emails", "phone,other_emails"},
		"ai_replies.monthly_limit":    {"12.50", "12.5"},
		"ai_replies.no_daily_email":   {"yes", "true"},
	}
	cfg := &Config{Inbox: InboxConfig{Email: "me@example.org", Server: "imap.example.org"}, AIReplies: AIReplies{APIKey: "made-up"}}
	for _, k := range Keys {
		s, ok := samples[k.Name]
		if !ok {
			t.Errorf("no sample value for %s: add one to TestKeysSetAndGet", k.Name)
			continue
		}
		if err := k.Set(cfg, s[0]); err != nil {
			t.Errorf("%s: Set(%q): %v", k.Name, s[0], err)
			continue
		}
		if got := k.Get(cfg); got != s[1] {
			t.Errorf("%s: Get = %q, want %q", k.Name, got, s[1])
		}
	}
}

func TestKeysRejectBadValues(t *testing.T) {
	cfg := &Config{}
	for name, bad := range map[string]string{
		"options.template":          "nope",
		"options.send_mode":         "fax",
		"options.broker_list":       "all",
		"options.rate_limit_ms":     "-1",
		"options.daily_send_limit":  "0",
		"options.resend_after_days": "-1",
		"options.regions":           "mars",
		"options.english_copy":      "removal, letters",
		"options.broker_file":       "/no/such/file.yaml",
		"email.from":                "not an address",
		"inbox.provider":            "nosuchprovider",
		"inbox.folder":              "INBOX\r\nA1 DELETE",
		"email.smtp.port":           "http",
		// a letter's name is not an approval of its wording
		"options.form_reply_approved": "yes",
		"ai_replies.letters":          "appeal",
		"ai_replies.allow":            "date_of_birth",
		"ai_replies.monthly_limit":    "NaN",
	} {
		k, _ := LookupKey(name)
		if err := k.Set(cfg, bad); err == nil {
			t.Errorf("%s accepted %q", name, bad)
		}
	}
	limit, _ := LookupKey("ai_replies.monthly_limit")
	for _, bad := range []string{"-1", "0.5", "1001", "Inf", "ten"} {
		if err := limit.Set(cfg, bad); err == nil {
			t.Errorf("monthly limit accepted %q", bad)
		}
	}
	ai, _ := LookupKey("ai_replies.on")
	if err := ai.Set(cfg, "true"); err == nil || cfg.AIReplies.On {
		t.Errorf("AI replies on without a key: err=%v on=%v", err, cfg.AIReplies.On)
	}
	if err := limit.Set(cfg, "0"); err != nil {
		t.Errorf("0 is the default: %v", err)
	}
	// custom needs text; inbox needs an account first; failures leave the config alone
	tpl, _ := LookupKey("options.template")
	if err := tpl.Set(cfg, "custom"); err == nil || cfg.Options.Template != "" {
		t.Errorf("custom without text: err=%v template=%q", err, cfg.Options.Template)
	}
	on, _ := LookupKey("inbox.enabled")
	if err := on.Set(cfg, "true"); err == nil || cfg.Inbox.Enabled {
		t.Errorf("enabling an empty inbox: err=%v enabled=%v", err, cfg.Inbox.Enabled)
	}
}

func TestIntKeysHaveAnUpperBound(t *testing.T) {
	for name, most := range map[string]int{
		"options.rate_limit_ms":     3600000,
		"options.daily_send_limit":  10000,
		"options.resend_after_days": 3650,
		"schedule.interval_hours":   24,
		"schedule.daily_limit":      10000,
		"email.smtp.port":           65535,
		"inbox.port":                65535,
	} {
		k, _ := LookupKey(name)
		cfg := &Config{}
		if err := k.Set(cfg, strconv.Itoa(most)); err != nil {
			t.Errorf("%s refused %d: %v", name, most, err)
		}
		if err := k.Set(cfg, strconv.Itoa(most+1)); err == nil || k.Get(cfg) != strconv.Itoa(most) {
			t.Errorf("%s accepted %d", name, most+1)
		}
	}
	for _, k := range Keys {
		if k.Type == KeyInt && k.Set(&Config{}, "9300000000000") == nil {
			t.Errorf("%s has no upper bound", k.Name)
		}
	}
}

// The bounds are for changes; a file that already has such a value still opens.
func TestLoadKeepsOutOfRangeNumbers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("options:\n  rate_limit_ms: 9300000000000\n  resend_after_days: 200000\n  daily_send_limit: 99999\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil || c.Options.RateLimitMs != 9300000000000 || c.Options.ResendAfterDays != 200000 || c.Options.DailySendLimit != 99999 {
		t.Errorf("loaded %+v, %v", c, err)
	}
}

func TestFingerprintsAreStoredLowerCase(t *testing.T) {
	upper, cfg := strings.Repeat("0A", 32), &Config{}
	for _, name := range []string{"options.form_reply_approved", "ai_replies.letters"} {
		k, _ := LookupKey(name)
		if err := k.Set(cfg, upper); err != nil || k.Get(cfg) != strings.ToLower(upper) {
			t.Errorf("%s = %q, %v", name, k.Get(cfg), err)
		}
	}
}

func TestDefaultGate(t *testing.T) {
	var nilCfg *Config
	on := &Config{Options: Options{AIProviders: true}}
	for _, tc := range []struct {
		name      string
		c         *Config
		cats, ids []string
		want      string
	}{
		{"no config", nilCfg, nil, nil, "ai-provider,device-id-only"},
		{"other category", &Config{}, []string{"marketing"}, nil, "ai-provider,device-id-only"},
		{"asked for ai", &Config{}, []string{"People-Search", "AI-Provider"}, nil, "device-id-only"},
		{"asked for device ids", &Config{}, []string{"Device-ID-Only"}, nil, "ai-provider"},
		{"explicit id", &Config{}, nil, []string{"openai"}, ""},
		{"opted in to ai", on, nil, nil, "device-id-only"},
	} {
		if got := strings.Join(tc.c.DefaultGate(tc.cats, tc.ids), ","); got != tc.want {
			t.Errorf("%s: gate = %q, want %q", tc.name, got, tc.want)
		}
	}
	excl := &Config{Options: Options{ExcludedCategories: []string{"requires-id"}}}
	if got := strings.Join(excl.SkippedCategories(nil, nil), ","); got != "requires-id,ai-provider,device-id-only" {
		t.Errorf("SkippedCategories = %q", got)
	}
}

func TestSkippedCategoriesNilConfig(t *testing.T) {
	var c *Config
	if got := c.SkippedCategories(nil, nil); strings.Join(got, ",") != "ai-provider,device-id-only" {
		t.Errorf("nil config skips %v, want just the default gate", got)
	}
}
