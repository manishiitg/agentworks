package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	"github.com/manishiitg/coding-agent-loop/workspace/dashboards"
	wf "github.com/manishiitg/coding-agent-loop/workspace/workflowfiles"
)

// Sharing a dashboard (#4545, four choices since #6416): one choice at a time, never a mix.
//
//   - team: only the people who work in the project. A Crew's People are its owner, co-owners, Users and Teams; a
//     Goal's or Flow's are its owners.
//   - people: the Team plus people the owner picks from the company.
//   - company: anyone at the company with the link, signed in.
//   - public: anyone with the link opens a frozen copy of one page without signing in (dashboard_public_link.go).
//
// Storage is unchanged. Project (Crew): the owner registry's Private flag (off = company) and RunPeople (people). They
// open the dashboard pages and their data only (crewPageAccess), not the project. Goal and Flow: WorkflowAccess.Readers
// plus RunEveryone, which still give Run use of the Goal or Flow. Public is per page: choosing it keeps the signed-in
// audience as it is, and choosing any other access turns that page's public copy off. Nothing becomes visible to more
// people unless its owner shares it.

const runShareAccessDescription = "Share has four choices, one at a time (access): team (only the people who work in the project: its owner, co-owners, Users and Teams; for a Goal or Flow its owners), people (the Team plus people picked from the company), company (anyone at the company with the link, signed in) or public (anyone with the link opens a frozen copy of one page without signing in; a project on the server, its main owner only). People given a project's dashboard open its published pages and the data on them, nothing else: not the project, its chats, agents or files, and no Ask or function buttons; to let others ask a project's agent, add them to its Team and turn on \"Let the Team ask it\" on the agent. For a Goal or Flow, people added also run it and ask it in Run mode."

const (
	runShareEveryone = "everyone"
	runSharePeople   = "people"
	runSharePrivate  = "private"
)

// The four Share choices, as screens, tools and logs name them.
const (
	dashboardAccessTeam    = "team"
	dashboardAccessPeople  = "people"
	dashboardAccessCompany = "company"
	dashboardAccessPublic  = "public"
)

type runSharePerson struct {
	ID       string `json:"id"`
	Email    string `json:"email,omitempty"`
	Username string `json:"username,omitempty"`
}

type runShareAccount struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
	Use  string `json:"use"`
}

// dashboardShareChoice is one of the four choices as the Share window lists it, worded here.
type dashboardShareChoice struct {
	Access string `json:"access"`
	Label  string `json:"label"`
	Line   string `json:"line"`
}

type runShareState struct {
	Accounts []runShareAccount `json:"accounts,omitempty"`
	Mode     string            `json:"mode"`
	// Access is the one choice in force for this page: team, people, company or public.
	Access string `json:"access,omitempty"`
	// Summary is Access in plain words ("Team + 3 people"), the same as the project's right panel line.
	Summary string           `json:"summary,omitempty"`
	People  []runSharePerson `json:"people,omitempty"`
	Unknown []string         `json:"unknown_emails,omitempty"`
	// Previous is who had access before this change, so the owner or agent sees exactly who was removed.
	Previous *runShareState `json:"previous,omitempty"`
	// CanShare tells the screen whether to offer sharing: only the project's owner can.
	CanShare       bool `json:"can_share"`
	NeedsDashboard bool `json:"needs_dashboard,omitempty"`
	// Owner says the caller owns the project (a Crew on their Mac is theirs even while sharing is blocked).
	Owner bool `json:"owner,omitempty"`
	// HasOwners says the project keeps an owner list: Goals, Flows and Crews on the server (co-owners). A Mac Crew has its Team.
	HasOwners bool `json:"has_owners,omitempty"`
	// PagesOnly says the dashboard opens its pages only, not the project (a project's dashboard, #4545); a Goal's or
	// Flow's share still lets people run and ask it.
	PagesOnly bool `json:"pages_only,omitempty"`
	// ShareBlocked is the plain reason sharing is unavailable, shown as given.
	ShareBlocked string `json:"share_blocked,omitempty"`
	// LocalOnly says the project is only on this Mac (no online copy, no Team): its link stays local and nothing is
	// shared (owner, 8 Dec). The screen offers Copy link only.
	LocalOnly bool   `json:"local_only,omitempty"`
	OnDevice  bool   `json:"on_device,omitempty"`
	Inherited string `json:"inherited,omitempty"`
	// Note says anything the owner should know about what the share did.
	Note   string            `json:"note,omitempty"`
	Agents []sharedCrewAgent `json:"agents,omitempty"`
	// DashboardID and DashboardTitle name the page this share speaks about: the one named, else the project's main page.
	DashboardID    string `json:"dashboard_id,omitempty"`
	DashboardTitle string `json:"dashboard_title,omitempty"`
	// Choices are the choices the owner may pick here; public only where a public copy can be made.
	Choices []dashboardShareChoice `json:"choices,omitempty"`
	// PublicLink is this page's public copy (its address while on, the warning to show before turning it on).
	PublicLink *dashboardPublicView `json:"public_link,omitempty"`
	// PublicPages are the project's pages with a public copy on, so an agent sees every page anyone can open.
	PublicPages []dashboardPublicView `json:"public_pages,omitempty"`
}

// dashboardAccessOf is the signed-in choice a stored share mode stands for.
func dashboardAccessOf(mode string) string {
	switch mode {
	case runShareEveryone:
		return dashboardAccessCompany
	case runSharePeople:
		return dashboardAccessPeople
	}
	return dashboardAccessTeam
}

const dashboardShareAccessHint = "Pass access: team, people (with the people to add in emails), company, or public (one page, by dashboard_id)."

// dashboardShareMode maps a signed-in choice to the stored share mode (applyRunShare makes people with nobody named team).
func dashboardShareMode(access string) (string, bool) {
	switch access {
	case dashboardAccessTeam:
		return runSharePrivate, true
	case dashboardAccessPeople:
		return runSharePeople, true
	case dashboardAccessCompany:
		return runShareEveryone, true
	}
	return "", false
}

// dashboardShareSummary is a choice in the words the Share window and the right panel use.
func dashboardShareSummary(access string, people int) string {
	switch access {
	case dashboardAccessCompany:
		return "Whole company"
	case dashboardAccessPublic:
		return "Anyone with the link"
	case dashboardAccessPeople:
		if people > 0 {
			return fmt.Sprintf("Team + %d %s", people, plural(people, "person", "people"))
		}
	}
	return "Team"
}

func dashboardShareChoices(kind string, public bool) []dashboardShareChoice {
	team := "Only the people who work in this project."
	if kind != "crew" {
		team = "Only you and the other owners."
	}
	choices := []dashboardShareChoice{
		{dashboardAccessTeam, "Team", team},
		{dashboardAccessPeople, "Specific people", "The Team plus people you pick from the company."},
		{dashboardAccessCompany, "Whole company", "Anyone at the company with the link, signed in."},
	}
	if public {
		choices = append(choices, dashboardShareChoice{dashboardAccessPublic, "Publish a public copy", "Anyone with this link can open a frozen copy without signing in. It has no live actions."})
	}
	return choices
}

func dashboardShareAction(action string) bool { return action == "share" || action == "share_status" }

const dashboardLocalOnlyBlocked = "This project is only on your computer, so its pages stay here: Copy link opens them in your browser here. To share them, put the project online or start a Team."

// dashboardShareLocalOnly: on the Mac app, a project with no online copy (so no Team and no company server) has no
// one to share with; its link stays local (owner, 8 Dec).
func dashboardShareLocalOnly(target dashboardTarget) bool {
	if !IsLocalMode() {
		return false
	}
	if target.Kind == "crew" {
		if b, err := crewroot.ReadSync(target.ID); err == nil && b != nil && b.ConnectionID != "" {
			return false
		}
	}
	return true
}

// resolveShareEmails maps emails to active accounts. An email with no active
// account is reported back, never dropped silently.
func resolveShareEmails(dir *userDirectory, emails []string) (people []runSharePerson, unknown []string) {
	seen := map[string]bool{}
	for _, raw := range emails {
		email := strings.ToLower(strings.TrimSpace(raw))
		if email == "" || seen[email] {
			continue
		}
		seen[email] = true
		var user *UserRecord
		if dir != nil {
			user = dir.byEmail(email)
		}
		if user == nil || user.Disabled {
			unknown = append(unknown, email)
			continue
		}
		people = append(people, runSharePerson{ID: user.ID, Email: user.Email, Username: user.Username})
	}
	sort.Strings(unknown)
	return people, unknown
}

func peopleForIDs(dir *userDirectory, ids []string) []runSharePerson {
	out := make([]runSharePerson, 0, len(ids))
	for _, id := range ids {
		person := runSharePerson{ID: id}
		if dir != nil {
			if user := dir.byID(id); user != nil {
				person.Email, person.Username = user.Email, user.Username
			}
		}
		out = append(out, person)
	}
	return out
}

// workflowRunEveryone: a workflow its owner opened to every account that may use the product.
func workflowRunEveryone(claims *UserClaims, m *WorkflowManifest, product string) bool {
	if claims == nil || m == nil || m.Access == nil || !m.Access.RunEveryone {
		return false
	}
	access := userAccessForClaims(claims)
	return !access.Disabled && access.Known && userAllowedProduct(claims, product)
}

// dashboardShareOwner reports whether the caller owns the project behind the dashboard (sharing is the owner's act).
func (api *StreamingAPI) dashboardShareOwner(ctx context.Context, claims *UserClaims, target dashboardTarget) bool {
	switch target.Kind {
	case "crew":
		crew, ok := resolveCrewPath(ctx, claims.UserID, target.Root)
		return ok && crew.OwnerID == sanitizeUserIDForPath(claims.UserID)
	case "workflow":
		access, _ := workflowAccessForWorkspacePath(ctx, claims, target.Root)
		return access == WorkflowAccessOwner
	}
	return false
}

func (api *StreamingAPI) readRunShare(ctx context.Context, claims *UserClaims, target dashboardTarget) (runShareState, error) {
	state := runShareState{Mode: runSharePrivate, NeedsDashboard: target.Kind == "crew" && !hasDashboard(ctx, target.Root)}
	switch target.Kind {
	case "crew":
		if crewDashboardOpenToCompany(target.Root) {
			state.Mode = runShareEveryone
		} else if id, ok := projectIdentityOf(target.Root); ok && isProjectProfileID(id.Product) {
			if rec, found := defaultProjectOwners().Lookup(id.Product, id.Folder); found && len(rec.RunPeople) > 0 {
				state.Mode = runSharePeople
				dir, _ := readUserDirectoryFile()
				state.People = peopleForIDs(dir, rec.RunPeople)
			}
		}
	case "workflow":
		manifest, found, err := ReadWorkflowManifest(ctx, target.Root)
		if err != nil || !found || manifest == nil {
			return state, dashboardFailure(404, "project unavailable")
		}
		dir, _ := readUserDirectoryFile()
		switch {
		case manifest.Access != nil && manifest.Access.RunEveryone:
			state.Mode = runShareEveryone
		case len(manifest.effectiveReaders()) > 0:
			state.Mode = runSharePeople
			state.People = peopleForIDs(dir, manifest.effectiveReaders())
		}
	default:
		return state, dashboardFailure(404, "sharing is not available for this kind of project")
	}
	if target.Kind == "crew" {
		var err error
		state.Agents, err = crewShareAgents(ctx, claims.UserID, target.Root, crewProjectOwnedByCaller(claims.UserID, target.Root))
		if err != nil {
			return state, err
		}
	}
	if (target.Kind == "crew") && api.dashboardShareOwner(ctx, claims, target) {
		state.Accounts = api.workspaceShareAccounts(ctx, target)
	}
	return state, nil
}

// logDashboardShareRefusal logs a refused Share change with the choice asked for (access) and where it stopped.
func logDashboardShareRefusal(claims *UserClaims, target dashboardTarget, access, stage string, err, cause error) {
	user := ""
	if claims != nil {
		user = sanitizeUserIDForPath(claims.UserID)
	}
	if cause == nil {
		cause = err
	}
	log.Printf("[DASHBOARD_SHARE] event=refused user_id=%q kind=%q target=%q root=%q access=%q stage=%q status=%d cause_status=%d reason=%q", user, target.Kind, target.ID, target.Root, access, stage, wf.StatusCode(err), wf.StatusCode(cause), cause.Error())
}

func (api *StreamingAPI) applyRunShare(ctx context.Context, claims *UserClaims, target dashboardTarget, mode string, emails []string, createDashboard bool, changes ...crewAgentShareChange) (state runShareState, err error) {
	if target.Kind == "crew" && claims != nil {
		if refusal := crewSetupLockRefusalFor(target.Root, claims.UserID, "share"); refusal != "" {
			return runShareState{}, dashboardFailure(http.StatusForbidden, refusal)
		}
	}
	// One agent switched from the Team tab (shared_agent) with no mode: who it is shared with stays as it is.
	if strings.TrimSpace(mode) == "" && len(changes) > 0 && changes[0].Agent != "" {
		current, readErr := api.readRunShare(ctx, claims, target)
		if readErr != nil {
			return runShareState{}, readErr
		}
		mode, emails = current.Mode, nil
		for _, person := range current.People {
			emails = append(emails, person.Email)
		}
	}
	mode = strings.ToLower(strings.TrimSpace(mode))
	stage := "mode"
	var cause error
	defer func() {
		if err != nil {
			logDashboardShareRefusal(claims, target, dashboardAccessOf(mode), stage, err, cause)
		}
	}()
	if mode != runShareEveryone && mode != runSharePeople && mode != runSharePrivate {
		return runShareState{}, dashboardFailure(400, "mode must be everyone, people or private")
	}
	// Named people with nobody named is the owners alone: the screen sends the list, the server decides the mode.
	if mode == runSharePeople && !slices.ContainsFunc(emails, func(email string) bool { return strings.TrimSpace(email) != "" }) {
		mode = runSharePrivate
	}
	stage = "owner"

	if !api.dashboardShareOwner(ctx, claims, target) {
		if target.Kind == "crew" {
			return runShareState{}, dashboardFailure(403, "Only the owner changes who can open these")
		}
		return runShareState{}, dashboardFailure(403, "only the owner can share this project")
	}
	// Sharing is sharing the dashboard: there must be one published to share. Making it private needs none.
	madeDefault := false
	stage = "dashboard"
	if mode != runSharePrivate && !hasDashboard(ctx, target.Root) {
		if target.Kind == "crew" && !createDashboard {
			return runShareState{NeedsDashboard: true}, dashboardFailure(409, "Create an app for this project before sharing it. Ask the owner whether to create a standard app, then retry with create_dashboard=true only if they agree.")
		}
		if _, generated, defaultErr := api.ensureDefaultDashboard(ctx, claims, target); defaultErr != nil || !hasDashboard(ctx, target.Root) {
			cause = defaultErr
			return runShareState{}, dashboardFailure(409, "Could not create a standard app. Build an app in this project, then share it.")
		} else {
			madeDefault = generated
		}
	}
	before, _ := api.readRunShare(ctx, claims, target)
	stage = "save"
	state, err = api.applyRunShareChange(ctx, claims, target, mode, emails, changes...)
	if err == nil {
		state.Previous = &before
		if madeDefault {
			state.Note = "Shared its standard app. You can build your own later."
		}
	}
	return state, err
}

func (api *StreamingAPI) applyRunShareChange(ctx context.Context, claims *UserClaims, target dashboardTarget, mode string, emails []string, changes ...crewAgentShareChange) (runShareState, error) {
	switch target.Kind {
	case "crew":
		crew, ok := resolveCrewPath(ctx, claims.UserID, target.Root)
		if !ok {
			return runShareState{}, dashboardFailure(404, "project unavailable")
		}
		id, ok := projectIdentityOf(crew.Root)
		if !ok || !isProjectProfileID(id.Product) {
			return runShareState{}, dashboardFailure(404, "project unavailable")
		}
		var ids []string
		var unknown []string
		if mode == runSharePeople {
			dir, _ := readUserDirectoryFile()
			people, missing := resolveShareEmails(dir, emails)
			unknown = missing
			if len(people) == 0 {
				return runShareState{Mode: runSharePeople, Unknown: unknown}, dashboardFailure(400, "none of those emails match an active account"+unknownSuffix(unknown))
			}
			for _, person := range people {
				ids = append(ids, person.ID)
			}
		}
		keys := crewSharedAgentKeys(target.Root)
		if len(changes) > 0 && changes[0].changesAgents() {
			var err error
			keys, err = validateCrewAgentShare(ctx, claims.UserID, target.Root, changes[0])
			if err != nil {
				return runShareState{}, dashboardFailure(400, err.Error())
			}
		}
		registry := defaultProjectOwners()
		if err := registry.SetAudience(id.Product, id.Folder, mode != runShareEveryone, ids, keys); err != nil {
			return runShareState{}, dashboardFailure(500, "could not save the sharing choice")
		}
		log.Printf("[DASHBOARD_SHARE] event=set user_id=%s kind=crew project=%s/%s access=%s people=%d unknown=%d", sanitizeUserIDForPath(claims.UserID), id.Product, id.Folder, dashboardAccessOf(mode), len(ids), len(unknown))
		state, err := api.readRunShare(ctx, claims, target)
		state.Unknown = unknown
		return state, err
	case "workflow":
		manifest, found, err := ReadWorkflowManifest(ctx, target.Root)
		if err != nil || !found || manifest == nil || manifest.Access == nil {
			return runShareState{}, dashboardFailure(404, "project unavailable")
		}
		var unknown []string
		switch mode {
		case runShareEveryone:
			manifest.Access.RunEveryone = true
		case runSharePrivate:
			manifest.Access.RunEveryone = false
			manifest.Access.Readers = nil
		case runSharePeople:
			dir, _ := readUserDirectoryFile()
			people, missing := resolveShareEmails(dir, emails)
			unknown = missing
			if len(people) == 0 {
				return runShareState{Mode: runSharePeople, Unknown: unknown}, dashboardFailure(400, "none of those emails match an active account"+unknownSuffix(unknown))
			}
			ids := []string{}
			for _, person := range people {
				if containsID(manifest.effectiveOwners(), person.ID) {
					continue // already an owner
				}
				ids = append(ids, person.ID)
			}
			manifest.Access.RunEveryone = false
			manifest.Access.Readers = ids
		}
		if err := WriteWorkflowManifest(ctx, target.Root, manifest); err != nil {
			log.Printf("[DASHBOARD_SHARE] event=save_failed kind=%q root=%q access=%q reason=%q", target.Kind, target.Root, dashboardAccessOf(mode), err)
			return runShareState{}, dashboardFailure(500, "could not save the sharing choice")
		}
		log.Printf("[DASHBOARD_SHARE] event=set user_id=%s kind=%s project=%s access=%s people=%d unknown=%d", sanitizeUserIDForPath(claims.UserID), target.Kind, target.ID, dashboardAccessOf(mode), len(manifest.Access.Readers), len(unknown))
		state, err := api.readRunShare(ctx, claims, target)
		state.Unknown = unknown
		return state, err
	default:
		return runShareState{}, dashboardFailure(404, "sharing is not available for this kind of project")
	}
}

func hasDashboard(ctx context.Context, root string) bool {
	res, err := dashboardWorkspaceRequest(ctx, dashboards.Request{Root: root, Action: "has_any"})
	if err != nil {
		return false
	}
	return res.HasAny
}

func unknownSuffix(unknown []string) string {
	if len(unknown) == 0 {
		return ""
	}
	return fmt.Sprintf(" (no account: %s)", strings.Join(unknown, ", "))
}

// dashboardShareRequest is one Share read or change: the choice (access), the people for people, and the page it is about
// (a dashboard_id or its document path; empty is the project's main page). PeopleOnly is the Team panel's people level,
// which changes the signed-in audience and leaves every public page as it is.
type dashboardShareRequest struct {
	Access, Page    string
	Emails          []string
	CreateDashboard bool
	PeopleOnly      bool
	Changes         []crewAgentShareChange
}

// handleDashboardShare reads (share_status) or sets (share) who can open a project's dashboards: one of the four choices.
func (api *StreamingAPI) handleDashboardShare(w http.ResponseWriter, r *http.Request, claims *UserClaims, target dashboardTarget, action string, in dashboardShareRequest) {
	ctx := r.Context()
	access, page, emails, changes := in.Access, in.Page, in.Emails, in.Changes
	var (
		state runShareState
		err   error
	)
	access = strings.ToLower(strings.TrimSpace(access))
	// A Mac Crew's empty twin is used only by its owner from the phone; sharing needs the Crew on the server (C3, PLAT-856-509).
	macTwin := crewRelayTwin(target.ID)
	localOnly := dashboardShareLocalOnly(target)
	if action == "share" {
		mode, known := dashboardShareMode(access)
		// No access with an agent switch keeps who can open it (applyRunShare).
		agentOnly := access == "" && len(changes) > 0 && changes[0].changesAgents()
		switch {
		case macTwin:
			logDashboardShareRefusal(claims, target, access, "mac_crew", dashboardFailure(409, "project lives on a Mac"), nil)
			externalError(w, 409, "mac_crew", macCrewShareBlocked)
			return
		case localOnly:
			logDashboardShareRefusal(claims, target, access, "mac_only", dashboardFailure(409, "project is only on this Mac"), nil)
			externalError(w, 409, "mac_only", dashboardLocalOnlyBlocked)
			return
		case !known && access != dashboardAccessPublic && !agentOnly:
			logDashboardShareRefusal(claims, target, access, "access", dashboardFailure(400, "unknown access"), nil)
			externalError(w, 400, "invalid_arguments", dashboardShareAccessHint)
			return
		case !dashboardAuthoringAllowed(claims, &target):
			logDashboardShareRefusal(claims, target, access, "authoring_scope", dashboardFailure(403, "sharing requires owner and project authoring consent"), nil)
			externalError(w, 403, "insufficient_scope", "Sharing needs the project's owner and existing authoring consent for this project.")
			return
		}
		if access == dashboardAccessPublic {
			var id string
			if id, err = api.shareDashboardPublic(ctx, claims, target, page); err != nil {
				logDashboardShareRefusal(claims, target, access, "public", err, nil)
			} else {
				log.Printf("[DASHBOARD_SHARE] event=set user_id=%s kind=%s project=%s access=public dashboard=%s", sanitizeUserIDForPath(claims.UserID), target.Kind, target.ID, id)
				page = id
				state, err = api.readRunShare(ctx, claims, target)
			}
		} else {
			state, err = api.applyRunShare(ctx, claims, target, mode, emails, in.CreateDashboard, changes...)
			// Choosing another access for a public page turns its public copy off: one choice at a time.
			if err == nil && !agentOnly && !in.PeopleOnly {
				err = endDashboardPublicCopy(ctx, claims, target, page, access)
			}
		}
	} else {
		state, err = api.readRunShare(ctx, claims, target)
	}
	if err != nil {
		if state.NeedsDashboard {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error(), "dashboard_required": true})
			return
		}
		if len(state.Unknown) > 0 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(400)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error(), "unknown_emails": state.Unknown})
			return
		}
		dashboardError(w, err)
		return
	}
	state.Owner = api.dashboardShareOwner(ctx, claims, target)
	state.Access = dashboardAccessOf(state.Mode)
	state.PagesOnly = target.Kind == "crew"
	state.HasOwners = target.Kind != "crew" || crewLivesOnServer(target.ID)
	state.CanShare = state.Owner && dashboardAuthoringAllowed(claims, &target) && !macTwin && !localOnly
	if macTwin {
		state.OnDevice = true
		state.ShareBlocked = "This project lives on another device. Open it there and choose Share to put the item online for your Team."
	}
	if localOnly {
		state.LocalOnly, state.ShareBlocked = true, dashboardLocalOnlyBlocked
	}
	publicOK := false
	if target.Kind == "crew" {
		chosen, published := dashboardSharePages(ctx, target.Root, page)
		records := dashboardPublicRecords(target.Root)
		if chosen != nil {
			state.DashboardID, state.DashboardTitle = chosen.ID, chosen.Title
			if _, on := records[chosen.ID]; on {
				state.Access = dashboardAccessPublic
			}
		}
		publicOK = state.CanShare && chosen != nil && publicBaseURL() != "" && !dashboardPublicMacCrewBlocked(target.ID) && dashboardPublicMainOwner(ctx, claims, target)
		if publicOK {
			var record *dashboardPublicRecord
			if found, on := records[chosen.ID]; on {
				record = &found
			}
			view := dashboardPublicViewOf(chosen.ID, chosen.Title, chosen.Artifact, record)
			state.PublicLink = &view
			for _, d := range published {
				if found, on := records[d.ID]; on {
					state.PublicPages = append(state.PublicPages, dashboardPublicViewOf(d.ID, d.Title, d.Artifact, &found))
				}
			}
		}
	}
	state.Summary = dashboardShareSummary(state.Access, len(state.People))
	if localOnly {
		state.Summary = "Only on this computer"
	}
	if state.CanShare {
		state.Choices = dashboardShareChoices(target.Kind, publicOK)
		if target.Kind == "crew" {
			state.Inherited = "People in this project, including its linked Teams, already have access. Sharing pages does not add members."
		} else {
			state.Inherited = "Owners keep editing access. People added here can run the workflow and see results, not edit it."
		}
	}
	// The Share window polls this; log what it shows only when it changes.
	logOnChange("dashboard_share:"+sanitizeUserIDForPath(claims.UserID)+":"+target.Root+":"+state.DashboardID, "[DASHBOARD_SHARE] event=state user_id=%s kind=%s project=%s dashboard=%s access=%s people=%d public_pages=%d can_share=%t local_only=%t", sanitizeUserIDForPath(claims.UserID), target.Kind, target.ID, state.DashboardID, state.Access, len(state.People), len(state.PublicPages), state.CanShare, state.LocalOnly)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(state)
}
