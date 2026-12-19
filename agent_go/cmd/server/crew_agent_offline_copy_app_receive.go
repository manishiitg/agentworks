package server

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"

	"github.com/gorilla/mux"
)

func crewOfflineRequestOwner(r *http.Request, t crewTeam, agent string, b crewOfflineBinding, name string) error {
	if b.Provider == "agentworks" {
		return crewOfflineAppOwner(r, t, agent, b)
	}
	return crewOfflineTerminalOwner(r.Context(), t, agent, b, name)
}

func crewOfflineRequestSource(r *http.Request, t crewTeam, agent string, b crewOfflineBinding, name string) error {
	if b.Provider != "agentworks" {
		return crewOfflineSource(r.Context(), t, agent, b, name)
	}
	if err := crewOfflineAppOwner(r, t, agent, b); err != nil {
		return err
	}
	a := t.Agents[agent]
	wanted, err := crewOfflineAppWanted(t, a, b)
	if err != nil || !wanted {
		return fmt.Errorf("source app copy not requested")
	}
	return nil
}

// Ownership/pair proof is independent of whether online intent exists yet.
func crewOfflineAppOwner(r *http.Request, t crewTeam, agent string, b crewOfflineBinding) error {
	claims := GetUserFromContext(r.Context())
	a, ok := t.Agents[agent]
	// The normal desktop sign-in + current exact Mac pair can speak for its
	// own source. No model/scoped token can claim this path by choosing a key.
	if claims == nil || claims.AccessToken != nil || claims.Scope != "" || !ok || a.OwnerID != claims.UserID || a.Kind == "terminal" || crewOfflineSourceOwner(t, claims.UserID, a) != nil || !crewTeamAccountActive(claims.UserID) || ownerOfCrewProjectID(t.ProjectID) != t.OwnerID || !crewTeamAccountActive(t.OwnerID) || !b.valid() {
		return fmt.Errorf("source app owner unavailable")
	}
	pair, paired := crewOfflineMakerPair(t, a)
	sent := r.Header.Get(crewMacPairHeader)
	if !paired || sent == "" || subtle.ConstantTimeCompare([]byte(pair), []byte(sent)) != 1 {
		return fmt.Errorf("source app pair changed")
	}
	return nil
}

// Sharing with the Team turns on automatic history sync; a joined terminal
// session syncs because joining is its capture choice. Private agents keep no
// online copy (crew_agent_synced_chat_cleanup.go deletes what is no longer
// wanted). This never creates a home, enables Team or uploads other chats.
func crewOfflineAppWanted(t crewTeam, a crewTeamRegisteredAgent, _ ...crewOfflineBinding) (bool, error) {
	if a.Kind == "terminal" && a.Terminal != nil {
		return true, nil
	}
	// Any agent shared with someone (Whole Team or chosen people, #8197) keeps an online copy for them.
	return t.On && a.audience() != crewTeamAudienceOnlyMe, nil
}

// crewOfflineStatusInputReason names why a copy-status request is not a current app conversation ("" when it is).
func crewOfflineStatusInputReason(decodeErr error, b crewOfflineBinding) string {
	switch {
	case decodeErr != nil:
		return "bad_body"
	case b.Provider != "agentworks":
		return "not_app_provider"
	case !productConversationKeyPattern.MatchString(b.Session):
		return "invalid_session"
	case !b.valid():
		return "invalid_attachment"
	}
	return ""
}

func (api *StreamingAPI) handleCrewOfflineAppStatus(w http.ResponseWriter, r *http.Request) {
	var in struct {
		crewOfflineBinding
		SourceTab string `json:"source_tab"`
		// Reset drops this source's copy first (an Edit and resend on the Mac, #3707).
		Reset bool `json:"reset,omitempty"`
	}
	decodeErr := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in)
	project := mux.Vars(r)["project"]
	claims := GetUserFromContext(r.Context())
	if reason := crewOfflineStatusInputReason(decodeErr, in.crewOfflineBinding); reason != "" {
		// 138 of these a day had no reason in the log (health check 19 Dec); one line per person, project and reason.
		person := ""
		if claims != nil {
			person = claims.UserID
		}
		logOnChangeEvery("offline_status_invalid|"+project+"|"+person+"|"+reason, logOnChangeSteady, "[AGENT_OFFLINE_COPY] project=%s person=%s tab=%s event=status_refused reason=%s provider=%q", project, person, in.SourceTab, reason, in.Provider)
		externalError(w, 400, "invalid_source", "Choose a current source app conversation.")
		return
	}
	if claims == nil {
		externalError(w, 403, "source_unavailable", "This source project is unavailable.")
		return
	}
	dir, err := crewTeamDir(project)
	if err != nil {
		log.Printf("[AGENT_OFFLINE_COPY] project=%s person=%s tab=%s event=status_refused reason=invalid_project", project, claims.UserID, in.SourceTab)
		externalError(w, 403, "source_unavailable", "This source project is unavailable.")
		return
	}
	// Hold crewTeamRecordMutex before reading team.json so status checks read
	// team.json once live instead of twice per poll (#7004).
	mu := crewTeamRecordMutex(dir)
	mu.Lock()
	defer mu.Unlock()
	t, err := readCrewTeam(project)
	statusKey := "offline_copy_status|" + project + "|" + claims.UserID + "|" + in.SourceTab
	if errors.Is(err, fs.ErrNotExist) {
		// A Mac project linked online without a Team has nothing to copy: say so
		// instead of failing every finished turn. An existing Team already answers
		// wanted=false to a caller with no agent in it, so this reveals nothing new.
		logOnChangeEvery(statusKey, logOnChangeSteady, "[AGENT_OFFLINE_COPY] project=%s person=%s tab=%s event=status wanted=false reason=no_team", project, claims.UserID, in.SourceTab)
		externalJSON(w, map[string]bool{"wanted": false})
		return
	}
	if err != nil {
		logOnChangeEvery(statusKey, logOnChangeSteady, "[AGENT_OFFLINE_COPY] project=%s person=%s tab=%s event=status_refused reason=team_read_failed err=%q", project, claims.UserID, in.SourceTab, err.Error())
		externalError(w, 403, "source_unavailable", "This source project is unavailable.")
		return
	}
	var source crewTeamRegisteredAgent
	for _, a := range t.Agents {
		if a.OwnerID == claims.UserID && a.Tab == in.SourceTab && a.Kind != "terminal" {
			if source.ID != "" {
				externalError(w, 409, "source_changed", "This source agent is ambiguous.")
				return
			}
			source = a
		}
	}
	// The Mac polls this per agent; its [API] lines are quiet (isQuietAPIPath), so the answer is logged when it changes.
	if source.ID == "" {
		logOnChangeEvery(statusKey, logOnChangeSteady, "[AGENT_OFFLINE_COPY] project=%s person=%s tab=%s event=status wanted=false reason=not_registered", project, claims.UserID, in.SourceTab)
		externalJSON(w, map[string]bool{"wanted": false})
		return
	}
	wanted, err := crewOfflineAppWanted(t, source, in.crewOfflineBinding)
	if err != nil {
		externalError(w, 503, "copy_unavailable", "Copy status is unavailable.")
		return
	}
	// Even a 'not wanted' response must not confirm a foreign source's identity.
	if !wanted {
		logOnChangeEvery(statusKey, logOnChangeSteady, "[AGENT_OFFLINE_COPY] project=%s person=%s tab=%s agent=%s event=status wanted=false reason=not_in_team", project, claims.UserID, in.SourceTab, source.ID)
		externalJSON(w, map[string]bool{"wanted": false})
		return
	}
	if err := crewOfflineRequestSource(r, t, source.ID, in.crewOfflineBinding, ""); err != nil {
		logOnChangeEvery(statusKey, logOnChangeSteady, "[AGENT_OFFLINE_COPY] project=%s person=%s tab=%s agent=%s event=status_refused reason=source_changed err=%q", project, claims.UserID, in.SourceTab, source.ID, err.Error())
		externalError(w, 403, "source_unavailable", "The source app or pair changed.")
		return
	}
	dir, err = crewOfflineWritableDirectory(project, source.ID)
	if err == nil && in.Reset {
		err = resetCrewOfflineCopy(project, source.ID, dir, in.crewOfflineBinding)
	}
	var h crewOfflineHistory
	if err == nil {
		h, err = readCrewOfflineHistory(dir, in.crewOfflineBinding)
	}
	if err != nil {
		externalError(w, 409, "copy_unavailable", "This source history binding changed.")
		return
	}
	logOnChangeEvery(statusKey, logOnChangeSteady, "[AGENT_OFFLINE_COPY] project=%s person=%s tab=%s agent=%s event=status wanted=true revision=%d reset=%t", project, claims.UserID, in.SourceTab, source.ID, h.Revision, in.Reset)
	externalJSON(w, map[string]any{"wanted": true, "agent": source.ID, "revision": h.Revision, "offset": h.Offset, "tail_hash": h.TailHash, "reset": in.Reset})
}
