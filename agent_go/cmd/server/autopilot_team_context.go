package server

import (
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
)

// Autopilot reuses Team context (owner, 14 Dec): the links the Team already listed (Slack channels, Linear projects,
// Notion pages, docs) ride on the lead's tasks read, so the lead watches the ones that bring work with ordinary
// Watchers feeding this one list. No second list, no Team-side copy, nothing for the person to set up. Only links are
// passed (names, purpose, URL); the lead reads them with its own person's connections. Behind autopilot_team_context.
const autopilotTeamContextFlag = "autopilot_team_context"

type autopilotTeamRef struct {
	Kind    string `json:"kind"`
	Title   string `json:"title"`
	Purpose string `json:"purpose,omitempty"`
	URL     string `json:"url"`
}

func autopilotTeamContext(project string) []autopilotTeamRef {
	if strings.TrimSpace(project) == "" {
		return nil
	}
	if !featureflags.On(autopilotTeamContextFlag) {
		return nil
	}
	dir, err := crewTeamDir(project)
	if err != nil {
		return nil
	}
	book, err := readTeamSources(dir)
	if err != nil {
		logOnChange("autopilot_team_context_read|"+project, "[AUTOPILOT] event=team_context project=%s refs=0 reason=read_failed err=%q", project, err.Error())
		return nil
	}
	refs := []autopilotTeamRef{}
	for _, s := range book.Sources {
		// Brain folders and pages are knowledge, not a stream of work to watch.
		if s.URL == "" || s.Kind == teamBrainKind || s.Kind == brainPageKind {
			continue
		}
		refs = append(refs, autopilotTeamRef{Kind: s.Kind, Title: s.Title, Purpose: s.Purpose, URL: s.URL})
	}
	logOnChange("autopilot_team_context|"+project, "[AUTOPILOT] event=team_context project=%s team_sources=%d refs=%d", project, len(book.Sources), len(refs))
	return refs
}
