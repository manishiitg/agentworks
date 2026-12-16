package server

import (
	"context"
	"log"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/conditiontrigger"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/productschedule"
)

// Canonical service IDs for Share destinations (#8529).
var crewSharePlaceServiceIDs = map[string]bool{
	"slack":           true,
	"github":          true,
	"gmail":           true,
	"google_chat":     true,
	"google_docs":     true,
	"google_sheets":   true,
	"google_calendar": true,
	"linear":          true,
	"notion":          true,
}

const crewShareTagPrefix = "[share:"

// crewShareActivePlaces returns the enabled owner watches and [Share:<id>]-tagged schedules
// for one project, keyed first by exact chat key ("<project>:chat:<tabID>", matching
// scheduleChatKey) and then by canonical service ID. It reads only saved local scheduler and
// watcher definitions for user/project, keeps no global state, and never makes external calls.
func crewShareActivePlaces(ctx context.Context, user, project string) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	user = strings.TrimSpace(user)
	project = strings.TrimSpace(project)
	if user == "" || project == "" {
		return out
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return out
	}
	api := runningServerAPI
	if api == nil || api.projectActions == nil {
		return out
	}
	jobs, err := api.projectActions.JobsForUserProject(ctx, user, project)
	if err != nil {
		log.Printf("[CREW_SHARE] event=active_places project=%s user=%s outcome=failed reason=%q", project, user, err.Error())
		return out
	}
	return crewShareActivePlacesFromJobs(user, project, jobs, time.Now())
}

// crewShareActivePlacesFromJobs normalizes a slice of saved jobs into active places per exact
// chat key for user and project. Pure and stateless for deterministic unit testing.
func crewShareActivePlacesFromJobs(user, project string, jobs []productScheduleJob, now time.Time) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	user = strings.TrimSpace(user)
	project = strings.TrimSpace(project)
	if user == "" || project == "" || len(jobs) == 0 {
		return out
	}
	for _, job := range jobs {
		if strings.TrimSpace(job.UserID) != user || strings.TrimSpace(job.ProjectID) != project || strings.TrimSpace(job.Profile.ID) != crewProfileID {
			continue
		}
		eff := job.Effective()
		if !eff.Enabled || strings.TrimSpace(eff.WorkflowID) != "" {
			continue
		}
		chatKey := crewShareJobChatKey(job, eff)
		if chatKey == "" {
			continue
		}
		service := crewShareJobService(eff, now)
		if service == "" {
			continue
		}
		if out[chatKey] == nil {
			out[chatKey] = map[string]bool{}
		}
		out[chatKey][service] = true
	}
	return out
}

// crewShareMatchChatKey validates raw using scheduleChatKey's exact "<project>:chat:<tabID>" rule.
func crewShareMatchChatKey(project, raw string) string {
	return scheduleChatKey(productScheduleJob{
		ProjectID: project,
		Schedule:  productschedule.Schedule{ChatKey: raw},
	})
}

// crewShareJobChatKey resolves the exact "<project>:chat:<tabID>" key a watch or tagged schedule
// belongs to, returning "" when it is global, main-only, ephemeral ("new"), isolated, or foreign.
func crewShareJobChatKey(job productScheduleJob, eff productschedule.Schedule) string {
	project := strings.TrimSpace(job.ProjectID)
	if project == "" {
		return ""
	}
	if cfg := eff.Condition; cfg != nil {
		if cfg.Target.Kind != "agent" {
			return ""
		}
		if boundKey, _, native := cfg.BoundChat(); native {
			if strings.TrimSpace(boundKey) != "" {
				return crewShareMatchChatKey(project, boundKey)
			}
			if id := strings.TrimSpace(cfg.Target.ChatID); id != "" && id != codeChatMainName && !strings.EqualFold(id, conditionNewChatTab) {
				return crewShareMatchChatKey(project, project+codeChatSideMarker+id)
			}
			return scheduleChatKey(job)
		}
		id := strings.TrimSpace(cfg.Target.ChatID)
		if id == "" || id == codeChatMainName || strings.EqualFold(id, conditionNewChatTab) {
			return ""
		}
		return crewShareMatchChatKey(project, project+codeChatSideMarker+id)
	}
	if eff.Isolated || eff.New || strings.TrimSpace(job.AgentName) != "" {
		return ""
	}
	return scheduleChatKey(job)
}

// crewShareJobService maps an enabled saved watch or [Share:<id>]-tagged schedule to its canonical
// Share service ID, or "" when unrelated.
func crewShareJobService(eff productschedule.Schedule, now time.Time) string {
	if cfg := eff.Condition; cfg != nil {
		if w := cfg.EffectiveReplyWait(); w != nil {
			if !w.Ongoing && w.ExpiresAt > 0 && !now.IsZero() && now.Unix() >= w.ExpiresAt {
				return ""
			}
			switch w.Source {
			case conditiontrigger.ReplySourceSlack:
				return "slack"
			case conditiontrigger.ReplySourceGitHubIssue:
				return "github"
			default:
				return ""
			}
		}
		if cfg.GitHubPR != nil {
			return "github"
		}
		if cfg.PersonalGmail() {
			return "gmail"
		}
		if cfg.WakesOnEvents() && strings.EqualFold(strings.TrimSpace(cfg.EventAuthMode), "github") {
			return "github"
		}
		return crewShareTaggedService(eff.Name)
	}
	return crewShareTaggedService(eff.Name)
}

// crewShareTaggedService extracts a canonical service ID from a leading "[Share:<id>]" title prefix.
func crewShareTaggedService(title string) string {
	trimmed := strings.TrimSpace(title)
	if len(trimmed) <= len(crewShareTagPrefix) || !strings.EqualFold(trimmed[:len(crewShareTagPrefix)], crewShareTagPrefix) {
		return ""
	}
	rest := trimmed[len(crewShareTagPrefix):]
	end := strings.IndexByte(rest, ']')
	if end <= 0 {
		return ""
	}
	id := strings.ToLower(strings.TrimSpace(rest[:end]))
	if !crewSharePlaceServiceIDs[id] {
		return ""
	}
	return id
}

// crewShareWatchHints returns at most one safe Team context suggestion hint per supported service
// ("slack" -> "#channel", "github" -> "owner/repo") using smartWatchTeamHints. It reads only
// local Team context files the caller is admitted to read and never makes external requests.
func crewShareWatchHints(user, project string) map[string]string {
	out := map[string]string{}
	user = strings.TrimSpace(user)
	project = strings.TrimSpace(project)
	if user == "" || project == "" {
		return out
	}
	slackHints, repoHints := smartWatchTeamHints(user, project, true, true)
	if len(slackHints) > 0 {
		out["slack"] = slackHints[0]
	}
	if len(repoHints) > 0 {
		out["github"] = repoHints[0]
	}
	return out
}
