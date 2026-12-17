package server

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log"
	"slices"
	"strings"
)

// A proposal collects a fresh inventory; the UUIDs used for card edits change
// on every read. Only the agent gets omission handles, scoped to the original
// source, destination and inventory. They can never turn anything on.
func (p *continueOnlinePlan) setupHandles() map[*transferChoice]string {
	if p.Machine {
		return nil
	}
	var inventory []string
	keys := make(map[*transferChoice]string)
	for _, r := range p.Review {
		b, _ := json.Marshal([]any{r.kind, r.ref, r.Group, r.Label, r.Detail, r.scope, r.Selected, r.Unavailable})
		keys[r] = string(b)
		inventory = append(inventory, string(b))
	}
	slices.Sort(inventory)
	scope, _ := json.Marshal([]any{p.macProject, p.sourceKey, p.conn.ID, p.conn.User.ID, p.team, p.Space, p.ProjectID, p.App, inventory})
	sum := sha256.Sum256(scope)
	handles := make(map[*transferChoice]string)
	for r, key := range keys {
		if !r.Selected || r.Unavailable {
			continue
		}
		switch r.kind {
		case "app", "google", "skill", "plugin":
		case "key":
			// Never override repository access, or the person's sole choice
			// about extra .env / login inputs (including a matching Vault key).
			if r.ref == onlineKeyGitHub || r.ref == onlineKeyKnownHosts || strings.HasPrefix(r.ref, onlineKeySSHPrefix) ||
				slices.ContainsFunc(p.Also, func(a continueOnlineAlso) bool { return slices.Contains(a.Names, r.ref) }) {
				continue
			}
		default:
			continue
		}
		h := sha256.Sum256(append(sum[:], key...))
		handles[r] = fmt.Sprintf("%x", h[:12])
	}
	return handles
}

type setupSuggestion struct {
	*transferChoice
	OmitID string `json:"omit_id,omitempty"`
}

func (p *continueOnlinePlan) setupSuggestions() []setupSuggestion {
	handles := p.setupHandles()
	rows := make([]setupSuggestion, 0, len(p.Review))
	for _, r := range p.Review {
		rows = append(rows, setupSuggestion{r, handles[r]})
	}
	return rows
}

// Fixed labels only: no model-provided errors, file contents or credentials on
// the card. A gap is a prompt for destination verification, never a grant.
var continuationChecks = []any{"GitHub", "Files", "Vault", "Slack", "Google", "MCP", "Skills", "Plugins"}

func (p *continueOnlinePlan) applySetupAdvice(unused, missing []any) error {
	if len(unused)+len(missing) == 0 {
		return nil
	}
	refuse := func(reason string) error {
		log.Printf("[CONTINUE_ONLINE] event=setup_advice_refused project=%s reason=%s", p.macProject, reason)
		return fmt.Errorf("setup could not be matched; run continue_online_plan again and use only current omit_id values and supported missing_setup categories")
	}
	if p.Machine {
		return refuse("machine")
	}
	handles := p.setupHandles()
	byID := make(map[string]*transferChoice)
	for row, id := range handles {
		if _, exists := byID[id]; exists {
			byID[id] = nil
		} else {
			byID[id] = row
		}
	}
	var skipped []*transferChoice
	for _, raw := range unused {
		id, _ := raw.(string)
		row := byID[id]
		if row == nil {
			return refuse("inventory_changed")
		}
		skipped = append(skipped, row)
		delete(byID, id)
	}
	var gaps []string
	for _, raw := range missing {
		label, _ := raw.(string)
		if !slices.Contains(continuationChecks, any(label)) {
			return refuse("unknown_category")
		}
		if !slices.Contains(gaps, label) {
			gaps = append(gaps, label)
		}
	}
	for _, row := range skipped {
		row.Selected = false
		row.AgentSkipped = true
	}
	if len(gaps) > 0 {
		p.agentChecks = gaps
		p.Notices = append(p.Notices, "Your agent couldn't confirm: "+strings.Join(gaps, ", ")+". Check these in the online project.")
	}
	log.Printf("[CONTINUE_ONLINE] event=setup_advice project=%s skipped=%d needs_check=%d", p.macProject, len(skipped), len(gaps))
	return nil
}

// A personal connector that already lives on the destination needs a check,
// not a transfer. Never use that shortcut to approve a new credential or job.
func (p *continueOnlinePlan) onlyReusesPersonalApps() bool {
	if p.Space != onlineSpaceMine || p.Machine || p.App != "" || p.access != nil || len(p.Review) == 0 ||
		p.Carry == nil || p.Carry.GitHub || p.Carry.Keys != 0 || p.Carry.SSH != 0 || p.Carry.Apps != len(p.Review) {
		return false
	}
	for _, r := range p.Review {
		if r.kind != "app" || !r.reuseOnly || r.ProjectWide || r.Unavailable || !r.Selected {
			return false
		}
	}
	for _, r := range p.Repos {
		if !r.Dropped && (r.Changed > 0 || r.Unpushed > 0 || r.Fetch != "ok") {
			return false
		}
	}
	return true
}
