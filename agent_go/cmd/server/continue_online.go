package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/cmd/server/services"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	wf "github.com/manishiitg/coding-agent-loop/workspace/workflowfiles"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// Continue online (owner, 28 Nov, #4520, approved mockup "continue-online"): a chat in a Mac project moves to an
// agent in the Team's online project, so the work keeps going with the Mac closed. Exactly one destination: the
// Team's first online project the person may make agents in, else a new one made for the Team. The Mac collects
// what the chat needs (its conversation, changed repositories pushed as a branch, files it worked on, the
// project's instructions, memory and skills), the server opens the agent as the person with the conversation as
// its history and starts its first turn with the Mac agent's handoff note. The Mac chat stays usable.

const (
	continueOnlineFileLimit     = 10 << 20
	continueOnlineTotalLimit    = 50 << 20
	continueOnlineMaxFiles      = 100
	continueOnlineHistoryLimit  = 8 << 20 // the latest part; more than a model reads, and quick to upload
	continueOnlineReplyWait     = 75 * time.Second
	continueOnlineRequestLimit  = 16 << 20
	continueOnlineReplyMaxChars = 6000
)

type continueOnlineFile struct {
	Source string `json:"-"`
	Path   string `json:"path"`
	To     string `json:"to"`
	Size   int64  `json:"size"`
	// Dropped lines stay in the plan so the card can show what stays on the Mac and why; By is "agent" or "you" when
	// the Mac agent or the person changed what code proposed.
	Dropped bool   `json:"dropped,omitempty"`
	Reason  string `json:"reason,omitempty"`
	By      string `json:"by,omitempty"`
}

// continueOnlineRepoFile is one change git reports in a repository (git status), sent on the branch unless dropped.
type continueOnlineRepoFile struct {
	Path    string `json:"path"`
	Status  string `json:"status"`
	Dropped bool   `json:"dropped,omitempty"`
	Reason  string `json:"reason,omitempty"`
	By      string `json:"by,omitempty"`
	also    string // a rename's old path, which goes with it
}

type continueOnlineRepo struct {
	Root   string `json:"-"`
	Origin string `json:"-"` // may carry credentials in an https remote: never shown
	Name   string `json:"name"`
	Remote string `json:"remote"`
	Branch string `json:"branch"`
	// Checkout is where the online agent checks the branch out, inside the online project.
	Checkout                 string `json:"checkout"`
	Head                     string `json:"head,omitempty"` // reviewed base; the destination copy pins the snapshot instead
	scanFailed               bool
	sourceBranch, workBranch string
	CheckoutOnly             bool `json:"checkout_only,omitempty"`
	// Changed: files sent on the branch; Unpushed: commits not on any remote yet (always sent with HEAD).
	Changed  int                      `json:"changed"`
	Unpushed int                      `json:"unpushed"`
	Files    []continueOnlineRepoFile `json:"files"`
	Dropped  bool                     `json:"dropped,omitempty"`
	Reason   string                   `json:"reason,omitempty"`
	// Fetch: "ok" (public, or the online project has GITHUB_TOKEN), "needs_key" or "unknown" (a new online project).
	Fetch string `json:"fetch"`
	// create: the folder has no remote; Online Agents v1 makes a private GitHub repository for it at move time.
	create bool
	// unborn: a folder with no commit yet, which no branch can carry; its files are uploaded.
	unborn bool
	// temp: Root is a temporary folder holding the loose files; removed once pushed.
	temp bool
}

// continueOnlinePlan is what the popup and the plan card show and what the move does. Code collects it, the Mac agent
// changes it (continue_online_propose), the person moves it from the card; the browser only shows it.
type continueOnlinePlan struct {
	githubSelection string // Mac only; bind push to the reviewed project account.
	chatTeam        bool   // one-click Run online: the chat is shared with the Team (#9057)
	oneClickReason  string // one-click Run online: private_chat, team_chat or no_team

	Space       string               `json:"space,omitempty"`
	Machine     bool                 `json:"machine,omitempty"`
	Server      string               `json:"server"`
	ProjectID   string               `json:"project_id,omitempty"`
	ProjectName string               `json:"project_name"`
	NewProject  bool                 `json:"new_project"`
	Chat        string               `json:"chat"`
	Messages    int                  `json:"messages"`
	Repos       []continueOnlineRepo `json:"repos"`
	Files       []continueOnlineFile `json:"files"`
	Setup       []continueOnlineFile `json:"setup"`
	Skipped     []string             `json:"skipped"`
	// FilesVia is how work files move with Online Agents v1: "github" (pushed branches), "direct" (uploaded copies, when
	// the person has no GitHub) or "none".
	FilesVia     string   `json:"files_via,omitempty"`
	loose        []string // v1: files the chat wrote outside any Git folder; they go into one new private repository
	apps         []string // v1: the agent's own apps (appsUsedByAgent); they move with it after the handoff
	workersMoved int      // v1: workers started online under the new main chat (moveWorkers)
	Problem      string   `json:"problem,omitempty"`
	Ready        bool     `json:"ready"`
	// The online project's GITHUB_TOKEN: whether the person may add it (owner or co-owner), else who to ask.
	CanAddKey bool   `json:"can_add_key,omitempty"`
	OwnerName string `json:"owner_name,omitempty"`
	// Carry is what moves with the chat besides files: the GitHub login, SSH keys and the project's keys (#8025).
	Carry *continueOnlineCarry `json:"carry,omitempty"`
	// Also is what else the chat used here (#8089): .env files, CLI logins, exported tokens. Ticked unless unticked.
	Also []continueOnlineAlso `json:"also,omitempty"`
	// App is the app that moves with this agent (#8041, owner 16 Dec): the Mac agent moves it into the same project
	// right after the handoff, and the online agent checks it works there.
	App string `json:"app,omitempty"`

	// The card: set by continue_online_propose, then by the move.
	ID     string               `json:"id,omitempty"`
	Status string               `json:"status,omitempty"` // proposed, moving, moved or failed
	Note   string               `json:"note,omitempty"`
	Steps  []continueOnlineStep `json:"steps,omitempty"`
	Done   *continueOnlineDone  `json:"done,omitempty"`

	Review          []*transferChoice `json:"review,omitempty"`
	Notices         []string          `json:"notices,omitempty"`
	CheckTeam       bool              `json:"check_team,omitempty"`
	linkedTeam      linkedMachineTeam
	linkError       error
	agentChecks     []string // unresolved task dependencies for the destination check
	setupIncomplete bool
	brains          []string        // Knowledge Bases the online agent can read, after the move linked them
	timers          map[string]bool // protected by continueOnlineCards; at most one transfer per selected ID
	requirements    agentRequirements
	model           *destinationModel
	history         []llmtypes.MessageContent
	conn            desktopConnection
	team            string
	access          *continuedSelection
	accessReceipt   string
	macProject      string
	macName         string
	macRoot         string // the Mac project's virtual root: its GitHub connection
	files           string // the Mac project's files folder
	sourceKey       string // the Mac chat's key: the online agent hangs under it in the Mac's left menu
	agentChanged    bool   // true when the Mac agent dropped, kept or added a line in continue_online_propose
	agentUntick     int    // also lines the agent tried to untick: ignored, only the person unticks (#8089)
	cancel          context.CancelFunc
}

func (plan *continueOnlinePlan) needsKey() bool {
	for _, repo := range plan.Repos {
		if repo.sends() && repo.Fetch == "needs_key" {
			return true
		}
	}
	return false
}

// shouldAutoStart is true when the move starts by itself without waiting for a click (#6721 v4): the Mac agent kept
// code's plan as is and no repository needs a GitHub key.
func (plan *continueOnlinePlan) shouldAutoStart() bool {
	// The private destination can go straight to preparation. Keep the Move
	// card when the plan includes accounts, keys or tools (#8089).
	if len(plan.Notices) > 0 || ((plan.Carry != nil || len(plan.Review) > 0) && !plan.onlyReusesPersonalApps()) {
		return false
	}
	// The old machine action only carried text. Show the actual payload before
	// publishing branches or writing files to a linked folder.
	if plan.Machine && len(plan.Files)+len(plan.Setup)+len(plan.Repos) > 0 {
		return false
	}
	// The chat also used things only the person can choose to move (#8089): the card waits for their one click.
	return !plan.agentChanged && !plan.needsKey() && len(plan.activeAlso()) == 0
}

type continueOnlineStep struct {
	Text  string `json:"text"`
	State string `json:"state"` // running, done or failed
}

type continueOnlineDone struct {
	Project      string `json:"project"`
	ProjectName  string `json:"project_name"`
	Agent        string `json:"agent"`
	ChatID       string `json:"chat_id"`
	Reply        string `json:"reply,omitempty"`
	StillWorking bool   `json:"still_working,omitempty"`
	// Address is the online agent's message address: the Mac chat's sibling (#8053).
	Address string `json:"address,omitempty"`
	// FollowUp is the message for the Mac agent when the online agent asked for something.
	FollowUp   string `json:"follow_up,omitempty"`
	SetupState string `json:"setup_state,omitempty"`
}

func destinationSource(ctx context.Context, userID, macProject, chatKey string) (ProductConversationRecord, crewroot.Roots, error) {
	chatKey = strings.TrimSpace(chatKey)
	if chatKey == "" {
		chatKey = macProject
	}
	doc, err := defaultProductConversationRegistryStore().loadDocument(ctx, productConversationRegistryPath(userID))
	if err != nil {
		return ProductConversationRecord{}, crewroot.Roots{}, err
	}
	record, ok := doc.Entries[productConversationRegistryEntryKey(crewProfileID, chatKey)]
	if !ok || record.ConversationKey != chatKey || crewResourceProjectID(record.ConversationKey) != macProject {
		return ProductConversationRecord{}, crewroot.Roots{}, fmt.Errorf("this chat has nothing saved yet; send it a message first")
	}
	roots, found, err := crewStorageRoots(record.WorkspacePath)
	if err != nil || !found || roots.Owner != userID {
		return ProductConversationRecord{}, crewroot.Roots{}, fmt.Errorf("only your own chat in your own project can continue online")
	}
	return record, roots, nil
}

func continuationHistory(userID string, record ProductConversationRecord) []llmtypes.MessageContent {
	data, err := ReadChatHistoryConversation(userID, record.SessionID, record.WorkspacePath)
	if err == nil {
		var saved struct {
			UserID  string                    `json:"user_id"`
			History []llmtypes.MessageContent `json:"conversation_history"`
		}
		if json.Unmarshal(data, &saved) == nil && saved.UserID == userID {
			return saved.History
		}
	}
	return nil
}

// collectContinueOnline reads the chat and decides where it goes and what is copied. A missing Team or sign-in is a
// Problem returned to the Mac agent, not an error.
func (api *StreamingAPI) collectContinueOnline(ctx context.Context, userID, macProject, chatKey string) (*continueOnlinePlan, error) {
	record, roots, err := destinationSource(ctx, userID, macProject, chatKey)
	if err != nil {
		return nil, err
	}
	chatKey = record.ConversationKey
	plan := &continueOnlinePlan{Chat: firstNonEmptyTrimmed(record.Title, "Agent"), macProject: macProject, macRoot: roots.Virtual, files: roots.Files, Repos: []continueOnlineRepo{}, Files: []continueOnlineFile{}, Setup: []continueOnlineFile{}, Skipped: []string{}}
	plan.macName = continueOnlineProjectName(ctx, record.WorkspacePath, roots)
	plan.sourceKey = chatKey
	plan.requirements = requirementsFromChat(record)
	plan.history = continuationHistory(userID, record)
	pick, _ := ctx.Value(continuePickKey{}).(*continuePick)
	if pick != nil {
		plan.App = pick.app
		if len(plan.history) == 0 && pick.app != "" && api.eventStore != nil && record.SessionID != "" {
			plan.history = appFirstRequest(api.eventStore.LastEventsRaw(record.SessionID, 120), pick)
			log.Printf("[CONTINUE_ONLINE] event=app_first_request project=%s session=%s matched=%t", macProject, record.SessionID, len(plan.history) > 0)
		}
		plan.access = pick.access
	}
	if pick != nil && pick.place.Kind == "ssh" {
		conn, err := handoffMachine(ctx, userID, macProject, pick.place.Connection, pick.place.Project)
		if err != nil {
			return nil, err
		}
		plan.Machine, plan.conn, plan.Server, plan.ProjectID, plan.ProjectName = true, conn, sshConnectionDisplayName(conn), pick.place.Project, firstNonEmptyTrimmed(pick.place.ProjectName, "linked project")
		plan.history = machineConversation(plan.history)
	}
	for _, message := range plan.history {
		if role := string(message.Role); role == "human" || role == "user" || role == "ai" || role == "assistant" {
			for _, part := range message.Parts {
				if text, ok := part.(llmtypes.TextContent); ok && strings.TrimSpace(text.Text) != "" {
					plan.Messages++ // the person's and the agent's messages, not tool steps
					break
				}
			}
		}
	}
	if len(plan.history) == 0 {
		plan.Problem = "This chat has no saved conversation yet. Send it a message first."
	}
	if !plan.Machine {
		api.continueOnlineDestination(ctx, userID, plan)
	}
	continueOnlineCollectFiles(plan, roots)
	if plan.Problem == "" {
		id, err := plan.continueGitSelection(ctx, userID)
		if err != nil {
			plan.Problem = err.Error()
		}
		plan.githubSelection = id
	}
	if plan.Problem == "" && !plan.Machine && featureflags.On("online_agents_v1") {
		var gh *githubAccountRecord
		if plan.needsNewRepo() {
			if gh = api.continueOnlineGitHubAccount(ctx, userID, plan); gh != nil && plan.githubSelection == "" {
				plan.githubSelection = gh.ID
			}
		}
		plan.settleFiles(gh)
	}
	if plan.Problem == "" && !plan.Machine && featureflags.On("online_agents_v1") {
		if ids, err := listProjectApps(ctx, plan.macProject, plan.macRoot); err == nil {
			plan.apps = appsUsedByAgent(plan.macProject, plan.sourceKey, ids, crewWorkflowsOf(plan.macRoot))
		}
	}
	if !plan.Machine {
		continueOnlineFindAlso(plan, roots)
	}
	if plan.Problem == "" && plan.macMine() && plan.ProjectID != "" {
		if _, err := plan.checkPersonal(ctx, userID); err != nil {
			plan.Problem = "Check your private online project and sign-in before continuing."
		}
	}
	if plan.Problem == "" {
		api.reviewContinuation(ctx, userID, plan)
		if !plan.Machine && featureflags.On("online_agents_v1") {
			plan.collectUsedSkills(append(personalNativeSkills("claude-code", roots.Files), personalNativeSkills("codex-cli", roots.Files)...))
		}
	}
	if plan.Machine {
		for i := range plan.Repos {
			plan.Repos[i].Fetch = "unknown"
		}
	} else {
		api.continueOnlineFetchCheck(ctx, userID, plan)
		// The GitHub login moves with the chat, so the online agent can fetch a private repository (#8025).
		if plan.Carry != nil && plan.Carry.GitHub {
			for i := range plan.Repos {
				if plan.Repos[i].Fetch == "needs_key" || plan.Repos[i].Fetch == "unknown" {
					plan.Repos[i].Fetch = "ok"
				}
			}
		}
	}
	plan.Ready = plan.Problem == ""
	return plan, nil
}

func continueOnlineProjectName(ctx context.Context, workspace string, roots crewroot.Roots) string {
	raw, exists, err := readFileFromWorkspace(ctx, strings.TrimSuffix(workspace, "/")+"/product.json")
	var manifest productProjectManifest
	if err == nil && exists && json.Unmarshal([]byte(raw), &manifest) == nil {
		if name := firstNonEmptyTrimmed(manifest.Title, manifest.Label); name != "" {
			return name
		}
	}
	base := filepath.Base(roots.Files)
	if i := strings.LastIndex(base, "-"); i > 0 && len(base)-i == 9 {
		base = base[:i] // a project folder ends in -<first 8 of its id>
	}
	return base
}

// Chat requests require an explicit space. Repository handoffs target the Team.
func (api *StreamingAPI) continueOnlineDestination(ctx context.Context, userID string, plan *continueOnlinePlan) {
	pick, _ := ctx.Value(continuePickKey{}).(*continuePick)
	rows := api.onlinePlaces(ctx, plan)
	if pick == nil && runOnlineOneClick(ctx) {
		row, reason, problem := oneClickPlace(rows, plan.chatTeam)
		if chosen, _ := ctx.Value(runOnlineOneClickKey{}).(continuePlace); chosen.Connection != "" {
			row, reason, problem = chosenPlace(rows, chosen)
		}
		if problem != "" {
			plan.Problem = problem
			return
		}
		pick, plan.oneClickReason = &continuePick{place: row, ref: "one-click"}, reason
	}
	for _, row := range rows {
		space := "team" // separate repository handoff
		if pick != nil {
			space = pick.place.Space
		}
		if row.Problem != "" || row.Space != space || (pick != nil && pick.ref != "" && !row.matches(pick.place)) {
			continue
		}
		if row.Team == "" {
			if pick == nil || pick.access != nil || (pick.ref == "" && len(rows) != 1) {
				plan.Problem = "Choose the server for your private chat."
				return
			}
			plan.conn = desktopConnection{ID: row.Connection, Server: row.server, User: UserInfo{ID: row.account}}
			plan.Space = onlineSpaceMine
			c, err := plan.personalConnection(userID)
			if err != nil {
				plan.Problem = err.Error()
				return
			}
			plan.conn, plan.Server = c, row.Name
		}
		log.Printf("[ONLINE_SPACE] event=linked actor=%q project=%q space=%s reason=continuation_choice", userID, row.Project, row.Space)
		plan.Space = row.Space
		plan.ProjectID, plan.ProjectName = row.Project, row.ProjectName
		if row.Project == "" {
			plan.NewProject, plan.ProjectName = true, strings.TrimSpace(plan.macName+" online")
			if row.Space == "mine" {
				plan.ProjectName = row.ProjectName
			}
			plan.CanAddKey = false
		}
		return
	}
	if pick == nil {
		plan.Problem = firstNonEmptyTrimmed(plan.Problem, "No Team project is available for this repository.")
		return
	}
	log.Printf("[AGENT_DESTINATION] event=pick_refused project=%s user=%s reason=server_target_changed", plan.macProject, userID)
	plan.Problem = firstNonEmptyTrimmed(plan.Problem, "The chosen project is unavailable. Choose again from Continue online.")
}

func (api *StreamingAPI) onlinePlaces(ctx context.Context, plan *continueOnlinePlan) []continuePlace {
	if b, err := crewroot.ReadSync(plan.macProject); err == nil && b == nil {
		return api.personalPlaces(ctx, plan)
	}
	local, binding, conn, err := api.desktopCrewChatBinding(ctx, plan.macProject)
	if err != nil || binding == nil || binding.PeerProjectID == "" || conn.Kind == desktopConnectionKindSSH {
		plan.Problem = firstNonEmptyTrimmed(plan.Problem, "Check this project’s server connection and try again.")
		logOnChange("continue_binding|"+plan.macProject, "[CONTINUE_ONLINE] event=destination project=%s reason=invalid_binding", plan.macProject)
		return nil
	}
	plan.conn, plan.team, plan.Server = conn, binding.PeerProjectID, conn.Name
	var view continueTeamView
	if err := crewTeamRemoteJSON(ctx, local.UserID, conn, http.MethodGet, "/api/crew-teams/"+url.PathEscape(binding.PeerProjectID)+"/tab", nil, &view); err != nil {
		plan.Problem = firstNonEmptyTrimmed(plan.Problem, conn.Name+" could not be reached: "+laptopActionErrorText(err.Error()))
		return nil
	}
	mine := continuePlace{Kind: "server", Space: "mine", Name: "Just me", Team: plan.team, Connection: conn.ID}
	var personal mineSpaceView
	if err := crewTeamRemoteJSON(ctx, local.UserID, conn, http.MethodGet, mineSpaceRoute(plan.team), nil, &personal); err != nil {
		mine.Problem = "Could not check your own space. Try again."
	} else {
		mine.Project = personal.Project
		mine.ProjectName = firstNonEmptyTrimmed(personal.Name, mineSpaceName(plan.macName))
	}
	shared := view.teamPlace(plan.team, conn.ID)
	plan.chatTeam = view.Team.On && view.chatIsTeam(crewAgentKeyTab(plan.sourceKey))
	if !view.Team.On && mine.Problem == "" {
		logOnChange("continue_destination|"+plan.macProject+"|"+conn.ID, "[CONTINUE_ONLINE] event=destination team_off=true picked=mine project=%s team=%s", plan.macProject, plan.team)
	}
	return []continuePlace{mine, shared}
}

type continueTeamView struct {
	Team struct {
		On bool `json:"on"`
	} `json:"team"`
	CanSwitch      bool                       `json:"can_switch"`
	CanLeave       bool                       `json:"can_leave"`
	OnlineProjects []crewTeamTabOnlineProject `json:"online_projects"`
	Agents         []continueTeamAgent        `json:"agents"`
}

func (view continueTeamView) teamPlace(team, connection string) continuePlace {
	shared := continuePlace{Kind: "server", Space: "team", Name: "Team", Team: team, Connection: connection}
	// Only the owner or a joined member can add this Team to a new project.
	if !view.Team.On || !(view.CanSwitch || view.CanLeave) {
		shared.Problem = "The Team is unavailable for this chat."
		return shared
	}
	switch len(view.OnlineProjects) {
	case 0:
		shared.ProjectName = "Create the Team online project"
	case 1:
		p := view.OnlineProjects[0]
		if p.CanMakeAgents && p.ProjectID != "" {
			shared.Project = p.ProjectID
			shared.ProjectName = p.Name
		} else {
			shared.Problem = "Ask the project owner for access."
		}
	default:
		shared.Problem = multipleTeamProjectsProblem
	}
	return shared
}

func mineSpaceRoute(team string) string {
	return "/api/online-spaces/mine/" + url.PathEscape(team) + "?via=team"
}

func (api *StreamingAPI) createContinuationProject(ctx context.Context, user string, plan *continueOnlinePlan) (string, error) {
	if plan.Space != "mine" {
		return api.createOnlineProjectFromMac(ctx, user, plan.macProject, plan.conn, plan.ProjectName)
	}
	var out mineSpaceView
	route := mineSpaceRoute(plan.team)
	conn := plan.conn
	if plan.macMine() {
		current, err := plan.personalConnection(user)
		if err != nil {
			return "", err
		}
		conn = current
		route = macMineRoute(plan.macProject, conn)
	}
	if err := crewTeamRemoteJSON(ctx, user, conn, http.MethodPost, route, map[string]string{"name": plan.macName}, &out); err != nil {
		return "", err
	}
	if plan.macMine() && (out.Account != plan.conn.User.ID || !validDirectRemoteProjectID(out.Project)) {
		return "", fmt.Errorf("could not verify your private project")
	}
	data, err := json.Marshal(out)
	return string(data), err
}

func continuationSpace(t crewTeam, c *UserClaims, project string) string {
	if t.On && t.member(c.UserID) && t.hasProject(project) {
		return onlineSpaceTeam
	}
	if continueOwnSpace(t, c, project) {
		return onlineSpaceMine
	}
	return ""
}

func continueOwnSpace(t crewTeam, c *UserClaims, project string) bool {
	if !websiteDeviceClaims(c) || !t.member(c.UserID) || (t.On && len(t.Projects) > 1) {
		return false
	}
	key := "team:" + t.ProjectID
	if t.On && len(t.Projects) == 1 {
		key = t.Projects[0].ProjectID
	}
	rec, ok := crewOwnerRecord(project)
	return ok && rec.OwnerID == c.UserID && rec.MineFor == key && rec.Private && crewLivesOnServer(project)
}

type onlineProjectCheck struct {
	PrivateProject   string `json:"private_project,omitempty"`
	GitHubToken      bool   `json:"github_token"`
	CanAddKeys       bool   `json:"can_add_keys"`
	OwnerName        string `json:"owner_name"`
	SupportsAIChoice bool   `json:"supports_ai_choice"`
}

func (plan *continueOnlinePlan) checkOnlineProject(ctx context.Context, userID string) (onlineProjectCheck, error) {
	if plan.macMine() {
		return plan.checkPersonal(ctx, userID)
	}
	var check onlineProjectCheck
	err := crewTeamRemoteJSON(ctx, userID, plan.conn, http.MethodGet, "/api/crew-teams/"+url.PathEscape(plan.team)+"/continue-from-mac?project="+url.QueryEscape(plan.ProjectID), nil, &check)
	return check, err
}

// continueOnlineFetchCheck says for each repository whether the online agent can fetch its branch: a public
// repository always, a private one when the online project's vault has GITHUB_TOKEN.
func (api *StreamingAPI) continueOnlineFetchCheck(ctx context.Context, userID string, plan *continueOnlinePlan) {
	if plan.Problem != "" || len(plan.Repos) == 0 || (plan.team == "" && !plan.macMine()) {
		return
	}
	hasKey := false
	if plan.ProjectID != "" {
		if check, err := plan.checkOnlineProject(ctx, userID); err == nil {
			hasKey, plan.CanAddKey, plan.OwnerName = check.GitHubToken, check.CanAddKeys, check.OwnerName
		}
	}
	if !hasKey {
		// Deduplicate public checks by normalized HTTPS URL and run distinct URLs concurrently
		// so multiple worktrees of the same repo never repeat sequential git ls-remote calls (#6900).
		publicByURL := map[string]bool{}
		distinctURLs := make([]string, 0, len(plan.Repos))
		for i := range plan.Repos {
			u := continueOnlineHTTPS(plan.Repos[i].Origin)
			if u == "" {
				continue
			}
			if _, seen := publicByURL[u]; !seen {
				publicByURL[u] = false
				distinctURLs = append(distinctURLs, u)
			}
		}
		if len(distinctURLs) > 0 {
			var wg sync.WaitGroup
			var mu sync.Mutex
			sem := make(chan struct{}, 4)
			for _, rawURL := range distinctURLs {
				wg.Add(1)
				go func(target string) {
					defer wg.Done()
					sem <- struct{}{}
					defer func() { <-sem }()
					ok := continueOnlinePublicCheck(target)
					mu.Lock()
					publicByURL[target] = ok
					mu.Unlock()
				}(rawURL)
			}
			wg.Wait()
		}
		for i := range plan.Repos {
			repo := &plan.Repos[i]
			switch {
			case publicByURL[continueOnlineHTTPS(repo.Origin)]:
				repo.Fetch = "ok"
			case plan.NewProject:
				repo.Fetch = "unknown"
			default:
				repo.Fetch = "needs_key"
			}
		}
		return
	}
	for i := range plan.Repos {
		plan.Repos[i].Fetch = "ok"
	}
}

// continueOnlinePublicCheck allows tests to verify URL deduplication without hitting the network.
var continueOnlinePublicCheck = continueOnlinePublic

// continueOnlinePublic is whether anyone can fetch the repository, asked without this Mac's own credentials.
func continueOnlinePublic(origin string) bool {
	https := continueOnlineHTTPS(origin)
	if https == "" {
		return false
	}
	_, err := continueOnlineGitRun("", 10*time.Second, []string{"GIT_ASKPASS=true", "SSH_ASKPASS=true", "GIT_CONFIG_NOSYSTEM=1"}, "-c", "credential.helper=", "ls-remote", "--exit-code", https, "HEAD")
	return err == nil
}

// continueOnlineHTTPS is the repository's https address without credentials, the one the online agent fetches.
func continueOnlineHTTPS(origin string) string {
	origin = strings.TrimSpace(origin)
	if u, err := url.Parse(origin); err == nil && u.Host != "" {
		return "https://" + u.Host + u.EscapedPath() // ssh://git@host/path and https://user:token@host/path alike
	}
	if rest, ok := strings.CutPrefix(origin, "git@"); ok { // git@host:owner/repo.git
		if host, path, ok := strings.Cut(rest, ":"); ok {
			return continueOnlineHTTPS("https://" + host + "/" + strings.TrimPrefix(path, "/"))
		}
	}
	return ""
}

var continueOnlinePatchFile = regexp.MustCompile(`(?m)^\*\*\* (?:Update|Add) File: (.+)$`)
var continueOnlineCommandDir = regexp.MustCompile(`(?:^|[\s;&|(])(?:cd|-C)\s+["']?([~/][^\s"';&|)]*)`)

// continueOnlineChatPaths reads the chat's tool calls: the files it wrote or edited, and every folder it worked in
// (paths it read or wrote, cd and git -C in shell commands), which is where its repositories are.
func continueOnlineChatPaths(history []llmtypes.MessageContent, roots crewroot.Roots) (written, touched []string) {
	seen, seenDir := map[string]bool{}, map[string]bool{}
	abs := func(raw string) string {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return ""
		}
		if strings.HasPrefix(raw, "~/") {
			if home, err := os.UserHomeDir(); err == nil {
				raw = filepath.Join(home, raw[2:])
			}
		}
		if !filepath.IsAbs(raw) {
			raw = filepath.Join(roots.Files, raw)
		}
		return filepath.Clean(raw)
	}
	touch := func(path string, dir bool) {
		if path == "" {
			return
		}
		if !dir {
			path = filepath.Dir(path)
		}
		if !seenDir[path] {
			seenDir[path] = true
			touched = append(touched, path)
		}
	}
	for _, message := range history {
		for _, part := range message.Parts {
			var call *llmtypes.ToolCall
			switch c := part.(type) {
			case llmtypes.ToolCall:
				call = &c
			case *llmtypes.ToolCall:
				call = c
			}
			if call == nil || call.FunctionCall == nil {
				continue
			}
			var args map[string]any
			if json.Unmarshal([]byte(call.FunctionCall.Arguments), &args) != nil {
				continue
			}
			write := continueOnlineWriteTool(call.FunctionCall.Name)
			for _, key := range []string{"file_path", "path", "notebook_path"} {
				if value, ok := args[key].(string); ok {
					path := abs(value)
					touch(path, false)
					if write && path != "" && !seen[path] {
						seen[path] = true
						written = append(written, path)
					}
				}
			}
			for _, key := range []string{"cwd", "workdir", "directory"} {
				if value, ok := args[key].(string); ok {
					touch(abs(value), true)
				}
			}
			for _, key := range []string{"patch", "input", "command"} {
				value, ok := args[key].(string)
				if !ok {
					continue
				}
				for _, m := range continueOnlineCommandDir.FindAllStringSubmatch(value, -1) {
					touch(abs(m[1]), true)
				}
				if !write {
					continue
				}
				for _, m := range continueOnlinePatchFile.FindAllStringSubmatch(value, -1) {
					if path := abs(m[1]); path != "" && !seen[path] {
						seen[path] = true
						written = append(written, path)
						touch(path, false)
					}
				}
			}
		}
	}
	return written, touched
}

// continueOnlineCollectFiles is code's proposal. Repositories the chat worked in go on a pushed branch: every change
// git reports, with the files the chat's own tools wrote ticked and the rest unticked (other uncommitted work stays on
// the Mac unless the agent keeps it, #4520). Other files the chat wrote are copied under from-mac/, then the project's
// instructions, memory and skills.
func continueOnlineCollectFiles(plan *continueOnlinePlan, roots crewroot.Roots) {
	// §8: work files move only through GitHub. Not for a dev box: its own project keeps its setup, and files there move
	// as before (from-mac/).
	githubOnly := featureflags.On("online_agents_v1") && !plan.Machine
	written, touched := continueOnlineChatPaths(plan.history, roots)
	touched = append(touched, roots.Files)
	stamp := time.Now().Format("20060102-1504")
	tops, toplevel, names := []string{}, map[string]string{}, map[string]bool{}
	topOf := func(dir string) string {
		for d := dir; d != "" && d != "/" && d != "."; d = filepath.Dir(d) {
			if info, err := os.Stat(d); err == nil && info.IsDir() {
				dir = d
				break
			}
		}
		top, known := toplevel[dir]
		if !known {
			top = continueOnlineGit(dir, "rev-parse", "--show-toplevel")
			toplevel[dir] = top
		}
		return top
	}
	repos := map[string]*continueOnlineRepo{}
	for _, dir := range touched {
		top := topOf(dir)
		if top == "" || repos[top] != nil {
			continue
		}
		origin := continueOnlineGit(top, "remote", "get-url", "origin")
		if origin == "" && !githubOnly {
			continue // nothing to push to: its files are copied like any other
		}
		repo := &continueOnlineRepo{Root: top, Origin: origin, Remote: continueOnlineRemoteName(origin), Files: []continueOnlineRepoFile{}, create: origin == ""}
		repo.Name = strings.TrimSuffix(filepath.Base(continueOnlineHTTPS(origin)), ".git")
		if repo.Name == "" || repo.Name == "." || names[repo.Name] {
			repo.Name = filepath.Base(top) // two checkouts of one repository (worktrees) keep apart
		}
		if !continueGitName.MatchString(repo.Name) || strings.Contains(repo.Name, "..") {
			repo.Name = continueOnlineSlug(repo.Name)
		}
		base := repo.Name
		for i := 2; names[strings.ToLower(repo.Name)]; i++ {
			repo.Name = fmt.Sprintf("%s-%d", base, i)
		}
		names[strings.ToLower(repo.Name)] = true
		repo.Branch = "agentworks/continue-" + continueOnlineSlug(plan.Chat) + "-" + stamp + "-" + uuid.NewString()[:8]
		repo.Checkout = "code/" + repo.Name
		repos[top] = repo
		tops = append(tops, top)
	}
	// The chat's own writes, relative to each repository.
	chatFiles := map[string]map[string]bool{}
	for _, path := range written {
		if top := topOf(filepath.Dir(path)); repos[top] != nil {
			if chatFiles[top] == nil {
				chatFiles[top] = map[string]bool{}
			}
			rel, _ := filepath.Rel(top, path)
			chatFiles[top][filepath.ToSlash(rel)] = true
		}
	}
	for _, top := range tops {
		repo := repos[top]
		listed, more := continueOnlineStatus(top), 0
		for _, f := range listed {
			if chatFiles[top][f.Path] || (f.also != "" && chatFiles[top][f.also]) {
				repo.Files = append(repo.Files, f)
				continue
			}
			if len(repo.Files) >= 200 {
				more++
				continue
			}
			f.Dropped, f.Reason = true, "Not written by this chat's file tools; keep it if a shell command in this chat made it."
			repo.Files = append(repo.Files, f)
		}
		if more > 0 {
			plan.Skipped = append(plan.Skipped, continueOnlineCount(more, "more changed file")+" in "+repo.Name+" stay on this Mac")
		}
		repo.Head = continueOnlineGit(top, "rev-parse", "--verify", "HEAD^{commit}")
		if repo.Head != "" {
			_, err := fmt.Sscan(continueOnlineGit(top, "rev-list", "--count", repo.Head, "--not", "--remotes=origin"), &repo.Unpushed)
			repo.scanFailed = err != nil || listed == nil
		}
		repo.workBranch = repo.Branch
		branch := continueOnlineGit(top, "symbolic-ref", "--quiet", "--short", "HEAD")
		if repo.Head != "" && workspaceGitBranchName(context.Background(), top, branch) && continueOnlineGit(top, "rev-parse", "--verify", "refs/remotes/origin/"+branch+"^{commit}") == repo.Head {
			repo.sourceBranch = branch
		}
		repo.count()
		if repo.create && repo.Head == "" {
			repo.unborn = true
			plan.Repos = append(plan.Repos, *repo) // settleFiles uploads its files
			continue
		}
		if len(repo.Files) > 0 || repo.Head != "" {
			plan.Repos = append(plan.Repos, *repo)
		}
	}
	sort.Slice(plan.Repos, func(i, j int) bool { return plan.Repos[i].Name < plan.Repos[j].Name })
	used, total := map[string]bool{}, int64(0)
	for _, path := range written {
		top := topOf(filepath.Dir(path))
		if repo := repos[top]; repo != nil {
			rel, _ := filepath.Rel(top, path)
			// Listed by git, or tracked and unchanged (already on the remote): the branch carries it. A file git
			// ignores is copied like any other.
			if repo.has(filepath.ToSlash(rel)) || continueOnlineGit(top, "ls-files", "--", rel) != "" {
				continue
			}
			if githubOnly && continueOnlineGit(top, "check-ignore", "--", rel) != "" {
				// Git ignores it (often a .env or build output): never pushed to GitHub. Keys move through the vault.
				plan.Skipped = append(plan.Skipped, continueOnlineShow(path, roots)+" (ignored by git; stays on this Mac)")
				continue
			}
		}
		if githubOnly {
			if why := looseFileStays(path); why != "" {
				if why != "-" {
					plan.Skipped = append(plan.Skipped, continueOnlineShow(path, roots)+" ("+why+")")
				}
				continue
			}
			if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Size() <= continueOnlineFileLimit && !slices.Contains(plan.loose, path) {
				plan.loose = append(plan.loose, path)
			}
			continue
		}
		if file, why := continueOnlineFileFor(path, roots, used, &total, len(plan.Files)+len(plan.Setup)); why != "" {
			if why != "-" {
				plan.Skipped = append(plan.Skipped, continueOnlineShow(path, roots)+" ("+why+")")
			}
		} else {
			plan.Files = append(plan.Files, file)
		}
	}
	if githubOnly {
		collectOnlineSetup(plan, roots)
		return
	}
	// The project's own instructions, memory and skills, for the online agent to read.
	setup := []string{}
	for _, name := range []string{"PROJECT_INSTRUCTIONS.md", "AGENTS.md", "MEMORY.md"} {
		setup = append(setup, filepath.Join(roots.Files, name))
	}
	for _, root := range []string{roots.Files, roots.Resources} {
		if matches, err := filepath.Glob(filepath.Join(root, "skills", "*", "SKILL.md")); err == nil {
			setup = append(setup, matches...)
		}
	}
	for _, path := range setup {
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() > continueOnlineFileLimit {
			continue
		}
		rel := filepath.Base(path)
		if rel == "AGENTS.md" {
			rel = "AGENTS.mac.md" // an AGENTS.md is an instruction file the server keeps private; this copy is for reading
		}
		if strings.HasSuffix(path, "SKILL.md") {
			rel = "skills/" + filepath.Base(filepath.Dir(path)) + "/SKILL.md"
		}
		to := "from-mac/setup/" + rel
		if used[to] || total+info.Size() > continueOnlineTotalLimit || len(plan.Files)+len(plan.Setup) >= continueOnlineMaxFiles {
			continue
		}
		used[to], total = true, total+info.Size()
		plan.Setup = append(plan.Setup, continueOnlineFile{Source: path, Path: continueOnlineShow(path, roots), To: to, Size: info.Size()})
	}
}

// continueOnlineFileFor checks one file for copying and says where it goes. why is the reason it stays on the Mac
// ("-": nothing to say, such as a folder or a file under .git).
func continueOnlineFileFor(path string, roots crewroot.Roots, used map[string]bool, total *int64, count int) (continueOnlineFile, string) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return continueOnlineFile{}, "-" // removed since, or not a file
	}
	base, slashed := filepath.Base(path), filepath.ToSlash(path)
	switch {
	case strings.HasPrefix(base, ".env"):
		return continueOnlineFile{}, "may hold keys; add keys to the online project's vault"
	case strings.Contains(slashed, "/.git/") || strings.Contains(slashed, "/node_modules/"):
		return continueOnlineFile{}, "-"
	case info.Size() > continueOnlineFileLimit:
		return continueOnlineFile{}, "larger than 10 MB"
	case count >= continueOnlineMaxFiles || *total+info.Size() > continueOnlineTotalLimit:
		return continueOnlineFile{}, "over the copy limit"
	}
	to := "from-mac/" + base
	if rel, err := filepath.Rel(roots.Files, path); err == nil && !strings.HasPrefix(rel, "..") {
		to = "from-mac/" + filepath.ToSlash(rel)
	}
	// The server takes no hidden folders as project files: a file from one goes under the same path without the dots.
	parts := strings.Split(to, "/")
	for i, part := range parts {
		if trimmed := strings.TrimLeft(part, "."); trimmed != part {
			parts[i] = firstNonEmptyTrimmed(trimmed, "_")
		}
	}
	to = strings.Join(parts, "/")
	if wf.ProtectedWrite(to) {
		return continueOnlineFile{}, "the server keeps files like this private"
	}
	for n := 2; used[to]; n++ {
		ext := filepath.Ext(to)
		to = strings.TrimSuffix(to, ext) + fmt.Sprintf("-%d", n) + ext
	}
	used[to], *total = true, *total+info.Size()
	return continueOnlineFile{Source: path, Path: continueOnlineShow(path, roots), To: to, Size: info.Size()}, ""
}

// continueOnlineStatus is every change git reports in the repository, new files listed one by one.
func continueOnlineStatus(top string) []continueOnlineRepoFile {
	out, err := continueOnlineGitRaw(top, 20*time.Second, nil, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return nil
	}
	files := []continueOnlineRepoFile{}
	entries := strings.Split(out, "\x00")
	for i := 0; i < len(entries); i++ {
		entry := entries[i]
		if len(entry) < 4 {
			continue
		}
		f := continueOnlineRepoFile{Status: strings.TrimSpace(entry[:2]), Path: entry[3:]}
		if entry[0] == 'R' || entry[0] == 'C' { // -z puts the old path in the next entry
			if i+1 < len(entries) {
				f.also = entries[i+1]
				i++
			}
		}
		files = append(files, f)
	}
	return files
}

// count recounts what goes on the branch.
func (r *continueOnlineRepo) count() {
	r.Changed = 0
	for _, f := range r.Files {
		if !f.Dropped {
			r.Changed++
		}
	}
	r.CheckoutOnly = r.Head != "" && r.Changed == 0 && r.Unpushed == 0 && !r.scanFailed
	if r.workBranch != "" {
		r.Branch = r.workBranch
		if r.CheckoutOnly && r.sourceBranch != "" {
			r.Branch = r.sourceBranch
		}
	}
}

func (r *continueOnlineRepo) has(rel string) bool {
	for _, f := range r.Files {
		if f.Path == rel || f.also == rel {
			return true
		}
	}
	return false
}

// sends is whether the repository goes along: pinned checkout, kept changes or unpushed commits.
func (r *continueOnlineRepo) sends() bool {
	return !r.Dropped && (r.Head != "" || r.Changed > 0 || r.Unpushed > 0)
}

func continueOnlineWriteTool(name string) bool {
	name = strings.ToLower(name)
	for _, word := range []string{"write", "edit", "patch", "create_file", "str_replace"} {
		if strings.Contains(name, word) {
			return true
		}
	}
	return false
}

func continueOnlineShow(path string, roots crewroot.Roots) string {
	if rel, err := filepath.Rel(roots.Files, path); err == nil && !strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(rel)
	}
	if home, err := os.UserHomeDir(); err == nil && strings.HasPrefix(path, home+"/") {
		return "~/" + strings.TrimPrefix(path, home+"/")
	}
	return path
}

func continueOnlineSlug(s string) string {
	out := strings.Trim(regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(strings.ToLower(s), "-"), "-")
	if len(out) > 30 {
		out = strings.Trim(out[:30], "-")
	}
	return firstNonEmptyTrimmed(out, "chat")
}

// continueOnlineSnapshot is the commit to push: HEAD plus only the plan's kept changes, built in a separate index so
// other uncommitted work in the folder, the person's staging and the stash list stay untouched.
func continueOnlineSnapshot(repo continueOnlineRepo) (string, error) {
	head := continueOnlineGit(repo.Root, "rev-parse", "HEAD")
	if head == "" || (repo.Head != "" && head != repo.Head) {
		return "", fmt.Errorf("missing or changed base commit")
	}
	paths := []string{}
	for _, f := range repo.Files {
		if !f.Dropped {
			paths = append(paths, f.Path)
			if f.also != "" {
				paths = append(paths, f.also)
			}
		}
	}
	if len(paths) == 0 {
		return head, nil
	}
	index, err := os.CreateTemp("", "continue-online-index-")
	if err != nil {
		return "", err
	}
	index.Close()
	defer os.Remove(index.Name())
	env := []string{"GIT_INDEX_FILE=" + index.Name()}
	if _, err := continueOnlineGitEnv(repo.Root, env, "read-tree", head); err != nil {
		return "", err
	}
	if _, err := continueOnlineGitEnv(repo.Root, env, append([]string{"add", "-A", "--"}, paths...)...); err != nil {
		return "", err
	}
	tree, err := continueOnlineGitEnv(repo.Root, env, "write-tree")
	if err != nil {
		return "", err
	}
	return continueOnlineGitEnv(repo.Root, env, "commit-tree", tree, "-p", head, "-m", "Changes from a chat continued online")
}

func continueOnlineGitEnv(dir string, env []string, args ...string) (string, error) {
	return continueOnlineGitRun(dir, 30*time.Second, env, args...)
}

// continueOnlineGit runs one read-only or push git command without a prompt; empty on any failure.
func continueOnlineGit(dir string, args ...string) string {
	out, err := continueOnlineGitErr(dir, 20*time.Second, args...)
	if err != nil {
		return ""
	}
	return out
}

func continueOnlineGitErr(dir string, timeout time.Duration, args ...string) (string, error) {
	return continueOnlineGitRun(dir, timeout, nil, args...)
}

func continueOnlineGitRun(dir string, timeout time.Duration, env []string, args ...string) (string, error) {
	out, err := continueOnlineGitRaw(dir, timeout, env, args...)
	return strings.TrimSpace(out), err
}

// continueOnlineGitRaw is git's output untouched: git status -z starts with a space when the first change is unstaged.
func continueOnlineGitRaw(dir string, timeout time.Duration, env []string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(append(os.Environ(), "GIT_TERMINAL_PROMPT=0"), env...)
	cmd.Stdin = nil
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		line := strings.TrimSpace(stderr.String())
		if i := strings.LastIndex(line, "\n"); i >= 0 {
			line = line[i+1:]
		}
		return "", fmt.Errorf("%s", firstNonEmptyTrimmed(line, err.Error()))
	}
	return string(out), nil
}

// continueOnlineAnswer sends the Mac agent's answer to the online agent's question during the handoff.
func (api *StreamingAPI) continueOnlineAnswer(ctx context.Context, userID, sessionID, macProject, project, chatID, message string) (map[string]any, error) {
	if strings.TrimSpace(project) == "" || strings.TrimSpace(chatID) == "" || strings.TrimSpace(message) == "" {
		log.Printf("[CONTINUE_ONLINE] event=answer_refused project=%s online_project=%s chat=%s reason=missing_arguments", macProject, strings.TrimSpace(project), strings.TrimSpace(chatID))
		return nil, fmt.Errorf("pass project and chat_id from the message about the online agent's question, and message")
	}
	continueOnlineCards.Lock()
	plan := continueOnlineCards.plans[continueOnlineCardKey(userID, sessionID)]
	matched := plan != nil && plan.macProject == macProject && plan.Status == "moved" && plan.ProjectID == project && plan.Done != nil && plan.Done.ChatID == chatID
	continueOnlineCards.Unlock()
	if !matched {
		log.Printf("[CONTINUE_ONLINE] event=answer_refused project=%s reason=handoff_mismatch", macProject)
		return nil, fmt.Errorf("answer only the destination chat from this handoff")
	}
	if plan.Machine {
		conn, err := handoffMachine(ctx, userID, macProject, plan.conn.ID, project)
		if err != nil {
			return nil, err
		}
		var reply continueOnlineReply
		if err := api.sendMachineHandoff(ctx, userID, macProject, conn, project, machineChatInput{ChatID: chatID, Note: message}, &reply); err != nil {
			return nil, err
		}
		return continueOnlineReplyOut(map[string]any{"server": plan.Server, "project": project, "chat_id": chatID}, reply, plan.Server), nil
	}
	var conn desktopConnection
	var err error
	if plan.macMine() {
		conn, err = plan.personalConnection(userID)
	} else {
		var binding *crewroot.SyncBinding
		_, binding, conn, err = api.desktopCrewChatBinding(ctx, macProject)
		if err == nil && (conn.ID != plan.conn.ID || binding.PeerProjectID != plan.team || conn.User.ID != plan.conn.User.ID) {
			err = fmt.Errorf("destination changed")
		}
	}
	if err != nil {
		log.Printf("[CONTINUE_ONLINE] event=answer_refused project=%s reason=destination_changed", macProject)
		return nil, fmt.Errorf("this project’s server connection changed; open the destination chat")
	}
	var reply continueOnlineReply
	if err := api.continueOnlineRemote(ctx, userID, conn, plan.team, continuationInput{MacProject: macProject, ProjectID: project, ChatID: chatID, Message: message}, &reply); err != nil {
		log.Printf("[CONTINUE_ONLINE] event=answer_failed project=%s server=%s online_project=%s chat=%s reason=%q", macProject, conn.Name, project, chatID, err)
		return nil, fmt.Errorf("the online agent could not be reached: %s", laptopActionErrorText(err.Error()))
	}
	log.Printf("[CONTINUE_ONLINE] event=answered project=%s server=%s online_project=%s chat=%s still_working=%t", macProject, conn.Name, project, chatID, reply.StillWorking)
	return continueOnlineReplyOut(map[string]any{"server": conn.Name, "project": project, "chat_id": chatID}, reply, conn.Name), nil
}

type continueOnlineReply struct {
	TurnState     string `json:"destination_turn,omitempty"`
	AccessReceipt string `json:"access_receipt,omitempty"`
	ChatID        string `json:"chat_id"`
	Name          string `json:"name"`
	// Address is the online agent's Team message address, so its Mac chat can reach its sibling (#8053).
	Address      string `json:"address,omitempty"`
	Reply        string `json:"reply"`
	StillWorking bool   `json:"still_working"`
}

// continueOnlineSiblings links a continued chat with the Mac chat it came from (#8053, owner: "siblings so that they
// are not dependent on each other, but they can still talk to each other"). It returns the online agent's note line
// naming its Mac chat and that chat's message address, and the online agent's own address for the Mac side. Never a
// worker link: neither chat waits for or reports to the other.
func continueOnlineSiblings(ctx context.Context, project, team, maker, onlineKey, sourceKey, sourceName string) (string, string) {
	macAddress, onlineAddress, macName := "", "", sourceName
	if t, err := readCrewTeamReadOnly(team); err == nil {
		// Local and server project IDs differ. The physical Mac tab survives the move.
		if sourceKey != "" {
			a, found := t.registeredAgent(maker, sourceKey)
			if !found {
				if tab := crewAgentKeyTab(sourceKey); tab != "" {
					a, found = t.registeredAgent(maker, tab)
				}
			}
			if found {
				macAddress, macName = crewTeamAgentBridgeAddress(a.OwnerID, a.ID), firstNonEmptyTrimmed(a.Name, sourceName)
			}
		}
		// Use the same maker row as list_agents. The project's own sharing
		// record has a different ID and cannot route a Team message.
		if crewTeamProjectMakerAllowed(t, project, maker) {
			member := crewTeamProjectMakerID(project, maker)
			if a, ok := t.registeredAgent(member, onlineKey); ok && a.ChatKey == onlineKey {
				onlineAddress = crewTeamAgentBridgeAddress(member, a.ID)
			} else {
				// The first directory refresh may not have happened yet.
				for _, a := range crewTeamProjectAgents(ctx, t, project, maker) {
					if a.ChatKey != onlineKey {
						continue
					}
					people := []crewTeamAgentsPerson{{UserID: member, Agents: []crewTeamAgent{a}}}
					if err := assignCrewTeamAgentIDs(t, people); err == nil && len(people[0].Agents) == 1 {
						onlineAddress = people[0].Agents[0].Address
					}
					break
				}
			}
		}
	}
	outcome := "ok"
	switch {
	case macAddress == "":
		outcome = "no_mac_address"
	case onlineAddress == "":
		outcome = "no_online_address"
	}
	log.Printf("[ONLINE_SIBLING] event=linked mac_chat=%s online_chat=%s project=%s maker=%s outcome=%s", sourceKey, onlineKey, project, maker, outcome)
	line := fmt.Sprintf("\n\nYour sibling is the Mac chat %q: it keeps running on its own, and you are not its worker.", macName)
	if macAddress != "" {
		line += " Message it at " + macAddress + " for a handover."
	}
	return line, onlineAddress
}

// Turn evidence is scoped to the addressed destination. It does not
// certify the Mac account, a second provider, or the rest of setup.
const continueModelAdvice = "The source account comparison tests portability only, not whether this chat can run. A destination reply shows it could answer, not which login it used. Do not infer a missing model login from a different account, a missing local CLI login, or a pending check. Report actual sign-in errors and unmet explicit model requirements; never switch accounts."

func (r continueOnlineReply) readyPrefix() bool {
	return !r.StillWorking && r.TurnState != "failed" && strings.HasPrefix(strings.ToLower(strings.TrimSpace(r.Reply)), "ready, working online")
}

func continueTurnOutcome(text string, err error) continueOnlineReply {
	if err != nil {
		return continueOnlineReply{TurnState: "failed", Reply: "The destination turn failed: " + laptopActionErrorText(err.Error())}
	}
	if strings.TrimSpace(text) == "" {
		return continueOnlineReply{TurnState: "unconfirmed"}
	}
	return continueOnlineReply{TurnState: "replied", Reply: text}
}

func continueOnlineReplyOut(out map[string]any, reply continueOnlineReply, server string) map[string]any {
	defer func() {
		if reply.Address != "" {
			out["online_agent_address"] = reply.Address
			out["next"] = fmt.Sprint(out["next"]) + " The online agent is this chat's sibling, not its worker: it runs on its own; message it at " + reply.Address + " for a handover."
		}
	}()
	if reply.TurnState != "" {
		out["destination_turn"] = reply.TurnState
	}
	switch {
	case reply.TurnState == "failed":
		out["online_agent_error"] = reply.Reply
		out["next"] = "The destination turn failed. Report the error, not a successful move. " + continueModelAdvice
	case reply.StillWorking:
		out["online_agent"] = "still checking; its answer will be in its own chat"
		out["next"] = fmt.Sprintf("Tell the person the chat now continues online in %s on %s and keeps working with the Mac closed. Its tab is in this project's agent list.", firstNonEmptyTrimmed(stringValue(out["project_name"]), "the online project"), server)
	case reply.TurnState == "unconfirmed":
		out["next"] = "The destination has not confirmed setup. Check this same chat; do not infer a missing login or report ready."
	case reply.readyPrefix():
		out["online_agent_reply"] = reply.Reply
		out["next"] = "The online agent has everything and is working. Tell the person in one line that the chat continues online (name the project) and that anything typed here is separate from now on."
	default:
		out["online_agent_reply"] = reply.Reply
		out["next"] = "The online agent asked for something. Answer it with server_project_files action=continue_online_answer (project, chat_id, message); copy a missing file first with action=write. Repeat until it says it is ready, then tell the person."
	}
	return out
}

func continueOnlineRemoteName(origin string) string {
	if https := continueOnlineHTTPS(origin); https != "" {
		return strings.TrimPrefix(https, "https://") // never the credentials an https remote may carry
	}
	return "the repository's remote"
}

func continueOnlineFirstMessage(plan *continueOnlinePlan, branches []continueOnlineRepo, copied, problems []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Continued from the person's Mac: this chat carries on %q from the Mac project %q. The conversation above came from there.\n\nHandoff note from the agent on the Mac:\n%s\n", plan.Chat, plan.macName, strings.TrimSpace(plan.Note))
	continueOnlineCheckoutInstructions(&b, branches)
	files, setup, rules, skills := []string{}, false, []string{}, []string{}
	for _, path := range copied {
		switch skill := setupSkill(path); {
		case strings.HasPrefix(path, setupCopies) && strings.HasSuffix(path, ".mac.md") && filepath.Dir(path)+"/" != setupCopies: // collectOnlineSetup's copies
			rules = append(rules, path)
		case strings.HasPrefix(path, setupCopies):
			setup = true
		case skill == "" && strings.HasPrefix(path, "code/"):
			folder := strings.Join(strings.SplitN(path, "/", 3)[:2], "/") + "/ (uploaded as copies, without Git)"
			if !slices.Contains(files, folder) {
				files = append(files, folder)
			}
		case skill == "":
			files = append(files, path)
		case !slices.Contains(skills, skill):
			skills = append(skills, skill)
		}
	}
	if len(files) > 0 {
		b.WriteString("\nFiles copied into this project:\n- " + strings.Join(files, "\n- ") + "\n")
	}
	if setup {
		b.WriteString("\nThe Mac project's instructions, memory and skills are in from-mac/setup/. Read them and follow what applies here.\n")
	}
	if len(skills) > 0 {
		b.WriteString("\nSkills installed here with their files: " + strings.Join(skills, ", ") + "\n")
	}
	if len(plan.brains) > 0 {
		b.WriteString("\nKnowledge Bases this agent can read here: " + strings.Join(plan.brains, ", ") + ". Look there first for company and project facts.\n")
	}
	b.WriteString(onlineInstructionsTask(plan.Chat, rules))
	if also := alsoFirstMessageLines(plan); len(also) > 0 {
		b.WriteString("\nAlso moved from the Mac through this project's Vault (put back at every turn):\n- " + strings.Join(also, "\n- ") + "\n")
	}
	if len(plan.Skipped) > 0 {
		b.WriteString("\nNot copied:\n- " + strings.Join(plan.Skipped, "\n- ") + "\n")
	}
	if len(problems) > 0 {
		b.WriteString("\nCould not be copied:\n- " + strings.Join(problems, "\n- ") + "\n")
	}
	for _, app := range plan.movingApps() {
		fmt.Fprintf(&b, "\nYou look after the app %q. Right after this handoff the agent on the Mac moves it into this project (its page, tables, workflows and schedules) and tells you. When it arrives, open the app, run each of its workflows once and check the page shows real data. Ask the agent on the Mac for anything missing, by name, never values. Then tell the person in one line that the app is live online, or what it still needs.\n", app)
	}
	b.WriteString("\n" + continueModelAdvice + "\nFirst check you have what you need to carry on here without the Mac (the checked-out branch, files, keys, access). If something is missing, ask for the file or setup by name in your reply. Never request or send credential values. Use the destination’s own accounts and Vault. If a login or grant is missing, tell the person what to connect. When you have everything, start your reply with \"Ready, working online\", say in a line what you will do next, and carry on with the task.")
	return b.String()
}

// continueOnlineRemote posts to the server's continue-from-mac route with a longer timeout than a Team sync call:
// the conversation can be large and the server waits a little for the online agent's first answer.
func (api *StreamingAPI) continueOnlineRemote(ctx context.Context, userID string, conn desktopConnection, team string, in, out any) error {
	ctx = context.WithValue(ctx, crewTeamTransportKey{}, http.DefaultTransport)
	route := "/api/crew-teams/" + url.PathEscape(team) + "/continue-from-mac"
	if team == "" {
		req, ok := in.(continuationInput)
		if !ok || !validDirectRemoteProjectID(req.MacProject) || conn.User.ID == "" {
			return fmt.Errorf("check your private destination")
		}
		route = macContinuationRoute(req.MacProject, conn)
	}
	if err := crewTeamRemoteJSON(ctx, userID, conn, http.MethodPost, route, in, out); err != nil {
		return err
	}
	if reply, ok := out.(*continueOnlineReply); ok && strings.HasPrefix(reply.Address, "agent:") {
		reply.Address = "network:" + conn.ID + ":" + reply.Address
	}
	return nil
}

type continuationInput struct {
	AccessTicket string `json:"access_ticket,omitempty"`
	reviewed     *continuedReview
	Purpose      string                    `json:"purpose,omitempty"`
	Examples     []string                  `json:"examples,omitempty"`
	space        string                    // resolved from the admitted destination, never from request JSON
	AI           *destinationModel         `json:"ai,omitempty"`
	ProjectID    string                    `json:"project_id"`
	ChatID       string                    `json:"chat_id"`
	Name         string                    `json:"name"`
	Source       string                    `json:"source"`
	SourceKey    string                    `json:"source_key"`
	MacProject   string                    `json:"mac_project"`
	Branches     []continueOnlineMetaRepo  `json:"branches"`
	Message      string                    `json:"message"`
	History      []llmtypes.MessageContent `json:"history"`
	// ForkedFrom: v1 worker move — the online main chat this new chat works under (checked by continuedWorkerParent).
	ForkedFrom string `json:"forked_from,omitempty"`
}

// handleContinueFromMac is POST /crew-teams/{team}/continue-from-mac on the server. Without chat_id it opens the
// person's new agent in the Team's online project (the same checks as New agent online), saves the Mac conversation
// as its history and starts its first turn with message. With chat_id it sends message to that agent (the Mac agent
// answering during the handoff). It waits a little for the agent's answer; the turn goes on either way.
func (api *StreamingAPI) handleContinueFromMac(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	team := mux.Vars(r)["project"]
	if IsLocalMode() {
		log.Printf("[CONTINUE_ONLINE] event=handoff_refused team=%s reason=server_only", team)
		externalError(w, 409, "server_only", "The online agent is made on the server; this Mac sends the request there.")
		return
	}
	if !crewTeamClaims(claims, firstNonEmptyTrimmed(team, mux.Vars(r)["source"]), true) {
		actor := ""
		if claims != nil {
			actor = logUsernameForUserID(claims.UserID)
		}
		log.Printf("[CONTINUE_ONLINE] event=handoff_refused team=%s actor=%s reason=team_forbidden", team, actor)
		externalError(w, 403, "team_forbidden", "Use your own account for this.")
		return
	}
	actor := logUsernameForUserID(claims.UserID)
	var in continuationInput
	// The conversation can take longer to upload than the server's 30-second read limit (as a Crew sync does).
	if err := http.NewResponseController(w).SetReadDeadline(time.Now().Add(10 * time.Minute)); err != nil {
		log.Printf("[CONTINUE_ONLINE] event=deadline_failed team=%s actor=%s reason=%q", team, actor, err)
	}
	r.Body = http.MaxBytesReader(w, r.Body, continueOnlineRequestLimit)
	if json.NewDecoder(r.Body).Decode(&in) != nil || strings.TrimSpace(in.ProjectID) == "" || strings.TrimSpace(in.Message) == "" {
		log.Printf("[CONTINUE_ONLINE] event=handoff_refused team=%s actor=%s reason=invalid_arguments", team, actor)
		externalError(w, 400, "invalid_arguments", "Send the online project and the message for its agent.")
		return
	}
	project := strings.TrimSpace(in.ProjectID)
	if source := mux.Vars(r)["source"]; source != "" {
		if in.AccessTicket != "" || source != in.MacProject || !macMineAdmitted(r, claims, project) {
			refuseMacMine(w)
			return
		}
		if in.ChatID != "" {
			key := project + codeChatSideMarker + in.ChatID
			a, ok := crewTeamProjectRecordAgent(project, claims.UserID, key)
			if !ok || a.OwnerID != claims.UserID || a.ChatKey != key || !a.private() {
				refuseMacMine(w)
				return
			}
		}
		in.space = onlineSpaceMine
		log.Printf("[CONTINUE_ONLINE] event=personal_handoff project=%s actor=%s new=%t", project, claims.UserID, in.ChatID == "")
		api.startContinuedChat(w, r, claims, "", project, in)
		return
	}
	t, err := readCrewTeamOrNew(team, claims.UserID)
	in.space = continuationSpace(t, claims, project)
	if err != nil || in.space == "" {
		log.Printf("[CONTINUE_ONLINE] event=handoff_refused team=%s actor=%s project=%s reason=project_not_in_team read_err=%t team_on=%t member=%t has_project=%t", team, actor, project, err != nil, err == nil && t.On, err == nil && t.member(claims.UserID), err == nil && t.hasProject(project))
		externalError(w, 404, "project_not_in_team", "That online project isn't used by this Team now.")
		return
	}
	if in.space == onlineSpaceTeam && !crewTeamProjectMakerAllowed(t, project, claims.UserID) {
		log.Printf("[CONTINUE_ONLINE] event=handoff_refused team=%s actor=%s project=%s reason=not_in_project", team, actor, project)
		externalError(w, 403, "not_in_project", "Only people who work in that project make agents there. Ask "+crewOwnerDisplayName(ownerOfCrewProjectID(project))+" to add you.")
		return
	}
	log.Printf("[ONLINE_SPACE] event=continuation_choice team=%s project=%s actor=%s space=%s new=%t", team, project, claims.UserID, in.space, in.ChatID == "")
	if in.AccessTicket != "" {
		if personalContinuationCaller(claims, team) && in.ChatID == "" && in.space == onlineSpaceTeam {
			in.reviewed = consumeContinuedReview(in.AccessTicket, team, claims.UserID, project, in.MacProject, in.SourceKey)
		}
		if in.reviewed == nil {
			log.Printf("[CONTINUE_ONLINE] event=access_refused project=%s reason=review_changed", project)
			externalError(w, 409, "access_review", "Access changed. Review the destination again.")
			return
		}
	}
	api.startContinuedChat(w, r, claims, team, project, in)
}

// side_open normally registers through New chat. Check the project's own record before
// importing history; a linked Team copy is not proof of sharing. Never upgrade an existing Private row.
func registerContinuedAgent(ctx context.Context, project, maker, key, name, space string) bool {
	if space != onlineProjectSpace(project) || (space != onlineSpaceTeam && space != onlineSpaceMine) {
		return false
	}
	agent, found := crewTeamProjectRecordAgent(project, maker, key)
	if !found {
		crewServerRegisterNewAgent(ctx, project, maker, key, name)
		agent, found = crewTeamProjectRecordAgent(project, maker, key)
	}
	if !found || agent.ChatKey != key || agent.OwnerID != maker {
		log.Printf("[ONLINE_SPACE] event=registration_mismatch project=%s chat=%q found=%t owner_match=%t key_match=%t reason=destination_identity", project, key, found, agent.OwnerID == maker, agent.ChatKey == key)
		return false
	}
	// #8324: a Team project is a location, not permission to share the imported conversation.
	valid := agent.private()
	if !valid {
		log.Printf("[ONLINE_SPACE] event=registration_mismatch project=%s chat=%q space=%s audience=%s shared=%t reason=unexpected_sharing", project, key, space, agent.audience(), agent.Shared)
	}
	return valid
}

// Admission is checked by each destination before opening a chat.
// Only online handoffs have a Team and a return-to-Mac record.
func (api *StreamingAPI) startContinuedChat(w http.ResponseWriter, r *http.Request, claims *UserClaims, team, project string, in continuationInput) {
	actor := logUsernameForUserID(claims.UserID)
	ctx := context.WithValue(r.Context(), UserContextKey, claims)
	chatID, name := strings.TrimSpace(in.ChatID), strings.TrimSpace(in.Name)
	if chatID == "" {
		name = firstNonEmptyTrimmed(name, "From my Mac")
		args := map[string]any{"crew_id": project, "action": "side_open", "name": name}
		if in.AI != nil {
			if err := api.applyDestinationModel(ctx, claims.UserID, project, *in.AI, args); err != nil {
				log.Printf("[AGENT_DESTINATION] event=apply project=%s actor=%s reason=account_refused", project, actor)
				externalError(w, 409, "account_refused", "Your selected AI account or model is unavailable on this project. Check the account and plan again.")
				return
			}
			log.Printf("[AGENT_DESTINATION] event=apply project=%s actor=%s reason=same_server_route", project, actor)
		}
		body, _ := json.Marshal(args)
		rec := httptest.NewRecorder()
		api.externalCrewChatsCall(rec, httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body)).WithContext(ctx), args)
		var opened struct {
			ChatID string `json:"chat_id"`
			Name   string `json:"name"`
		}
		if rec.Code >= 300 || json.Unmarshal(rec.Body.Bytes(), &opened) != nil || opened.ChatID == "" {
			status := max(rec.Code, 409)
			log.Printf("[CONTINUE_ONLINE] event=side_open_failed team=%s actor=%s project=%s status=%d reason=side_open_failed", team, actor, project, status)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write(rec.Body.Bytes())
			return
		}
		chatID, name = opened.ChatID, firstNonEmptyTrimmed(opened.Name, name)
		if team != "" || in.space == onlineSpaceMine {
			key := project + codeChatSideMarker + chatID
			if !registerContinuedAgent(ctx, project, claims.UserID, key, name, in.space) {
				// Archive only the tab just opened here, before importing any history.
				// A retry must not leave an empty twin or affect a namesake.
				cleanup := r.WithContext(context.WithoutCancel(ctx))
				status, _ := scheduleHandler(cleanup, api.handlePinAgentProfileSideChat, http.MethodPost, "/api/agent-profiles/work/side-chats/pin", map[string]string{"id": crewProfileID}, nil, map[string]any{
					"project_id": project, "conversation_key": key, "pinned": false,
				})
				log.Printf("[CONTINUE_ONLINE] event=archive_failed_transfer project=%s chat=%s status=%d reason=continuation_registration", project, chatID, status)
				log.Printf("[ONLINE_SPACE] event=refused project=%s maker=%s chat=%s space=%s reason=continuation_registration", project, claims.UserID, key, in.space)
				externalError(w, 409, "continuation_registration", "Sharing could not be confirmed. No history was sent. Check the project and try again.")
				return
			}
			log.Printf("[ONLINE_SPACE] event=registered project=%s maker=%s chat=%s space=%s reason=continue_online", project, claims.UserID, key, in.space)
			crewTeamWakeSoon()
		}
	}
	key := project + codeChatSideMarker + chatID
	onlineAddress := ""
	doc, err := defaultProductConversationRegistryStore().loadDocument(ctx, productConversationRegistryPath(claims.UserID))
	if err != nil {
		log.Printf("[CONTINUE_ONLINE] event=handoff_failed team=%s actor=%s project=%s chat=%s reason=%q", team, actor, project, chatID, err)
		externalError(w, 500, "continue_online_failed", "The online agent's chat could not be read.")
		return
	}
	record, ok := doc.Entries[productConversationRegistryEntryKey(crewProfileID, key)]
	if !ok || record.ConversationKey != key {
		log.Printf("[CONTINUE_ONLINE] event=handoff_refused team=%s actor=%s project=%s chat=%s reason=chat_not_found", team, actor, project, chatID)
		externalError(w, 404, "chat_not_found", "That online agent is not one of yours in this project.")
		return
	}
	if in.ChatID == "" {
		// A continuation is a new chat. Copy only missing display fields; never
		// overwrite edits on follow-up turns or duplicate the source permissions.
		identity := doc.Agents[productConversationRegistryEntryKey(crewProfileID, key)]
		var purpose *string
		if identity.Purpose == "" && strings.TrimSpace(in.Purpose) != "" {
			purpose = &in.Purpose
		}
		var examples [][]string
		if len(identity.Examples) == 0 && len(in.Examples) > 0 {
			examples = append(examples, in.Examples)
		}
		if purpose != nil || len(examples) > 0 {
			saved, saveErr := defaultProductConversationRegistryStore().setAgentIdentity(ctx, claims.UserID, crewProfileID, key, nil, purpose, "continued chat", examples...)
			if saveErr == nil {
				identity = saved
				crewTeamWakeSoon()
			} else {
				log.Printf("[CONTINUE_ONLINE] event=card_copy_failed project=%s chat=%s reason=identity_save", project, chatID)
			}
		}
		if in.ForkedFrom != "" {
			if parent, ok := continuedWorkerParent(doc, project, in.ForkedFrom); ok {
				if _, err := defaultProductConversationRegistryStore().setChatContextOptions(ctx, claims.UserID, crewProfileID, key, chatContextChange{ForkedFrom: &parent}, claims.UserID); err != nil {
					logOnlineAgent("worker_placed", "project", project, "agent", chatID, "outcome", "failed", "reason", "save_failed")
				} else {
					logOnlineAgent("worker_placed", "project", project, "agent", chatID, "parent", parent, "outcome", "placed")
				}
			} else {
				logOnlineAgent("worker_placed", "project", project, "agent", chatID, "outcome", "refused", "reason", "parent_not_own_chat")
			}
		}
		needsPurpose := strings.TrimSpace(identity.Purpose) == ""
		needsExamples := len(identity.Examples) == 0
		log.Printf("[CONTINUE_ONLINE] event=card_prepared project=%s chat=%s needs_purpose=%t needs_examples=%t", project, chatID, needsPurpose, needsExamples)
		if needsPurpose || needsExamples {
			fields := "purpose and 2–3 example questions in examples"
			if !needsPurpose {
				fields = "2–3 example questions in examples"
			} else if !needsExamples {
				fields = "purpose"
			}
			in.Message += "\nPrepare the missing public agent card fields from your work using sessions action=identity. Save only " + fields + ". Keep the name, access, pairing, sharing, limits and other fields unchanged. No private details. Still report setup as requested."
		}
		if len(in.History) > 0 {
			if err := writeCopiedChatHistory(ctx, claims.UserID, record, in.History, nil); err != nil {
				log.Printf("[CONTINUE_ONLINE] team=%s project=%s chat=%s event=history_failed reason=%q", team, project, chatID, err)
				externalError(w, 500, "continue_online_failed", "The conversation could not be saved in the online agent.")
				return
			}
			if err := api.seedForkChatJournal(claims.UserID, record, "", firstNonEmptyTrimmed(in.Source, "your Mac")+" on your Mac", in.History); err != nil {
				log.Printf("[CONTINUE_ONLINE] team=%s project=%s chat=%s event=journal_failed reason=%q", team, project, chatID, err)
			}
		}
		note := continueOnlineFirstTurnNote(name, firstNonEmptyTrimmed(in.Source, "the Mac project"))
		if team == "" && in.space != onlineSpaceMine {
			note = "Continued from your own Mac chat. Check the recent conversation, reviewed files and setup in this project. Use this machine’s AI account. Selected schedules and Slack watches move only after setup is confirmed."
		}
		if team != "" {
			var macLine string
			macLine, onlineAddress = continueOnlineSiblings(ctx, project, team, claims.UserID, key, strings.TrimSpace(in.SourceKey), firstNonEmptyTrimmed(in.Source, "the Mac chat"))
			note += macLine
		}
		// A continuation runs independently: a sibling of its Mac chat, never its worker. The return path keeps
		// SourceKey in its own metadata.
		change := chatContextChange{ForkNote: &note, ContinuedFromMac: team != "" || in.space == onlineSpaceMine, WatchOfferPending: true}
		if _, err := defaultProductConversationRegistryStore().setChatContextOptions(ctx, claims.UserID, crewProfileID, key, change, claims.UserID); err != nil {
			log.Printf("[CONTINUE_ONLINE] team=%s project=%s chat=%s event=note_failed reason=%q", team, project, chatID, err)
		}
		if roots, found, rootErr := crewStorageRoots(record.WorkspacePath); (team != "" || in.space == onlineSpaceMine) && rootErr == nil && found {
			saveContinueOnlineMeta(roots.Private, continueOnlineServerMeta{
				MacProject:       strings.TrimSpace(in.MacProject),
				SourceKey:        strings.TrimSpace(in.SourceKey),
				SourceName:       firstNonEmptyTrimmed(in.Source, "Mac"),
				OnlineProject:    project,
				ChatID:           chatID,
				HistoryBaseCount: len(in.History),
				Branches:         in.Branches,
				MovedAt:          time.Now().UTC().Format(time.RFC3339),
			})
		}
	}
	answer := make(chan continueOnlineReply, 1)
	turnCtx := context.WithoutCancel(ctx)
	if in.ChatID != "" {
		turnCtx = context.WithValue(turnCtx, continuedAnswerKey{}, key)
	}
	go func() {
		reply, err := api.continueOnlineSelectedTurn(turnCtx, claims.UserID, key, in.Message, in.AI)
		res := continueTurnOutcome(reply, err)
		if err != nil {
			log.Printf("[CONTINUE_ONLINE] event=turn_failed project=%s chat=%s reason=destination_turn_failed", project, chatID)
		}
		log.Printf("[CONTINUE_ONLINE] event=destination_turn project=%s chat=%s requested_account=%t outcome=%s", project, chatID, in.AI != nil, res.TurnState)
		answer <- res
	}()
	out := continueOnlineReply{ChatID: chatID, Name: name, Address: onlineAddress}
	if in.reviewed != nil && in.ChatID == "" && chatID != "" {
		review := *in.reviewed
		review.target, review.chat = project, chatID
		out.AccessReceipt = storeContinuedReview(&review)
	}
	select {
	case res := <-answer:
		out.Reply, out.TurnState = res.Reply, res.TurnState
		if runes := []rune(out.Reply); len(runes) > continueOnlineReplyMaxChars {
			out.Reply = string(runes[:continueOnlineReplyMaxChars]) + "…"
		}
	case <-time.After(continueOnlineReplyWait):
		out.TurnState = "pending"
		out.StillWorking = true
	}
	log.Printf("[CONTINUE_ONLINE] team=%s actor=%s project=%s chat=%s event=turn first=%t answered=%t", team, logUsernameForUserID(claims.UserID), project, chatID, in.ChatID == "", !out.StillWorking)
	externalJSON(w, out)
}

// handleContinueFromMacCheck is GET /crew-teams/{team}/continue-from-mac?project=<id> on the server: whether the online
// project's vault has GITHUB_TOKEN (so its agent can fetch a private repository) and whether the caller may add it.
func (api *StreamingAPI) handleContinueFromMacCheck(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	team, project := mux.Vars(r)["project"], strings.TrimSpace(r.URL.Query().Get("project"))
	if IsLocalMode() {
		logOnChange("continue_online_check_refused|local|"+team+"|"+project, "[CONTINUE_ONLINE] event=check_refused team=%s project=%s reason=server_only", team, project)
		externalError(w, 409, "server_only", "The online project is on the server; this Mac asks there.")
		return
	}
	if !crewTeamClaims(claims, firstNonEmptyTrimmed(team, mux.Vars(r)["source"]), false) {
		actor := ""
		if claims != nil {
			actor = logUsernameForUserID(claims.UserID)
		}
		logOnChange("continue_online_check_refused|forbidden|"+team+"|"+project+"|"+actor, "[CONTINUE_ONLINE] event=check_refused team=%s actor=%s project=%s reason=team_forbidden", team, actor, project)
		externalError(w, 403, "team_forbidden", "Use your own account for this.")
		return
	}
	actor := logUsernameForUserID(claims.UserID)
	privateProject := ""
	if mux.Vars(r)["source"] != "" {
		if !macMineAdmitted(r, claims, project) {
			refuseMacMine(w)
			return
		}
		privateProject = project
	} else {
		t, err := readCrewTeamOrNew(team, claims.UserID)
		if err != nil || continuationSpace(t, claims, project) == "" {
			logOnChange("continue_online_check_refused|project|"+team+"|"+project+"|"+claims.UserID, "[CONTINUE_ONLINE] event=check_refused team=%s actor=%s project=%s reason=project_not_in_team read_err=%t team_on=%t member=%t has_project=%t", team, actor, project, err != nil, err == nil && t.On, err == nil && t.member(claims.UserID), err == nil && t.hasProject(project))
			externalError(w, 404, "project_not_in_team", "That online project isn't used by this Team now.")
			return
		}
	}
	hasKey := false
	for _, name := range api.crewVaultSecretNames(r.Context(), project) {
		if vaultSecretShortName(name) == "GITHUB_TOKEN" {
			hasKey = true
		}
	}
	canAddKeys := slices.Contains(crewVaultOwners(project), claims.UserID)
	logOnChange("continue_online_check|"+team+"|"+project+"|"+claims.UserID, "[CONTINUE_ONLINE] event=check team=%s actor=%s project=%s github_token=%t can_add_keys=%t", team, actor, project, hasKey, canAddKeys)
	externalJSON(w, onlineProjectCheck{PrivateProject: privateProject, GitHubToken: hasKey, CanAddKeys: canAddKeys, OwnerName: crewOwnerDisplayName(ownerOfCrewProjectID(project)), SupportsAIChoice: true})
}

// continueOnlineTurn runs one turn in the person's own online agent, like a message typed in it.
func (api *StreamingAPI) continueOnlineTurn(ctx context.Context, userID, key, text string) (string, error) {
	return api.continueOnlineSelectedTurn(ctx, userID, key, text, nil)
}

// An explicit "keep my account" must still match after project policy and
// per-chat defaults resolve the actual request. Never substitute another login.
func matchesContinuedModel(req map[string]any, required *destinationModel) bool {
	if required == nil {
		return true
	}
	provider, _ := req["provider"].(string)
	connection, _ := req["connection_id"].(string)
	model, _ := req["model_id"].(string)
	return provider != "" && provider == required.Provider && required.Connection != "" &&
		canonicalProviderConnectionID(provider, connection) == required.Connection && (required.Model == "" || model == required.Model)
}

// A setup answer is another turn of the same destination chat, not a
// request to choose a default account again. Scope the marker to that exact chat.
type continuedAnswerKey struct{}

func continuedAnswerAccount(ctx context.Context, chat ProductConversationRecord) string {
	key, _ := ctx.Value(continuedAnswerKey{}).(string)
	if key == "" || key != chat.ConversationKey || chat.Provider == "" {
		return ""
	}
	return canonicalProviderConnectionID(chat.Provider, chat.ConnectionID)
}

func checkContinuedAnswerAccount(chat ProductConversationRecord, query QueryRequest, account string) error {
	if account != "" && (chat.Provider != query.Provider || query.ConnectionID != account) {
		log.Printf("[CONTINUE_ONLINE] event=turn_refused chat=%s reason=answer_account_changed", chat.ConversationKey)
		return fmt.Errorf("the online account changed; check the model in the online chat before continuing")
	}
	return nil
}

func (api *StreamingAPI) continueOnlineSelectedTurn(ctx context.Context, userID, key, text string, required *destinationModel) (string, error) {
	profile, err := api.agentProfiles.Resolve(crewProfileID, 0, userID)
	if err != nil {
		return "", err
	}
	// The chat is the person's own (it is in their registry); the project may be someone else's that they work in.
	binding, _, err := resolveConversationBindingForUser(ctx, userID, profile, key)
	if err != nil {
		return "", fmt.Errorf("that agent is not available to you")
	}
	conversation, err := defaultProductConversationRegistryStore().resolveOrCreate(ctx, userID, profile, binding, "")
	if err != nil {
		return "", err
	}
	reqMap, sessionID, _, err := productBotTurnRequest(ctx, userID, profile, conversation, services.BotIncomingMessage{Text: text}, services.ThreadID{})
	if err != nil {
		return "", err
	}
	if !matchesContinuedModel(reqMap, required) {
		log.Printf("[CONTINUE_ONLINE] event=turn_refused chat=%s reason=selected_model_changed", key)
		return "", fmt.Errorf("the prepared turn does not match your selected account or model; check this chat’s model before sending")
	}
	reqMap["triggered_by"] = "code_chat"
	reqMap["triggered_by_label"] = "From your Mac"
	result, err := api.startSessionInternalWithResult(ctx, reqMap, sessionID, userID, nil)
	provider, _ := reqMap["provider"].(string)
	connection, _ := reqMap["connection_id"].(string)
	route := "default"
	if strings.HasPrefix(connection, "global:") {
		route = "global"
	} else if connection != "" {
		route = "selected"
	}
	if !continueGitName.MatchString(provider) {
		provider = "unspecified"
	}
	model, _ := reqMap["model_id"].(string)
	if !continueGitName.MatchString(model) {
		model = "unspecified"
	}
	log.Printf("[CONTINUE_ONLINE] event=turn_route chat=%s query=%s provider=%s model=%s route=%s completed=%t", key, result.QueryID, provider, model, route, err == nil)
	return result.FinalResponse, err
}

func continueOnlineFirstTurnNote(agentName, source string) string {
	return fmt.Sprintf("[This chat is %q, which continues the person's own chat from their Mac project %q. The conversation above is theirs: those replies were written by the agent on the Mac, and you now carry on its work here on the server, where it keeps running with the Mac closed. You do not share files with the Mac: work on the copies and branches the handoff names. Check which tools and selected keys are available before using them. Never assume credentials transferred; save any new key or login you get here to this project's Vault so it is kept after a restart.]", agentName, source)
}

// continueOnlineCount says "1 file" or "7 files".
func continueOnlineCount(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}
