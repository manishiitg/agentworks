package server

import (
	"context"
	"encoding/json"
	"log"
	"maps"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
)

type continuedChoice struct {
	Mode  string `json:"mode"`
	Draft string `json:"draft_ref,omitempty"`
}

func (c continuedChoice) valid(p continuePlace) bool {
	if p.Kind != "server" || p.Space != onlineSpaceTeam || p.Team == "" || p.Connection == "" || p.Problem != "" {
		return false
	}
	switch c.Mode {
	case "ask", "collaborate":
		return c.Draft == ""
	case "custom":
		return c.Draft != ""
	}
	return false
}

// Only the opaque pick reaches the model. The plan keeps the ticket out of
// card JSON; the selected people and mode are frozen on the destination.
type continuedSelection struct {
	src                   continueSource
	place                 continuePlace
	server, maker, ticket string
}

func (s *continuedSelection) matches(src continueSource, p *continueOnlinePlan) bool {
	return s.src == src && p.sourceKey == src.chat && p.macProject == src.project && p.Space == onlineSpaceTeam && !p.Machine && p.App == "" &&
		p.team == s.place.Team && p.ProjectID == s.place.Project && p.conn.ID == s.place.Connection && p.conn.User.ID == s.maker && p.conn.Server == s.server && s.ticket != ""
}

type continuedAccessRequest struct {
	Project string            `json:"project"`
	Source  string            `json:"source,omitempty"`
	Key     string            `json:"key,omitempty"`
	Mode    string            `json:"mode,omitempty"`
	Grants  map[string]string `json:"grants,omitempty"`
	Receipt string            `json:"receipt,omitempty"`
	Chat    string            `json:"chat,omitempty"`
}
type continuedAccessResult struct {
	Supported bool   `json:"access_supported,omitempty"`
	Ticket    string `json:"ticket,omitempty"`
	Maker     string `json:"maker,omitempty"`
	Applied   bool   `json:"applied,omitempty"`
}

func continuedAccessRoute(team string) string {
	return "/api/crew-teams/" + url.PathEscape(team) + "/continue-from-mac/access"
}

// A successful tab lookup alone does not prove that a mixed-version
// destination can redeem the review. Probe the same authenticated route.
func supportsContinuedAccess(ctx context.Context, user string, c desktopConnection, places []continuePlace) bool {
	for _, p := range places {
		if p.Kind != "server" || p.Space != onlineSpaceTeam || p.Problem != "" || p.Team == "" || p.Connection != c.ID || c.User.ID == "" {
			continue
		}
		var out continuedAccessResult
		err := crewTeamRemoteJSON(ctx, user, c, http.MethodGet, continuedAccessRoute(p.Team), nil, &out)
		return err == nil && out.Supported && out.Maker == c.User.ID
	}
	return false
}

func prepareContinuedAccess(ctx context.Context, src continueSource, p continuePlace, c desktopConnection, choice continuedChoice) *continuedSelection {
	if c.ID != p.Connection || c.User.ID == "" || c.Server == "" {
		return nil
	}
	req := continuedAccessRequest{Project: p.Project, Source: src.project, Key: src.chat, Mode: choice.Mode}
	if choice.Mode == "custom" {
		grants, err := reviewedContinueAccess(src.user, src.project, src.chat, p.Connection, p.Team, p.Project, choice.Draft)
		if err != nil || grants == nil {
			return nil
		}
		req.Grants = maps.Clone(grants)
	}
	var out continuedAccessResult
	if crewTeamRemoteJSON(ctx, src.user, c, http.MethodPost, continuedAccessRoute(p.Team), req, &out) != nil || out.Ticket == "" || out.Maker != c.User.ID {
		return nil
	}
	return &continuedSelection{src, p, c.Server, out.Maker, out.Ticket}
}

// A review authorizes one fresh fork, never an existing chat. After the
// private fork the server exchanges it for a different, chat-bound receipt.
// Restart, expiry and replay all fail closed, without repeating the move.
type continuedReview struct {
	team, maker, target, source, key, mode, chat string
	grants                                       map[string]string
	scope                                        map[string]string
}

var continuedReviews sync.Map

func storeContinuedReview(r *continuedReview) string {
	id := uuid.NewString()
	continuedReviews.Store(id, r)
	time.AfterFunc(time.Hour, func() { continuedReviews.CompareAndDelete(id, r) })
	return id
}

func takeContinuedReview(id, team, maker, project, source, key, chat string) *continuedReview {
	v, ok := continuedReviews.Load(id)
	if !ok {
		return nil
	}
	r := v.(*continuedReview)
	if r.team != team || r.maker != maker || project == "" || r.chat != chat {
		return nil
	}
	if chat == "" {
		if source == "" || key == "" || source != r.source || key != r.key || (r.target != "" && project != r.target) {
			return nil
		}
	} else if r.target != project {
		return nil
	}
	if !continuedReviews.CompareAndDelete(id, r) {
		return nil
	}
	return r
}

func consumeContinuedReview(id, team, maker, project, source, key string) *continuedReview {
	r := takeContinuedReview(id, team, maker, project, source, key, "")
	if r == nil || !r.current(project) {
		return nil
	}
	return r
}

// Scope is the selected Team, not the union of all Teams linked to
// the destination. Include inherited reader roles in the comparison.
func continuedScope(team, maker, project string) map[string]string {
	t, err := readCrewTeamReadOnly(team)
	if err != nil || !t.On || t.ProjectID != team || !t.member(maker) || !crewTeamAccountActive(maker) {
		return nil
	}
	scope := map[string]string{}
	for _, p := range t.peopleRows() {
		if t.member(p.UserID) && crewTeamAccountActive(p.UserID) {
			scope[p.UserID] = "member"
		}
	}
	if !crewTeamAccountActive(t.OwnerID) {
		return nil
	}
	scope[t.OwnerID] = "member"
	if scope[maker] == "" {
		return nil
	}
	if project == "" {
		if len(t.Projects) != 0 {
			return nil
		}
		scope[maker] = "owner"
		return scope
	}
	if len(t.Projects) != 1 || !crewTeamProjectMakerAllowed(t, project, maker) {
		return nil
	}
	links, complete := scanProjectTeamLinks(project, false)
	if !complete || len(links) != 1 || links[0].ProjectID != team {
		return nil
	}
	rec, ok := crewOwnerRecord(project)
	if !ok || scope[rec.OwnerID] == "" || len(rec.CompanyTeams) > 0 || len(rec.TeamSelections) > 0 {
		return nil
	}
	for _, id := range rec.CoOwners {
		if scope[id] == "" {
			return nil
		}
		scope[id] = "coowner"
	}
	scope[rec.OwnerID] = "owner"
	// Include the online project's own Team rows, even if its ownership
	// record and linked Teams alone look correct.
	target, _ := crewTeamProjectRecordRaw(project)
	actual := map[string]bool{maker: true}
	for _, ids := range [][]string{crewContinuedAccessEligiblePeople(target, project, maker), crewServerProjectAudiencePeople(project)} {
		for _, id := range ids {
			if scope[id] == "" {
				return nil
			}
			actual[id] = true
		}
	}
	if len(actual) != len(scope) {
		return nil
	}
	return scope
}

func (r *continuedReview) current(project string) bool {
	return len(r.scope) > 0 && maps.Equal(r.scope, continuedScope(r.team, r.maker, project))
}

func (r *continuedReview) valid() bool {
	if r.source == "" || r.key == "" || r.scope[r.maker] == "" || len(r.scope) < 2 {
		return false
	}
	if r.mode != continuedAccessModeCustom && r.grants != nil {
		return false
	}
	eligible := make([]string, 0, len(r.scope)-1)
	for id := range r.scope {
		if id != r.maker {
			eligible = append(eligible, id)
		}
	}
	// Reuse the write path's validation, including inherited reader restrictions.
	_, _, err := buildContinuedAccessState(r.target, r.mode, eligible, r.grants)
	return err == nil
}

func personalContinuationCaller(c *UserClaims, team string) bool {
	return !IsLocalMode() && c != nil && c.AccessToken == nil && c.Scope == "" && c.Provider != "bot_route" && crewTeamClaims(c, team, true)
}

func (api *StreamingAPI) handleContinuedAccess(w http.ResponseWriter, req *http.Request) {
	c := GetUserFromContext(req.Context())
	team := mux.Vars(req)["project"]
	refuse := func(status int, reason string) {
		log.Printf("[CONTINUE_ONLINE] event=access_refused team=%s reason=%s", team, reason)
		externalError(w, status, "access_review", "Could not confirm access. Review the Team and people again.")
	}
	if !personalContinuationCaller(c, team) {
		refuse(403, "not_personal")
		return
	}
	if req.Method == http.MethodGet {
		t, err := readCrewTeamReadOnly(team)
		if err != nil || !t.On || !t.member(c.UserID) {
			refuse(403, "team_unavailable")
			return
		}
		externalJSON(w, continuedAccessResult{Supported: true, Maker: c.UserID})
		return
	}
	var in continuedAccessRequest
	if json.NewDecoder(http.MaxBytesReader(w, req.Body, 1<<20)).Decode(&in) != nil {
		refuse(400, "invalid_request")
		return
	}
	if in.Receipt == "" {
		r := &continuedReview{team: team, maker: c.UserID, target: in.Project, source: in.Source, key: in.Key, mode: in.Mode, grants: in.Grants, scope: continuedScope(team, c.UserID, in.Project)}
		if in.Chat != "" || !r.valid() {
			refuse(409, "invalid_scope")
			return
		}
		log.Printf("[CONTINUE_ONLINE] event=access_reviewed team=%s mode=%s people=%d", team, r.mode, len(r.scope))
		externalJSON(w, continuedAccessResult{Ticket: storeContinuedReview(r), Maker: r.maker})
		return
	}
	if in.Chat == "" || in.Mode != "" || in.Grants != nil || in.Key != "" || in.Source != "" {
		refuse(400, "invalid_receipt")
		return
	}
	r := takeContinuedReview(in.Receipt, team, c.UserID, in.Project, "", "", in.Chat)
	if r == nil || !r.current(in.Project) {
		refuse(409, "stale_review")
		return
	}
	key := r.target + codeChatSideMarker + r.chat
	a, ok := crewTeamProjectRecordAgent(r.target, r.maker, key)
	if !ok || a.ChatKey != key || a.OwnerID != r.maker || !a.private() {
		refuse(409, "not_private_sibling")
		return
	}
	if err := applyContinuedAccess(r.target, r.maker, r.chat, r.mode, r.grants); err != nil {
		refuse(409, "apply_failed")
		return
	}
	log.Printf("[CONTINUE_ONLINE] event=access_applied project=%s chat=%s mode=%s", r.target, r.chat, r.mode)
	externalJSON(w, continuedAccessResult{Applied: true})
}

func finishContinuedAccess(ctx context.Context, user, key string, p *continueOnlinePlan, state string, failed int) bool {
	continueOnlineCards.Lock()
	if continueOnlineCards.plans[key] != p || p.Done == nil || p.Status != "moved" {
		continueOnlineCards.Unlock()
		return false
	}
	ready := state == "ready" && p.Done.SetupState == "ready" && !p.setupIncomplete && failed == 0
	for _, step := range p.Steps {
		if step.State == "failed" {
			ready = false
		}
	}
	in := continuedAccessRequest{Project: p.ProjectID, Chat: p.Done.ChatID, Receipt: p.accessReceipt}
	p.accessReceipt = ""
	continueOnlineCards.Unlock()
	reason := "setup_incomplete"
	text := "Team access wasn’t added because setup didn’t finish. Check the online chat."
	if ready && in.Receipt != "" {
		var out continuedAccessResult
		if crewTeamRemoteJSON(ctx, user, p.conn, http.MethodPost, continuedAccessRoute(p.team), in, &out) == nil && out.Applied {
			continueOnlineCards.Lock()
			p.Steps = append(p.Steps, continueOnlineStep{State: "done", Text: "The access you chose is active on the online chat."})
			continueOnlineCards.Unlock()
			return true
		}
		reason = "apply_not_confirmed"
		text = "Couldn’t confirm Team access. Check who has access on the online chat."
	} else if ready {
		reason = "missing_receipt"
		text = "Team access wasn’t added. Review access on the online chat."
	}
	log.Printf("[CONTINUE_ONLINE] event=access_refused project=%s chat=%s reason=%s", in.Project, in.Chat, reason)
	continueOnlineCards.Lock()
	p.Done.SetupState = "missing"
	p.Steps = append(p.Steps, continueOnlineStep{State: "failed", Text: text})
	continueOnlineCards.Unlock()
	return false
}
