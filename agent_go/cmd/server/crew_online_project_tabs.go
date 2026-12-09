package server

import (
	"encoding/json"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// ownOnlineProjectTabs are the person's own chats in the online projects their Mac project's Team uses, listed with
// that project's chats on the website and phone as the Mac app lists them (owner, 9 Dec, #6758).
func (api *StreamingAPI) ownOnlineProjectTabs(r *http.Request, project, person string) []AgentProfileSideChat {
	t, err := readCrewTeam(project)
	if err != nil || !t.On || !t.member(person) {
		return nil
	}
	var out []AgentProfileSideChat
	seen := map[string]bool{}
	for _, p := range t.People {
		online, ok := crewTeamMemberProjectID(p.UserID)
		if !ok || seen[online] || online == project || !crewTeamProjectMakerAllowed(t, online, person) {
			continue
		}
		seen[online] = true
		_, name := crewOwnerAndTitle(online)
		req := r.Clone(r.Context())
		req.Method = http.MethodGet
		req.URL.RawQuery = url.Values{"project_id": {online}}.Encode()
		capture := &internalResponseCapture{}
		started := time.Now()
		api.handleListAgentProfileSideChats(capture, req)
		var rows []AgentProfileSideChat
		if capture.status >= 300 || json.Unmarshal(capture.body.Bytes(), &rows) != nil {
			log.Printf("[CREW_PLACE] project=%s event=online_chats_unavailable target_project=%s user=%s status=%d waited_ms=%d", project, online, logUsernameForUserID(person), capture.status, time.Since(started).Milliseconds())
			continue
		}
		for _, row := range rows {
			if !row.CanWrite || row.SessionID == "" || !strings.HasPrefix(row.ConversationKey, online+":") {
				continue
			}
			row.IsDefaultAgent, row.AgentID = false, ""
			row.TabOwnerID, row.TabOwnerName = crewTeamProjectMemberID(online), name+" · online"
			row.OnlineProject = &apicontract.SidebarOnlineProject{ID: online, Name: name}
			out = append(out, row)
		}
	}
	return out
}
