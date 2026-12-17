package server

import (
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/skills"
)

func init() {
	skills.SetAttachEventReporter(reportSkillAttachEvent)
}

// reportSkillAttachEvent logs skill attachment failures and recoveries via
// logOnChangeEvery (transitions only), keyed by stable workspace source + skill
// name so hourly/repeated turns do not spam missing-install lines while
// preserving first failure, reason changes, and recovery.
func reportSkillAttachEvent(ev skills.AttachLogEvent) {
	source := strings.TrimSpace(ev.WorkspacePath)
	if source == "" {
		source = "workspace"
	}
	skill := strings.TrimSpace(ev.Skill)
	key := "skills_load|" + source + "|" + skill
	if ev.Loaded {
		if prev, ok := logOnChangeLast.Load(key); ok && strings.Contains(prev.(logOnChangeEntry).line, "event=load_skipped") {
			logOnChangeEvery(key, 0, "[SKILLS] event=load_recovered source=%s skill=%s", source, skill)
		}
		return
	}
	reason := strings.TrimSpace(ev.Reason)
	if reason == "" {
		reason = "load_failed"
	}
	if reason == "not_installed" {
		logOnChangeEvery(key, 0, "[SKILLS] event=load_skipped source=%s skill=%s reason=not_installed", source, skill)
		return
	}
	errText := ""
	if ev.Err != nil {
		errText = ev.Err.Error()
	}
	logOnChangeEvery(key, 0, "[SKILLS] event=load_skipped source=%s skill=%s reason=%s err=%q", source, skill, reason, errText)
}
