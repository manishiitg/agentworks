package server

import "github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"

// featureFlagRefused logs that a feature stayed off here (#8043). Screens poll,
// so the line is written when it changes, not on every request.
func featureFlagRefused(flag, where string) {
	logOnChange("feature_flag_refused:"+flag+":"+where, "[FLAGS] event=refused flag=%s ring=%s where=%s reason=feature_off", flag, featureflags.Ring(), where)
}

// featureFlagsView is this installation's ring and every flag with whether it
// is on here; agents read it in settings action=get.
func featureFlagsView() map[string]any {
	return map[string]any{"ring": featureflags.Ring(), "flags": featureflags.Statuses()}
}
