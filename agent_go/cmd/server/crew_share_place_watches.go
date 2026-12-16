package server

import (
	"context"
	"log"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/conditiontrigger"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/productschedule"
)

// Canonical service IDs for Share destinations (#8529, #8557).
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

// crewShareActivePlaces returns the enabled owner watches and recurring [Share:<id>]-tagged
// schedules for one project, keyed first by exact chat key ("<project>:chat:<tabID>", matching
// scheduleChatKey, plus bare "<project>" only when a native watch explicitly binds that legacy
// main chat) and then by canonical service ID. It reads only saved local scheduler/watcher
// definitions and ledgers for user/project, keeps no global state, and never makes external calls.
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
	// Co-owners' RunAs schedules live under the primary project owner's Crew root, which
	// JobsForUserProject filters out by primary OwnerID. Supplement from the project workspace
	// while still enforcing job.UserID == user below so owner and co-owner watches never mix.
	if owner := ownerOfCrewProjectID(project); owner != "" && owner != user {
		if workspace := crewProjectRootByID(project); workspace != "" {
			if coJobs, coErr := api.projectActions.JobsForBuilderWorkspace(ctx, user, workspace); coErr == nil {
				jobs = append(jobs, coJobs...)
			} else {
				log.Printf("[CREW_SHARE] event=active_places project=%s user=%s outcome=co_owner_failed reason=%q", project, user, coErr.Error())
			}
		}
	}
	isCompleted := func(job productScheduleJob) bool {
		cfg := job.Schedule.Condition
		if cfg == nil || !cfg.Native() {
			return false
		}
		ledger, readErr := api.projectActions.conditionService().engine.Read(ctx, conditionKey(job))
		if readErr != nil {
			return false
		}
		return ledger.Done || !ledger.CompletedAt.IsZero() || !ledger.OnceCompletedAt.IsZero()
	}
	return crewShareActivePlacesFromJobs(user, project, jobs, time.Now(), isCompleted)
}

// crewShareActivePlacesFromJobs normalizes a slice of saved jobs into active places per exact
// chat key for user and project. Pure and stateless for deterministic unit testing.
func crewShareActivePlacesFromJobs(user, project string, jobs []productScheduleJob, now time.Time, isCompleted func(productScheduleJob) bool) map[string]map[string]bool {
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
		if isCompleted != nil && isCompleted(job) {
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

// crewShareJobChatKey resolves the exact chat key a watch or tagged schedule belongs to,
// returning "" when it is global, ephemeral ("new"), isolated, or foreign.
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
			trimmedBound := strings.TrimSpace(boundKey)
			if trimmedBound != "" {
				if trimmedBound == project {
					// Legacy main chats bind native watches directly to bare project ID.
					return project
				}
				return crewShareMatchChatKey(project, trimmedBound)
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

// crewShareJobService maps an enabled ongoing watch or recurring [Share:<id>]-tagged schedule
// to its canonical Share service ID, or "" when unrelated or one-shot.
func crewShareJobService(eff productschedule.Schedule, now time.Time) string {
	if cfg := eff.Condition; cfg != nil {
		if cfg.Once {
			return ""
		}
		if w := cfg.EffectiveReplyWait(); w != nil {
			// Unrelated one-shot sent-message waits (and legacy SlackThread) have Ongoing=false.
			if !w.Ongoing {
				return ""
			}
			if w.ExpiresAt > 0 && !now.IsZero() && now.Unix() >= w.ExpiresAt {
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
			// Count Share-tagged PR watches (any mode) or ongoing autofix/ready watches; ignore
			// unrelated one-shot PR checks/deployment watches.
			if crewShareTaggedService(eff.Name) == "github" || cfg.GitHubPR.FollowsHead() {
				return "github"
			}
			return ""
		}
		if cfg.PersonalGmail() {
			return "gmail"
		}
		if cfg.WakesOnEvents() && strings.EqualFold(strings.TrimSpace(cfg.EventAuthMode), "github") {
			return "github"
		}
		return crewShareTaggedService(eff.Name)
	}
	// Plain schedules represent Share destinations only when recurring; one-time RunAt/Dates
	// reminders stay Enabled=true even after firing and are not ongoing watches.
	if strings.TrimSpace(eff.RunAt) != "" || (eff.When != nil && len(eff.When.Dates) > 0) {
		return ""
	}
	if strings.TrimSpace(eff.CronExpression) == "" && eff.CadenceHours <= 0 && (eff.When == nil || strings.TrimSpace(eff.When.Cron) == "") {
		return ""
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
