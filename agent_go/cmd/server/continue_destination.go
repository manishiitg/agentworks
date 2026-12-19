package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
)

type continuePlace struct {
	server, account string // local identity behind the opaque pick, never accepted from JSON
	Space           string `json:"space,omitempty"`
	Kind            string `json:"kind"`
	Connection      string `json:"connection"`
	Team            string `json:"team,omitempty"`
	Project         string `json:"project"`
	Name            string `json:"name"`
	ProjectName     string `json:"project_name"`
	Problem         string `json:"problem,omitempty"`
}

func (p continuePlace) matches(q continuePlace) bool {
	return (q.account == "" || (p.account == q.account && p.server == q.server)) && p.Problem == "" && p.Connection != "" && p.Connection == q.Connection && p.Space == q.Space && p.Kind == q.Kind && p.Team == q.Team && p.Project == q.Project
}

type continueSource struct{ user, project, chat string }
type continuePick struct {
	access *continuedSelection
	place  continuePlace
	ref    string
	app    string // the app (dashboard ID) that moves with this agent, when the move started from the app (#8041)
}
type continuePickKey struct{}

// One pending menu choice per own chat. An old queued prompt cannot use a newer choice.
var continuePicks sync.Map

func (src continueSource) resolve(ref, action string) (*continuePick, error) {
	v, ok := continuePicks.Load(src)
	if !ok && !strings.HasPrefix(ref, "pick:") {
		return nil, nil
	}
	if ok {
		p := v.(*continuePick)
		if ref == p.ref && (action != "continue_on_machine" || p.place.Kind == "ssh") {
			return p, nil
		}
	}
	log.Printf("[AGENT_DESTINATION] event=pick_refused user=%s project=%s reason=selection_changed", src.user, src.project)
	return nil, fmt.Errorf("the destination doesn't match this chat's selection; reopen Continue online and choose again")
}

func machinePlaces(ctx context.Context, user string, c desktopConnection, selected string, targets []machineChatTarget) []continuePlace {
	row := continuePlace{Kind: "ssh", Connection: c.ID, Name: sshConnectionDisplayName(c)}
	reason, _ := desktopAgentNetworkConnSkipReason(user, c)
	if reason == "" {
		projects, err := fetchSSHConnectionProjects(ctx, user, c)
		if err == nil {
			names := map[string]int{}
			for _, p := range projects {
				names[p.Name]++
			}
			var rows []continuePlace
			for _, p := range projects {
				if !linkedChatDestination(targets, c.ID, p.ID) || !validDirectRemoteProjectID(p.ID) || (selected != "" && p.ID != selected) {
					continue
				}
				item := row
				item.Project, item.ProjectName = p.ID, p.Name
				if names[p.Name] > 1 {
					item.ProjectName += " · " + firstNonEmptyTrimmed(p.Folder, p.WorkspacePath, p.ID)
				}
				rows = append(rows, item)
			}
			if len(rows) > 0 {
				// Bound work on large machines. Confirmation only checks the chosen project.
				var wg sync.WaitGroup
				for worker := 0; worker < 4 && worker < len(rows); worker++ {
					wg.Add(1)
					go func(i int) {
						defer wg.Done()
						for ; i < len(rows); i += 4 {
							item := &rows[i]
							target := remoteDestinationResources(ctx, user, c, item.Project)
							if target == nil {
								item.Problem = "Check access or update AgentWorks on this box."
							} else if !target.AcceptsMachineChat {
								item.Problem = "This project can't accept a chat. Check access on the box."
							}
							if item.Problem != "" {
								item.Problem = item.ProjectName + " — " + item.Problem
								log.Printf("[AGENT_DESTINATION] event=place_disabled connection=%s project=%s reason=machine_not_ready probe_ok=%t", c.ID, item.Project, target != nil)
							}
						}
					}(worker)
				}
				wg.Wait()
				return rows
			}
			reason = "no_projects"
			row.Problem = "Check this project’s linked folder on the box."
		} else {
			reason = "unreachable"
		}
	}
	if reason == "tunnel_not_ready" {
		if sshLoginWasRefused(c.ID) {
			reason = "ssh_auth_refused"
			row.Problem = "SSH sign-in refused. Check your SSH key or sign in from Settings."
		}
	}
	if row.Problem == "" {
		row.Problem = "Offline — reconnect in Settings."
	}
	log.Printf("[AGENT_DESTINATION] event=machine_unavailable user=%s connection=%s reason=%s", user, c.ID, reason)
	return []continuePlace{row}
}

func (api *StreamingAPI) handleContinueDestinations(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	project := mux.Vars(r)["project"]
	if !IsLocalMode() || claims == nil || !crewTeamClaims(claims, project, true) || ownerOfCrewProjectID(project) != claims.UserID || claims.Provider == "bot_route" {
		log.Printf("[AGENT_DESTINATION] event=pick_refused project=%s reason=not_local_owner", project)
		externalError(w, 403, "owner_only", "Choose a destination from your own Mac project.")
		return
	}
	user := claims.UserID
	var in struct {
		Key    string           `json:"key"`
		Place  continuePlace    `json:"place"`
		Access *continuedChoice `json:"access"`
		// App: the move started from an app's menu; the agent moves it into the same project after itself (#8041).
		App string `json:"app"`
	}
	selecting := r.Method == http.MethodPost
	if selecting {
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384)).Decode(&in) != nil || in.Key == "" || in.Place.Connection == "" {
			log.Printf("[AGENT_DESTINATION] event=pick_refused project=%s reason=invalid_choice", project)
			externalError(w, 400, "invalid_choice", "Choose a destination again.")
			return
		}
		// A workflow without a page is an app too (owner, 16 Dec): workflow:<id>, as publish_dashboard_online takes it.
		if in.App != "" && !crewAppUseID.MatchString(strings.TrimPrefix(in.App, "workflow:")) {
			log.Printf("[AGENT_DESTINATION] event=pick_refused project=%s reason=invalid_app", project)
			externalError(w, 400, "invalid_choice", "Open the app again and choose Online 24/7.")
			return
		}
		if _, _, err := destinationSource(r.Context(), user, project, in.Key); err != nil {
			log.Printf("[AGENT_DESTINATION] event=pick_refused project=%s reason=no_source", project)
			externalError(w, 409, "no_source", "Send a message in your own chat first.")
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	targets, err := machineChatTargets(ctx, user, project)
	if err != nil {
		log.Printf("[AGENT_DESTINATION] event=places_unavailable project=%s reason=links_unreadable", project)
		externalError(w, 503, "links_unreadable", "Could not load linked projects. Try again.")
		return
	}
	var conns []desktopConnection
	seen := map[string]bool{}
	for _, target := range targets {
		c := target.connection
		if selecting && (in.Place.Kind != "ssh" || c.ID != in.Place.Connection) {
			continue
		}
		if !seen[c.ID] {
			seen[c.ID] = true
			conns = append(conns, c)
		}
	}
	var wg sync.WaitGroup
	groups := make([][]continuePlace, len(conns)+1)
	for i, c := range conns {
		wg.Add(1)
		go func() { defer wg.Done(); groups[i+1] = machinePlaces(ctx, user, c, in.Place.Project, targets) }()
	}
	var server desktopConnection
	if !selecting || in.Place.Kind == "server" {
		plan := &continueOnlinePlan{macProject: project}
		groups[0] = api.onlinePlaces(ctx, plan)
		server = plan.conn
		if plan.Problem != "" {
			groups[0] = []continuePlace{{Kind: "server", Name: firstNonEmptyTrimmed(plan.Server, "Company server"), Problem: plan.Problem}}
			log.Printf("[AGENT_DESTINATION] event=server_unavailable project=%s reason=binding_or_server_unavailable", project)
		}
	}
	wg.Wait()
	rows := []continuePlace{}
	for _, group := range groups {
		rows = append(rows, group...)
	}
	if !selecting {
		supported := claims.AccessToken == nil && claims.Scope == "" && supportsContinuedAccess(ctx, user, server, groups[0])
		oneClick := featureflags.On("online_agents_v1")
		_, choose := privatePlace(groups[0])
		choose = oneClick && choose
		log.Printf("[AGENT_DESTINATION] event=places project=%s user=%s rows=%d access_supported=%t one_click=%t choose_server=%t", project, user, len(rows), supported, oneClick, choose)
		externalJSON(w, map[string]any{"places": rows, "access_supported": supported, "one_click": oneClick, "choose_server": choose})
		return
	}
	for _, row := range rows {
		if !row.matches(in.Place) {
			continue
		}
		src := continueSource{user, project, in.Key}
		pick := &continuePick{place: row, ref: "pick:" + uuid.NewString(), app: in.App}
		if in.Access != nil {
			if claims.AccessToken == nil && claims.Scope == "" && in.App == "" && in.Access.valid(row) {
				pick.access = prepareContinuedAccess(ctx, src, row, server, *in.Access)
			}
			if pick.access == nil {
				log.Printf("[CONTINUE_ONLINE] event=access_refused project=%s reason=invalid_or_stale_review", project)
				externalError(w, 409, "access_review", "Could not verify access for this Team. Review the people and destination again.")
				return
			}
		}
		continuePicks.Store(src, pick)
		time.AfterFunc(15*time.Minute, func() { continuePicks.CompareAndDelete(src, pick) })
		log.Printf("[AGENT_DESTINATION] event=picked user=%s project=%s kind=%s connection=%s target=%s app=%s", user, project, row.Kind, row.Connection, row.Project, in.App)
		externalJSON(w, map[string]string{"ref": pick.ref})
		return
	}
	log.Printf("[AGENT_DESTINATION] event=pick_refused project=%s reason=destination_unavailable", project)
	externalError(w, 409, "destination_unavailable", "That destination is no longer available. Choose again.")
}
