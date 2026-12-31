// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package bounces

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/history"
)

func TestSentLookupSearchesEveryProfile(t *testing.T) {
	store, err := history.NewStore(filepath.Join(t.TempDir(), "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	if err := store.Add(&history.Record{ProfileID: "second", BrokerID: "acme", BrokerName: "Acme", Email: "privacy@acme.example",
		Template: "gdpr", Status: history.StatusSent, SentAt: time.Now(), MessageID: "<mine-1@outis.example>"}); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{Profiles: []config.NamedProfile{{ID: "first"}, {ID: "second"}}}
	lookup := SentLookup(cfg, store)
	for _, tc := range []struct {
		name, broker string
		ids          []string
		want         bool
	}{
		{"found in the second profile", "acme", []string{"mine-1@outis.example"}, true},
		{"wrong broker", "globex", []string{"mine-1@outis.example"}, false},
		{"unknown id", "acme", []string{"other@x"}, false},
		{"no ids", "acme", nil, false},
	} {
		if got := lookup(tc.broker, tc.ids); got != tc.want {
			t.Errorf("%s: got %v", tc.name, got)
		}
	}
	if SentLookup(&config.Config{}, store)("acme", []string{"mine-1@outis.example"}) {
		t.Error("a config with no profiles must find nothing")
	}
}
