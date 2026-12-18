package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/manishiitg/coding-agent-loop/workspace/pluginbundle"
)

// PLAT-746-2473. Browser selections refer only to opaque, per-proposal rows.
// No credential values, timer inputs or plugin manifests are held on the card.
type transferChoice struct {
	ID           string `json:"id"`
	Group        string `json:"group"`
	Label        string `json:"label"`
	Detail       string `json:"detail"`
	Selected     bool   `json:"selected"`
	Unavailable  bool   `json:"unavailable,omitempty"`
	AgentSkipped bool   `json:"agent_skipped,omitempty"`
	ProjectWide  bool   `json:"project_wide,omitempty"`
	reuseOnly    bool   // existing personal connector on this same account; never import
	running      bool   // a schedule or Watcher that is switched on at the source; one click moves only these
	kind, ref    string
	signature    [32]byte
	pin          *portablePluginPin
	scope        string
}

const (
	transferSecrets   = "Secrets"
	transferApps      = "Apps & MCPs"
	transferPlugins   = "Skills & plugins"
	transferSchedules = "Schedules"
)

func (p *continueOnlinePlan) option(group, kind, ref, label, detail string) *transferChoice {
	row := &transferChoice{ID: uuid.NewString(), Group: group, Label: label, Detail: detail, kind: kind, ref: ref, Selected: kind != "timer" && kind != slackWatchKind}
	p.Review = append(p.Review, row)
	return row
}

// moveRunningJobs is the one-click choice (owner, 18 Dec 19:25): every schedule and Slack Watcher that is switched on
// moves with no question; paused ones stay on the Mac, so a second move never adds a second online job. Other rows
// keep their defaults. It returns how many jobs will move.
func (p *continueOnlinePlan) moveRunningJobs() int {
	n := 0
	for _, row := range p.Review {
		if row.kind != "timer" && row.kind != slackWatchKind {
			continue
		}
		row.Selected = row.running && !row.Unavailable
		if row.Selected {
			n++
		}
	}
	return n
}

func (p *continueOnlinePlan) chooseReview(choices map[string]bool) bool {
	if len(choices) != len(p.Review) {
		return false
	}
	for _, row := range p.Review {
		if on, ok := choices[row.ID]; !ok || on && row.Unavailable {
			return false
		}
	}
	for _, row := range p.Review {
		row.Selected = choices[row.ID]
	}
	return true
}
func (p *continueOnlinePlan) wants(kind, ref string) bool {
	return slices.ContainsFunc(p.Review, func(row *transferChoice) bool {
		return row.kind == kind && row.ref == ref && row.Selected && !row.Unavailable
	})
}

func timerSignature(req CreateScheduleRequest, enabled bool) [32]byte {
	b, _ := json.Marshal([]any{req, enabled})
	return sha256.Sum256(b)
}

func (api *StreamingAPI) reviewContinuation(ctx context.Context, user string, p *continueOnlinePlan) {
	if p.Machine {
		p.linkedTeam, p.linkError = linkedMachineTeamOf(user, p.macProject)
		p.CheckTeam = p.linkedTeam.ID != ""
	}
	var keys []onlineKeyItem
	audience := "Project Vault · Anyone working in this project can use it"
	if p.Machine {
		audience = "Personal Vault · Selected on the dev box project"
	}
	for _, k := range api.continueOnlineKeyItems(ctx, user, p) {
		if p.Machine && k.kind == "ssh" {
			continue
		} // SSH access to the host is not a project key.
		keys = append(keys, k)
		label := k.name
		if k.kind == "github" {
			label = "GitHub · " + k.name
		}
		p.option(transferSecrets, "key", k.name, label, audience).ProjectWide = !p.Machine
	}
	apps := api.continueOnlineAppItems(ctx, user, p, false)
	p.Carry = carrySummary(keys, len(apps))
	var home desktopConnection
	if !p.Machine && slices.ContainsFunc(apps, func(a onlineAppItem) bool { return a.homeConnector != "" }) {
		home, _ = homeVaultServer(ctx, user)
	}
	for _, app := range apps {
		detail := audience
		if app.homeConnector != "" {
			detail = "Personal · Use existing sign-in"
		} else if app.in.OAuthServer != "" {
			detail = "Personal · May need a sign-in"
		}
		row := p.option(transferApps, "app", app.vaultID, app.name, detail)
		row.reuseOnly = app.homeConnector != "" && home.ID != "" && home.ID == p.conn.ID && home.User.ID != "" && home.User.ID == p.conn.User.ID && app.vaultID == serverVaultName(home.ID, app.homeConnector)
		row.ProjectWide = !p.Machine && app.homeConnector == "" && app.in.OAuthServer == ""
	}
	// A key already on all my computers stays personal. Match it through
	// the box's own home Vault, never via an export to a shared project.
	inv, invErr := api.projectVaultInventory(ctx, user, p.macRoot)
	if invErr != nil || inv.Incomplete {
		p.Notices = append(p.Notices, "Some Vault items could not be checked. Unlisted items stay here.")
	}
	for _, g := range inv.Vaults {
		for _, item := range g.Items {
			if !item.Selected {
				continue
			}
			switch item.Kind {
			case "shared_secret":
				if p.wants("key", item.Name) {
					continue
				}
				if p.Machine && item.Everywhere && item.Location == "server" {
					p.option(transferSecrets, "home_key", item.Name, item.Name, "Personal · Use existing key")
				} else {
					p.Notices = append(p.Notices, item.Name+" stays in its original Vault. Check access at the destination.")
				}
			case "mcp":
				if !p.wants("app", item.ID) {
					p.Notices = append(p.Notices, item.Name+" needs its own connection at the destination.")
				}
			}
		}
	}
	if _, account, ok := continueOnlineGoogleAccount(user, p.macRoot); ok {
		p.option(transferApps, "google", account.ID, "Google Apps", "Personal · Current permissions")
	}
	for _, name := range p.requirements.selected {
		if slug, ok := companySkillSlug(name); ok && slug != "" && !p.wants("skill", slug) {
			p.option(transferPlugins, "skill", slug, slug, "Company skill")
		}
	}
	if plugins, err := transferReleases(ctx, p.macRoot); err == nil {
		for _, r := range plugins {
			if r.Hidden || r.Archived || r.Blocked {
				continue
			}
			pin, e := pinForRelease(r.Current, nil)
			row := p.option(transferPlugins, "plugin", r.Current.ID, r.Current.Name, strings.TrimSpace(r.scope+" plugin · "+r.Current.Version))
			row.scope = r.scope
			if e != nil {
				row.Unavailable = true
				row.Selected = false
				row.Detail = "Not portable · Install separately at the destination"
			} else {
				row.pin = &pin
			}
		}
	} else {
		p.Notices = append(p.Notices, "Could not check installed plugins.")
	}
	if api.projectActions == nil {
		p.Notices = append(p.Notices, "Schedules could not be checked and stay on this Mac.")
		return
	}
	jobs, err := api.destinationChatJobs(ctx, user, p.macProject, p.sourceKey)
	if err != nil {
		p.Notices = append(p.Notices, "Could not check schedules. They stay on this Mac.")
		return
	}
	for _, job := range jobs {
		s := job.Effective()
		if s.Condition != nil {
			if portableSlackWatch(s) {
				detail := "Uses your Slack account and resumes from the last checked message"
				if !s.Enabled {
					detail = "Stays paused"
				}
				row := p.option("Slack Watchers", slackWatchKind, s.ID, firstNonEmptyTrimmed(s.Name, "Slack Watcher"), detail)
				row.signature = slackWatchSignature(s)
				row.running = s.Enabled
			}
			continue
		}
		req, ok := destinationTimerRequest(s, time.Now())
		label := firstNonEmptyTrimmed(s.Name, "Scheduled message")
		if !ok {
			p.Notices = append(p.Notices, label+" stays on this Mac because it needs its original settings.")
			continue
		}
		detail := scheduleTimingSummary(ScheduledJobResponse{ScheduleType: req.ScheduleType, CalendarItems: req.CalendarItems, CronExpression: req.CronExpression, Timezone: req.Timezone})
		if !s.Enabled {
			detail += " · Paused"
		}
		row := p.option(transferSchedules, "timer", s.ID, label, detail)
		row.signature = timerSignature(req, s.Enabled)
		row.running = s.Enabled
	}
	log.Printf("[CONTINUE_ONLINE] event=review project=%s machine=%t team=%t items=%d notices=%d", p.macProject, p.Machine, p.CheckTeam, len(p.Review), len(p.Notices))
}

type transferRelease struct {
	Current          pluginbundle.Release
	Hidden, Archived bool
	Blocked          bool `json:"policy_blocked"`
	scope            string
}

func transferReleases(ctx context.Context, root string) ([]transferRelease, error) {
	result, err := workspacePluginRequest(ctx, root, pluginbundle.Request{Action: "list"})
	if err != nil {
		return nil, err
	}
	var all []transferRelease
	for _, key := range []string{"installed", "personal"} {
		var rows []transferRelease
		raw, err := json.Marshal(result[key])
		if err != nil {
			return nil, err
		}
		if err = json.Unmarshal(raw, &rows); err != nil {
			return nil, err
		}
		for _, r := range rows {
			r.scope = "project"
			if key == "personal" {
				r.scope = "personal"
			}
			all = append(all, r)
		}
	}
	return all, nil
}

// Verify the saved project link, then confirm that this machine's own account
// can read that exact Team. Never create a Team, change membership or pair a chat.
func (p *continueOnlinePlan) checkLinkedTeam(ctx context.Context, user string) bool {
	team, err := linkedMachineTeamOf(user, p.macProject)
	if err != nil || p.linkError != nil || team != p.linkedTeam {
		return false
	}
	if team.ID == "" {
		return true
	}
	if !p.install(ctx, user, transferInstall{Team: &team, Probe: true}) {
		return false
	}
	if err := linkMachineBack(ctx, user, p.conn, p.macProject, p.macRoot, p.ProjectID); err != nil {
		return false
	}
	return p.install(ctx, user, transferInstall{Team: &team})
}

func (p *continueOnlinePlan) install(ctx context.Context, user string, in transferInstall) bool {
	var out struct{ Verified bool }
	return crewTeamRemoteJSON(ctx, user, p.conn, http.MethodPost, "/api/agent-destinations/"+url.PathEscape(p.ProjectID)+"/setup", in, &out) == nil && out.Verified
}

func (api *StreamingAPI) transferExtensions(ctx context.Context, user string, p *continueOnlinePlan) []string {
	var missing []string
	var releases []transferRelease
	var target *destinationResources
	for _, row := range p.Review {
		if !row.Selected {
			continue
		}
		switch row.kind {
		case "skill":
			if target == nil {
				target = remoteDestinationResources(ctx, user, p.conn, p.ProjectID)
			}
			if target != nil && target.SkillsKnown && slices.Contains(target.CompanySkills, row.ref) {
				continue
			}
			var result struct {
				Installed bool
				Slug      string
			}
			err := crewTeamRemoteJSON(ctx, user, p.conn, http.MethodPost, "/api/agent-destinations/"+url.PathEscape(p.ProjectID)+"/skills/"+url.PathEscape(row.ref), nil, &result)
			if err == nil && result.Installed && result.Slug == row.ref {
				target = remoteDestinationResources(ctx, user, p.conn, p.ProjectID)
				if target != nil && slices.Contains(target.CompanySkills, row.ref) {
					continue
				}
			}
		case "plugin":
			if releases == nil {
				releases, _ = transferReleases(ctx, p.macRoot)
			}
			current := slices.ContainsFunc(releases, func(r transferRelease) bool {
				if r.scope != row.scope || r.Current.ID != row.ref || r.Hidden || r.Blocked || r.Archived {
					return false
				}
				pin, err := pinForRelease(r.Current, nil)
				return err == nil && row.pin != nil && pin.Fingerprint == row.pin.Fingerprint
			})
			if current && p.install(ctx, user, transferInstall{Pin: row.pin, Scope: row.scope}) {
				continue
			}
		default:
			continue
		}
		missing = append(missing, row.Label)
	}
	return missing
}

func (p *continueOnlinePlan) checkTimer(id string, req CreateScheduleRequest, enabled bool) error {
	for _, r := range p.Review {
		if r.kind == "timer" && r.ref == id && r.signature != timerSignature(req, enabled) {
			return fmt.Errorf("schedule changed since review; check it on this Mac")
		}
	}
	return nil
}

// Re-fetch only at execution. New keys and unchecked keys never come along
// because of an unrelated .env or a change since the review.
func (p *continueOnlinePlan) reviewedKeys(keys, also []onlineKeyItem) []onlineKeyItem {
	var selected []onlineKeyItem
	for _, k := range keys {
		if p.wants("key", k.name) {
			selected = append(selected, k)
		}
	}
	if p.Machine {
		return selected
	}
	also = slices.DeleteFunc(also, func(k onlineKeyItem) bool {
		return slices.ContainsFunc(p.Review, func(r *transferChoice) bool { return r.kind == "key" && r.ref == k.name && !r.Selected })
	})
	return mergeOnlineKeyItems(selected, also)
}

// Only the confirmed destination reply advances the selected schedules. A
// successful upload, started agent or pending reply isn't proof of readiness.
func (api *StreamingAPI) finishContinuationReview(ctx context.Context, user, session, source, dest, tab string) map[string]any {
	key := continueOnlineCardKey(user, session)
	continueOnlineCards.Lock()
	p := continueOnlineCards.plans[key]
	if p == nil || p.Done == nil || p.ProjectID != dest || p.Done.ChatID != tab || p.macProject != source {
		continueOnlineCards.Unlock()
		return map[string]any{"setup_state": "superseded", "failed": 1, "slack_watchers_moved": 0}
	}
	state, chat := p.Done.SetupState, p.sourceKey
	continueOnlineCards.Unlock()
	if p.macMine() && state == "ready" {
		if _, err := p.checkPersonal(ctx, user); err != nil {
			log.Printf("[CONTINUE_ONLINE] event=review_refused project=%s reason=private_destination_changed", source)
			continueOnlineCards.Lock()
			if continueOnlineCards.plans[key] == p {
				p.Done.SetupState = "missing"
			}
			continueOnlineCards.Unlock()
			return map[string]any{"setup_state": "missing", "failed": 1, "slack_watchers_moved": 0, "problem": "Check your private online project and server sign-in."}
		}
	}
	var results []string
	failed, moved := 0, 0
	for _, row := range p.Review {
		if row.kind == slackWatchKind && !row.Selected {
			log.Printf("[SMART_WATCHER] event=handoff_move project=%s watcher=%s outcome=left reason=not_selected", source, row.ref)
		}
		if (row.kind != "timer" && row.kind != slackWatchKind) || !row.Selected {
			continue
		}
		line, step := row.Label+" stayed on this Mac. Check setup before moving it.", "failed"
		if state == "ready" {
			_, err := api.moveChatTimer(ctx, user, session, source, chat, row.ref, p)
			if err != nil {
				line = row.Label + ": " + err.Error()
			} else {
				line = row.Label + " moved · " + row.Detail
				step = "done"
			}
		}
		if step == "failed" {
			failed++
		}
		if row.kind == slackWatchKind {
			if step == "done" {
				moved++
				log.Printf("[SMART_WATCHER] event=handoff_move project=%s watcher=%s outcome=moved reason=confirmed", source, row.ref)
			} else {
				log.Printf("[SMART_WATCHER] event=handoff_move project=%s watcher=%s outcome=failed reason=transfer_not_confirmed setup=%s", source, row.ref, state)
			}
		}
		results = append(results, line)
		continueOnlineCards.Lock()
		p.Steps = append(p.Steps, continueOnlineStep{Text: line, State: step})
		continueOnlineCards.Unlock()
		log.Printf("[AGENT_DESTINATION] event=schedule_review source=%s destination=%s tab=%s schedule=%s outcome=%s", source, dest, tab, row.ref, step)
	}
	if p.access != nil && !finishContinuedAccess(ctx, user, key, p, state, failed) {
		state = "missing"
		failed++
	}
	return map[string]any{"setup_state": state, "schedules": results, "failed": failed, "slack_watchers_moved": moved}
}
