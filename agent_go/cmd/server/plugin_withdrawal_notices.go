package server

import (
	"crypto/sha256"
	"fmt"
	"log"
	"strings"

	"github.com/google/uuid"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/companyskills"
)

func withdrawalPrefix(person string) string {
	return fmt.Sprintf("withdrawn:%x:", sha256.Sum256([]byte(person)))
}

// A recipient-specific event, plus a one-event comparison tag so a linked
// device can exclude its installed copies without receiving catalog metadata.
type pluginWithdrawal struct {
	Event string `json:"event"`
	Match string `json:"match"`
}

func withdrawalTag(event, source string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(event+"\x00"+source)))
}

// Keep a recipient-scoped baseline even for members who joined after
// publication. Only complete, unfiltered catalog reads may infer a loss.
func pluginWithdrawals(person string, items []companyskills.SkillSummary) []pluginWithdrawal {
	visible := map[string]bool{}
	for _, item := range items {
		if item.IsPlugin() {
			visible[item.Slug] = item.PublishedBy != person
		}
	}
	var out []pluginWithdrawal
	prefix := withdrawalPrefix(person)
	eligible := "eligible:" + prefix
	losses := 0
	err := teamPluginNotices(person, func(ledger map[string]string) bool {
		changed := false
		for slug, recipient := range visible {
			if ledger[prefix+slug] != "" {
				delete(ledger, prefix+slug)
				changed = true
			}
			if recipient && ledger[eligible+slug] == "" {
				ledger[eligible+slug] = "1"
				changed = true
			}
		}
		for key := range ledger {
			slug, ok := strings.CutPrefix(key, eligible)
			if !ok || visible[slug] {
				continue
			}
			delete(ledger, key)
			changed = true
			if _, publisher := visible[slug]; !publisher && ledger[prefix+slug] == "" {
				ledger[prefix+slug] = uuid.NewString()
				losses++
			}
		}
		for key, event := range ledger {
			if slug, ok := strings.CutPrefix(key, prefix); ok {
				out = append(out, pluginWithdrawal{event, withdrawalTag(event, catalogBundlePrefix+slug)})
			}
		}
		return changed
	})
	if err != nil {
		logOnChange("plugin_withdrawals|"+person, "[PLUGINS] event=withdrawal_failed person=%q reason=ledger_unavailable", person)
		return nil
	}
	if losses > 0 {
		log.Printf("[PLUGINS] event=withdrawal_reconciled person=%q losses=%d", person, losses)
	}
	return out
}

func (p pluginSharePolicy) uninstalledNotices(installed []string) []string {
	if !p.complete {
		return nil
	}
	var out []string
events:
	for _, notice := range p.withdrawals {
		for _, source := range installed {
			if withdrawalTag(notice.Event, source) == notice.Match {
				continue events
			}
		}
		out = append(out, notice.Event)
	}
	return out
}

type pluginWithdrawalListKey struct{}
