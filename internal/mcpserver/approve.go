// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package mcpserver

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/justinjdev/outis/internal/config"
	"github.com/justinjdev/outis/internal/history"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// approvalTTL is how long a question waits, in the box and on the page.
const approvalTTL = 15 * time.Minute

// maxPendingApprovals caps the requests an agent can leave waiting for one
// profile, so it can't flood the approval queue.
const maxPendingApprovals = 10

// openBox is a question that was put to the client. Its key is random and goes
// only to the client program, as RequestState. The stored row's ID is never
// used for that, nor shown to the agent.
type openBox struct {
	planID, profileID, digest, kind string
	expires                         time.Time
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
// so it must change nothing. Only the function it returns may act.
func registerAsk[I any](s *Service, name, description string, external bool, plan func(context.Context, I) (ask, func(context.Context) (map[string]any, error), error)) {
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
func askDigest(profileID, tool string, args any, a ask) string {
	return digest(struct {
		Profile, Tool string
		Args          any
		Ask           ask
		Page          map[string]any
	}{profileID, tool, args, a, a.page})
}

// approveAndRun is the only way from an ask to its action. A *refusal error
// means nothing was done.
func approveAndRun[I any](ctx context.Context, s *Service, tool string, in I, covered any, call boxCall, plan func(context.Context, I) (ask, func(context.Context) (map[string]any, error), error)) (*mcp.CallToolResult, map[string]any, error) {
	profileID, err := s.askProfile()
	if err != nil {
		return nil, nil, err
	}
	a, act, err := plan(ctx, in)
	if err != nil {
		return nil, nil, err
	}
	if _, ok := askWords[a.Kind]; !ok || a.Title == "" {
		return nil, nil, fmt.Errorf("outis cannot explain this request, so it cannot ask for approval")
	}
	if a.hidesText() {
		return nil, nil, fmt.Errorf("the text holds characters that can't be seen, so the user could not check it; nothing was done. Write it again in plain text")
	}
	want := askDigest(profileID, tool, covered, a)

	var box openBox
	if call.answered {
		var ok bool
		if box, ok = s.takeBox(call.state); !ok {
			return nil, nil, askAgain(call, tool, "That answer does not belong to an open question.")
		}
		answer := readAnswer(box.kind, call.answer)
		if answer == boxNo || (answer == boxYes && box.digest != want) {
			if err := s.store.DeclineBatch(box.planID); err != nil && !errors.Is(err, history.ErrNoPendingApproval) {
				return nil, nil, err
			}
		}
		if answer == boxNo {
			return nil, nil, &refusal{declined: true, note: fmt.Sprintf("The user chose %q. Nothing was done. Do not ask again unless the user wants you to.", askWords[box.kind].no)}
		}
		if box.digest != want || box.profileID != profileID {
			return nil, nil, askAgain(call, tool, "What the user saw has changed since.")
		}
		if answer == boxYes {
			// it may have been approved on the page meanwhile, which ApprovedFor finds
			if err := s.store.ApproveBatch(box.planID, "box:"+s.client); err != nil && !errors.Is(err, history.ErrNoPendingApproval) {
				return nil, nil, err
			}
		}
	}

	planID, err := s.store.ApprovedFor(profileID, want)
	if err == nil {
		err = s.store.ConsumeBatchApproval(profileID, planID, want)
	}
	if err == nil {
		out, err := act(ctx)
		return nil, out, err
	}
	if !errors.Is(err, history.ErrNoPendingApproval) {
		return nil, nil, err
	}
	if call.answered { // ask at most once per call
		if readAnswer(box.kind, call.answer) == boxYes {
			return nil, nil, askAgain(call, tool, "The question is no longer open.")
		}
		return nil, nil, s.onPage(tool, "The user closed the box without answering.", box.planID, box.expires)
	}

	row, err := s.pendingRow(profileID, want, a)
	if err != nil {
		return nil, nil, err
	}
	message := boxMessage(profileID, a)
	if !call.canShow || !fitsBox(message, claudeCodeLimits) {
		return nil, nil, s.onPage(tool, "This needs the user's approval, which has to happen in Outis.", row.PlanID, row.ExpiresAt)
	}
	return &mcp.CallToolResult{
		InputRequests: mcp.InputRequestMap{boxKey: boxQuestion(message, a.Kind)},
		RequestState:  s.openBox(openBox{planID: row.PlanID, profileID: profileID, digest: want, kind: a.Kind, expires: row.ExpiresAt}),
	}, nil, nil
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
	if !seen && s.opts.OpenPage != nil {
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
	waiting := 0
	for _, p := range pending {
		if p.ProfileID != profileID {
			continue
		}
		if p.Digest == want {
			return p, nil
		}
		waiting++
	}
	if waiting >= maxPendingApprovals {
		return history.BatchApproval{}, fmt.Errorf("%d approvals are already waiting for this profile; ask the user to answer them on the Automation page in Outis or wait 15 minutes for them to expire", waiting)
	}
	return s.storeAsk(profileID, want, a, time.Now().Add(approvalTTL))
}

func (s *Service) storeAsk(profileID, want string, a ask, expires time.Time) (history.BatchApproval, error) {
	row := history.BatchApproval{PlanID: rand.Text(), ProfileID: profileID, Digest: want, Preview: askPreview(profileID, a), ExpiresAt: expires}
	return row, s.store.CreateBatchApproval(row)
}

// askPreview is what the Automation page reads. internal/web refuses to offer
// Approve for a field it doesn't know, so a new one needs a change there.
func askPreview(profileID string, a ask) string {
	preview := map[string]any{}
	for k, v := range a.page {
		preview[k] = v
	}
	shown, hidden := a.shown()
	preview["profile_id"], preview["ask"], preview["hidden"] = profileID, shown, hidden
	return digestPreview(preview)
}
