// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package config_test

import (
	"slices"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/aireply"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/formreply"
	"github.com/justinjdev/outis/internal/history"
)

// config can't import these packages, so its copies of what they know are
// checked here.
func TestPolicyKnowsTheRealDefaults(t *testing.T) {
	if config.DefaultResendAfterDays*24*time.Hour != history.ConfirmedRecheck {
		t.Errorf("DefaultResendAfterDays = %d, history waits %v", config.DefaultResendAfterDays, history.ConfirmedRecheck)
	}
	var ids []string
	for _, c := range aireply.Choices() {
		ids = append(ids, c.ID)
	}
	if !slices.Equal(ids, config.AIReplyDetails) {
		t.Errorf("AIReplyDetails = %q, Settings offers %q", config.AIReplyDetails, ids)
	}
}

func TestApprovalKeysTakeTheRealFingerprints(t *testing.T) {
	c := &config.Config{}
	set := func(name, v string) {
		t.Helper()
		k, ok := config.LookupKey(name)
		if !ok {
			t.Fatalf("no key %s", name)
		}
		if err := k.Set(c, v); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	set("options.form_reply_approved", formreply.Digest())
	set("ai_replies.letters", aireply.Digest(aireply.LetterAppeal))
	if !formreply.Approved(c) || !aireply.Approved(c, aireply.LetterAppeal) || aireply.Approved(c, aireply.LetterOverdue) {
		t.Errorf("approvals not stored as given: %+v %+v", c.Options, c.AIReplies)
	}
	set("options.form_reply_approved", "")
	if formreply.Approved(c) {
		t.Error("blank must take the approval back")
	}
}
