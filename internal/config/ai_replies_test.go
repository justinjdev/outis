// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package config

import (
	"os"
	"strings"
	"testing"
)

func TestAIKeyIsStoredLikeAPassword(t *testing.T) {
	withMachineID(t, "machine-one")
	p := writeCfg(t, secretCfg)
	cfg, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	cfg.AIReplies = AIReplies{On: true, APIKey: "sk-made-up"}
	if err := Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "sk-made-up") {
		t.Error("the key is readable in config.yaml")
	}
	got, err := Load(p)
	if err != nil || got.AIReplies.APIKey != "sk-made-up" || !got.AIReplies.Active() {
		t.Errorf("after a reload: %+v %v", got.AIReplies, err)
	}
}

func TestAIRepliesDefaults(t *testing.T) {
	if (AIReplies{On: true}).Active() || (AIReplies{APIKey: "k"}).Active() {
		t.Error("active without both a key and the switch")
	}
	if got := (AIReplies{}).Limit(); got != 10 {
		t.Errorf("limit = %v, want 10", got)
	}
	if got := (AIReplies{MonthlyLimit: 3}).Limit(); got != 3 {
		t.Errorf("limit = %v, want 3", got)
	}
}
