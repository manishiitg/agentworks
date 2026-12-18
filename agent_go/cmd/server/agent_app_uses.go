package server

import "strings"

// appsUsedByAgent lists the project's apps that move with an agent (Online Agents v1 §8, #9057): apps whose linked
// agents include it, and apps with a linked workflow the agent runs. agentKey may be the chat tab or project+tab.
func appsUsedByAgent(project, agentKey string, apps []string, workflows []crewExecutableBinding) []string {
	tab := strings.TrimPrefix(agentKey, project+codeChatSideMarker)
	runs := map[string]bool{}
	for _, wf := range workflows {
		if strings.TrimPrefix(wf.LinkedAgent, project+codeChatSideMarker) == tab && tab != "" {
			runs[wf.ID] = true
		}
	}
	out := []string{}
	for _, app := range apps {
		links, _, err := readAppLinks(project, app)
		if err != nil {
			continue
		}
		uses := appSelected(links.Agents, tab)
		for _, wf := range links.Workflows {
			uses = uses || runs[wf]
		}
		if uses {
			out = append(out, app)
		}
	}
	return out
}

// movingApps is every app this move carries: the one it started from, then the agent's own apps.
func (p *continueOnlinePlan) movingApps() []string {
	out := []string{}
	for _, app := range append([]string{p.App}, p.apps...) {
		if app != "" && !appSelected(out, app) {
			out = append(out, app)
		}
	}
	return out
}
