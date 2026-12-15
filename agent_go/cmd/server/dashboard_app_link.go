package server

import (
	"fmt"
	"log"
	"net/http"
	"strings"
)

// link_app (#8041, owner 15 Dec 2026): one plain action for "connect this app to what it uses". It adds or removes
// workflows, agents, schedules, tables, files and functions by ID or name, keeps every other link, and saves through
// the same save_links checks. The left menu shows the result as the app's group at once. Called with nothing to add
// or remove, it lists what is linked and what could be.

type appLinkView struct {
	App       string      `json:"app"`
	Workflows []appChoice `json:"workflows"`
	Agents    []appChoice `json:"agents"`
	Schedules []appChoice `json:"schedules"`
	Tables    []string    `json:"tables"`
	Files     []string    `json:"files"`
	Functions []string    `json:"functions"`
}

type appLinkResult struct {
	Saved     bool        `json:"saved"`
	Linked    appLinkView `json:"linked"`
	Available appLinkView `json:"available"`
	Message   string      `json:"message"`
}

// appLinkPick finds one choice by exact ID, then by name (any case).
func appLinkPick(choices []appChoice, want string) (string, bool) {
	want = strings.TrimSpace(want)
	for _, c := range choices {
		if c.ID == want {
			return c.ID, true
		}
	}
	for _, c := range choices {
		if strings.EqualFold(strings.TrimSpace(c.Name), want) {
			return c.ID, true
		}
	}
	return "", false
}

func appLinkNames(values []string) []appChoice {
	out := make([]appChoice, 0, len(values))
	for _, v := range values {
		out = append(out, appChoice{v, v})
	}
	return out
}

func appLinkAdd(list []string, id string) []string {
	if appSelected(list, id) {
		return list
	}
	return append(list, id)
}

func appLinkDrop(list []string, choices []appChoice, gone []string) []string {
	out := list[:0:0]
	for _, id := range list {
		name := ""
		for _, c := range choices {
			if c.ID == id {
				name = c.Name
			}
		}
		drop := false
		for _, g := range gone {
			g = strings.TrimSpace(g)
			if g == id || (name != "" && strings.EqualFold(g, name)) {
				drop = true
			}
		}
		if !drop {
			out = append(out, id)
		}
	}
	return out
}

func appLinkViewOf(id string, l appLinks, o appPublishResult) appLinkView {
	pick := func(ids []string, choices []appChoice) []appChoice {
		out := []appChoice{}
		for _, v := range ids {
			name := v
			for _, c := range choices {
				if c.ID == v {
					name = c.Name
				}
			}
			out = append(out, appChoice{v, name})
		}
		return out
	}
	return appLinkView{App: id, Workflows: pick(l.Workflows, o.Workflows), Agents: pick(l.Agents, o.LocalAgents), Schedules: pick(l.Timers, o.Timers),
		Tables: append([]string{}, l.Tables...), Files: append([]string{}, l.Assets...), Functions: append([]string{}, l.Functions...)}
}

func (api *StreamingAPI) linkApp(r *http.Request, c *UserClaims, t dashboardTarget, id string, in appPublishOptions) (appLinkResult, error) {
	var res appLinkResult
	cur, err := api.publishLocalApp(r, c, t, id, "links", "", "", appPublishOptions{})
	if err != nil {
		return res, err
	}
	res.Available = appLinkView{App: id, Workflows: cur.Workflows, Agents: cur.LocalAgents, Schedules: cur.Timers, Tables: cur.Tables, Files: cur.Assets, Functions: cur.Functions}
	links := cur.Links
	added := 0
	for _, kind := range []struct {
		label   string
		want    []string
		choices []appChoice
		into    *[]string
	}{
		{"workflow", in.Workflows, cur.Workflows, &links.Workflows},
		{"agent", in.Agents, cur.LocalAgents, &links.Agents},
		{"schedule", in.Timers, cur.Timers, &links.Timers},
		{"table", in.Tables, appLinkNames(cur.Tables), &links.Tables},
		{"file", in.Assets, appLinkNames(cur.Assets), &links.Assets},
		{"function", in.Functions, appLinkNames(cur.Functions), &links.Functions},
	} {
		for _, want := range kind.want {
			found, ok := appLinkPick(kind.choices, want)
			if !ok {
				log.Printf("[APP_GROUPS] event=app_linked project=%s app=%s saved=false kind=%s reason=not_found", t.ID, id, kind.label)
				return res, fmt.Errorf("No %s called %q in this project. Call link_app with nothing to add to see what can be linked", kind.label, want)
			}
			*kind.into = appLinkAdd(*kind.into, found)
			added++
		}
	}
	if len(in.Unlink) > 0 {
		links.Workflows = appLinkDrop(links.Workflows, cur.Workflows, in.Unlink)
		links.Agents = appLinkDrop(links.Agents, cur.LocalAgents, in.Unlink)
		links.Timers = appLinkDrop(links.Timers, cur.Timers, in.Unlink)
		links.Tables = appLinkDrop(links.Tables, nil, in.Unlink)
		links.Assets = appLinkDrop(links.Assets, nil, in.Unlink)
		links.Functions = appLinkDrop(links.Functions, nil, in.Unlink)
	}
	// A workflow's own schedules go with it.
	for timer, wf := range cur.TimerWorkflows {
		if appSelected(links.Workflows, wf) {
			links.Timers = appLinkAdd(links.Timers, timer)
		} else if appSelected(links.Timers, timer) {
			links.Timers = appLinkDrop(links.Timers, nil, []string{timer})
		}
	}
	if added == 0 && len(in.Unlink) == 0 {
		res.Linked = appLinkViewOf(id, cur.Links, cur)
		res.Message = "Nothing changed. linked lists what this app uses; available lists what can be linked."
		return res, nil
	}
	links.Required = cur.Links.Required
	save := appPublishOptions{appLinks: links}
	saved, err := api.publishLocalApp(r, c, t, id, "save_links", cur.Revision, "", save)
	if err != nil {
		return res, err
	}
	res.Saved = true
	res.Linked = appLinkViewOf(id, saved.Links, cur)
	res.Message = fmt.Sprintf("Saved. The left menu shows %s with %d workflow(s), %d agent(s) and %d table(s).", id, len(links.Workflows), len(links.Agents), len(links.Tables))
	log.Printf("[APP_GROUPS] event=app_linked project=%s app=%s saved=true added=%d unlinked=%d workflows=%d agents=%d timers=%d tables=%d via=link_app",
		t.ID, id, added, len(in.Unlink), len(links.Workflows), len(links.Agents), len(links.Timers), len(links.Tables))
	return res, nil
}

func (api *StreamingAPI) linkAppCall(w http.ResponseWriter, r *http.Request, c *UserClaims, t dashboardTarget, id string, in appPublishOptions) {
	out, err := api.linkApp(r, c, t, id, in)
	if err != nil {
		reason, status := appRefusal(err)
		log.Printf("[APP_GROUPS] event=app_link_refused actor=%q project=%q app=%q reason=%s upstream_status=%d", c.UserID, t.ID, id, reason, status)
		externalError(w, 409, "link_failed", err.Error())
		return
	}
	externalJSON(w, out)
}
