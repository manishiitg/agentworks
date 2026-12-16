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
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workspace"
	"github.com/manishiitg/coding-agent-loop/workspace/dashboards"
)

// Automatic app links (#8041, owner 15 Dec 2026: "fix the left menu where I will see in apps everything properly").
// An app that was never linked gets its links worked out when something in the project changes, and saved, so the left menu groups it with no step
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

// Auto-linking runs where things change (owner perf rule, 16 Dec 2026: stop the work, don't cache it): when an app is
// created or saved, a workflow is created or saved, or an agent is named. The left menu only reads saved links.
// Changes close together share one run per project.
var (
	appAutoLinkMu      sync.Mutex
	appAutoLinkPending = map[string]string{} // project root -> cause of the waiting run
	appAutoLinkRunning sync.Map              // project root -> *sync.Mutex, one run at a time per project
	appAutoLinkStarted sync.Map              // project root -> true once a run was queued since the server started
	appAutoLinkDelay   = 2 * time.Second
	// appAutoLinkApps replaces listProjectApps in a test.
	appAutoLinkApps func(ctx context.Context, project, root string) ([]string, error)
)

// listProjectApps: the IDs of the project's apps. Artifacts (mockups, reports) are pages, not apps: the left menu
// never groups them, so they are not matched (first live run: 227 pages, 3 apps).
func listProjectApps(ctx context.Context, project, root string) ([]string, error) {
	list, err := dashboardWorkspaceRequest(ctx, dashboards.Request{Root: root, Action: "list"})
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(list.Dashboards))
	for _, d := range list.Dashboards {
		if !d.Artifact {
			ids = append(ids, d.ID)
			continue
		}
		// One-off cleanup (#8525): before Artifacts were skipped, a run could save links on one. People cannot link an
		// Artifact (link_app and save_links refuse it), so any links on one are the auto-linker's: drop them. Remove
		// this once every install has run it.
		if _, file, e := readAppLinks(project, d.ID); e == nil && file != "" && appLinksSaved(file) && os.Remove(file) == nil {
			log.Printf("[APP_GROUPS] event=artifact_links_removed project=%s app=%s reason=auto_linked_artifact", project, d.ID)
		}
	}
	return ids, nil
}

// queueAppAutoLink links the project's unlinked apps shortly after a change. It never blocks the save that called it.
func queueAppAutoLink(root, cause string) {
	root = canonicalCrewWorkspaceRoot(strings.TrimSpace(root))
	if root == "" || !featureflags.On("app_groups") {
		return
	}
	if id, ok := projectIdentityOf(root); !ok || id.Product != crewProfileID {
		return
	}
	appAutoLinkStarted.Store(root, true)
	appAutoLinkMu.Lock()
	_, waiting := appAutoLinkPending[root]
	appAutoLinkPending[root] = cause
	appAutoLinkMu.Unlock()
	if waiting {
		return
	}
	time.AfterFunc(appAutoLinkDelay, func() {
		appAutoLinkMu.Lock()
		cause := appAutoLinkPending[root]
		delete(appAutoLinkPending, root)
		appAutoLinkMu.Unlock()
		lock, _ := appAutoLinkRunning.LoadOrStore(root, &sync.Mutex{})
		lock.(*sync.Mutex).Lock()
		defer lock.(*sync.Mutex).Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		autoLinkProjectApps(ctx, root, cause)
	})
}

// queueAppAutoLinkForAgent: an agent of a project got a name.
func queueAppAutoLinkForAgent(profileID, conversationKey string) {
	if profileID != crewProfileID {
		return
	}
	if rec, ok := defaultProjectOwners().FindByProjectID(crewProfileID, crewResourceProjectID(conversationKey)); ok {
		queueAppAutoLink(crewRecordRoot(rec), "agent_named")
	}
}

// autoLinkProjectApps works out links for the project's apps that have none saved, and saves them.
func autoLinkProjectApps(ctx context.Context, root, cause string) {
	start := time.Now()
	manifest, err := readCrewProjectManifests(ctx, crewProfileID, root)
	owner, ok := crewProjectOwnerID(root)
	if err != nil || !ok {
		log.Printf("[APP_GROUPS] event=auto_link_run root=%s cause=%s saved=false reason=project_unavailable", root, cause)
		return
	}
	project := manifest.ID
	listApps := listProjectApps
	if appAutoLinkApps != nil {
		listApps = appAutoLinkApps
	}
	ids, err := listApps(ctx, project, root)
	if err != nil {
		log.Printf("[APP_GROUPS] event=auto_link_run project=%s cause=%s saved=false reason=apps_unreadable", project, cause)
		return
	}
	unlinked, taken := map[string]string{}, map[string]bool{}
	for _, id := range ids {
		links, file, e := readAppLinks(project, id)
		if e != nil {
			continue
		}
		if !appLinksSaved(file) {
			unlinked[id] = file
		}
		for _, wf := range links.Workflows {
			taken[wf] = true
		}
	}
	linked := autoLinkApps(ctx, owner, project, root, unlinked, taken)
	log.Printf("[APP_GROUPS] event=auto_link_run project=%s cause=%s apps=%d unlinked=%d linked=%d ms=%d", project, cause, len(ids), len(unlinked), len(linked), time.Since(start).Milliseconds())
}

// autoLinkApps works out links for apps that have none saved. taken holds workflows already linked to another app.
func autoLinkApps(ctx context.Context, owner, project, root string, unlinked map[string]string, taken map[string]bool) map[string]appLinks {
	out := map[string]appLinks{}
	if len(unlinked) == 0 {
		return out
	}
	agents, _ := appAgents(ctx, owner, dashboardTarget{Root: root, Kind: "crew", ID: project})
	workflows := crewWorkflowsOf(root)
	ids := make([]string, 0, len(unlinked))
	for id := range unlinked {
		ids = append(ids, id)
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
	tables := appProjectTables(ctx, owner, root)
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
			continue // counted in the run's line (unlinked - linked)
		}
		if appLinksSaved(unlinked[id]) {
			continue // the person (or an agent) saved links meanwhile; saved links are never overwritten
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

func appProjectTables(ctx context.Context, owner, root string) []string {
	client := workspace.NewClient(getWorkspaceAPIURL(), workspace.WithUserID(owner), workspace.WithDatabaseCallerID(owner))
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
