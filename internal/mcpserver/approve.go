// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package mcpserver

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/justinjdev/outis/internal/actions"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/history"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// approvalTTL is how long a question waits, in the box and on the page.
const approvalTTL = 15 * time.Minute

// maxPendingApprovals caps the requests of one kind an agent can leave waiting
// for one profile, so it can't flood the page or block the other kinds.
const maxPendingApprovals = 10

const (
	askRest      = 5 * time.Minute // after a no, before a box may ask the same again
	maxPrompts   = 6               // boxes and opened pages without a yes, per promptWindow
	promptWindow = 10 * time.Minute
)

// openBox is a question that was put to the client. Its key is random and goes
// only to the client program, as RequestState. The stored row's ID is never
// used for that, nor shown to the agent.
type openBox struct {
	planID, digest, kind string
	expires              time.Time
}

// boxCall is what the client program sent along with a tool call. All of it is
// untrusted.
type boxCall struct {
	canShow  bool
	answered bool
	state    string
	answer   mcp.InputResponse
}

func boxCallOf(req *mcp.CallToolRequest) boxCall {
	c := boxCall{canShow: canShowBox(req.ClientCapabilities())}
	if req.Params != nil {
		c.state, c.answer = req.Params.RequestState, req.Params.InputResponses[boxKey]
		c.answered = c.state != "" || len(req.Params.InputResponses) > 0
	}
	return c
}

// refusal says why a tool did not act. begin_batch and retry_action return it
// as an error, the newer tools as a result.
type refusal struct {
	waiting, declined bool
	where, url, note  string
}

func (r *refusal) Error() string { return r.note }

func (r *refusal) result() map[string]any {
	out := map[string]any{"waiting": r.waiting, "note": r.note}
	if r.where != "" {
		out["where"] = r.where
	}
	if r.url != "" {
		out["url"] = r.url
	}
	if r.declined {
		out["declined"] = true
	}
	return out
}

// registerAsk adds a tool that acts only after a person said yes to exactly
// what plan worked out. plan runs on every call, twice or more per approval,
// so it must change nothing. Only the function it returns may act, and only
// with what plan worked out and put in the ask: loading settings, a letter or an
// address again there could pick up something the person never saw.
func registerAsk[I any](s *Service, name, description string, external bool, plan func(context.Context, I) (ask, func(context.Context) (map[string]any, error), error)) {
	s.askTools = append(s.askTools, name)
	out := outputSchema(name, outputTypes[name])
	addWaiting(out)
	addTool(s, name, description, out, false, external, func(ctx context.Context, req *mcp.CallToolRequest, in I) (*mcp.CallToolResult, map[string]any, error) {
		res, result, err := approveAndRun(ctx, s, name, in, in, boxCallOf(req), plan)
		if r, ok := errors.AsType[*refusal](err); ok {
			return nil, r.result(), nil
		}
		return res, result, err
	})
}

// registerAskOrFail is registerAsk for the two tools whose clients expect an
// error while there is no approval. covered is the part of the arguments the
// approval binds.
func registerAskOrFail[I any](s *Service, name, description string, covered func(I) any, plan func(context.Context, I) (ask, func(context.Context) (map[string]any, error), error)) {
	s.askTools = append(s.askTools, name)
	addTool(s, name, description, outputSchema(name, outputTypes[name]), false, false, func(ctx context.Context, req *mcp.CallToolRequest, in I) (*mcp.CallToolResult, map[string]any, error) {
		return approveAndRun(ctx, s, name, in, covered(in), boxCallOf(req), plan)
	})
}

// addWaiting lets a tool's result also be a waiting or declined one. The
// schema can't say "either", so no field is required.
func addWaiting(sc *jsonschema.Schema) {
	if sc.Properties == nil {
		sc.Properties = map[string]*jsonschema.Schema{}
	}
	for name, p := range map[string]*jsonschema.Schema{
		"waiting":  {Type: "boolean", Description: "True when nothing was done yet because the user has not approved it"},
		"where":    {Type: "string", Description: "Where the user can answer", Enum: []any{"box", "page"}},
		"url":      {Type: "string", Description: "The page where the user can answer"},
		"declined": {Type: "boolean", Description: "True when the user said no"},
		"note":     {Type: "string"},
	} {
		if sc.Properties[name] == nil {
			sc.Properties[name] = p
		}
	}
	sc.Required = nil
}

// askDigest binds an approval to the profile, the tool, its arguments and the
// whole ask, State included.
func askDigest(profileID, tool string, args any, a ask) (string, error) {
	v := struct {
		Profile, Tool string
		Args          any
		Ask           ask
		Page          map[string]any
	}{profileID, tool, args, a, a.page}
	if _, err := json.Marshal(v); err != nil {
		return "", fmt.Errorf("outis cannot store this request, so it cannot ask for approval: %w", err)
	}
	return digest(v), nil
}

// approveAndRun is the only way from an ask to its action. A *refusal error
// means nothing was done.
func approveAndRun[I any](ctx context.Context, s *Service, tool string, in I, covered any, call boxCall, plan func(context.Context, I) (ask, func(context.Context) (map[string]any, error), error)) (*mcp.CallToolResult, map[string]any, error) {
	var box openBox
	answer := boxClosed
	if call.answered {
		var ok bool
		if box, ok = s.takeBox(call.state); !ok {
			return nil, nil, askAgain(call, tool, "That answer does not belong to an open question.")
		}
		// a no counts first, whatever has changed or fails since
		if answer = readAnswer(box.kind, call.answer); answer == boxNo {
			if err := s.store.DeclineBatch(box.planID); err != nil && !errors.Is(err, history.ErrNoPendingApproval) {
				return nil, nil, err
			}
			return nil, nil, &refusal{declined: true, note: fmt.Sprintf("The user chose %q. Nothing was done. Do not ask again unless the user wants you to.", history.AskKinds[box.kind].No)}
		}
	}

	profileID, err := s.askProfile()
	if err != nil {
		return nil, nil, err
	}
	a, act, err := plan(ctx, in)
	if err != nil {
		// the yes is for what the box showed, so like one on the page it waits
		// until the send that is in the way is over
		if r, ok := errors.AsType[actions.Refusal](err); ok && r.Kind == actions.Busy && answer == boxYes {
			if e := s.store.ApproveBatch(box.planID, "box:"+s.client); e != nil && !errors.Is(e, history.ErrNoPendingApproval) {
				return nil, nil, e
			}
		}
		return nil, nil, err
	}
	if err := a.check(); err != nil {
		return nil, nil, err
	}
	want, err := askDigest(profileID, tool, covered, a)
	if err != nil {
		return nil, nil, err
	}

	if call.answered && box.digest != want {
		if answer == boxYes { // a yes to something that is no longer so
			if err := s.store.WithdrawApproval(box.planID); err != nil {
				return nil, nil, err
			}
		}
		return nil, nil, askAgain(call, tool, "What the user saw has changed since.")
	}
	if answer == boxYes {
		// it may have been approved on the page meanwhile, which ApprovedFor finds
		if err := s.store.ApproveBatch(box.planID, "box:"+s.client); err != nil && !errors.Is(err, history.ErrNoPendingApproval) {
			return nil, nil, err
		}
	}

	planID, err := s.store.ApprovedFor(profileID, want)
	if err == nil {
		err = s.store.ConsumeBatchApproval(profileID, planID, want)
	}
	if err == nil {
		s.prompts = nil // the person is answering, so they can be asked more
		out, err := act(ctx)
		return nil, out, err
	}
	if !errors.Is(err, history.ErrNoPendingApproval) {
		return nil, nil, err
	}
	if answer == boxYes { // ask at most once per call
		return nil, nil, askAgain(call, tool, "The question is no longer open.")
	}
	if call.answered {
		return nil, nil, s.onPage(tool, "The user closed the box without answering.", box.planID, box.expires)
	}

	declined, err := s.store.DeclinedSince(profileID, want, time.Now().Add(-askRest))
	if err != nil {
		return nil, nil, err
	}
	row, err := s.pendingRow(profileID, want, a)
	if err != nil {
		return nil, nil, err
	}
	if declined {
		return nil, nil, &refusal{waiting: true, declined: true, where: "page", note: fmt.Sprintf("The user said no to exactly this a few minutes ago, so they were not asked again. Nothing was done. Only if they say they changed their mind: they can approve it on the Automation page in Outis, and then you call %s again with the same arguments.", tool)}
	}
	message, exact := boxMessage(profileID, a)
	if !call.canShow || !exact || !fitsBox(message, claudeCodeLimits) {
		return nil, nil, s.onPage(tool, "This needs the user's approval, which has to happen in Outis.", row.PlanID, row.ExpiresAt)
	}
	if !s.mayPrompt() {
		return nil, nil, s.onPage(tool, "The user was asked several times in the last minutes, so no box was shown.", row.PlanID, row.ExpiresAt)
	}
	return &mcp.CallToolResult{
		InputRequests: mcp.InputRequestMap{boxKey: boxQuestion(message, a.Kind)},
		RequestState:  s.openBox(openBox{planID: row.PlanID, digest: want, kind: a.Kind, expires: row.ExpiresAt}),
	}, nil, nil
}

// mayPrompt limits how often a box or a page is put in front of the person
// without a yes in between. Past it a request only waits on the page.
func (s *Service) mayPrompt() bool {
	s.prompts = slices.DeleteFunc(s.prompts, func(t time.Time) bool { return time.Since(t) > promptWindow })
	if len(s.prompts) >= maxPrompts {
		return false
	}
	s.prompts = append(s.prompts, time.Now())
	return true
}

// approvalPage is where a waiting request was shown. It is opened once per
// request, however often the tool is called.
type approvalPage struct {
	url     string
	opened  bool
	expires time.Time
}

// onPage leaves a request on the Automation page and tells the assistant to
// send the user there.
func (s *Service) onPage(tool, why, planID string, expires time.Time) *refusal {
	page, seen := s.approvalPages[planID]
	if !seen && s.opts.OpenPage != nil && s.mayPrompt() {
		for id, old := range s.approvalPages {
			if time.Now().After(old.expires) {
				delete(s.approvalPages, id)
			}
		}
		// without a page to open the user can still go there
		if url, opened, err := s.opts.OpenPage("approvals"); err == nil {
			page = approvalPage{url: url, opened: opened, expires: expires}
			s.approvalPages[planID] = page
		}
	}
	where := "Ask the user to open the Automation page in Outis"
	switch {
	case s.demo != nil:
		where = s.demo.review() + " and go to Automation. Ask them to read it there"
	case page.opened:
		where = "The Automation page in Outis was opened for the user: " + page.url + " Ask them to read it there"
	case page.url != "":
		where = "Give the user this link to the Automation page in Outis: " + page.url + " Ask them to read it there"
	}
	return &refusal{waiting: true, where: "page", url: page.url, note: fmt.Sprintf("%s Nothing was done. %s and answer within 15 minutes. Once they approved it, call %s again with the same arguments.", why, where, tool)}
}

func askAgain(call boxCall, tool, why string) *refusal {
	where := "page"
	if call.canShow {
		where = "box"
	}
	return &refusal{waiting: true, where: where, note: fmt.Sprintf("%s Nothing was done. Call %s again so Outis can ask the user.", why, tool)}
}

// askProfile is the profile an approval belongs to. Before setup there is no
// config, and the first profile still needs a yes.
func (s *Service) askProfile() (string, error) {
	cfg, err := config.LoadWithoutPasswords(s.opts.ConfigPath)
	if errors.Is(err, fs.ErrNotExist) {
		if s.opts.ProfileID != "" {
			return s.opts.ProfileID, nil
		}
		return config.DefaultProfileID, nil
	}
	if err != nil {
		return "", err
	}
	p, err := cfg.GetProfile(s.opts.ProfileID)
	return p.ID, err
}

func (s *Service) openBox(b openBox) string {
	for k, old := range s.boxes {
		if time.Now().After(old.expires) {
			delete(s.boxes, k)
		}
	}
	state := rand.Text()
	s.boxes[state] = b
	return state
}

// takeBox uses up a question's key, so an answer counts once.
func (s *Service) takeBox(state string) (openBox, bool) {
	b, ok := s.boxes[state]
	delete(s.boxes, state)
	return b, ok && time.Now().Before(b.expires)
}

// pendingRow returns the request already waiting for this exact ask, or stores one.
func (s *Service) pendingRow(profileID, want string, a ask) (history.BatchApproval, error) {
	pending, err := s.store.PendingBatchApprovals()
	if err != nil {
		return history.BatchApproval{}, err
	}
	var same []history.BatchApproval // oldest first
	for _, p := range pending {
		if p.ProfileID != profileID {
			continue
		}
		if p.Digest == want {
			return p, nil
		}
		if askKindOf(p) == a.Kind {
			same = append(same, p)
		}
	}
	for ; len(same) >= maxPendingApprovals; same = same[1:] {
		if a.Kind != "batch" {
			return history.BatchApproval{}, fmt.Errorf("%d approvals like this are already waiting for this profile; ask the user to answer them on the Automation page in Outis or wait 15 minutes for them to expire", len(same))
		}
		// every prepare_batch stores one, most of them never used: the oldest gives way
		if err := s.store.WithdrawApproval(same[0].PlanID); err != nil {
			return history.BatchApproval{}, err
		}
		maps.DeleteFunc(s.plans, func(_ string, p *batchPlan) bool { return p.askDigest == same[0].Digest })
	}
	preview, err := askPreview(profileID, a)
	if err != nil {
		return history.BatchApproval{}, err
	}
	row := history.BatchApproval{PlanID: rand.Text(), ProfileID: profileID, Digest: want, Preview: preview, ExpiresAt: time.Now().Add(approvalTTL)}
	return row, s.store.CreateBatchApproval(row)
}

func askKindOf(row history.BatchApproval) string {
	var p struct{ Ask struct{ Kind string } }
	_ = json.Unmarshal([]byte(row.Preview), &p) // a row that can't be read is of no kind
	return p.Ask.Kind
}

// askPreview is what the Automation page reads. It refuses to offer Approve for
// a key it doesn't know, so a new one needs a change in internal/web.
func askPreview(profileID string, a ask) (string, error) {
	preview := map[string]any{}
	maps.Copy(preview, a.page)
	shown, hidden := a.shown()
	preview["profile_id"], preview["ask"], preview["hidden"] = profileID, shown, hidden
	b, err := json.Marshal(preview)
	return string(b), err
}
