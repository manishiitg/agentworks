package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
)

type onlineMoveInput struct {
	Chat   string   `json:"chat"`
	Review string   `json:"review"`
	Fresh  bool     `json:"fresh"`
	Add    []string `json:"add"`
}
type onlineMoveItem struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Reason string `json:"reason,omitempty"`
}
type onlineMoveReview struct {
	session, updated string
	undo             []func() error
	Project          string           `json:"project"`
	Name             string           `json:"name"`
	People           []string         `json:"people"`
	Items            []onlineMoveItem `json:"items"`
	Key              string           `json:"key"`
}

func moveTeamProject(source, user string) (string, error) {
	rec, ok := crewOwnerRecord(source)
	if !ok || rec.OwnerID != user || !rec.Private || rec.MineFor == "" || !crewLivesOnServer(source) {
		return "", errors.New("Choose an agent in your own linked online space.")
	}
	links, complete := scanProjectTeamLinks(source, true)
	if !complete || len(links) > 0 || len(rec.Users)+len(rec.CoOwners) > 0 {
		return "", errors.New("Check the source project's access.")
	}
	target := rec.MineFor
	if team, found := strings.CutPrefix(target, "team:"); found {
		t, e := readCrewTeam(team)
		if e != nil || !t.On || !t.member(user) || len(t.Projects) != 1 {
			return "", errors.New("Link a Team online project first.")
		}
		target = t.Projects[0].ProjectID
	}
	if target == source || !crewServerProjectMaker(target, user) || len(projectAgentAudience(target)) < 2 {
		return "", errors.New("Check your access to the Team project.")
	}
	return target, nil
}

func (api *StreamingAPI) reviewOnlineMove(r *http.Request, actor, source, chat string) (onlineMoveReview, error) {
	var out onlineMoveReview
	project, err := moveTeamProject(source, actor)
	if err != nil {
		return out, err
	}
	suffix, ok := strings.CutPrefix(chat, source+codeChatSideMarker)
	if !ok || suffix == "" || strings.Contains(suffix, ":") {
		return out, errors.New("Choose your own online chat.")
	}
	rec, _, ok, err := defaultProductConversationRegistryStore().lookupEntryWithIdentity(r.Context(), actor, crewProfileID, chat)
	if err != nil || !ok || rec.SessionID == "" || rec.WorkspacePath != crewProjectRootByID(source) {
		return out, errors.New("Open your own saved chat first.")
	}
	out.session, out.updated = rec.SessionID, rec.UpdatedAt
	out.Project = project
	out.Name = crewTeamProjectName(project)
	audience := projectAgentAudience(project)
	slices.Sort(audience)
	for _, id := range audience {
		out.People = append(out.People, crewOwnerDisplayName(id))
	}
	out.Items = []onlineMoveItem{}
	inv, err := api.serverCrewVaultInventory(r.Context(), r, actor, crewProjectRootByID(project), project)
	if err != nil || inv.Incomplete {
		return out, errors.New("Could not check the Team Vault. Try again.")
	}
	if !inv.CanEditProjectVault {
		log.Printf("[ONLINE_SPACE] event=refused actor=%q to=%q action=add_items reason=not_project_owner", actor, project)
	}
	for _, group := range inv.Vaults {
		if group.ID != "yours" {
			continue
		}
		for _, item := range group.Items {
			if item.Kind != "mcp" && item.Kind != "shared_secret" {
				continue
			}
			opt := onlineMoveItem{ID: item.ID, Kind: item.Kind, Name: item.Name}
			switch {
			case item.OverriddenByProject:
				opt.Reason = "already_available"
			case item.SignIn:
				opt.Reason = "personal_sign_in"
			case !inv.CanEditProjectVault:
				opt.Reason = "not_project_owner"
			case item.Kind == "mcp":
				saved, e := vaultSavedConnection(r.Context(), item.ID)
				if e != nil || !teamWayShared(saved) {
					opt.Reason = "personal_sign_in"
				}
			case !item.CanCopyToProject:
				opt.Reason = "unavailable"
			}
			out.Items = append(out.Items, opt)
		}
	}
	sort.Slice(out.Items, func(i, j int) bool { return out.Items[i].ID < out.Items[j].ID })
	raw, _ := json.Marshal([]any{source, actor, chat, rec.SessionID, rec.UpdatedAt, audience, out})
	out.Key = fmt.Sprintf("%x", sha256.Sum256(raw))
	return out, nil
}

func (api *StreamingAPI) addMoveItems(ctx context.Context, actor string, review *onlineMoveReview, ids []string) string {
	if len(ids) == 0 {
		return ""
	}
	if !slices.Contains(crewVaultOwners(review.Project), actor) || !personVaultActive(actor) || crewIsProjectUser(crewProjectRootByID(review.Project), actor) {
		return "not_project_owner"
	}
	allowed := map[string]onlineMoveItem{}
	for _, v := range review.Items {
		if v.Reason == "" {
			allowed[v.ID] = v
		}
	}
	for _, id := range ids {
		if _, ok := allowed[id]; !ok {
			return "item_unavailable"
		}
		delete(allowed, id)
	}
	dest, e := api.crewVaultFor(ctx, actor, review.Project)
	if e != nil {
		return "vault_unavailable"
	}
	defer forgetCrewVaultContents(review.Project)
	for _, v := range review.Items {
		if !slices.Contains(ids, v.ID) {
			continue
		}
		if v.Kind == "mcp" {
			mine, e := ensurePersonalVault(ctx, actor)
			if e != nil {
				return "vault_unavailable"
			}
			saved, e := vaultSavedConnection(ctx, v.ID)
			if e != nil || !teamWayShared(saved) {
				return "personal_sign_in"
			}
			payload, _ := json.Marshal(map[string]string{"to_vault": dest, "to_owner": actor})
			data, err := vaultPersonRequest(ctx, actor, http.MethodPost, "/api/vaults/"+url.PathEscape(mine)+"/connectors/"+url.PathEscape(v.ID)+"/copy", payload)
			var copied struct{ ID string }
			if err != nil || json.Unmarshal(data, &copied) != nil || copied.ID == "" {
				return "connector_copy_failed"
			}
			review.undo = append(review.undo, func() error {
				_, err := vaultPersonRequest(context.WithoutCancel(ctx), actor, http.MethodDelete, "/api/vaults/"+url.PathEscape(dest)+"/connectors/"+url.PathEscape(copied.ID), nil)
				return err
			})
		} else {
			_, short, _, err := api.copySecretInto(ctx, actor, crewProjectRootByID(review.Project), v.ID, secretPlaceProject)
			if err != nil {
				return "secret_copy_failed"
			}
			review.undo = append(review.undo, func() error { return api.removeVaultSecret(context.WithoutCancel(ctx), actor, dest, short) })
		}
	}
	return ""
}

func (api *StreamingAPI) handleOnlineMove(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	source := mux.Vars(r)["project"]
	c := GetUserFromContext(r.Context())
	actor := ""
	if c != nil {
		actor = c.UserID
	}
	var in onlineMoveInput
	fail := func(reason, msg string) {
		log.Printf("[ONLINE_SPACE] event=refused actor=%q from=%q reason=%s", actor, source, reason)
		externalError(w, 409, reason, msg)
	}
	if IsLocalMode() || !websiteDeviceClaims(c) || !crewTeamClaims(c, source, true) {
		fail("account_required", "Use your own server account.")
		return
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384)).Decode(&in) != nil {
		fail("invalid_request", "Choose your chat again.")
		return
	}
	defer lockPublication("move:" + actor + ":" + in.Chat)()
	review, err := api.reviewOnlineMove(r, actor, source, in.Chat)
	if err != nil {
		fail("review_unavailable", err.Error())
		return
	}
	if in.Review == "" {
		log.Printf("[ONLINE_SPACE] event=review actor=%q from=%q to=%q items=%d reason=move_to_team", actor, source, review.Project, len(review.Items))
		externalJSON(w, review)
		return
	}
	if in.Review != review.Key {
		fail("review_changed", "The chat, Team or connections changed. Review again.")
		return
	}
	rollback := func() {
		for _, undo := range review.undo {
			if undo() != nil {
				log.Printf("[ONLINE_SPACE] event=refused actor=%q to=%q reason=undo_failed", actor, review.Project)
			}
		}
		forgetCrewVaultContents(review.Project)
	}
	if reason := api.addMoveItems(r.Context(), actor, &review, in.Add); reason != "" {
		rollback()
		fail(reason, "Could not add all selected items. Check the Team Vault before trying again.")
		return
	}
	key, err := moveOnlineChat(r.Context(), source, review.Project, actor, in, review)
	if err != nil {
		rollback()
		fail("move_failed", "Could not move this agent. Check the chat and Team Vault before retrying.")
		return
	}
	log.Printf("[ONLINE_SPACE] event=moved from=%q to=%q agent=%q actor=%q fresh=%t reason=confirmed", source, review.Project, key, actor, in.Fresh)
	externalJSON(w, map[string]string{"chat": key, "project": review.Project})
}

func moveOnlineChat(ctx context.Context, source, target, actor string, in onlineMoveInput, review onlineMoveReview) (string, error) {
	t, err := readCrewTeamOrNew(target, ownerOfCrewProjectID(target))
	if err != nil {
		return "", err
	}
	store := defaultProductConversationRegistryStore()
	path := productConversationRegistryPath(actor)
	mu := productConversationRegistryMutex(path)
	mu.Lock()
	doc, err := store.readDocument(ctx, path)
	if err != nil {
		mu.Unlock()
		return "", err
	}
	from := productConversationRegistryEntryKey(crewProfileID, in.Chat)
	row, found := doc.Entries[from]
	if !found || row.WorkspacePath != crewProjectRootByID(source) || row.SessionID == "" || row.SessionID != review.session || row.UpdatedAt != review.updated {
		mu.Unlock()
		return "", errors.New("missing chat")
	}
	tab := uuid.NewString()[:8]
	key := target + codeChatSideMarker + tab
	to := productConversationRegistryEntryKey(crewProfileID, key)
	if _, exists := doc.Entries[to]; exists {
		mu.Unlock()
		return "", errors.New("duplicate chat")
	}
	identity := doc.Agents[from]
	old := row
	row.ConversationKey, row.ResourceID, row.WorkspacePath = key, target, crewProjectRootByID(target)
	row.ConnectionID, row.Provider, row.ModelID, row.ReasoningEffort = "", "", "", ""
	row.EnabledServers, row.WorkflowContextPaths, row.CurrentWorkflowRun = nil, nil, nil
	row.SkillFilesDigest = ""
	if in.Fresh {
		row.Title = identity.Name
		row.Description = ""
		row.SessionID = "product-" + uuid.NewString()
		row.ConversationID = "conversation-" + uuid.NewString()
	}
	if doc.Agents == nil {
		doc.Agents = map[string]ProductAgentIdentity{}
	}
	doc.Agents[to] = ProductAgentIdentity{Name: identity.Name, Purpose: identity.Purpose, Instructions: identity.Instructions, Examples: identity.Examples}
	doc.Entries[to] = row
	delete(doc.Entries, from)
	delete(doc.Agents, from)
	err = store.writeDocument(ctx, path, doc)
	mu.Unlock()
	if err != nil {
		return "", err
	}
	id := crewTeamAgentIDPrefix + uuid.NewString()
	err = writeCrewTeamWithAgents(t, func(rows map[string]crewTeamRegisteredAgent) {
		rows[id] = crewTeamRegisteredAgent{ID: id, OwnerID: actor, ChatKey: key, Tab: tab, Name: firstNonEmptyTrimmed(identity.Name, row.Title, "Agent"), Purpose: identity.Purpose, InTeam: true, Rule: crewTeamDefaultRule(), Place: "web"}
	})
	if err != nil {
		mu.Lock()
		defer mu.Unlock()
		if current, e := store.readDocument(ctx, path); e == nil {
			current.Entries[from] = old
			current.Agents[from] = identity
			delete(current.Entries, to)
			delete(current.Agents, to)
			if e = store.writeDocument(ctx, path, current); e != nil {
				return "", e
			}
		}
		return "", err
	}
	closeCodingCLIAndReleaseTurnMarkers(old.SessionID, "move_to_team")
	if err := removeCrewAgentListing(source, actor, in.Chat); err != nil {
		log.Printf("[ONLINE_SPACE] event=refused from=%q agent=%q reason=source_listing", source, in.Chat)
	}
	publishCrewPanelChanged(source)
	publishCrewPanelChanged(target)
	return key, nil
}
