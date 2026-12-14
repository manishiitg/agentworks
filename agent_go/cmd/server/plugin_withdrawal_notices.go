package server

import (
	"crypto/sha256"
	"fmt"
	"log"
	"strings"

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

func pluginWithdrawals(person string, items []companyskills.SkillSummary) []pluginWithdrawal {
	visible := map[string]bool{}
	for _, item := range items {
		visible[item.Slug] = true
	}
	var out []pluginWithdrawal
	prefix := withdrawalPrefix(person)
	err := teamPluginNotices(person, func(ledger map[string]string) bool {
		for key, event := range ledger {
			if slug, ok := strings.CutPrefix(key, prefix); ok && !visible[slug] {
				out = append(out, pluginWithdrawal{event, withdrawalTag(event, catalogBundlePrefix+slug)})
			}
		}
		return false
	})
	if err != nil {
		logOnChange("plugin_withdrawals|"+person, "[PLUGINS] event=withdrawal_failed person=%q reason=ledger_read", person)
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
