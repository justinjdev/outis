// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package mcpserver

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

type planFunc[I any] = func(context.Context, I) (ask, func(context.Context) (map[string]any, error), error)

// checkArgumentsShown fails unless the person can see what each argument does.
// changed holds, per argument, the same call with only that one different: what
// the person reads must differ too. unseen names the arguments that are not
// shown, with the reason that is safe. Every tool behind registerAsk needs this
// in its samples' shown.
func checkArgumentsShown[I any](t *testing.T, plan planFunc[I], base I, changed map[string]I, unseen map[string]string) {
	t.Helper()
	read := func(in I) string {
		t.Helper()
		a, _, err := plan(context.Background(), in)
		if err != nil {
			t.Fatalf("plan(%+v): %v", in, err)
		}
		if err := a.check(); err != nil {
			t.Fatalf("plan(%+v): %v", in, err)
		}
		// without page, which the box doesn't show
		shown, _ := a.shown()
		b, err := json.Marshal(shown)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	before := read(base)
	typ := reflect.TypeFor[I]()
	for i := range typ.NumField() {
		name, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
		if unseen[name] != "" {
			continue
		}
		in, ok := changed[name]
		if !ok {
			t.Errorf("no changed call for argument %s, and no reason why it is not shown", name)
			continue
		}
		for j := range typ.NumField() {
			same := reflect.DeepEqual(reflect.ValueOf(base).Field(j).Interface(), reflect.ValueOf(in).Field(j).Interface())
			if same == (i == j) {
				t.Errorf("the changed call for %s must differ in that argument alone", name)
			}
		}
		if read(in) == before {
			t.Errorf("argument %s changes the action, but not what the person reads", name)
		}
	}
}

// firstSamples covers the tools that came before the areas.
var firstSamples = toolSamples{shown: map[string]func(*testing.T){
	"begin_batch": func(t *testing.T) {
		s := testService(t)
		prepare := func(broker string) beginInput {
			out, err := s.prepare(context.Background(), prepareInput{BrokerIDs: []string{broker}})
			if err != nil {
				t.Fatal(err)
			}
			return beginInput{out["batch_id"].(string)}
		}
		checkArgumentsShown(t, s.planBegin, prepare("one"), map[string]beginInput{"batch_id": prepare("two")}, nil)
	},
	"retry_action": func(t *testing.T) {
		s := testService(t)
		id := beginTestBatch(t, s, prepareInput{BrokerIDs: []string{"one", "two"}, TaskIDs: []string{"broker:one"}})
		for _, scope := range []string{"send:one", "send:two"} {
			if err := s.store.ClaimAutomationAction("alice", scope, scope); err != nil {
				t.Fatal(err)
			}
		}
		base := retryInput{BatchID: id, BrokerID: "one", ActionKey: "send:one", Reason: "You looked and it is not there."}
		reason := base
		reason.Reason = "Another reason that is long enough."
		checkArgumentsShown(t, s.planRetry, base, map[string]retryInput{"reason": reason}, map[string]string{
			"batch_id":    "only the one active batch is accepted",
			"task_id":     "exclusive with broker_id; the company and its page are shown",
			"broker_id":   "changes together with action_key, checked below",
			"action_key":  "an attempt belongs to one company, checked below",
			"approval_id": "ignored",
		})
		other := base
		other.BrokerID, other.ActionKey = "two", "send:two"
		a, _, err := s.planRetry(context.Background(), base)
		if err != nil {
			t.Fatal(err)
		}
		b, _, err := s.planRetry(context.Background(), other)
		if err != nil || a.Companies[0] == b.Companies[0] {
			t.Errorf("another company reads the same: %v, %v, %v", a.Companies, b.Companies, err)
		}
	},
}}

func TestEveryAskingToolShowsItsArguments(t *testing.T) {
	shown := map[string]func(*testing.T){}
	for _, a := range allSamples() {
		for name, check := range a.shown {
			shown[name] = check
		}
	}
	tools := testService(t).askTools
	if len(tools) < 2 {
		t.Fatalf("asking tools: %v", tools)
	}
	for _, name := range tools {
		if shown[name] == nil {
			t.Errorf("%s asks for approval but has no checkArgumentsShown in its samples' shown", name)
			continue
		}
		t.Run(name, shown[name])
	}
}
