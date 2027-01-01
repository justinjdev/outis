// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package config

import (
	"slices"
	"strings"
	"testing"
)

func law(t *testing.T, id string) StateLaw {
	t.Helper()
	l, ok := LookupStateLaw(id)
	if !ok {
		t.Fatalf("no law %s", id)
	}
	return l
}

func TestStateLawWording(t *testing.T) {
	if tn, tx := law(t, "us-tn"), law(t, "tdpsa"); tn.Data() != "personal information" || tx.Data() != "personal data" {
		t.Errorf("%q, %q", tn.Data(), tx.Data())
	}
	va := law(t, "us-va")
	if va.Subject() != "Virginia Consumer Data Protection Act Request - Deletion and Opt-Out of Sale" {
		t.Error(va.Subject())
	}
	if want := "Virginia Consumer Data Protection Act, § 59.1-577(A)(3) (Right to Delete). The company must respond within 45 days, extendable once by 45 days with notice (§ 59.1-577(B)(1))."; va.Basis() != want {
		t.Error(va.Basis())
	}
	if got := law(t, "us-ut").Basis(); !strings.Contains(got, "covers data the person provided") {
		t.Error(got)
	}
	i := slices.IndexFunc(StateLaws, func(l StateLaw) bool { return l.Delete == "" })
	if i < 0 {
		t.Fatal("no law without a right to deletion")
	}
	if nv := StateLaws[i]; !strings.HasSuffix(nv.Subject(), "Do Not Sell My Information") || !strings.Contains(nv.Basis(), "no right to deletion") {
		t.Errorf("%q, %q", nv.Subject(), nv.Basis())
	}
}

func TestInTexas(t *testing.T) {
	for _, c := range []struct {
		p    Profile
		want bool
	}{
		{Profile{State: "TX"}, true}, {Profile{State: " texas ", Country: "US"}, true},
		{Profile{State: "Virginia"}, false}, {Profile{State: "TX", Country: "DE"}, false}, {Profile{}, false},
	} {
		if c.p.InTexas() != c.want {
			t.Errorf("%+v: %v", c.p, !c.want)
		}
	}
}

func TestScheduleApprovals(t *testing.T) {
	s := Schedule{AllBrokers: []string{"Ann", "bob"}}
	before := s.AllBrokers
	if !s.Sends() || !s.SendsFor("bob") || s.SendsFor("eve") || !(Schedule{SendRequests: true}).SendsFor("eve") {
		t.Error("who runs write for")
	}
	s.Forget("ann")
	if !slices.Equal(s.AllBrokers, []string{"bob"}) || !slices.Equal(before, []string{"Ann", "bob"}) {
		t.Errorf("left %v, and the old list is %v", s.AllBrokers, before)
	}
}

func TestAutoDailyLimit(t *testing.T) {
	for _, c := range []struct{ runs, all, want int }{
		{0, 0, min(DefaultAutoDailyLimit, DefaultDailySendLimit)}, {20, 100, 20}, {200, 100, 100}, {0, 10, 10}, {-1, 1000, DefaultAutoDailyLimit},
	} {
		cfg := &Config{}
		cfg.Schedule.DailyLimit, cfg.Options.DailySendLimit = c.runs, c.all
		if got := cfg.AutoDailyLimit(); got != c.want {
			t.Errorf("%+v: %d", c, got)
		}
	}
}

func TestSearchFields(t *testing.T) {
	f := Profile{FirstName: "Test", LastName: "Person", City: "Austin", State: "TX", Country: "US", Email: "test@example.com"}.SearchFields()
	if f.First != "Test" || f.Last != "Person" || f.City != "Austin" || f.State != "TX" || f.Country != "US" {
		t.Errorf("%+v", f)
	}
}
