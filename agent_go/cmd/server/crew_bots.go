package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// A bot is one agent of a project on the server that its maker shares for others to use without joining the project
// (#4545). Each person who uses it gets a private chat with it (their own conversation, Run mode, cost to them), and
// other agents call the project's functions its maker picks by name, which the bot's agent then does in a fresh chat
// per call (adoptCrewBotIdentity); Ask (its chat) is always on. A bot is not a co-owner, User or Team
// share (those are people who work in the project), and not the dashboard (shared by link).
type crewBot struct {
	// Icon is an emoji; Avatar, when set, is a photo or an icon on a colour and shows instead (crew_bot_avatar.go).
	Icon   string         `json:"icon,omitempty"`
	Avatar *crewBotAvatar `json:"avatar,omitempty"`
	// Everyone is anyone at the company; otherwise People and the people of Teams are its audience.
	Everyone  bool     `json:"everyone,omitempty"`
	People    []string `json:"people,omitempty"`
	Teams     []string `json:"teams,omitempty"`
	Functions []string `json:"functions,omitempty"`
	// Maker is the person whose agent this is (the main owner or a co-owner); only they change it.
	Maker string `json:"maker"`
	Since string `json:"since,omitempty"`
}

const crewBotIconMaxRunes = 8

// crewBotRoot is the folder of a project on the server from its registry record.
func crewBotRoot(rec projectOwnerRecord) string {
	if rec.CanonicalRoot != "" {
		return rec.CanonicalRoot
	}
	return "Crew/" + rec.Folder
}

// crewBotAdmits says whether user may use the bot at key: the project's builders always may; otherwise the person must
// be an active account with the project product and in the bot's audience. Read on every call, so a Team leave or an
// audience change takes effect at once.
func crewBotAdmits(rec projectOwnerRecord, key, user string) bool {
	bot, ok := rec.Bots[key]
	user = strings.TrimSpace(user)
	if !ok || user == "" || !crewLivesOnServer(rec.ProjectID) {
		return false
	}
	if user == rec.OwnerID || containsID(rec.CoOwners, user) {
		return true
	}
	if !crewTeamAccountActive(user) {
		return false
	}
	if bot.Everyone || containsID(bot.People, user) {
		return true
	}
	// Direct live header lookup for only the Teams listed on bot.Teams:
	// 0 directory scans and 0 full Agents decodes (#7125).
	for _, teamID := range bot.Teams {
		if teamID == "" {
			continue
		}
		team, _, _, err := readCrewTeamHeaderRaw(teamID)
		if err != nil {
			continue
		}
		crewTeamRecordHeaderOnly.Add(1)
		if team.On && (team.OwnerID == user || containsID(crewTeamJoinedPeople(team), user)) {
			return true
		}
	}
	return false
}

// crewBotAdmitsAny says whether a bot of the project at root admits user. It opens the project to them in Run mode,
// as any shared project does, but the project is not listed in their Projects: they reach it through Bots.
func crewBotAdmitsAny(root, user string) bool {
	rec, ok := crewOwnerRecordAt(root)
	if !ok {
		return false
	}
	for key := range rec.Bots {
		if crewBotAdmits(rec, key, user) {
			return true
		}
	}
	return false
}

// crewBotAgent is the bot's agent in its maker's chats, with its current name and purpose.
func crewBotAgent(ctx context.Context, rec projectOwnerRecord, key string) (crewOwnerChat, bool) {
	bot, ok := rec.Bots[key]
	if !ok {
		return crewOwnerChat{}, false
	}
	store := defaultProductConversationRegistryStore()
	records, err := store.projectChats(ctx, bot.Maker, rec.Product, rec.ProjectID)
	if err != nil {
		return crewOwnerChat{}, false
	}
	for _, record := range records {
		if record.ConversationKey == key {
			identities, _ := store.agentIdentities(ctx, bot.Maker, rec.Product, rec.ProjectID)
			return crewOwnerChat{Record: record, Identity: identities[key], OwnerID: bot.Maker}, true
		}
	}
	return crewOwnerChat{}, false
}

// crewBotSharedAgents are the bots of the project at root that admit caller, as shared agents (for the project's Ask
// chat and ask_crew with chat_id).
func crewBotSharedAgents(ctx context.Context, caller, root string) []sharedCrewAgent {
	rec, ok := crewOwnerRecordAt(root)
	if !ok {
		return nil
	}
	out := []sharedCrewAgent{}
	for _, key := range crewBotKeys(rec) {
		if !crewBotAdmits(rec, key, caller) {
			continue
		}
		tab, found := crewBotAgent(ctx, rec, key)
		if !found {
			continue
		}
		out = append(out, sharedCrewAgent{ChatID: key, Name: firstNonEmptyTrimmed(tab.Identity.Name, tab.Record.Title, "Agent"), Purpose: tab.Identity.Purpose, Examples: tab.Identity.Examples, Selected: true, OwnerName: crewOwnerDisplayName(tab.OwnerID), tab: tab})
	}
	return out
}

func crewBotKeys(rec projectOwnerRecord) []string {
	keys := make([]string, 0, len(rec.Bots))
	for key := range rec.Bots {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

type crewBotFunction struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	InputSchema map[string]any `json:"input_schema,omitempty"`
	// Workflow names the project workflow this function runs, for a workflow function.
	Workflow string `json:"workflow,omitempty"`
}

// crewBotOffer is one function a bot may offer. Workflow is set for a function of one of the project's workflows: a
// call through the bot runs that workflow with typed inputs, no agent turn in between (owner, 28 Nov).
type crewBotOffer struct {
	fn       crewFunction
	workflow *triggerTarget
}

func (o crewBotOffer) view(schema bool) crewBotFunction {
	out := crewBotFunction{Name: o.fn.Name, Description: o.fn.Description}
	if schema {
		out.InputSchema = o.fn.InputSchema
	}
	if o.workflow != nil {
		out.Workflow = o.workflow.Label
	}
	return out
}

// crewBotOffers lists what a bot of the project at root may offer besides Ask: the project's agent functions, then the
// functions of each of its workflows. A workflow function whose name is already taken is left out (logged), since
// callers name a bot function by its name alone.
func crewBotOffers(ctx context.Context, rec projectOwnerRecord, root string) []crewBotOffer {
	out := []crewBotOffer{}
	taken := map[string]bool{"ask": true}
	target := triggerTarget{Kind: triggerCallerCrew, Path: root, CrewID: rec.ProjectID, CrewProfile: rec.Product, CrewOwner: rec.OwnerID}
	if functions, err := readCrewFunctions(ctx, target); err == nil {
		for _, fn := range offeredCrewFunctions(ctx, target, functions) {
			if !taken[fn.Name] {
				taken[fn.Name] = true
				out = append(out, crewBotOffer{fn: fn})
			}
		}
	}
	for _, binding := range crewWorkflowsOf(root) {
		manifest, found, err := ReadWorkflowManifest(ctx, binding.Root)
		if err != nil || !found || manifest == nil {
			continue
		}
		workflow := &triggerTarget{Kind: triggerCallerWorkflow, Path: binding.Root, Label: firstNonEmptyTrimmed(manifest.Label, "Workflow"), Manifest: manifest}
		for _, fn := range workflowFunctions(manifest) {
			if taken[fn.Name] {
				log.Printf("[CREW_BOT] project=%s workflow=%s function=%s action=offer result=name_taken", rec.ProjectID, manifest.ID, fn.Name)
				continue
			}
			taken[fn.Name] = true
			out = append(out, crewBotOffer{fn: fn, workflow: workflow})
		}
	}
	return out
}

func findCrewBotOffer(offers []crewBotOffer, name string) (crewBotOffer, bool) {
	for _, o := range offers {
		if o.fn.Name == strings.TrimSpace(name) {
			return o, true
		}
	}
	return crewBotOffer{}, false
}

type crewBotView struct {
	userAvatarFields
	// Connection is, on a Mac, the sign-in of the bot's server: its photo is read through it.
	Connection   string            `json:"connection,omitempty"`
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	Purpose      string            `json:"purpose,omitempty"`
	Icon         string            `json:"icon,omitempty"`
	ProjectID    string            `json:"project_id"`
	ProjectTitle string            `json:"project_title"`
	Workspace    string            `json:"workspace"`
	MakerName    string            `json:"maker_name"`
	Mine         bool              `json:"mine,omitempty"`
	Functions    []crewBotFunction `json:"functions"`
	// Audience is shown to the maker only.
	Everyone bool     `json:"everyone,omitempty"`
	People   []string `json:"people,omitempty"`
	Teams    []string `json:"teams,omitempty"`
}

func crewBotFunctionsFor(ctx context.Context, rec projectOwnerRecord, root string, bot crewBot) []crewBotFunction {
	out := []crewBotFunction{{Name: "ask", Description: "Ask it anything in your own chat."}}
	if len(bot.Functions) == 0 {
		return out
	}
	for _, offer := range crewBotOffers(ctx, rec, root) {
		if containsID(bot.Functions, offer.fn.Name) {
			out = append(out, offer.view(true))
		}
	}
	return out
}

// crewBotsFor lists every bot on the server that admits caller, the caller's own first.
func crewBotsFor(ctx context.Context, caller string) []crewBotView {
	records, err := defaultProjectOwners().All()
	if err != nil {
		return nil
	}
	out := []crewBotView{}
	for _, rec := range records {
		if len(rec.Bots) == 0 || !isProjectProfileID(rec.Product) {
			continue
		}
		for _, key := range crewBotKeys(rec) {
			if view, ok := crewBotViewFor(ctx, rec, key, caller); ok {
				out = append(out, view)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Mine != out[j].Mine {
			return out[i].Mine
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out
}

// crewBotViewFor is the bot at key as caller sees it, when it admits them and its agent still exists.
func crewBotViewFor(ctx context.Context, rec projectOwnerRecord, key, caller string) (crewBotView, bool) {
	if !crewBotAdmits(rec, key, caller) {
		return crewBotView{}, false
	}
	tab, found := crewBotAgent(ctx, rec, key)
	if !found {
		return crewBotView{}, false
	}
	root := crewBotRoot(rec)
	_, title := crewOwnerAndTitle(rec.ProjectID)
	bot := rec.Bots[key]
	view := crewBotView{userAvatarFields: crewBotAvatarFields(key, rec.Bots[key]), ID: key, Name: firstNonEmptyTrimmed(tab.Identity.Name, tab.Record.Title, "Agent"), Purpose: tab.Identity.Purpose, Icon: bot.Icon, ProjectID: rec.ProjectID, ProjectTitle: firstNonEmptyTrimmed(title, rec.Folder), Workspace: root, MakerName: crewOwnerDisplayName(bot.Maker), Mine: bot.Maker == caller, Functions: crewBotFunctionsFor(ctx, rec, root, bot)}
	if view.Mine {
		view.Everyone, view.People, view.Teams = bot.Everyone, bot.People, bot.Teams
	}
	return view, true
}

// crewBotRecordByID is the project record that holds the bot with this id (its key starts with the project id).
func crewBotRecordByID(bot string) (projectOwnerRecord, bool) {
	projectID, _, found := strings.Cut(bot, codeChatSideMarker)
	if !found {
		return projectOwnerRecord{}, false
	}
	rec, ok := crewOwnerRecordAt(crewProjectRootByID(projectID))
	if !ok {
		return projectOwnerRecord{}, false
	}
	_, isBot := rec.Bots[bot]
	return rec, isBot
}

// crewBotChange is the maker's edit of one agent's bot. Nil fields keep what is saved.
type crewBotChange struct {
	Workspace string    `json:"workspace"`
	Agent     string    `json:"agent"`
	On        *bool     `json:"on,omitempty"`
	Icon      *string   `json:"icon,omitempty"`
	Name      *string   `json:"name,omitempty"`
	Purpose   *string   `json:"purpose,omitempty"`
	Everyone  *bool     `json:"everyone,omitempty"`
	People    *[]string `json:"people,omitempty"`
	Teams     *[]string `json:"teams,omitempty"`
	Functions *[]string `json:"functions,omitempty"`
	// Avatar sets (operation set: a photo, or an icon and colour) or removes (operation remove) the bot's picture.
	Avatar *userAvatarRequest `json:"avatar,omitempty"`
}

// crewBotEditable is the agent at key in the project at root when caller made it there (the main owner or a co-owner).
func crewBotEditable(ctx context.Context, caller, root, key string) (projectOwnerRecord, crewOwnerChat, error) {
	// The maker's card reads this on every open, so a refusal is logged once per change (#5024).
	refuse := func(rec projectOwnerRecord, reason, msg string) (projectOwnerRecord, crewOwnerChat, error) {
		logOnChange("crew_bot_edit|"+caller+"|"+root+"|"+key, "[CREW_BOT] event=edit_refused actor=%s project=%s agent=%s reason=%s", caller, rec.ProjectID, key, reason)
		return rec, crewOwnerChat{}, errors.New(msg)
	}
	rec, ok := crewOwnerRecordAt(root)
	if !ok || !crewLivesOnServer(rec.ProjectID) {
		return refuse(rec, fmt.Sprintf("not_server_project record=%t", ok), "Bots are for projects on the server. A project on a Mac shares its agents through its Team.")
	}
	if caller != rec.OwnerID && !containsID(rec.CoOwners, caller) {
		return refuse(rec, "not_owner_or_co_owner", "Only the person who made this agent can make it a bot.")
	}
	short, side := strings.CutPrefix(key, rec.ProjectID+codeChatSideMarker)
	if !side || short == "" || strings.Contains(short, ":") || hiddenFromTabStrip(key) || crewFunctionTabKey(key) {
		return refuse(rec, "not_project_agent", "Choose one of the project's own agents.")
	}
	store := defaultProductConversationRegistryStore()
	records, err := store.projectChats(ctx, caller, rec.Product, rec.ProjectID)
	if err != nil {
		return rec, crewOwnerChat{}, err
	}
	for _, record := range records {
		if record.ConversationKey == key {
			identities, _ := store.agentIdentities(ctx, caller, rec.Product, rec.ProjectID)
			return rec, crewOwnerChat{Record: record, Identity: identities[key], OwnerID: caller}, nil
		}
	}
	return refuse(rec, fmt.Sprintf("not_callers_agent chats=%d", len(records)), "Only the person who made this agent can make it a bot.")
}

func crewBotTeamChoices(user string) []map[string]string {
	out := []map[string]string{}
	for _, team := range crewTeamsOnHeaders() {
		if team.OwnerID == user || containsID(crewTeamJoinedPeople(team), user) {
			out = append(out, map[string]string{"team_id": team.ProjectID, "name": team.Name})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return strings.ToLower(out[i]["name"]) < strings.ToLower(out[j]["name"]) })
	return out
}

// applyCrewBotChange validates and saves the maker's change, then returns the bot as its maker sees it.
func applyCrewBotChange(ctx context.Context, caller string, change crewBotChange) (map[string]any, error) {
	state, err := applyCrewBotChangeChecked(ctx, caller, change)
	if err != nil {
		log.Printf("[CREW_BOT] event=save_refused actor=%s workspace=%q agent=%s reason=%q", caller, change.Workspace, change.Agent, err.Error())
	}
	return state, err
}

func applyCrewBotChangeChecked(ctx context.Context, caller string, change crewBotChange) (map[string]any, error) {
	root, key := strings.TrimSpace(change.Workspace), strings.TrimSpace(change.Agent)
	rec, tab, err := crewBotEditable(ctx, caller, root, key)
	if err != nil {
		return nil, err
	}
	bot, existed := rec.Bots[key]
	if existed && bot.Maker != caller {
		return nil, fmt.Errorf("Only the person who made this agent can change its bot.")
	}
	if change.On != nil && !*change.On {
		if err := writeCrewBot(root, key, nil); err != nil {
			return nil, err
		}
		log.Printf("[CREW_BOT] actor=%s project=%s agent=%s action=off", caller, rec.ProjectID, key)
		return crewBotState(ctx, caller, root, key)
	}
	if !existed && (change.On == nil || !*change.On) {
		return nil, fmt.Errorf("Turn the bot on first (on=true).")
	}
	if !existed {
		bot = crewBot{Maker: caller, Since: time.Now().UTC().Format(time.RFC3339), Icon: "🤖"}
		// A new bot offers every function the project offers (owner, 28 Nov); the maker unticks what they keep back.
		if change.Functions == nil {
			for _, offer := range crewBotOffers(ctx, rec, root) {
				bot.Functions = append(bot.Functions, offer.fn.Name)
			}
		}
	}
	if change.Icon != nil {
		icon := strings.TrimSpace(*change.Icon)
		if len([]rune(icon)) > crewBotIconMaxRunes {
			return nil, fmt.Errorf("Use one emoji or a few letters for the icon.")
		}
		bot.Icon = icon
		bot.Avatar = nil // an emoji replaces a picture
	}
	if change.Avatar != nil {
		avatar, err := crewBotAvatarFrom(*change.Avatar)
		if err != nil {
			return nil, err
		}
		bot.Avatar = avatar
		if avatar == nil && bot.Icon == "" {
			bot.Icon = "🤖"
		}
	}
	if change.Everyone != nil {
		bot.Everyone = *change.Everyone
	}
	if change.People != nil {
		people := []string{}
		for _, id := range *change.People {
			id = strings.TrimSpace(id)
			if id == "" || containsID(people, id) {
				continue
			}
			if !crewTeamAccountActive(id) {
				return nil, fmt.Errorf("Choose people from the company directory.")
			}
			people = append(people, id)
		}
		bot.People = people
	}
	if change.Teams != nil {
		choices := crewBotTeamChoices(caller)
		teams := []string{}
		for _, id := range *change.Teams {
			if !slices.ContainsFunc(choices, func(c map[string]string) bool { return c["team_id"] == id }) {
				return nil, fmt.Errorf("Choose a Team you are in.")
			}
			if !containsID(teams, id) {
				teams = append(teams, id)
			}
		}
		bot.Teams = teams
	}
	if change.Functions != nil {
		offers := crewBotOffers(ctx, rec, root)
		names := []string{}
		for _, name := range *change.Functions {
			if name == "ask" {
				continue
			}
			if _, found := findCrewBotOffer(offers, name); !found {
				return nil, fmt.Errorf("The project has no function %q.", name)
			}
			if !containsID(names, name) {
				names = append(names, name)
			}
		}
		bot.Functions = names
	}
	if change.Name != nil || change.Purpose != nil {
		if change.Name != nil && strings.TrimSpace(*change.Name) == "" {
			return nil, fmt.Errorf("A bot needs a name.")
		}
		if change.Purpose != nil && len([]rune(strings.Join(strings.Fields(*change.Purpose), " "))) > productAgentPurposeMaxRunes {
			return nil, fmt.Errorf("Keep the purpose under %d characters.", productAgentPurposeMaxRunes)
		}
		if _, err := defaultProductConversationRegistryStore().setAgentIdentity(ctx, caller, tab.Record.ProfileID, key, change.Name, change.Purpose, caller); err != nil {
			return nil, err
		}
	}
	if err := writeCrewBot(root, key, &bot); err != nil {
		return nil, err
	}
	log.Printf("[CREW_BOT] actor=%s project=%s agent=%s action=save everyone=%t people=%d teams=%d functions=%d", caller, rec.ProjectID, key, bot.Everyone, len(bot.People), len(bot.Teams), len(bot.Functions))
	return crewBotState(ctx, caller, root, key)
}

func writeCrewBot(root, key string, bot *crewBot) error {
	identity, ok := projectIdentityOf(root)
	if !ok {
		return fmt.Errorf("Project unavailable")
	}
	var project string
	err := defaultProjectOwners().modify(func(projects map[string]projectOwnerRecord) (bool, error) {
		id := projectOwnerKey(identity.Product, identity.Folder)
		record, exists := projects[id]
		if !exists {
			return false, fmt.Errorf("Project unavailable")
		}
		bots := map[string]crewBot{}
		for k, v := range record.Bots {
			bots[k] = v
		}
		if bot == nil {
			if _, had := bots[key]; !had {
				return false, nil
			}
			delete(bots, key)
		} else {
			bots[key] = *bot
		}
		if len(bots) == 0 {
			bots = nil
		}
		record.Bots = bots
		projects[id] = record
		project = record.ProjectID
		return true, nil
	})
	if err == nil {
		publishCrewPanelChanged(project) // the agent's header bot chip and card read it again
	}
	return err
}

// crewTabBot is an agent's bot on its header chip (crew_tab_setup.go): how many functions other agents can call, and
// who may use it, worded by the server. The audience is the maker's to see (as in Bots); others read "Shared as a bot".
type crewTabBot = apicontract.TeamTabBot

func crewTabBotFor(key string, bot crewBot, viewer string) *crewTabBot {
	count := len(bot.Functions)
	fns := crewBotOffersLine(count)
	who := "Shared as a bot"
	if viewer == bot.Maker {
		who = crewBotAudienceLine(bot)
	}
	return &crewTabBot{UserAvatarFields: crewBotAvatarFields(key, bot), Icon: bot.Icon, Functions: count, Line: who + " · " + fns}
}

// crewBotOffersLine is what a bot offers: Ask is always on, so a bot with no functions ticked still answers questions
// (owner, 28 Nov: "0 functions" read as if it could do nothing).
func crewBotOffersLine(functions int) string {
	switch functions {
	case 0:
		return "Ask only"
	case 1:
		return "Ask + 1 function"
	default:
		return fmt.Sprintf("Ask + %d functions", functions)
	}
}

// crewBotAudienceLine is who may use the bot, in a few words.
func crewBotAudienceLine(bot crewBot) string {
	if bot.Everyone {
		return "Anyone at the company"
	}
	parts := []string{}
	if n := len(bot.People); n > 0 {
		parts = append(parts, fmt.Sprintf("%d %s", n, map[bool]string{true: "person", false: "people"}[n == 1]))
	}
	if n := len(bot.Teams); n > 0 {
		parts = append(parts, fmt.Sprintf("%d Team%s", n, map[bool]string{true: "", false: "s"}[n == 1]))
	}
	if len(parts) == 0 {
		return "Only you so far"
	}
	return strings.Join(parts, " and ")
}

// crewBotState is the maker's card for one agent: whether it is a bot, its settings and what can be chosen.
func crewBotState(ctx context.Context, caller, root, key string) (map[string]any, error) {
	rec, tab, err := crewBotEditable(ctx, caller, root, key)
	if err != nil {
		return nil, err
	}
	available := []crewBotFunction{}
	for _, offer := range crewBotOffers(ctx, rec, root) {
		available = append(available, offer.view(false))
	}
	people := []map[string]string{}
	bot, on := rec.Bots[key]
	for _, id := range bot.People {
		people = append(people, map[string]string{"user_id": id, "name": crewOwnerDisplayName(id)})
	}
	out := map[string]any{
		"on": on, "agent": key, "name": firstNonEmptyTrimmed(tab.Identity.Name, tab.Record.Title, "Agent"), "purpose": tab.Identity.Purpose,
		"icon": bot.Icon, "everyone": bot.Everyone, "people": people, "teams": nonNilStrings(bot.Teams), "functions": nonNilStrings(bot.Functions),
		"available_functions": available, "team_choices": crewBotTeamChoices(caller), "avatar_icons": avatarBotIcons,
	}
	if on {
		fields := crewBotAvatarFields(key, bot)
		out["avatar_url"], out["avatar_icon"], out["avatar_color"] = fields.AvatarURL, fields.AvatarIcon, fields.AvatarColor
	}
	return out, nil
}

// crewBotCallKey marks a function call made through a bot with the bot's key, so the bot's agent does the work
// (crewFunctionCall.BotAgent, adoptCrewBotIdentity). Set only by crewBotCall, never from a request.
type crewBotCallKey struct{}

// adoptCrewBotIdentity gives a call made through a bot that bot agent's setup (owner, 28 Nov): the call's fresh chat
// takes the agent's name, purpose, examples, own instructions, reply style and model, so the agent people were given is
// the one that answers. The chat's prompt and model come from that identity like any chat's. A maker's own provider
// account stays theirs: another person's run uses the model on the project's account.
func adoptCrewBotIdentity(ctx context.Context, owner, profileID, conversationKey string, call *crewFunctionCall) {
	rec, ok := crewBotRecordByID(call.BotAgent)
	if !ok {
		log.Printf("[CREW_BOT] bot=%s call=%s action=run_as_agent result=bot_gone", call.BotAgent, call.ID)
		return
	}
	tab, found := crewBotAgent(ctx, rec, call.BotAgent)
	if !found {
		log.Printf("[CREW_BOT] bot=%s call=%s action=run_as_agent result=agent_gone", call.BotAgent, call.ID)
		return
	}
	from := tab.Identity
	from.Name = firstNonEmptyTrimmed(from.Name, tab.Record.Title)
	if tab.OwnerID != owner {
		from.ConnectionID = ""
	}
	err := defaultProductConversationRegistryStore().adoptAgentIdentity(ctx, owner, profileID, conversationKey, from, tab.OwnerID)
	log.Printf("[CREW_BOT] bot=%s call=%s action=run_as_agent err=%v", call.BotAgent, call.ID, err)
}

// crewBotCall runs one of the bot's functions as the signed-in person, on the same typed-call path MCP and dashboards
// use (access, caller policy and call ownership are checked there). The bot's agent does the work.
func (api *StreamingAPI) crewBotCall(w http.ResponseWriter, r *http.Request, caller string, botID, function string, args map[string]any, submissionID string) {
	projectID, _, _ := strings.Cut(botID, codeChatSideMarker)
	root := crewProjectRootByID(projectID)
	rec, ok := crewOwnerRecordAt(root)
	if root == "" || !ok || !crewBotAdmits(rec, botID, caller) {
		log.Printf("[CREW_BOT] event=call_refused bot=%s user=%s function=%q reason=not_shared project_found=%t record=%t", botID, caller, function, root != "", ok)
		externalError(w, 404, "not_found", "This bot is not shared with you.")
		return
	}
	if !containsID(rec.Bots[botID].Functions, function) {
		log.Printf("[CREW_BOT] event=call_refused bot=%s user=%s function=%q reason=function_not_offered offered=%d", botID, caller, function, len(rec.Bots[botID].Functions))
		externalError(w, 404, "not_found", "This bot has no such function. Ask it in its chat instead.")
		return
	}
	if args == nil {
		args = map[string]any{}
	}
	ctx := context.WithValue(r.Context(), crewBotCallKey{}, botID)
	if offer, found := findCrewBotOffer(crewBotOffers(ctx, rec, root), function); found && offer.workflow != nil {
		api.crewBotWorkflowCall(w, ctx, *offer.workflow, offer.fn, args, submissionID)
		return
	}
	req := httptest.NewRequest(http.MethodPost, "/api/external/call", nil)
	req = req.WithContext(ctx)
	rec2 := httptest.NewRecorder()
	api.externalCrewCall(rec2, req, "project_functions_call", map[string]any{"crew_id": projectID, "function": function, "input": args, "submission_id": submissionID, "wait_seconds": float64(20)})
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(rec2.Code)
	_, _ = w.Write(rec2.Body.Bytes())
}

// crewBotWorkflowCall runs a project workflow's function for someone a bot admits, as that person: the function's own
// caller list still decides, the call and its cost are theirs, and the workflow runs with typed inputs, no agent turn
// in between. Being admitted by the bot is the access; the caller is not given the workflow itself.
func (api *StreamingAPI) crewBotWorkflowCall(w http.ResponseWriter, ctx context.Context, target triggerTarget, fn crewFunction, args map[string]any, submissionID string) {
	bot, _ := ctx.Value(crewBotCallKey{}).(string)
	claims := GetUserFromContext(ctx)
	if claims == nil {
		log.Printf("[CREW_BOT] event=call_refused bot=%s workflow=%s function=%q reason=signed_out", bot, target.stampID(), fn.Name)
		externalError(w, 401, "unauthorized", "Sign in again to use this bot.")
		return
	}
	if token := claims.AccessToken; token != nil && !token.Allows("runs:execute") {
		log.Printf("[CREW_BOT] event=call_refused bot=%s user=%s workflow=%s function=%q reason=token_scope need=runs:execute", bot, logUsernameForUserID(claims.UserID), target.stampID(), fn.Name)
		externalError(w, 403, "forbidden", "This connection cannot run functions.")
		return
	}
	schedule, err := findWorkflowFunctionTrigger(target.Manifest, fn.Name)
	if err != nil || !sharedFunctionCallerAllowed(target.Manifest, schedule.Function, externalCrewCaller(claims).Stamp) {
		reason := "caller_not_in_function_callers"
		if err != nil {
			reason = "workflow_function_missing"
		}
		log.Printf("[CREW_BOT] event=call_refused bot=%s user=%s workflow=%s function=%q reason=%s", bot, logUsernameForUserID(claims.UserID), target.stampID(), fn.Name, reason)
		externalError(w, 403, "forbidden", "This function does not allow you to call it.")
		return
	}
	call, err := api.startCrewFunctionCall(context.WithoutCancel(ctx), claims.UserID, externalCrewCaller(claims), target, fn, args, externalCrewCallTimeout, submissionID)
	if err != nil {
		externalError(w, 400, "call_refused", err.Error())
		return
	}
	externalJSON(w, externalWorkflowCallResponse(ctx, call, 20*time.Second))
}

// crewBotWorkflowCallReadable: a workflow call made through a bot is read (functions action=status) by its caller while
// the bot still admits them and the connection may use the bot's project.
func crewBotWorkflowCallReadable(claims *UserClaims, call *crewFunctionCall) bool {
	call.mu.Lock()
	bot, kind := call.BotAgent, call.TargetKind
	call.mu.Unlock()
	if bot == "" || kind != triggerCallerWorkflow {
		return false
	}
	rec, ok := crewBotRecordByID(bot)
	if !ok || !crewBotAdmits(rec, bot, sanitizeUserIDForPath(claims.UserID)) {
		return false
	}
	return claims.AccessToken == nil || claims.AccessToken.AllowsCrew(workspaceTokenProjectID(rec.ProjectID))
}

// handleCrewBots serves the Company page's Bots tab and the maker's bot card:
// GET  /api/bots                          bots shared with me and my own
// GET  /api/bots/agent?workspace=&agent=  the maker's card for one agent
// PUT  /api/bots/agent                    save the maker's change
// POST /api/bots/call                     call one of a bot's functions
// POST /api/bots/ask                      ask a bot (a Mac project's agents, through the Mac's sign-in)
// GET  /api/bots/read?inbox_id=           read the bot's answer to an ask
// GET  /api/bots/avatar?bot=&revision=   the bot's photo, for someone it admits
func (api *StreamingAPI) handleCrewBots(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if IsLocalMode() && !IsMultiUserMode() {
		// On a Mac, bots come from the server it is signed in to; a project on this Mac can add them (crew_bots_mac.go).
		api.handleMacProjectBots(w, r)
		return
	}
	claims := GetUserFromContext(r.Context())
	if claims == nil || claims.UserID == "" || claims.Provider == "bot_route" || !userAllowedProduct(claims, crewProfileID) {
		externalError(w, 401, "authentication_required", "Sign in to use bots.")
		return
	}
	caller := sanitizeUserIDForPath(claims.UserID)
	path := strings.TrimSuffix(r.URL.Path, "/")
	switch {
	case r.Method == http.MethodGet && strings.HasSuffix(path, "/bots/avatar"):
		serveCrewBotAvatar(w, r, caller)
	case r.Method == http.MethodPost && strings.HasSuffix(path, "/bots/ask"):
		var body struct {
			Bot          string `json:"bot"`
			Message      string `json:"message"`
			InboxID      string `json:"inbox_id"`
			SubmissionID string `json:"submission_id"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&body) != nil || decoder.Decode(new(any)) != io.EOF {
			externalError(w, 400, "invalid_arguments", "invalid bot ask")
			return
		}
		api.externalBotsCall(w, r, map[string]any{"action": "ask", "bot": body.Bot, "message": body.Message, "inbox_id": body.InboxID, "submission_id": body.SubmissionID})
	case r.Method == http.MethodGet && strings.HasSuffix(path, "/bots/read"):
		api.externalBotsCall(w, r, map[string]any{"action": "read", "inbox_id": r.URL.Query().Get("inbox_id")})
	case r.Method == http.MethodGet && strings.HasSuffix(path, "/bots"):
		externalJSON(w, map[string]any{"bots": crewBotsFor(r.Context(), caller)})
	case r.Method == http.MethodGet && strings.HasSuffix(path, "/bots/agent"):
		state, err := crewBotState(r.Context(), caller, r.URL.Query().Get("workspace"), r.URL.Query().Get("agent"))
		if err != nil {
			externalError(w, 403, "not_allowed", err.Error())
			return
		}
		externalJSON(w, state)
	case r.Method == http.MethodPut && strings.HasSuffix(path, "/bots/agent"):
		var change crewBotChange
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 7<<20)) // a picture's photo is up to 5 MB
		decoder.DisallowUnknownFields()
		if decoder.Decode(&change) != nil || decoder.Decode(new(any)) != io.EOF {
			externalError(w, 400, "invalid_arguments", "invalid bot change")
			return
		}
		if !userAccessForClaims(claims).CanEdit {
			log.Printf("[CREW_BOT] event=save_refused actor=%s reason=account_cannot_edit", caller)
			externalError(w, 403, "not_allowed", "Your account cannot change projects.")
			return
		}
		state, err := applyCrewBotChange(r.Context(), caller, change)
		if err != nil {
			externalError(w, 400, "bot_refused", err.Error())
			return
		}
		externalJSON(w, state)
	case r.Method == http.MethodPost && strings.HasSuffix(path, "/bots/call"):
		var body struct {
			Bot          string         `json:"bot"`
			Function     string         `json:"function"`
			Args         map[string]any `json:"args"`
			SubmissionID string         `json:"submission_id"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&body) != nil || decoder.Decode(new(any)) != io.EOF {
			externalError(w, 400, "invalid_arguments", "invalid bot call")
			return
		}
		api.crewBotCall(w, r, caller, body.Bot, body.Function, body.Args, body.SubmissionID)
	default:
		externalError(w, 404, "not_found", "Unknown bots request.")
	}
}

const externalBotsTool = "bots"

// crewBotsUseLine points a project's agents at the bots shared with their person (#4545): the same words every turn,
// so it keeps the prompt cache (about 30 tokens).
const crewBotsUseLine = " Before asking people for help with something outside this project, see if a bot shared with you fits (list shows each one's purpose and functions)."

func externalBotsDefinition(add func(string, string, bool, bool, map[string]any, ...string)) {
	strList := map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
	add(externalBotsTool, "Bots: agents of projects on the server that their makers share for others to use without joining the project. list: the bots shared with you and your own (each with its id, icon, name, purpose, project and functions; ask is always one). ask (bot, message, optional inbox_id): ask a bot; read (inbox_id) returns its answer (the same as messages action=read). call (bot, function, input): call one of its functions by name; read the result with functions action=status. Makers: get (crew_id, agent) shows whether one of your agents in that project is a bot and what can be chosen; set (crew_id, agent, on, and any of icon, name, purpose, everyone, people, teams, functions) makes it a bot, changes it or stops it (on=false). Only the person who made the agent (the project's owner or a co-owner) sets it. everyone=true shares it with anyone at the company; otherwise people (user ids) and teams (team_id from get's team_choices). functions are the project's functions other agents may call by name, its workflows' functions included (a call runs that workflow). Every bot shared with you works in all your projects and over MCP; there is nothing to add first. A bot is not co-owners or Users (people who work in the project: crew_owners) and not the dashboard (shared by its link).", true, false, map[string]any{
		"action":        map[string]any{"type": "string", "enum": []any{"list", "ask", "read", "call", "get", "set"}},
		"bot":           externalString("ask, call: the bot's id from list."),
		"message":       externalString("ask: your message."),
		"inbox_id":      externalString("ask: the inbox from an earlier ask, to continue it. read: the inbox ask returned."),
		"function":      externalString("call: the function's name from list."),
		"input":         map[string]any{"type": "object", "description": "call: the function's input."},
		"submission_id": externalString("ask, call: optional retry key."),
		"crew_id":       externalString("get, set: the project's id."),
		"agent":         externalString("get, set: your agent in that project, by name or chat id."),
		"on":            map[string]any{"type": "boolean", "description": "set: true makes it a bot, false stops it."},
		"icon":          externalString("set: one emoji (clears a picture)."),
		"avatar_icon":   map[string]any{"type": "string", "enum": stringsToAny(avatarBotIcons), "description": "set: show this icon on avatar_color instead of the emoji. A photo is set from the bot card in the app."},
		"avatar_color":  map[string]any{"type": "string", "enum": []any{"blue", "purple", "green", "orange"}, "description": "set: the icon's colour (default blue)."},
		"name":          externalString("set: the bot's name (the agent's name)."),
		"purpose":       externalString("set: one plain sentence on what it does."),
		"everyone":      map[string]any{"type": "boolean", "description": "set: share with anyone at the company."},
		"people":        strList,
		"teams":         strList,
		"functions":     strList,
	}, "action")
}

// crewBotAgentKey finds the caller's agent in a project by chat id or name.
func crewBotAgentKey(ctx context.Context, caller, root, agent string) string {
	agent = strings.TrimSpace(agent)
	rec, ok := crewOwnerRecordAt(root)
	if !ok || agent == "" || strings.Contains(agent, codeChatSideMarker) {
		return agent
	}
	store := defaultProductConversationRegistryStore()
	records, _ := store.projectChats(ctx, caller, rec.Product, rec.ProjectID)
	identities, _ := store.agentIdentities(ctx, caller, rec.Product, rec.ProjectID)
	for _, record := range records {
		name := firstNonEmptyTrimmed(identities[record.ConversationKey].Name, record.Title)
		if strings.EqualFold(name, agent) || strings.TrimPrefix(record.ConversationKey, rec.ProjectID+codeChatSideMarker) == agent {
			return record.ConversationKey
		}
	}
	return agent
}

func (api *StreamingAPI) externalBotsCall(w http.ResponseWriter, r *http.Request, args map[string]any) {
	claims := GetUserFromContext(r.Context())
	if claims == nil || claims.UserID == "" || !userAllowedProduct(claims, crewProfileID) {
		externalError(w, 403, "not_allowed", "Bots need the projects product on this account.")
		return
	}
	if IsLocalMode() && !IsMultiUserMode() {
		externalError(w, 404, "server_only", "Bots are shared from projects on the server.")
		return
	}
	caller := sanitizeUserIDForPath(claims.UserID)
	str := func(key string) string {
		value, _ := args[key].(string)
		return strings.TrimSpace(value)
	}
	token := claims.AccessToken
	switch str("action") {
	case "list":
		externalJSON(w, map[string]any{"bots": crewBotsFor(r.Context(), caller)})
	case "ask":
		bot := str("bot")
		if token != nil && !token.Allows("crews:run") {
			log.Printf("[CREW_BOT] event=ask_refused bot=%s user=%s reason=token_scope need=crews:run", bot, caller)
			externalError(w, 403, "insufficient_scope", "Asking a bot needs a connection that may run projects.")
			return
		}
		projectID, _, _ := strings.Cut(bot, codeChatSideMarker)
		rec, ok := crewOwnerRecordAt(crewProjectRootByID(projectID))
		if !ok || !crewBotAdmits(rec, bot, caller) {
			log.Printf("[CREW_BOT] event=ask_refused bot=%s user=%s reason=not_shared record=%t", bot, caller, ok)
			externalError(w, 404, "not_found", "This bot is not shared with you. See bots action=list.")
			return
		}
		log.Printf("[CREW_BOT] event=ask_admitted bot=%s user=%s project=%s everyone=%t", bot, caller, rec.ProjectID, rec.Bots[bot].Everyone)
		// Asking a bot is a question: it expects an answer, so the bot's chat is told a reply is wanted.
		call := map[string]any{"crew_id": projectID, "chat_id": bot, "message": str("message"), "expects_reply": true}
		for _, key := range []string{"inbox_id", "submission_id"} {
			if v := str(key); v != "" {
				call[key] = v
			}
		}
		api.externalCrewCall(w, r, "ask_crew", call)
	case "read":
		// The bot's answer to an ask, from the inbox the ask returned (the same as messages action=read).
		if str("inbox_id") == "" {
			externalError(w, 400, "invalid_arguments", "read needs the inbox_id from ask.")
			return
		}
		api.externalAgentMessages(w, r, map[string]any{"action": "read", "inbox_id": str("inbox_id")})
	case "call":
		if token != nil && !token.Allows("crews:run") {
			log.Printf("[CREW_BOT] event=call_refused bot=%s user=%s function=%q reason=token_scope need=crews:run", str("bot"), caller, str("function"))
			externalError(w, 403, "insufficient_scope", "Calling a bot's function needs a connection that may run projects.")
			return
		}
		input, _ := args["input"].(map[string]any)
		api.crewBotCall(w, r, caller, str("bot"), str("function"), input, str("submission_id"))
	case "get", "set":
		root := crewProjectRootByID(str("crew_id"))
		if root == "" {
			externalError(w, 404, "not_found", "Project not found. Use its id from workspace action=list.")
			return
		}
		key := crewBotAgentKey(r.Context(), caller, root, str("agent"))
		if str("action") == "get" {
			state, err := crewBotState(r.Context(), caller, root, key)
			if err != nil {
				externalError(w, 403, "not_allowed", err.Error())
				return
			}
			externalJSON(w, state)
			return
		}
		if (token != nil && !token.Allows("crews:write")) || !userAccessForClaims(claims).CanEdit {
			log.Printf("[CREW_BOT] event=save_refused actor=%s project=%s reason=token_or_account_scope token=%t", caller, str("crew_id"), token != nil)
			externalError(w, 403, "insufficient_scope", "Changing a bot needs a connection that may change projects.")
			return
		}
		change := crewBotChange{Workspace: root, Agent: key}
		if v, ok := args["on"].(bool); ok {
			change.On = &v
		}
		if v, ok := args["everyone"].(bool); ok {
			change.Everyone = &v
		}
		for field, dst := range map[string]**string{"icon": &change.Icon, "name": &change.Name, "purpose": &change.Purpose} {
			if v, ok := args[field].(string); ok {
				*dst = &v
			}
		}
		if icon := str("avatar_icon"); icon != "" {
			change.Avatar = &userAvatarRequest{Operation: "set", Icon: icon, Color: str("avatar_color")}
		}
		for field, dst := range map[string]**[]string{"people": &change.People, "teams": &change.Teams, "functions": &change.Functions} {
			if raw, ok := args[field].([]any); ok {
				list := []string{}
				for _, item := range raw {
					if s, ok := item.(string); ok {
						list = append(list, s)
					}
				}
				*dst = &list
			}
		}
		state, err := applyCrewBotChange(r.Context(), caller, change)
		if err != nil {
			externalError(w, 400, "bot_refused", err.Error())
			return
		}
		externalJSON(w, state)
	default:
		externalError(w, 400, "invalid_arguments", "action must be list, ask, read, call, get or set.")
	}
}

// registerCrewBotsChatTool gives a server project's own chat the bots tool (same code as MCP), so a maker can make one
// of their agents here a bot from chat, and anyone can list and use the bots shared with them.
func (api *StreamingAPI) registerCrewBotsChatTool(reg definitionToolRegistrar, gate *productToolGate, claims *UserClaims, readOnly bool, root string) error {
	if claims == nil || claims.UserID == "" || readOnly {
		return nil
	}
	rec, ok := crewOwnerRecordAt(root)
	if ok && IsLocalMode() && !IsMultiUserMode() && rec.ProjectID != "" {
		// A project on this Mac uses the bots of the server it is signed in to.
		return api.registerMacProjectBotsTool(reg, gate, claims)
	}
	if !ok || !crewLivesOnServer(rec.ProjectID) {
		return nil
	}
	projectID := rec.ProjectID
	var description string
	var props map[string]any
	externalBotsDefinition(func(_ string, d string, _ bool, _ bool, p map[string]any, _ ...string) {
		description, props = d, p
	})
	gate.Declare(externalBotsTool)
	return reg.RegisterCustomToolWithTimeout(externalBotsTool, description+" In this chat, get and set default to this project."+crewBotsUseLine, map[string]any{"type": "object", "properties": props, "required": []string{"action"}}, func(ctx context.Context, args map[string]any) (string, error) {
		call := map[string]any{}
		for k, v := range args {
			call[k] = v
		}
		if _, set := call["crew_id"]; !set {
			call["crew_id"] = projectID
		}
		r := httptest.NewRequest(http.MethodPost, "/", nil).WithContext(context.WithValue(ctx, UserContextKey, claims))
		w := httptest.NewRecorder()
		api.externalBotsCall(w, r, call)
		if w.Code >= 300 {
			return "", fmt.Errorf("%s", laptopActionErrorText(w.Body.String()))
		}
		return w.Body.String(), nil
	}, time.Minute, "workspace_advanced")
}
