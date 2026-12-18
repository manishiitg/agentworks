package server

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// onlineProjectTabs are the chats in the online projects a Mac project's Team uses (plus the caller's own
// private "Just me" online space bound to this project), listed with that project's chats on the website and
// phone as the Mac app lists them: teammates' chats shared with the person, to read (#6793), and with own
// the person's own (owner, 9 Dec, #6758; #8958).
func (api *StreamingAPI) onlineProjectTabs(r *http.Request, project, person string, own bool) []AgentProfileSideChat {
	var out []AgentProfileSideChat
	t, err := readCrewTeam(project)
	teamActive := err == nil && t.On && t.member(person)
	if teamActive {
		out = crewTeamOnlineTeammateTabs(r.Context(), t, person)
	}
	if !own {
		return out
	}
	if !teamActive && ownerOfCrewProjectID(project) != person {
		return out
	}
	type onlineTarget struct {
		projectID string
		space     string
	}
	targets := []onlineTarget{}
	seenOnline := map[string]bool{}
	addTarget := func(online, space string) {
		if online == "" || online == project || seenOnline[online] {
			return
		}
		seenOnline[online] = true
		targets = append(targets, onlineTarget{projectID: online, space: space})
	}
	mineKeys := map[string]bool{"team:" + project: true}
	if b, bErr := crewroot.ReadSync(project); bErr == nil && b != nil && b.PeerProjectID != "" {
		mineKeys["mac:"+b.PeerProjectID] = true
	}
	if teamActive {
		for _, p := range t.Projects {
			if p.ProjectID != "" && p.ProjectID != project {
				mineKeys[p.ProjectID] = true
			}
			if p.ProjectID == project || !crewTeamProjectMakerAllowed(t, p.ProjectID, person) {
				continue
			}
			addTarget(p.ProjectID, t.onlineSpaceOf(p.ProjectID))
		}
	}
	// Include only the caller's own strictly private Just me space bound to this project; never widen access to teammates.
	if records, rErr := defaultProjectOwners().All(); rErr == nil {
		for _, rec := range records {
			if rec.OwnerID != person || !rec.Private || rec.Product != crewProfileID || !mineKeys[rec.MineFor] {
				continue
			}
			if len(rec.CoOwners)+len(rec.Users)+len(rec.RunPeople)+len(rec.SharedAgents) > 0 || !crewRecordLivesOnServer(rec) {
				continue
			}
			addTarget(rec.ProjectID, onlineSpaceMine)
		}
	}
	for _, target := range targets {
		online := target.projectID
		_, name := crewOwnerAndTitle(online)
		req := r.Clone(r.Context())
		req.Method = http.MethodGet
		req.URL.RawQuery = url.Values{"project_id": {online}}.Encode()
		capture := &internalResponseCapture{}
		started := time.Now()
		api.handleListAgentProfileSideChats(capture, req)
		var rows []AgentProfileSideChat
		if capture.status >= 300 || json.Unmarshal(capture.body.Bytes(), &rows) != nil {
			reason := "invalid_response"
			if capture.status >= 300 {
				reason = "http_status"
			}
			log.Printf("[CREW_PLACE] project=%s event=online_chats_unavailable target_project=%s actor=%s status=%d reason=%s waited_ms=%d", project, online, sanitizeUserIDForPath(person), capture.status, reason, time.Since(started).Milliseconds())
			continue
		}
		for _, row := range rows {
			if !row.CanWrite || row.SessionID == "" || !strings.HasPrefix(row.ConversationKey, online+":") {
				continue
			}
			row.IsDefaultAgent, row.AgentID = false, ""
			row.TabOwnerID, row.TabOwnerName = crewTeamProjectMemberID(online), name+" · online"
			row.OnlineProject = &apicontract.SidebarOnlineProject{ID: online, Name: name, Space: target.space}
			out = append(out, row)
		}
	}
	return out
}

// crewTeamOnlineTeammateTabs are the Team's agents of other people in its online projects that person may reach or is
// pairing in, by the Team's own rows: the project's list shows a person working there through the Team only their own chats.
func crewTeamOnlineTeammateTabs(ctx context.Context, t crewTeam, person string) []AgentProfileSideChat {
	var out []AgentProfileSideChat
	now := time.Now().UTC()
	for _, a := range t.Agents {
		maker := crewTeamProjectMaker(a.OwnerID)
		if maker == "" || !crewTeamMemberCurrent(t, a.OwnerID) || !t.chatInvite(a.ID, person, now) {
			continue
		}
		record, ok, err := defaultProductConversationRegistryStore().lookupEntry(ctx, maker, crewProfileID, a.ChatKey)
		if err != nil || !ok || record.SessionID == "" {
			logOnChange("online_teammate_tab|"+t.ProjectID+"|"+a.ID, "[CREW_PLACE] project=%s event=online_teammate_chat_left_out agent=%s found=%t reason=no_chat", t.ProjectID, a.ID, ok)
			continue
		}
		out = append(out, AgentProfileSideChat{ConversationKey: t.ProjectID + ":team:" + a.ChatKey, ConversationID: record.ConversationID, SessionID: record.SessionID,
			Name: firstNonEmptyTrimmed(a.Name, "Agent"), Purpose: a.Purpose, Examples: a.Examples, Pinned: true, TabOwnerID: a.OwnerID, TabOwnerName: crewOwnerDisplayName(maker)})
	}
	slices.SortFunc(out, func(a, b AgentProfileSideChat) int { return strings.Compare(a.ConversationKey, b.ConversationKey) })
	return out
}
