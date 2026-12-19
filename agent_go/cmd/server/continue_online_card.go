package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// Continue online v3 (owner, 29 Nov, #4520, approved mockup "continue-online" v3): code proposes what moves, the Mac
// agent decides in its chat (continue_online_plan, then continue_online_propose with its changes and the handoff
// note), and the plan shows as a card above the chat's message box. Its Move online button runs the move in code, with
// no agent turn: nothing moves without the person's click. The card is kept here on the Mac, one per chat.

var continueOnlineCards = struct {
	sync.Mutex
	plans map[string]*continueOnlinePlan
}{plans: map[string]*continueOnlinePlan{}}

// continueOnlineCardKey is the chat session that proposed the plan: its card shows in that chat only, never in the
// project's other chats (#4520: a key falling back to the project showed one card in every chat).
func continueOnlineCardKey(userID, sessionID string) string {
	if strings.TrimSpace(sessionID) == "" {
		return ""
	}
	return userID + "\x00" + strings.TrimSpace(sessionID)
}

// continueOnlineAgentView is what continue_online_plan and continue_online_propose return to the Mac agent: short,
// every line it may change by its path.
func continueOnlineAgentView(plan *continueOnlinePlan) map[string]any {
	repos := []map[string]any{}
	for _, repo := range plan.Repos {
		files := []string{}
		for _, f := range repo.Files {
			line := repo.Name + "/" + f.Path + " (" + firstNonEmptyTrimmed(f.Status, "changed") + ")"
			if f.Dropped {
				line += " stays: " + f.Reason
			}
			files = append(files, line)
		}
		repos = append(repos, map[string]any{"name": repo.Name, "branch": repo.Branch, "head": repo.Head, "checkout_only": repo.CheckoutOnly, "checkout": repo.Checkout, "remote": repo.Remote, "unpushed_commits": repo.Unpushed, "changes": files, "online_can_fetch": repo.Fetch})
	}
	lines := func(list []continueOnlineFile) []string {
		out := []string{}
		for _, f := range list {
			if skill := setupSkill(f.To); skill != "" && f.To != "skills/"+skill+"/SKILL.md" {
				continue // a skill is one line for all its files
			}
			line := f.Path + " -> " + f.To
			if f.Dropped {
				line += " (stays: " + f.Reason + ")"
			}
			out = append(out, line)
		}
		return out
	}
	out := map[string]any{"space": plan.Space, "goes_to": plan.ProjectName, "new_project": plan.NewProject, "server": plan.Server, "messages": plan.Messages, "repositories": repos, "files": lines(plan.Files), "setup": lines(plan.Setup), "stays_on_mac": plan.Skipped}
	out["review"] = plan.setupSuggestions()
	out["notices"] = plan.Notices
	if len(plan.Also) > 0 {
		also := []string{}
		for _, row := range plan.Also {
			line := row.Source + " (" + row.Label
			if len(row.Names) > 0 {
				line += ": " + strings.Join(row.Names, ", ")
			}
			line += ")"
			if row.Problem != "" {
				line += " can't move: " + row.Problem
			}
			also = append(also, line)
		}
		out["also_used"] = also
	}
	if plan.Problem != "" {
		out["problem"] = plan.Problem
	}
	return out
}

// continueOnlinePlanTool is continue_online_plan: what code found, for the Mac agent to review.
func (api *StreamingAPI) continueOnlinePlanTool(ctx context.Context, userID, macProject, chatKey, chatName string) (map[string]any, error) {
	plan, err := api.collectContinueOnline(ctx, userID, macProject, chatKey)
	if err != nil {
		return nil, err
	}
	if chatName != "" {
		plan.Chat = chatName
	}
	out := continueOnlineAgentView(plan)
	if plan.Problem == "" {
		out["project_dependency_check"] = api.destinationResourceCheck(ctx, userID, plan)
		out["destination_check"] = api.agentDestinationCheck(ctx, userID, plan.conn, plan.macRoot, plan.macProject, plan.sourceKey, plan.requirements)
	}
	out["next"] = continueModelAdvice + " Use the task, actual tools used, dependency files and destination checks. Compare GitHub revision and edits, read-only inputs, Vault key names, Slack, Google, other apps, MCPs, skills and plugins. On propose pass unused_setup with omit_id values ONLY for clearly unrelated review items. Keep dependencies and uncertain items selected. Never omit an app or key required by a selected tool. For a required item missing from both the transfer and destination pass missing_setup categories and describe the check in handoff_note. A missing destination item already being carried is not a gap. Leave schedules and Watchers to the person. also_used lists logins and .env files this chat's commands used; pass also_used in continue_online_propose with anything else this chat used here that the online agent needs (another .env, a login file or folder in the home folder, or an exported variable as $NAME), names and paths only, never values. also_used only adds: every item starts ticked and only the person unticks, so never drop an also line or tell the person to untick one. Then call continue_online_propose once with changes (only if you drop, keep a shell-made change, or add a file, each with a reason) and handoff_note. Use auto_started in the proposal result to tell whether the move started or needs review."
	if plan.App != "" {
		out["next"] = out["next"].(string) + " The plan card is the only choice. Do not ask another question or add a next card."
	}
	if plan.Machine {
		out["next"] = "Review the proposed files, setup and branches. Use continue_online_propose with the same destination and a handoff note. The dev box uses its own AI account. The person reviews setup and optional schedules on the card. Never include secret values."
	}
	if plan.App != "" {
		links, _, _ := readAppLinks(macProject, plan.App)
		out["app"] = map[string]any{"id": plan.App, "workflows": links.Workflows, "tables": links.Tables, "schedules": links.Timers, "agents": links.Agents}
		out["next"] = out["next"].(string) + fmt.Sprintf(" This move also carries the app %q: in handoff_note also say what the app shows, which workflows fill it and how often they run, and anything else it needs online (a workflow or table it reads that is not linked, a login its workflows use). You move the app yourself right after the handoff; the person is told on the card.", plan.App)
	}
	return out, nil
}

// continueOnlinePropose is continue_online_propose: code's plan with the Mac agent's changes, checked against the
// rules, saved as this chat's card.
func (api *StreamingAPI) continueOnlinePropose(ctx context.Context, userID, sessionID, macProject, chatKey, chatName, note string, changes, alsoUsed, unusedSetup, missingSetup []any, keepAI bool) (map[string]any, error) {
	if strings.TrimSpace(note) == "" {
		log.Printf("[CONTINUE_ONLINE] event=propose_refused project=%s reason=empty_handoff_note", macProject)
		return nil, fmt.Errorf("pass handoff_note: what the online agent needs to carry on (the task, where it stands, decisions made, what is next, keys it needs by name)")
	}
	key := continueOnlineCardKey(userID, sessionID)
	if key == "" {
		log.Printf("[CONTINUE_ONLINE] event=propose_refused project=%s reason=missing_session", macProject)
		return nil, fmt.Errorf("this chat can't be identified; continue online from the project chat you want to move")
	}
	continueOnlineCards.Lock()
	current := continueOnlineCards.plans[key]
	moving := current != nil && current.Status == "moving"
	continueOnlineCards.Unlock()
	if moving {
		log.Printf("[CONTINUE_ONLINE] event=propose_refused project=%s reason=moving", macProject)
		return nil, fmt.Errorf("this chat is moving online now; wait for the card to finish")
	}
	plan, err := api.collectContinueOnline(ctx, userID, macProject, chatKey)
	if err != nil {
		log.Printf("[CONTINUE_ONLINE] event=propose_failed project=%s reason=%q", macProject, err)
		return nil, err
	}
	if chatName != "" {
		plan.Chat = chatName
	}
	if plan.Problem != "" {
		log.Printf("[CONTINUE_ONLINE] event=propose_refused project=%s reason=%q", macProject, plan.Problem)
		return nil, fmt.Errorf("%s", plan.Problem)
	}
	if plan.Machine && keepAI {
		return nil, fmt.Errorf("a dev box uses its own AI account; sign in there first")
	}
	if keepAI {
		report := agentDestinationReport{Source: plan.requirements}
		api.resolveDestinationAI(ctx, userID, plan.conn, &report)
		if report.model == nil {
			log.Printf("[AGENT_DESTINATION] event=preserve_refused project=%s actor=%s reason=%s", macProject, userID, report.AccountReason)
			return nil, fmt.Errorf("I could not verify the same AI account on this server. No move started. Check AI accounts on the destination first.")
		}
		plan.model = report.model
	}
	roots := crewroot.Roots{Files: plan.files}
	problems := []string{}
	for _, raw := range changes {
		change, _ := raw.(map[string]any)
		path, action, reason := strings.TrimSpace(stringValue(change["path"])), strings.TrimSpace(stringValue(change["action"])), strings.TrimSpace(stringValue(change["reason"]))
		switch {
		case path == "" || reason == "":
			problems = append(problems, fmt.Sprintf("%q: give path and reason", path))
		case action == "drop" || action == "keep":
			if !plan.setLine(path, action == "keep", reason, "agent") {
				problems = append(problems, path+": not in the plan; use a path continue_online_plan listed")
			}
		case action == "add":
			if why := plan.addFile(path, reason, roots); why != "" {
				problems = append(problems, path+": "+why)
			}
		default:
			problems = append(problems, path+": action must be drop, keep or add")
		}
	}
	if len(alsoUsed) > 0 {
		if plan.Machine {
			problems = append(problems, "also_used: a dev box uses its own logins; leave also_used out")
		} else {
			problems = append(problems, plan.addAgentAlso(alsoUsed, roots)...)
		}
	}
	if len(problems) > 0 {
		log.Printf("[CONTINUE_ONLINE] event=propose_refused project=%s problems=%d reason=invalid_changes", macProject, len(problems))
		return nil, fmt.Errorf("nothing saved; fix these and propose again:\n- %s", strings.Join(problems, "\n- "))
	}
	if err := plan.applySetupAdvice(unusedSetup, missingSetup); err != nil {
		return nil, err
	}
	plan.ID, plan.Note, plan.Ready, plan.agentChanged = uuid.NewString(), strings.TrimSpace(note), true, len(changes) > plan.agentUntick
	if plan.agentUntick > 0 {
		log.Printf("[ONLINE_KEYS] event=agent_untick_ignored project=%s n=%d", macProject, plan.agentUntick)
	}
	logAlsoFound(plan, userID)
	autoStart := plan.shouldAutoStart()
	if active := len(plan.activeAlso()); active > 0 {
		// Only the person's Move click starts a move that carries what else the chat used.
		log.Printf("[CONTINUE_ONLINE] event=auto_start_refused project=%s also=%d reason=needs_person_move", macProject, active)
	}
	log.Printf("[CONTINUE_ONLINE] event=start auto=%t also=%d project=%s space=%s", autoStart, len(plan.activeAlso()), macProject, plan.Space)
	if autoStart {
		plan.Status = "moving"
	} else {
		plan.Status = "proposed"
	}
	continueOnlineCards.Lock()
	if existing := continueOnlineCards.plans[key]; existing != nil && existing.Status == "moving" {
		continueOnlineCards.Unlock()
		return nil, fmt.Errorf("This move is in progress. Check the existing card")
	}
	if plan.App != "" && plan.access == nil {
		pick, _ := ctx.Value(continuePickKey{}).(*continuePick)
		if pick == nil || !continuePicks.CompareAndDelete(continueSource{userID, macProject, chatKey}, pick) {
			continueOnlineCards.Unlock()
			return nil, fmt.Errorf("This app request has already been used or changed. Check the existing move card")
		}
	}
	if plan.access != nil {
		pick, _ := ctx.Value(continuePickKey{}).(*continuePick)
		src := continueSource{userID, macProject, chatKey}
		if !plan.access.matches(src, plan) || !continuePicks.CompareAndDelete(src, pick) {
			continueOnlineCards.Unlock()
			log.Printf("[CONTINUE_ONLINE] event=access_refused project=%s reason=selection_changed", macProject)
			return nil, fmt.Errorf("review the Team destination again")
		}
	}
	continueOnlineCards.plans[key] = plan
	continueOnlineCards.Unlock()
	log.Printf("[CONTINUE_ONLINE] event=proposed project=%s online_project=%s new_project=%t repos=%d files=%d changes=%d needs_key=%t auto_start=%t", macProject, plan.ProjectID, plan.NewProject, len(plan.Repos), len(plan.Files), len(changes), plan.needsKey(), autoStart)
	out := continueOnlineAgentView(plan)
	out["auto_started"] = autoStart
	if autoStart {
		log.Printf("[CONTINUE_ONLINE] event=move_started project=%s online_project=%s new_project=%t server=%s auto=true overrides=0", macProject, plan.ProjectID, plan.NewProject, plan.Server)
		go api.continueOnlineMove(userID, key)
		out["card"] = "moving now"
		out["next"] = "Nothing needed the person's decision, so the move started by itself. Tell the person in one line what is moving (branch, files, handoff note) and that they can watch or stop it on the card."
		return out, nil
	}
	out["card"] = "shown above the message box"
	out["next"] = "The plan card is waiting for the person because you changed the plan, it includes accounts, keys or tools, a GitHub key is missing, or it lists what else this chat used (all ticked). Tell them in one line what to check and to click Move online. Never ask them to untick anything and never untick an also line yourself: only the person decides what stays. Do not move anything yourself; if they ask for a change, propose again."
	if plan.Machine {
		out["next"] = "Review the selected setup, files and schedules, then click Send to dev box. The dev box uses its own AI account. The person reviews setup and optional schedules on the card."
	}
	return out, nil
}

// setLine ticks or unticks one line: a repository by name, one of its changes as <repo>/<path>, or a copied file.
func (plan *continueOnlinePlan) setLine(path string, send bool, reason, by string) bool {
	found := false
	for i := range plan.Also {
		if row := &plan.Also[i]; (path == "also:"+row.ID || path == row.Source) && row.Problem == "" {
			found = true
			if by == "agent" {
				// Everything the chat used starts ticked; only the person unticks (owner, 14 Dec, #8089).
				if !send {
					plan.agentUntick++
				}
				continue
			}
			row.Dropped = !send
		}
	}
	for i := range plan.Repos {
		repo := &plan.Repos[i]
		if path == repo.Name {
			repo.Dropped, repo.Reason, found = !send, reason, true
		}
		for j := range repo.Files {
			if f := &repo.Files[j]; repo.Name+"/"+f.Path == path {
				f.Dropped, f.Reason, f.By, found = !send, reason, by, true
				if send {
					repo.Dropped = false
				}
			}
		}
		repo.count()
	}
	for _, list := range []*[]continueOnlineFile{&plan.Files, &plan.Setup} {
		for i := range *list {
			if f := &(*list)[i]; f.Path == path || f.To == path {
				f.Dropped, f.Reason, f.By, found = !send, reason, by, true
			}
		}
	}
	return found
}

// addFile copies one more file the agent asked for, with the same rules as code's own: no .env, size limits, hidden
// folders under a visible path.
func (plan *continueOnlinePlan) addFile(path, reason string, roots crewroot.Roots) string {
	if strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			path = filepath.Join(home, path[2:])
		}
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(roots.Files, path)
	}
	path = filepath.Clean(path)
	if isEnvFileName(filepath.Base(path)) {
		return "a .env file holds keys: pass it in also_used, and its keys go to the online project's Vault"
	}
	used, total := map[string]bool{}, int64(0)
	for _, list := range [][]continueOnlineFile{plan.Files, plan.Setup} {
		for _, f := range list {
			if f.Source == path {
				return "already in the plan"
			}
			used[f.To], total = true, total+f.Size
		}
	}
	file, why := continueOnlineFileFor(path, roots, used, &total, len(plan.Files)+len(plan.Setup))
	if why == "-" {
		return "not a file on this Mac"
	}
	if why != "" {
		return why
	}
	file.Reason, file.By = reason, "agent"
	plan.Files = append(plan.Files, file)
	return ""
}

// handleContinueOnlineCard is /crew-teams/{project}/continue-online/card on the Mac. GET ?key= is the chat's card
// (empty when it has none); POST {key, id, action: move|cancel|add_key, send: {path: bool}} acts on it.
func (api *StreamingAPI) handleContinueOnlineCard(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	project := mux.Vars(r)["project"]
	if !IsLocalMode() || claims == nil || ownerOfCrewProjectID(project) != claims.UserID {
		externalJSON(w, map[string]any{}) // a chat on the server, or someone else's: no card
		return
	}
	var in struct {
		Key     string          `json:"key"`
		ID      string          `json:"id"`
		Action  string          `json:"action"`
		Send    map[string]bool `json:"send"`
		Choices map[string]bool `json:"choices"`
	}
	if r.Method == http.MethodGet {
		in.Key = r.URL.Query().Get("key")
	} else if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in) != nil {
		log.Printf("[CONTINUE_ONLINE] event=card_refused project=%s reason=invalid_arguments", project)
		externalError(w, 400, "invalid_arguments", "Send the chat and what to do.")
		return
	}
	key := continueOnlineCardKey(claims.UserID, in.Key)
	continueOnlineCards.Lock()
	plan := continueOnlineCards.plans[key]
	if plan != nil && plan.macProject != project {
		plan = nil
	}
	if r.Method == http.MethodGet || plan == nil {
		defer continueOnlineCards.Unlock()
		if plan == nil {
			if r.Method != http.MethodGet {
				log.Printf("[CONTINUE_ONLINE] event=card_refused project=%s action=%q reason=no_plan", project, in.Action)
				externalError(w, 404, "no_plan", "This chat has no plan to move now. Ask its agent to continue it online.")
				return
			}
			externalJSON(w, map[string]any{})
			return
		}
		externalJSON(w, plan)
		return
	}
	if in.ID != plan.ID {
		continueOnlineCards.Unlock()
		log.Printf("[CONTINUE_ONLINE] event=card_refused project=%s action=%q reason=plan_changed", project, in.Action)
		externalError(w, 409, "plan_changed", "The agent proposed a newer plan; check the card again.")
		return
	}
	switch in.Action {
	case "claim_check":
		defer continueOnlineCards.Unlock()
		// The same completed card can mount more than once (switching tabs or reloading).
		message := ""
		if plan.Status == "moved" && plan.Done != nil && plan.Done.SetupState == "pending" {
			message = plan.Done.FollowUp
			plan.Done.SetupState = "checking"
			log.Printf("[CONTINUE_ONLINE] event=setup_check project=%s chat=%s state=checking", project, plan.Done.ChatID)
		}
		externalJSON(w, map[string]string{"message": message})
	case "cancel":
		if plan.Status == "moving" {
			continueOnlineCards.Unlock()
			log.Printf("[CONTINUE_ONLINE] event=cancel_refused project=%s reason=moving", project)
			externalError(w, 409, "moving", "The move is running; it can't be cancelled now.")
			return
		}
		onlineProject := plan.ProjectID
		delete(continueOnlineCards.plans, key)
		continueOnlineCards.Unlock()
		api.settleAppChoice(in.Key, plan)
		log.Printf("[CONTINUE_ONLINE] event=cancelled project=%s online_project=%s", project, onlineProject)
		externalJSON(w, map[string]any{})
	case "stop":
		if plan.Status != "moving" {
			status := plan.Status
			continueOnlineCards.Unlock()
			log.Printf("[CONTINUE_ONLINE] event=stop_refused project=%s status=%s reason=not_moving", project, status)
			externalError(w, 409, "not_moving", "The move is not running now.")
			return
		}
		cancelFn := plan.cancel
		plan.cancel = nil
		plan.Status = "failed"
		if n := len(plan.Steps) - 1; n >= 0 && plan.Steps[n].State == "running" {
			plan.Steps[n].State, plan.Steps[n].Text = "failed", "Stopped by you."
		} else {
			plan.Steps = append(plan.Steps, continueOnlineStep{Text: "Stopped by you.", State: "failed"})
		}
		onlineProject := plan.ProjectID
		continueOnlineCards.Unlock()
		if cancelFn != nil {
			cancelFn()
		}
		log.Printf("[CONTINUE_ONLINE] event=move_stopped project=%s online_project=%s", project, onlineProject)
		continueOnlineCards.Lock()
		externalJSON(w, plan)
		continueOnlineCards.Unlock()
	case "move":
		if plan.Status != "proposed" && plan.Status != "failed" {
			status := plan.Status
			continueOnlineCards.Unlock()
			log.Printf("[CONTINUE_ONLINE] event=move_refused project=%s status=%s reason=not_ready", project, status)
			externalError(w, 409, "not_ready", "This plan is not waiting to move.")
			return
		}
		if !plan.chooseReview(in.Choices) {
			continueOnlineCards.Unlock()
			log.Printf("[CONTINUE_ONLINE] event=move_refused project=%s reason=review_changed", project)
			externalError(w, 409, "review_changed", "Review the current setup before continuing. Reload the card and try again.")
			return
		}
		for path, send := range in.Send {
			plan.setLine(path, send, map[bool]string{true: "You ticked it.", false: "You unticked it."}[send], "you")
		}
		plan.Status, plan.Steps, plan.Done = "moving", nil, nil
		onlineProject, newProject, serverName := plan.ProjectID, plan.NewProject, plan.Server
		continueOnlineCards.Unlock()
		api.settleAppChoice(in.Key, plan)
		// The card's Move click is the only way a reviewed plan starts; origin and agent say where the click came from.
		log.Printf("[CONTINUE_ONLINE] event=move_started project=%s online_project=%s new_project=%t server=%s auto=false overrides=%d origin=%q agent=%q", project, onlineProject, newProject, serverName, len(in.Send), r.Header.Get("Origin"), truncateRunes(r.UserAgent(), 80))
		go api.continueOnlineMove(claims.UserID, key)
		continueOnlineCards.Lock()
		externalJSON(w, plan)
		continueOnlineCards.Unlock()
	case "add_key":
		continueOnlineCards.Unlock()
		if err := api.continueOnlineAddKey(r.Context(), claims.UserID, plan); err != nil {
			log.Printf("[CONTINUE_ONLINE] event=github_key_failed project=%s online_project=%s reason=%q", project, plan.ProjectID, err)
			externalError(w, 409, "key_not_added", err.Error())
			return
		}
		continueOnlineCards.Lock()
		for i := range plan.Repos {
			if plan.Repos[i].Fetch == "needs_key" {
				plan.Repos[i].Fetch = "ok"
			}
		}
		startNow := plan.Status == "proposed" && plan.shouldAutoStart()
		var onlineProject, serverName string
		var newProject bool
		if startNow {
			plan.Status, plan.Steps, plan.Done = "moving", nil, nil
			onlineProject, newProject, serverName = plan.ProjectID, plan.NewProject, plan.Server
		}
		externalJSON(w, plan)
		continueOnlineCards.Unlock()
		if startNow {
			log.Printf("[CONTINUE_ONLINE] event=move_started project=%s online_project=%s new_project=%t server=%s auto=true overrides=0", project, onlineProject, newProject, serverName)
			go api.continueOnlineMove(claims.UserID, key)
		}
	default:
		continueOnlineCards.Unlock()
		log.Printf("[CONTINUE_ONLINE] event=card_refused project=%s action=%q reason=invalid_action", project, in.Action)
		externalError(w, 400, "invalid_arguments", "action must be move, stop, cancel or add_key.")
	}
}

// continueOnlineAddKey copies this Mac's GITHUB_TOKEN (the project's GitHub connection, else the person's own Vault
// key) into the online project's vault, which only its owner and co-owners may change (the server checks).
func (api *StreamingAPI) continueOnlineAddKey(ctx context.Context, userID string, plan *continueOnlinePlan) error {
	if plan.Machine {
		return fmt.Errorf("set up GitHub on the machine; Mac credentials do not move")
	}
	if plan.ProjectID == "" {
		return fmt.Errorf("the online project is made by the move; add GITHUB_TOKEN to its vault after it")
	}
	if plan.macMine() {
		if _, err := plan.checkPersonal(ctx, userID); err != nil {
			return err
		}
	}
	token := api.macGitHubToken(ctx, userID, plan.macRoot)
	if token == "" {
		return fmt.Errorf("this Mac has no GITHUB_TOKEN to add; connect GitHub in Vault (Settings, Vault, GitHub) first")
	}
	if err := saveOnlineProjectKey(ctx, userID, plan, "GITHUB_TOKEN", token); err != nil {
		return fmt.Errorf("GITHUB_TOKEN could not be added: %v", err)
	}
	log.Printf("[CONTINUE_ONLINE] project=%s online_project=%s event=github_key_added", plan.macProject, plan.ProjectID)
	return nil
}

// continueOnlineMove does the move the card shows, step by step, as the Mac project's owner signed in to the server.
// A failed step stops the steps after it; the card says which one and can try again.
func (api *StreamingAPI) continueOnlineMove(userID, key string) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	continueOnlineCards.Lock()
	plan := continueOnlineCards.plans[key]
	if plan != nil {
		plan.cancel = cancel
	}
	continueOnlineCards.Unlock()
	if plan == nil {
		return
	}
	defer func() {
		continueOnlineCards.Lock()
		if plan.cancel != nil {
			plan.cancel = nil
		}
		continueOnlineCards.Unlock()
	}()
	stopped := func() bool {
		if ctx.Err() != nil {
			return true
		}
		continueOnlineCards.Lock()
		defer continueOnlineCards.Unlock()
		return plan.Status != "moving"
	}
	update := func(change func()) {
		continueOnlineCards.Lock()
		change()
		continueOnlineCards.Unlock()
	}
	step := func(text string) int {
		n := 0
		update(func() {
			plan.Steps = append(plan.Steps, continueOnlineStep{Text: text, State: "running"})
			n = len(plan.Steps) - 1
		})
		return n
	}
	finish := func(n int, text string) {
		update(func() {
			if plan.Status == "moving" && n < len(plan.Steps) {
				plan.Steps[n].State, plan.Steps[n].Text = "done", firstNonEmptyTrimmed(text, plan.Steps[n].Text)
			}
		})
	}
	settleStep := func(n int, text string, ok bool) {
		finish(n, text)
		if !ok {
			update(func() {
				if plan.Status == "moving" && n < len(plan.Steps) {
					plan.Steps[n].State = "failed"
				}
			})
		}
	}
	fail := func(n int, reason, errDetail, text string) {
		if ctx.Err() != nil {
			return // stopped by user; keep the "Stopped by you." state
		}
		update(func() {
			if n < len(plan.Steps) {
				plan.Steps[n].State, plan.Steps[n].Text = "failed", text
			}
			plan.Status = "failed"
		})
		log.Printf("[CONTINUE_ONLINE] event=move_failed project=%s online_project=%s step=%d reason=%s err=%q", plan.macProject, plan.ProjectID, n, reason, errDetail)
		plan.logMove("failed", reason)
	}
	if stopped() {
		return
	}
	plan.logMove("started", "")
	if id, err := plan.continueGitSelection(ctx, userID); err != nil || id != plan.githubSelection {
		fail(step("Checking GitHub"), "github_selection_changed", "", "Check the selected GitHub account and review the move again.")
		return
	}
	conn := plan.conn
	if plan.macMine() {
		n := step("Checking your private destination")
		current, err := plan.personalConnection(userID)
		if err != nil || !api.unboundSource(ctx, userID, plan.macProject) || (plan.ProjectID == "" && !plan.NewProject) {
			fail(n, "private_destination_changed", "", "Check your server sign-in and choose the destination again.")
			return
		}
		plan.conn, conn = current, current
		finish(n, "Server sign-in checked")
	}
	if plan.Machine {
		n := step("Checking the linked machine project")
		ctx = context.WithValue(ctx, UserContextKey, &UserClaims{UserID: userID, Username: userID})
		current, err := handoffMachine(ctx, userID, plan.macProject, plan.conn.ID, plan.ProjectID)
		if err != nil {
			fail(n, "machine_unavailable", "linked project unavailable", err.Error())
			return
		}
		if current.MachineID != conn.MachineID || current.User.ID != conn.User.ID || current.RelayDeviceID != conn.RelayDeviceID {
			fail(n, "machine_changed", "", "Reconnect the selected dev box and start a new review.")
			return
		}
		conn = current
		plan.conn = current
		if !plan.checkLinkedTeam(ctx, userID) {
			fail(n, "team_unverified", "", "Could not verify the same Team. Reconnect the linked project and sign in on the dev box.")
			return
		}
		if plan.CheckTeam {
			finish(n, "Dev box and Team verified")
		} else {
			finish(n, "Machine project checked")
		}
	}
	if plan.NewProject && plan.ProjectID == "" {
		// A proposal can sit open while the Team is switched off or linked
		// elsewhere. Do not create a project for a stale destination.
		if plan.Space == onlineSpaceTeam {
			n := step("Checking the Team")
			check := &continueOnlinePlan{macProject: plan.macProject, macName: plan.macName}
			places := api.onlinePlaces(ctx, check)
			if check.conn.ID != conn.ID || check.team != plan.team || check.conn.User.ID != conn.User.ID ||
				!slices.ContainsFunc(places, func(p continuePlace) bool {
					return p.Space == onlineSpaceTeam && p.Problem == "" && p.Project == ""
				}) {
				fail(n, "team_destination_changed", "Team unavailable or already linked", "The Team changed. Nothing moved. Open Continue online again.")
				return
			}
			finish(n, "Team checked")
		}
		if stopped() {
			return
		}
		n := step("Making " + plan.ProjectName)
		made, err := api.createContinuationProject(ctx, userID, plan)
		var created struct {
			Project string `json:"project"`
			Name    string `json:"name"`
			Team    string `json:"team"`
		}
		_ = json.Unmarshal([]byte(made), &created)
		if err != nil || created.Project == "" {
			why := "its ID is unknown"
			if err != nil {
				why = laptopActionErrorText(err.Error())
			}
			fail(n, "create_project_failed", why, "The online project could not be made: "+why+". Try again.")
			return
		}
		if plan.Space != "mine" && created.Team != "in its Users" {
			// The online agent starts only in a project the Team is in: stop here, not two steps later. Try again makes
			// the same call, which returns the same project and adds the Team again.
			teamErr := strings.TrimPrefix(created.Team, "not added: ")
			fail(n, "team_not_added", teamErr, "Made "+plan.ProjectName+", but the Team could not be added to it ("+teamErr+"). Try again, or add the Team on its Access page (Users).")
			return
		}
		update(func() {
			plan.ProjectID, plan.ProjectName = created.Project, firstNonEmptyTrimmed(created.Name, plan.ProjectName)
		})
		finish(n, "Made "+plan.ProjectName)
	}
	if plan.ProjectID != "" {
		ctx = context.WithValue(ctx, UserContextKey, &UserClaims{UserID: userID, Username: userID})
		incomplete := false
		if !plan.Machine {
			if _, err := plan.checkOnlineProject(ctx, userID); err != nil {
				n := step("Checking the online project")
				fail(n, "project_changed", "", "Reopen Continue online to check your project access.")
				return
			}
		}
		if stopped() {
			return
		}
		finishStep := func(n int, text string, ok bool) {
			state := "done"
			if !ok {
				state = "failed"
			}
			update(func() {
				if plan.Status == "moving" && n < len(plan.Steps) {
					plan.Steps[n].State, plan.Steps[n].Text = state, firstNonEmptyTrimmed(text, plan.Steps[n].Text)
				}
			})
		}
		connCheck := api.newContinueConnectionCheck(ctx, userID, plan)
		keys := api.continueOnlineKeyItemsFromInventory(ctx, userID, plan, connCheck.srcInv, connCheck.srcInvErr)
		also, alsoProblems := alsoKeyItems(ctx, plan, userID)
		items := plan.reviewedKeys(keys, also)
		for _, row := range plan.Review {
			if row.Selected && row.kind == "key" && !slices.ContainsFunc(items, func(k onlineKeyItem) bool { return k.name == row.ref }) {
				alsoProblems = append(alsoProblems, verifySelectedKeyMissingReason(row, connCheck.srcInv, connCheck.srcInvErr))
			}
		}
		for _, row := range plan.Review {
			if !row.Selected || row.kind != "home_key" {
				continue
			}
			n := step("Checking " + row.Label)
			ok, line := api.verifyHomeKeyTransfer(ctx, userID, plan, row, connCheck)
			if !ok {
				incomplete = true
			}
			finishStep(n, line, ok)
		}
		if len(items) > 0 || len(alsoProblems) > 0 {
			n := step("Checking selected keys")
			saved, failed := api.continueOnlineCarryKeysChecked(ctx, userID, plan, items, connCheck)
			failed = append(failed, alsoProblems...)
			line := "Set up " + continueOnlineCount(saved, "key")
			if len(failed) > 0 {
				incomplete = true
				line += "; check in Vault: " + strings.Join(failed, "; ")
			}
			finishStep(n, line, len(failed) == 0)
		}
		if stopped() {
			return
		}
		apps := api.continueOnlineAppItemsFromInventory(ctx, userID, plan, true, connCheck.srcInv, connCheck.srcInvErr)
		var selected []onlineAppItem
		var missing []string
		for _, row := range plan.Review {
			if !row.Selected || row.kind != "app" {
				continue
			}
			i := slices.IndexFunc(apps, func(a onlineAppItem) bool { return a.vaultID == row.ref })
			if i < 0 {
				missing = append(missing, verifyMissingAppReason(ctx, row, connCheck.srcInv, connCheck.srcInvErr))
			} else if row.reuseOnly && apps[i].homeConnector == "" {
				missing = append(missing, row.Label+" (moved off your personal server Vault since review; reconnect in Vault)")
			} else {
				selected = append(selected, apps[i])
			}
		}
		if len(selected)+len(missing) > 0 {
			n := step("Connecting apps")
			saved, failed, signin := api.continueOnlineCarryAppsChecked(ctx, userID, plan, selected, connCheck)
			failed = append(failed, missing...)
			line := continueOnlineCount(saved-len(signin), "tool") + " connected"
			if len(signin) > 0 {
				line += "; sign in once: " + strings.Join(signin, ", ")
			}
			if len(failed) > 0 {
				line += "; check in Vault: " + strings.Join(failed, "; ")
			}
			ok := len(failed)+len(signin) == 0
			incomplete = incomplete || !ok
			finishStep(n, line, ok)
		}
		for _, row := range plan.Review {
			if row.Selected && row.kind == "google" {
				n := step("Checking Google Apps")
				ok, line := api.verifyGoogleTransfer(ctx, userID, plan, row, connCheck)
				incomplete = incomplete || !ok
				finishStep(n, line, ok)
			}
		}
		if stopped() {
			return
		}
		if extraProblems := api.verifyAdditionalConnections(ctx, userID, plan, connCheck); len(extraProblems) > 0 {
			n := step("Checking other project connections")
			incomplete = true
			finishStep(n, "Check at destination: "+strings.Join(extraProblems, "; "), false)
		}
		if stopped() {
			return
		}
		if slices.ContainsFunc(plan.Review, func(r *transferChoice) bool { return r.Group == transferPlugins && r.Selected }) {
			n := step("Checking skills and plugins")
			missing := api.transferExtensions(ctx, userID, plan)
			if len(missing) > 0 {
				incomplete = true
				finish(n, "Check at destination: "+strings.Join(missing, ", "))
			} else {
				finish(n, "Skills and plugins installed")
			}
		}
		plan.setupIncomplete = incomplete
	}
	// Do not let a destination ignore an explicit account choice.
	if plan.model != nil {
		if check, err := plan.checkOnlineProject(ctx, userID); err != nil || !check.SupportsAIChoice {
			n := step("Checking the online account")
			fail(n, "account_check_unavailable", "destination cannot confirm account selection", "This server could not confirm support for your AI account. Check the connection and server version.")
			return
		}
	}
	if plan.needsNewRepo() {
		n := step("Making a private GitHub repository for your files")
		var repos []continueOnlineRepo
		rec, err := projectGitHubConnection(ctx, userID, plan.macRoot)
		if err == nil && (rec == nil || rec.ID != plan.githubSelection || githubTokenValue(rec) == "") {
			err = fmt.Errorf("the selected GitHub account changed. Try again")
		}
		if err == nil {
			repos, err = newRepos(ctx, githubTokenValue(rec), plan.Chat, plan.Repos, plan.loose)
		}
		if err != nil {
			// The files still go, as uploaded copies.
			logOnlineAgent("repo_failed", "project", plan.macProject, "agent", plan.sourceKey, "reason", "github_repo_failed")
			update(func() { plan.uploadDirectly("github_repo_failed", nil) })
			finish(n, "Could not make a private GitHub repository ("+err.Error()+"), so your files are uploaded as copies instead")
		} else {
			update(func() { plan.Repos, plan.loose = repos, nil })
			finish(n, "Made a private GitHub repository for your files")
		}
	}
	branches := []continueOnlineRepo{}
	for _, repo := range plan.Repos {
		if stopped() {
			return
		}
		if !repo.sends() {
			continue
		}
		n := step("Checking the version of " + repo.Name)
		sha, err := plan.prepareGit(ctx, userID, repo)
		if err != nil {
			fail(n, "git_failed", repo.Name+": "+err.Error(), repo.Name+": "+err.Error())
			return
		}
		repo.Head = sha
		if repo.CheckoutOnly {
			finish(n, "Pinned "+repo.Name+" at "+sha[:12]+" for online checkout (no push)")
		} else {
			finish(n, "Pushed "+repo.Branch+" ("+repo.Name+"); your other uncommitted work stays as it is")
		}
		branches = append(branches, repo)
		if repo.temp {
			_ = os.RemoveAll(repo.Root) // pushed; the copy of the loose files is no longer needed
		}
	}
	copied, problems := []string{}, []string{}
	files := []continueOnlineFile{}
	installSetup := featureflags.On("online_agents_v1") && !plan.Machine // v1 §8: installed, not copied
	setup, install := plan.Setup, []continueOnlineFile{}
	if installSetup {
		setup, install = splitOnlineSetup(plan.Setup) // instructions go as copies to read; memory and skills are installed
	}
	for _, f := range append(append([]continueOnlineFile{}, plan.Files...), setup...) {
		if !f.Dropped {
			files = append(files, f)
		}
	}
	if len(files) > 0 {
		if stopped() {
			return
		}
		n := step(fmt.Sprintf("Uploading %s", continueOnlineCount(len(files), "file")))
		for _, file := range files {
			if stopped() {
				return
			}
			data, err := os.ReadFile(file.Source)
			if err != nil {
				problems = append(problems, file.Path+": could not be read")
				continue
			}
			if _, err := callServerTool(ctx, userID, conn, "files", map[string]any{"action": "write", "crew_id": plan.ProjectID, "path": file.To, "content_base64": base64.StdEncoding.EncodeToString(data)}); err != nil {
				problems = append(problems, file.Path+": "+err.Error())
				continue
			}
			copied = append(copied, file.To)
		}
		text := "Uploaded " + continueOnlineCount(len(copied), "file")
		if len(problems) > 0 {
			text += "; " + continueOnlineCount(len(problems), "file") + " could not be copied (the online agent is told)"
		}
		finish(n, text)
	}
	// What these two leave undone is checked again before the agent counts as ready (onlineSetupGaps), so it is told to
	// the online agent and shown to the person but does not settle the outcome yet.
	setupProblems := []string{}
	if installSetup && len(install) > 0 {
		if stopped() {
			return
		}
		n := step("Installing the agent's memory and skills")
		installed, kept, err := installSetupInSpace(ctx, serverSpaceFiles{owner: userID, project: plan.ProjectID, conn: conn}, plan.Chat, install)
		copied = append(copied, installed...)
		ready := []string{}
		if slices.ContainsFunc(install, func(f continueOnlineFile) bool { return f.To == "MEMORY.md" && !f.Dropped }) {
			ready = append(ready, "memory")
		}
		if count := len(skillNames(install)) - len(kept); count > 0 {
			ready = append(ready, continueOnlineCount(count, "skill"))
		}
		text := "Ready online: " + firstNonEmptyTrimmed(strings.Join(ready, " and "), "nothing new")
		if len(kept) > 0 {
			text += "; the project already had its own " + strings.Join(kept, ", ") + ", so it kept that"
			update(func() {
				for _, k := range kept {
					plan.Skipped = append(plan.Skipped, k+" (the online project has a different one with this name)")
				}
			})
		}
		if err != nil {
			failed := strings.ReplaceAll(err.Error(), "\n", "; ")
			setupProblems = append(setupProblems, "setup: "+failed)
			text = "Some memory or skills could not move: " + failed
		}
		logOnlineAgent("setup", "project", plan.macProject, "agent", plan.sourceKey, "instruction_copies", len(setup), "skills", len(skillNames(install)), "installed", len(installed), "kept", len(kept), "outcome", map[bool]string{true: "failed", false: "done"}[err != nil])
		settleStep(n, text, err == nil)
	}
	if installSetup {
		if stopped() {
			return
		}
		wanted := movingBrainRepos(effectiveBrainRepos(ctx, userID, plan.macRoot))
		n := -1
		if len(wanted) > 0 {
			n = step("Linking Knowledge Bases")
		}
		linked, missing, company := linkBrainRepos(wanted, serverBrain{owner: userID, project: plan.ProjectID, conn: conn}.calls(ctx))
		update(func() { plan.brains = linked })
		ok := len(missing) == 0
		logOnlineAgent("brain", "project", plan.macProject, "agent", plan.sourceKey, "wanted", len(wanted), "linked", len(linked), "missing", len(missing), "company_unreadable", len(company))
		missing = append(missing, company...)
		setupProblems = append(setupProblems, missing...)
		if n < 0 && len(missing) > 0 {
			n = step("Linking Knowledge Bases")
		}
		if n >= 0 {
			text := continueOnlineCount(len(linked), "Knowledge Base") + " linked: " + strings.Join(linked, ", ")
			if len(linked) == 0 {
				text = "No Knowledge Base linked"
			}
			if len(missing) > 0 {
				text += "; " + strings.Join(missing, "; ")
			}
			settleStep(n, text, ok)
		}
	}
	history := plan.history
	for len(history) > 1 {
		data, _ := json.Marshal(history)
		if len(data) <= continueOnlineHistoryLimit {
			break
		}
		history = history[max(1, len(history)/4):] // the oldest part goes first
	}
	if stopped() {
		return
	}
	metaBranches := make([]continueOnlineMetaRepo, 0, len(branches))
	for _, repo := range branches {
		metaBranches = append(metaBranches, continueOnlineMetaRepo{Name: repo.Name, Remote: repo.Remote, Branch: repo.Branch, Checkout: repo.Checkout})
	}
	n := step("Starting the online agent with the conversation")
	var reply continueOnlineReply
	message := continueOnlineFirstMessage(plan, branches, copied, append(slices.Clone(problems), setupProblems...))
	var err error
	if plan.Machine {
		err = api.sendMachineHandoff(ctx, userID, plan.macProject, conn, plan.ProjectID, machineChatInput{Name: plan.Chat, Note: message, History: history}, &reply)
	} else {
		// Carry public card text from the exact source, never its audience or rules.
		var card ProductAgentIdentity
		if doc, loadErr := defaultProductConversationRegistryStore().loadDocument(ctx, productConversationRegistryPath(userID)); loadErr == nil {
			card = doc.Agents[productConversationRegistryEntryKey(crewProfileID, plan.sourceKey)]
		}
		var ticket string
		if plan.access != nil {
			ticket = plan.access.ticket
		}
		if plan.macMine() {
			if _, e := plan.personalConnection(userID); e != nil {
				fail(n, "private_destination_changed", "", "Check your server sign-in and try again.")
				return
			}
		}
		err = api.continueOnlineRemote(ctx, userID, conn, plan.team, continuationInput{AccessTicket: ticket, ProjectID: plan.ProjectID, Name: plan.Chat, Purpose: card.Purpose, Examples: card.Examples, Source: plan.macName, SourceKey: plan.sourceKey, MacProject: plan.macProject, Branches: metaBranches, Message: message, History: history, AI: plan.model}, &reply)
	}
	if err != nil {
		errDetail := laptopActionErrorText(err.Error())
		fail(n, "start_agent_failed", errDetail, "The online agent could not be started: "+errDetail+". Try again.")
		return
	}
	if stopped() {
		return
	}
	done := &continueOnlineDone{Project: plan.ProjectID, ProjectName: plan.ProjectName, Agent: reply.Name, ChatID: reply.ChatID, Reply: reply.Reply, StillWorking: reply.StillWorking, Address: reply.Address}
	if !plan.Machine {
		markContinuedOnlineSibling(ctx, userID, plan.sourceKey, reply)
		if featureflags.On("online_agents_v1") && reply.TurnState != "failed" {
			moved, workerProblems := api.moveWorkers(ctx, userID, conn, plan, reply.ChatID, metaBranches)
			update(func() { plan.workersMoved, plan.Skipped = moved, append(plan.Skipped, workerProblems...) })
		}
	}
	text := "Online agent started"
	if plan.Machine {
		text = "Dev box agent started"
	}
	plan.setupIncomplete = plan.setupIncomplete || len(problems) > 0
	done.SetupState = "pending"
	if reply.TurnState == "failed" {
		text = "Online chat created, but its first turn failed"
		plan.setupIncomplete = true
		done.FollowUp = fmt.Sprintf("The destination chat was created but its first turn failed. Report the failure without private details. Do not send another turn, change accounts, move again or publish anything. Mark server_project_files action=continue_online_status project=%q chat_id=%q setup_state=missing.", plan.ProjectID, reply.ChatID)
	} else {
		if !reply.StillWorking && strings.TrimSpace(reply.Reply) != "" && !reply.readyPrefix() {
			done.FollowUp = fmt.Sprintf("The online agent %q in %s asked:\n\n%s\n\nAnswer it with server_project_files action=continue_online_answer (project=%s, chat_id=%s, message). Copy a missing file first with action=write (project=%s, server=%s). Use only the destination’s own credentials; never send secret values. Repeat until it says it is ready, then tell me in one line where the chat continues.", reply.Name, plan.ProjectName, reply.Reply, plan.ProjectID, reply.ChatID, plan.ProjectID, conn.ID)
		}
		// Reuse the existing Mac follow-up, only after this exact chat opened.
		// A real question already needs an answer; avoid a second turn in that case.
		if done.FollowUp == "" {
			route := fmt.Sprintf("using server_project_files action=continue_online_answer project=%q chat_id=%q", plan.ProjectID, reply.ChatID)
			if !plan.Machine && reply.Address != "" {
				route = fmt.Sprintf("using messages action=ask target=%q submission_id=%q", reply.Address, "setup-"+reply.ChatID)
			}
			done.FollowUp = fmt.Sprintf("Check the completed handoff. Send one setup check %s. Ask the new agent to verify its working folder, expected files and branches, available conversation context and required tools, then reply with what is ready or missing. No changes except to its PROJECT_INSTRUCTIONS.md, no credentials or private content. Do not repeat the move or try another destination. Report readiness only from its reply; if pending, say so.", route)
		} else {
			done.FollowUp += " In the same answer ask it to confirm setup and report anything missing, without credentials."
		}
		if installSetup {
			done.FollowUp += onlineSetupCheck(plan.ProjectID, len(setup) > 0, skillNames(install), plan.brains)
		}
		for _, app := range plan.movingApps() {
			route := plan.ProjectID
			if plan.Machine {
				route += " with placement=machine"
			}
			done.FollowUp += fmt.Sprintf(" Then move the app %q into the same project: call publish_dashboard_online with dashboard_id=%q, mode=review and online_project=%s. Keep its linked workflows, tables and schedules plus anything else it needs that you found, and route this agent to the new online agent %q (agent_routes, online_agent). Check the review, then call it again with mode=publish and the same selections, review_key, revision and target_revision as expected_revision (empty for a new app). If target_revision exists, omit tables; never re-import data. If the same move is already confirmed, do not publish again. Then tell the online agent the app is there so it can run its workflows once and check the page, and answer what it asks.", app, app, route, reply.ChatID)
			log.Printf("[CONTINUE_ONLINE] event=app_follows project=%s app=%s online_project=%s chat=%s", plan.macProject, app, plan.ProjectID, reply.ChatID)
		}
		if len(plan.agentChecks) > 0 {
			done.FollowUp += " Specifically confirm " + strings.Join(plan.agentChecks, ", ") + " in that same reply. Report missing if any required item remains unverified. Use read-only checks; never print key values."
		}
		done.FollowUp += " " + continueModelAdvice + " First destination turn: " + firstNonEmptyTrimmed(reply.TurnState, "unconfirmed") + "."
		done.FollowUp += fmt.Sprintf(" After receiving the destination reply, update the Mac card with server_project_files action=continue_online_status project=%q chat_id=%q setup_state=ready only if required checks passed, or setup_state=missing if anything required is missing. Describe missing items in chat without secrets. If awaiting a reply, leave the card pending and update it when the reply arrives.", plan.ProjectID, reply.ChatID)
	}
	continueOnlineCards.Lock()
	if ctx.Err() != nil || plan.Status != "moving" || n >= len(plan.Steps) {
		continueOnlineCards.Unlock()
		return
	}
	plan.Steps[n] = continueOnlineStep{Text: text, State: "done"}
	if reply.TurnState == "failed" {
		plan.Steps[n].State = "failed"
	}
	plan.accessReceipt = reply.AccessReceipt
	plan.Done, plan.Status = done, "moved"
	continueOnlineCards.Unlock()
	api.settleAppChoice(strings.TrimPrefix(key, userID+"\x00"), plan)
	plan.logMove("ready", "")
	log.Printf("[CONTINUE_ONLINE] event=move_finished project=%s server=%s online_project=%s chat=%s new_project=%t branches=%d files=%d problems=%d still_working=%t follow_up=%t", plan.macProject, plan.conn.Name, plan.ProjectID, reply.ChatID, plan.NewProject, len(branches), len(copied), len(problems), reply.StillWorking, done.FollowUp != "")
}

// markContinuedOnlineSibling gives the Mac chat its one note line about the online agent it continued as, and the
// left menu's "Continued online as" line (#8053). Siblings: neither chat is the other's worker.
func markContinuedOnlineSibling(ctx context.Context, userID, sourceKey string, reply continueOnlineReply) {
	sourceKey, name := strings.TrimSpace(sourceKey), firstNonEmptyTrimmed(reply.Name, "the online agent")
	if sourceKey == "" {
		log.Printf("[ONLINE_SIBLING] event=linked mac_chat= online_chat=%s side=mac outcome=no_mac_chat", reply.ChatID)
		return
	}
	note := fmt.Sprintf("This chat continued online as its sibling %q: it runs on its own, and is not your worker.", name)
	if reply.Address != "" {
		note += " Message it at " + reply.Address + " for a handover."
	}
	change := chatContextChange{ForkNote: &note, ContinuedOnlineAs: &name}
	outcome := "ok"
	if _, err := defaultProductConversationRegistryStore().setChatContextOptions(ctx, userID, crewProfileID, sourceKey, change, userID); err != nil {
		outcome = "save_failed"
	} else if reply.Address == "" {
		outcome = "no_online_address"
	}
	log.Printf("[ONLINE_SIBLING] event=linked mac_chat=%s online_chat=%s side=mac outcome=%s", sourceKey, reply.ChatID, outcome)
}

// Only the original Mac chat may report the outcome for its exact completed move.
func recordContinueSetup(userID, sessionID, macProject, project, chatID, state string) error {
	continueOnlineCards.Lock()
	defer continueOnlineCards.Unlock()
	plan := continueOnlineCards.plans[continueOnlineCardKey(userID, sessionID)]
	if plan == nil || plan.macProject != macProject || plan.Status != "moved" || plan.Done == nil || plan.ProjectID != project || chatID == "" || plan.Done.ChatID != chatID || plan.Done.SetupState != "checking" || (state != "ready" && state != "missing") {
		log.Printf("[CONTINUE_ONLINE] event=setup_refused project=%s reason=invalid_handoff_or_state", macProject)
		return fmt.Errorf("report ready or missing only for the current setup check")
	}
	if state == "ready" && plan.setupIncomplete {
		state = "missing"
	}
	plan.Done.SetupState = state
	log.Printf("[CONTINUE_ONLINE] event=setup_check project=%s chat=%s state=%s", macProject, chatID, state)
	return nil
}
