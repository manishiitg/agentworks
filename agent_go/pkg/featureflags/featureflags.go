// Package featureflags decides which installations get a feature that is still
// being tested (#8043). It is deliberately small: an installation is a test
// user or a customer, and a flag is on for test users only or for everyone.
//
// The owner decides by stage. A new feature starts at StageTest. When it is
// stable, a one-line change moves it to StageEveryone; a few weeks later the
// flag and its "off" code paths are deleted.
package featureflags

import (
	"log"
	"os"
	"sort"
	"strings"
)

// RingEnv says whether this installation is a test user ("test") or a
// customer (anything else, or unset). Each server sets it in its private
// config; run-from-source sets "test"; the installed Mac app leaves it unset.
const RingEnv = "AGENTWORKS_INSTALL_RING"

const (
	RingTest     = "test"
	RingCustomer = "customer"
)

// Stage is who gets a flag's feature.
type Stage string

const (
	StageLocal    Stage = "local"    // run from source on a laptop only; never a server or the installed app
	StageTest     Stage = "test"     // test installations only
	StageEveryone Stage = "everyone" // every installation; delete the flag soon
)

// Flag is one feature still being tested.
type Flag struct {
	Name        string
	Description string
	Issue       string
	Stage       Stage
	Held        bool // Do not expose even within the staged ring until integration is complete.
}

const AskThreads = "ask_threads"

// flags is every feature flag. Add new features at StageTest.
var flags = []Flag{
	{Name: AskThreads, Description: "Separate teammate Asks from the main chat and sync selected answers.", Issue: "#9153", Stage: StageLocal, Held: true},
	{Name: "unified_team_onboarding", Description: "Unified Team Onboarding bundle: bulk publish and hybrid 1-click Apply/Update all + per-item Review/Apply/Skip for plugins, skills, slash commands, schedules, Team Vault secrets and MCP setup.", Issue: "#8688", Stage: StageTest},
	{Name: "team_selection", Description: "Select individual people from a company Team in project People, with an access preview.", Issue: "#8652", Stage: StageTest},
	{Name: "team_onboarding", Description: "Team onboarding from invitation to first task: an editable plan (first task, agents to meet), shown on the invitation, on joining and in Team > Onboarding.", Issue: "#8644", Stage: StageTest},
	{Name: "live_shared_skills", Description: "Use the current shared skills and plugin guides without installing a copy.", Issue: "#8200", Stage: StageTest},
	{Name: "app_groups", Description: "Apps in the left menu as one group each: page, agent and linked workflows together.", Issue: "#8041", Stage: StageTest},
	{Name: "native_team_join", Description: "A new Claude Code chat joins its person's Team by itself (Codex later), Team-visible by default; /agentworks private opts it out.", Issue: "#8077", Stage: StageTest},
	{Name: "update_nudge", Description: "Mac app update nudge: the ready card comes back daily, a banner after 7 days or 3 releases behind, and a server's minimum app version.", Issue: "#8071", Stage: StageTest},
	{Name: "team_brain", Description: "Team brain (Team notes) as a Team Context source.", Issue: "#7831", Stage: StageTest},
	{Name: "autopilot_team_context", Description: "Autopilot's lead sees the Team context links and watches the ones that bring work, one Watcher each.", Issue: "#8134", Stage: StageTest},
	{Name: "claude_ai_link", Description: "Claude chats on a personal claude.ai login show on claude.ai and the Claude app (Remote Control): two-way, approvals answered on either side.", Issue: "#8241", Stage: StageEveryone},
	{Name: "claude_ai_link_server", Description: "Show on claude.ai for Claude chats on online servers: a person's own Claude login on the server, or the server's company Claude login.", Issue: "#8241", Stage: StageTest},
	{Name: "claude_ai_link_mirror", Description: "Mirror Bridge: sync a paired AgentWorks chat into a paired teammate's own claude.ai and Claude app while keeping one running agent on the chat owner's Claude account.", Issue: "#8814", Stage: StageTest},
	{Name: "company_teams", Description: "Company Teams: groups of people made once in Organization › Teams and added whole to online and Mac projects' People; Pair (Only me / Chosen people / Whole Team) and Share (Let the Team ask it) are independent (#8197).", Issue: "#8127", Stage: StageEveryone},
	{Name: "pair_access", Description: "Set View only or Can type for each person invited to a chat.", Issue: "#8510", Stage: StageEveryone},
	{Name: "unified_share", Description: "One Share menu with separate controls for asking the agent, reading or replying in its chat, and connected apps.", Issue: "#8903", Stage: StageTest},
	{Name: "personal_mcp_catchup", Description: "Multi-Team Catch Up over /api/external/v1/mcp with first-class annotated tools, bounded 1-chat read, optional Strict Read-only mode, and UI discovery touch points.", Issue: "#8986", Stage: StageTest},
	{Name: "share_places", Description: "Suggest places to use this agent from its Share menu.", Issue: "#8529", Stage: StageEveryone},
	{Name: "smart_watchers", Description: "Smart Watchers: ongoing Slack watches of online and dev-box agents, shown on their Team card as the public channels they cover.", Issue: "#8433", Stage: StageTest},
	{Name: "autopilot_linked_asks", Description: "Autopilot tasks follow the ask that hands them out: linked when sent, moved on when the agent says done, marked stuck when it stalls.", Issue: "#8416", Stage: StageEveryone},
	{Name: "mac_resource_row", Description: "A This Mac row in a chat's right panel (Expert mode): CPU, memory and disk, and which chats and apps use them.", Issue: "#8617", Stage: StageLocal},
	{Name: "long_file_nudge", Description: "A chat notice when a project's rules files, MEMORY.md or a skill grow past the recommended size, with one click to ask the agent to tidy them.", Issue: "#8483", Stage: StageLocal},
	{Name: "online_agents_v1", Description: "Online Agents version 1: one-click Run online, people outside the Team can pair with and steer an agent, everything an agent uses moves with it.", Issue: "#9057", Stage: StageTest},
	{Name: "autopilot_goals", Description: "Autopilot works from goals: every task has a done-when, the lead proposes 1-3 goals (outcome goals allowed) and plans tasks toward them.", Issue: "#8482", Stage: StageEveryone},
}

// Ring is this installation's ring: RingTest or RingCustomer. An unset or
// unknown value is a customer, so a missing setting never shows an unfinished
// feature.
func Ring() string {
	if strings.EqualFold(strings.TrimSpace(os.Getenv(RingEnv)), RingTest) {
		return RingTest
	}
	return RingCustomer
}

// runFromSourceLaptop is a test installation running on a laptop: servers run
// in "server" mode even when their ring is test, so a local-stage feature never
// reaches them.
func runFromSourceLaptop() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("AGENTWORKS_DEPLOYMENT_MODE")), "local")
}

// On reports whether the named flag's feature is on here. An unknown name is off.
func On(name string) bool {
	for _, flag := range flags {
		if flag.Name == name {
			if flag.Held {
				return false
			}
			switch flag.Stage {
			case StageEveryone:
				return true
			case StageLocal:
				return Ring() == RingTest && runFromSourceLaptop()
			}
			return Ring() == RingTest
		}
	}
	return false
}

// Status is a flag with whether it is on here, for agents and the app.
type Status struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Issue       string `json:"issue"`
	Stage       Stage  `json:"stage"`
	On          bool   `json:"on"`
}

// Statuses lists every flag, by name.
func Statuses() []Status {
	out := make([]Status, 0, len(flags))
	for _, flag := range flags {
		out = append(out, Status{Name: flag.Name, Description: flag.Description, Issue: flag.Issue, Stage: flag.Stage, On: On(flag.Name)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// LogStartup writes the one line that says what this installation runs.
func LogStartup() {
	on := []string{}
	for _, status := range Statuses() {
		if status.On {
			on = append(on, status.Name)
		}
	}
	log.Printf("[FLAGS] event=startup ring=%s on=%s", Ring(), strings.Join(on, ","))
}
