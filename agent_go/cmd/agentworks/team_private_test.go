package main

import "testing"

func TestParseTeamShareAndPairWords(t *testing.T) {
	shareCases := []struct {
		action     string
		rest       []string
		wantOn     bool
		wantLegacy bool
		wantUsage  bool
	}{
		{"share", nil, true, false, false},
		{"share", []string{"on"}, true, false, false},
		{"share", []string{"team"}, true, false, false},
		{"share", []string{"off"}, false, false, false},
		{"unshare", nil, false, false, false},
		{"share", []string{"@work"}, true, true, false},
		{"unshare", []string{"@work"}, false, true, false},
		{"share", []string{"docs"}, false, false, true},
		{"share", []string{"@"}, false, false, true},
		{"unshare", []string{"off"}, false, false, true},
	}
	for _, tc := range shareCases {
		gotOn, gotLegacy, usage := parseTeamShareWords(tc.action, tc.rest)
		if (usage != "") != tc.wantUsage || (!tc.wantUsage && (gotOn != tc.wantOn || gotLegacy != tc.wantLegacy)) {
			t.Fatalf("parseTeamShareWords(%q, %v) = (%v, %v, %q), want (%v, %v, usage=%v)", tc.action, tc.rest, gotOn, gotLegacy, usage, tc.wantOn, tc.wantLegacy, tc.wantUsage)
		}
	}

	pairCases := []struct {
		rest      []string
		wantMode  string
		wantUsage bool
	}{
		{nil, "whole_team", false},
		{[]string{"on"}, "whole_team", false},
		{[]string{"team"}, "whole_team", false},
		{[]string{"whole_team"}, "whole_team", false},
		{[]string{"off"}, "only_me", false},
		{[]string{"only_me"}, "only_me", false},
		{[]string{"alex"}, "", true},
		{[]string{"on", "extra"}, "", true},
	}
	for _, tc := range pairCases {
		gotMode, usage := parseTeamPairWords(tc.rest)
		if (usage != "") != tc.wantUsage || (!tc.wantUsage && gotMode != tc.wantMode) {
			t.Fatalf("parseTeamPairWords(%v) = (%q, %q), want (%q, usage=%v)", tc.rest, gotMode, usage, tc.wantMode, tc.wantUsage)
		}
	}
}
