package server

import (
	"context"
	"log"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workspace"
	"github.com/manishiitg/coding-agent-loop/workspace/dashboards"
)

// Automatic app links (#8041, owner 15 Dec 2026: "fix the left menu where I will see in apps everything properly").
// An app that was never linked gets its links worked out once and saved, so the left menu groups it with no step
// for the person:
//   - workflows whose name matches the app's (each workflow goes to its single best-matching app),
//   - agents whose name matches, and the agent that looks after a matched workflow,
//   - tables the page reads with SQL that exist in the project database.
// Saved links are never touched again here; the person (or an agent) changes them with App links / save_links.

var appNameStopwords = map[string]bool{"the": true, "a": true, "an": true, "of": true, "and": true, "for": true, "in": true, "my": true,
	"app": true, "dashboard": true, "report": true, "check": true, "view": true, "page": true}

var appNameSplit = regexp.MustCompile(`[^a-z0-9]+`)

func appNameTokens(s string) map[string]bool {
	out := map[string]bool{}
	for _, t := range appNameSplit.Split(strings.ToLower(s), -1) {
		if t != "" && !appNameStopwords[t] {
			out[t] = true
		}
	}
	return out
}

// appNameMatch is the share of words two names have in common (0 to 1).
func appNameMatch(a, b map[string]bool) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	common := 0
	for t := range a {
		if b[t] {
			common++
		}
	}
	return float64(common) / float64(len(a)+len(b)-common)
}

const appNameMatchMin = 0.5

// appBestMatch: the one app whose name best matches name, or "" when none reaches half the words or two tie.
func appBestMatch(name string, apps []string) string {
	w := appNameTokens(name)
	pick, top, tie := "", 0.0, false
	for _, id := range apps {
		score := appNameMatch(w, appNameTokens(id))
		if score > top {
			pick, top, tie = id, score, false
		} else if score == top && score > 0 {
			tie = true
		}
	}
	if tie || top < appNameMatchMin {
		return ""
	}
	return pick
}

var appPageTable = regexp.MustCompile(`(?i)\b(?:from|join)\s+["'\x60\[]?([A-Za-z_][A-Za-z0-9_]*)`)

// appAutoLinkChecked remembers, per app with no match, which workflows and agents it was checked against, so an
// unmatched app is not re-read on every menu refresh; a new workflow or agent checks it again.
var appAutoLinkChecked sync.Map

// autoLinkApps works out links for apps that have none saved. taken holds workflows already linked to another app.
func (api *StreamingAPI) autoLinkApps(ctx context.Context, claims *UserClaims, project, root string, unlinked map[string]string, taken map[string]bool) map[string]appLinks {
	out := map[string]appLinks{}
	if len(unlinked) == 0 {
		return out
	}
	agents, _ := appAgents(ctx, claims.UserID, dashboardTarget{Root: root, Kind: "crew", ID: project})
	workflows := crewWorkflowsOf(root)
	parts := make([]string, 0, len(workflows)+len(agents)+1)
	for _, wf := range workflows {
		parts = append(parts, wf.ID)
	}
	parts = append(parts, "|")
	for _, a := range agents {
		parts = append(parts, a.ID+"="+a.Name)
	}
	fingerprint := strings.Join(parts, ",")
	ids := make([]string, 0, len(unlinked))
	for id := range unlinked {
		if last, ok := appAutoLinkChecked.Load(project + "|" + id); !ok || last != fingerprint {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return out
	}
	sort.Strings(ids)
	best := func(name string) string { return appBestMatch(name, ids) }
	agentName := map[string]string{}
	for _, a := range agents {
		agentName[a.ID] = a.Name
	}
	links := map[string]*appLinks{}
	get := func(id string) *appLinks {
		if links[id] == nil {
			links[id] = &appLinks{}
		}
		return links[id]
	}
	for _, wf := range workflows {
		if taken[wf.ID] {
			continue
		}
		def, e := readCrewScript(ctx, wf.Root)
		if e != nil || def == nil {
			continue
		}
		app := best(def.Name)
		if app == "" {
			continue
		}
		l := get(app)
		l.Workflows = append(l.Workflows, wf.ID)
		if tab, ok := strings.CutPrefix(wf.LinkedAgent, project+codeChatSideMarker); ok && agentName[tab] != "" && !appSelected(l.Agents, tab) {
			l.Agents = append(l.Agents, tab)
		}
	}
	for _, a := range agents {
		if app := best(a.Name); app != "" && !appSelected(get(app).Agents, a.ID) {
			get(app).Agents = append(get(app).Agents, a.ID)
		}
	}
	tables := api.appProjectTables(ctx, claims, root)
	for _, id := range ids {
		for _, t := range appPageTables(ctx, root, id) {
			if appSelected(tables, t) && !appSelected(get(id).Tables, t) {
				get(id).Tables = append(get(id).Tables, t)
			}
		}
	}
	for _, id := range ids {
		l := links[id]
		if l == nil || len(l.Workflows)+len(l.Agents)+len(l.Tables) == 0 {
			appAutoLinkChecked.Store(project+"|"+id, fingerprint)
			logOnChange("app_auto_link_none:"+project+":"+id, "[APP_GROUPS] event=auto_linked project=%s app=%s saved=false reason=no_match", project, id)
			continue
		}
		sort.Strings(l.Workflows)
		sort.Strings(l.Tables)
		if e := saveLinkedApp(unlinked[id], *l); e != nil {
			log.Printf("[APP_GROUPS] event=auto_linked project=%s app=%s saved=false reason=save_failed", project, id)
			continue
		}
		log.Printf("[APP_GROUPS] event=auto_linked project=%s app=%s saved=true workflows=%d agents=%d tables=%d reason=name_and_page_match", project, id, len(l.Workflows), len(l.Agents), len(l.Tables))
		out[id] = *l
	}
	return out
}

// appPageTables: table names the app's page reads with SQL (FROM / JOIN), from its saved files.
func appPageTables(ctx context.Context, root, id string) []string {
	src, err := dashboardWorkspaceRequest(ctx, dashboards.Request{Root: root, Action: "get", ID: id})
	if err != nil || src.Snapshot == nil {
		return nil
	}
	var names []string
	for _, text := range src.Snapshot.Files {
		for _, m := range appPageTable.FindAllStringSubmatch(text, -1) {
			if !appSelected(names, m[1]) {
				names = append(names, m[1])
			}
		}
	}
	return names
}

func (api *StreamingAPI) appProjectTables(ctx context.Context, claims *UserClaims, root string) []string {
	client := api.reportPreviewWorkspaceClient(ctx, claims, root)
	if client == nil {
		return nil
	}
	rows, err := client.QueryAuthorizedWorkflowDB(ctx, workspace.QueryWorkflowDBParams{DBPath: path.Join(root, "db/db.sqlite"),
		SQL: "SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name", MaxRows: 500})
	if err != nil {
		return nil
	}
	var names []string
	for _, row := range rows.Rows {
		if name, ok := row["name"].(string); ok && appSQLName.MatchString(name) {
			names = append(names, name)
		}
	}
	return names
}

func appLinksSaved(file string) bool {
	if file == "" {
		return true
	}
	_, err := os.Stat(file)
	return err == nil
}
