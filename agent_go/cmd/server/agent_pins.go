package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Online Agents v1 §12 (#9057): agent pins are saved on the server per viewer, so the left menu's "Online agents" and
// Organization › Agents show the same pins on every device. Only IDs are kept; a pin for an agent the viewer can no
// longer ask is dropped when read.

type agentPin struct {
	ProjectID string `json:"project_id"`
	ChatKey   string `json:"chat_key"`
}

const agentPinsMax = 200

var agentPinsMu sync.Mutex

func agentPinsPath(viewer string) (string, error) {
	base, err := workflowCLIStateRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "agent-pins", sanitizeUserIDForPath(viewer)+".json"), nil
}

func readAgentPins(viewer string) []agentPin {
	path, err := agentPinsPath(viewer)
	if err != nil {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out struct {
		Pins []agentPin `json:"pins"`
	}
	_ = json.Unmarshal(raw, &out)
	return out.Pins
}

func writeAgentPins(viewer string, pins []agentPin) error {
	path, err := agentPinsPath(viewer)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	raw, err := json.Marshal(map[string]any{"pins": pins})
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// saveAgentPin pins or unpins one agent for viewer.
func saveAgentPin(viewer, project, chatKey string, pinned bool) error {
	agentPinsMu.Lock()
	defer agentPinsMu.Unlock()
	pins := []agentPin{}
	for _, p := range readAgentPins(viewer) {
		if p.ProjectID != project || p.ChatKey != chatKey {
			pins = append(pins, p)
		}
	}
	if pinned {
		pins = append(pins, agentPin{ProjectID: project, ChatKey: chatKey})
	}
	if len(pins) > agentPinsMax {
		pins = pins[len(pins)-agentPinsMax:]
	}
	return writeAgentPins(viewer, pins)
}

// visibleAgentPins is viewer's pins they can still ask; others are removed from the saved list and logged once.
func visibleAgentPins(viewer string, allowed func(viewer, project, chatKey string) bool) []agentPin {
	agentPinsMu.Lock()
	defer agentPinsMu.Unlock()
	saved := readAgentPins(viewer)
	out := []agentPin{}
	for _, p := range saved {
		if allowed(viewer, p.ProjectID, p.ChatKey) {
			out = append(out, p)
			continue
		}
		logOnChange("agent_pin_dropped:"+viewer+":"+p.ProjectID+":"+p.ChatKey, "[ONLINE_AGENT] event=pin_dropped viewer=%s project=%s agent=%s reason=no_access", viewer, p.ProjectID, p.ChatKey)
	}
	if len(out) != len(saved) {
		_ = writeAgentPins(viewer, out)
	}
	return out
}

// agentPinAllowed: the viewer builds the agent's project, or the agent reaches them (Team, Ask lists, organization).
func agentPinAllowed(viewer, project, chatKey string) bool {
	t, ok := readCrewServerTeamCached(project)
	if !ok {
		return false
	}
	if crewServerProjectBuilder(project, viewer) {
		return true
	}
	for _, a := range t.Agents {
		if a.ChatKey != chatKey {
			continue
		}
		return crewAgentReachesPerson(t, a, viewer) || a.canBeAskedByOrgWithTeams(viewer, personCompanyTeamIDs(viewer))
	}
	return false
}

// handleAgentPins is GET/POST /api/agent-pins: the viewer's pins, or one pin change {project, agent, pinned}.
func (api *StreamingAPI) handleAgentPins(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	if claims == nil || strings.TrimSpace(claims.UserID) == "" || !crewTeamAccountActive(claims.UserID) {
		externalError(w, http.StatusUnauthorized, "unauthorized", "Sign in to pin agents.")
		return
	}
	viewer := claims.UserID
	if IsLocalMode() {
		api.proxyAgentPins(w, r, viewer)
		return
	}
	if r.Method == http.MethodPost {
		var in struct {
			Project string `json:"project"`
			Agent   string `json:"agent"`
			Pinned  bool   `json:"pinned"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in) != nil || strings.TrimSpace(in.Project) == "" || strings.TrimSpace(in.Agent) == "" {
			externalError(w, http.StatusBadRequest, "invalid_arguments", "Choose an agent to pin.")
			return
		}
		if in.Pinned && !agentPinAllowed(viewer, in.Project, in.Agent) {
			logOnlineAgent("pin_saved", "viewer", viewer, "project", in.Project, "agent", in.Agent, "outcome", "refused", "reason", "no_access")
			externalError(w, http.StatusForbidden, "forbidden", "You can pin agents you can ask.")
			return
		}
		if err := saveAgentPin(viewer, in.Project, in.Agent, in.Pinned); err != nil {
			externalError(w, http.StatusInternalServerError, "save_failed", "The pin could not be saved. Try again.")
			return
		}
		logOnlineAgent("pin_saved", "viewer", viewer, "project", in.Project, "agent", in.Agent, "pinned", in.Pinned, "outcome", "saved")
	}
	externalJSON(w, map[string]any{"pins": visibleAgentPins(viewer, func(v, p, c string) bool { return agentPinAllowed(v, p, c) })})
}

// proxyAgentPins sends a Mac's pin call to the person's organization server, where pins live.
func (api *StreamingAPI) proxyAgentPins(w http.ResponseWriter, r *http.Request, person string) {
	conn, ok, reason := orgAgentsRemoteServerFor(person, r.URL.Query().Get("connection_id"))
	if !ok {
		logOnChange("agent_pins_proxy:"+person, "[ONLINE_AGENT] event=pins_proxy outcome=refused reason=%s", reason)
		externalJSON(w, map[string]any{"pins": []agentPin{}})
		return
	}
	var body []byte
	if r.Method == http.MethodPost {
		body, _ = io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, r.Method, strings.TrimRight(conn.Server, "/")+"/api/agent-pins", bytes.NewReader(body))
	if err != nil {
		externalError(w, http.StatusBadGateway, "proxy_failed", "Could not contact the organization server.")
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := desktopServerDo(crewTeamHTTPClient(ctx), person, conn, req)
	if err != nil {
		externalError(w, http.StatusBadGateway, "proxy_failed", "Could not reach the organization server.")
		return
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(out)
}
