package server

import (
	"strings"
	"testing"
)

func TestAppearanceThemeWarnings(t *testing.T) {
	t.Run("clean theme produces no warnings", func(t *testing.T) {
		theme := defaultAppearanceTheme()
		theme.Colors = map[string]map[string]string{
			"dark": {
				"background":       "#0d1017",
				"foreground":       "#eef2f8",
				"card":             "#161b26",
				"muted_foreground": "#9aa6bc",
				"working":          "#58c4ff",
				"done":             "#4cd68a",
				"waiting":          "#ffb84d",
				"error":            "#ff667a",
			},
		}
		theme.CSS = `[data-theme-row="agent"][data-theme-agent-selected="true"] { background: hsl(var(--primary) / .14); box-shadow: none !important; } [data-theme-row="agent"][data-theme-agent-selected="true"]::before { content: ""; background: #58c4ff; } span.rounded-full[data-theme-agent-state="running"] { box-shadow: 0 0 0 2px hsl(var(--info) / .22); } [role="menuitem"]:focus-visible { outline: 2px solid #58c4ff; } .conversation-markdown :not(pre) > code { background: hsl(var(--foreground) / 0.06); border: 0; } [data-theme-surface="code"] { outline: 1px solid hsl(var(--primary) / .3); }`
		if got := appearanceThemeWarnings(theme); len(got) != 0 {
			t.Fatalf("expected 0 warnings, got %v", got)
		}
	})

	t.Run("flags contrast, dot collision, blur over shader, narrow reading width, boxed rows, and CSS traps", func(t *testing.T) {
		blur := 8
		reading := 760
		width := 1
		theme := defaultAppearanceTheme()
		theme.Colors = map[string]map[string]string{
			"dark": {
				"background":       "#101018",
				"foreground":       "#38384a",
				"muted_foreground": "#252536",
				"working":          "#34d399",
				"done":             "#4ade80",
				"waiting":          "#f97316",
				"error":            "#f96016",
			},
		}
		theme.BackgroundShader = &appearanceShader{Code: "vec3 theme(vec2 uv){return vec3(0.);}", Speed: 1, Intensity: 0.5}
		theme.Materials = map[string]appearanceMaterial{"panel": {Blur: &blur}}
		theme.Chat = &appearanceChat{ReadingWidthPX: &reading}
		theme.Borders = map[string]appearanceBorder{"selected_agent": {WidthPX: &width}}
		theme.CSS = `[data-theme-surface="menu"] [role="menuitem"]:focus{box-shadow:inset 3px 0 #fff} [data-theme-row="agent"] > button[aria-current="page"]{background:#111} [data-app-main] + aside[data-theme-surface="panel"]{background:#000} .conversation-markdown :not(pre) > code { background: rgba(126,232,250,.13); border: 1px solid rgba(196,181,253,.24); } [data-theme-row="agent"][data-theme-agent-selected="true"]::before { background: #7ee8fa; } span.rounded-full[data-theme-agent-state="running"]::after { content: ""; inset: -4px; border: 2px solid #38bdf8; }`

		got := strings.Join(appearanceThemeWarnings(theme), "\n")
		for _, want := range []string{
			"foreground (#38384a) on background (#101018) has low contrast",
			"muted_foreground (#252536) on background (#101018) has low contrast",
			"working (#34d399) and done (#4ade80) look too close",
			"waiting (#f97316) and error (#f96016) look too close",
			"materials.panel.blur is 8px over a moving background",
			"chat.reading_width_px is 760px",
			"borders.selected_agent sets width_px=1",
			`[role="menuitem"]:focus`,
			`[data-theme-row="agent"] > button`,
			`[data-app-main] + aside`,
			`inline <code> spans`,
			`[data-theme-agent-state="running"]`,
			`clearing box-shadow: none`,
		} {
			if !strings.Contains(got, want) {
				t.Errorf("missing warning containing %q in:\n%s", want, got)
			}
		}
	})

	t.Run("detects boxed inline code CSS without flagging code frames or border:0", func(t *testing.T) {
		cases := []struct {
			name string
			css  string
			want bool
		}{
			{"boxed inline code", `.conversation-markdown :not(pre) > code { border: 1px solid #445; }`, true},
			{"outlined inline code", `[data-theme-message-body] code { outline: 1px solid #999; }`, true},
			{"nested media boxed inline code", `@media (prefers-color-scheme: dark) { .conversation-markdown :not(pre) > code { border: 1px solid rgba(255,255,255,.2); } }`, true},
			{"borderless inline code", `.conversation-markdown :not(pre) > code { background: hsl(var(--foreground) / 0.06); border: 0; }`, false},
			{"border none inline code", `.conversation-markdown :not(pre) > code { border: none !important; }`, false},
			{"code frame surface", `[data-theme-surface="code"], [data-theme-surface="terminal"] { border: 1px solid #334; outline: 1px solid #556; }`, false},
			{"fenced pre code block", `.conversation-markdown pre > code { border: 1px solid #334; }`, false},
			{"commented out border", `/* .conversation-markdown :not(pre) > code { border: 1px solid #fff; } */`, false},
		}
		for _, tc := range cases {
			if got := appearanceHasBoxedInlineCode(tc.css); got != tc.want {
				t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
			}
		}
	})

	t.Run("detects running dot ::after rings and selected-row strip ring clashes", func(t *testing.T) {
		dotCases := []struct {
			name string
			css  string
			want bool
		}{
			{"after ring", `span.rounded-full[data-theme-agent-state="running"]::after { content: ""; inset: -4px; border: 2px solid #38bdf8; }`, true},
			{"before ring", `[data-theme-agent-state="running"]::before { content: ""; }`, true},
			{"calm halo only", `span.rounded-full[data-theme-agent-state="running"] { box-shadow: 0 0 0 2px hsl(var(--info) / .22); }`, false},
			{"commented out ring", `/* span.rounded-full[data-theme-agent-state="running"]::after { content: ""; } */`, false},
		}
		for _, tc := range dotCases {
			if got := appearanceHasRunningDotPseudoRing(tc.css); got != tc.want {
				t.Errorf("running dot %s: got %v, want %v", tc.name, got, tc.want)
			}
		}

		rowCases := []struct {
			name string
			css  string
			want bool
		}{
			{"strip without clearing ring", `[data-theme-row="agent"]::before { content: ""; width: 3px; } [data-theme-row="agent"][data-theme-agent-selected="true"] { background: rgba(126,232,250,.13); }`, true},
			{"strip with box-shadow none", `[data-theme-row="agent"]::before { content: ""; width: 3px; } [data-theme-row="agent"][data-theme-agent-selected="true"] { background: rgba(126,232,250,.13); box-shadow: none !important; }`, false},
			{"no strip at all", `[data-theme-row="agent"][data-theme-agent-selected="true"] { background: rgba(126,232,250,.13); }`, false},
		}
		for _, tc := range rowCases {
			if got := appearanceHasSelectedRowStripRingClash(tc.css); got != tc.want {
				t.Errorf("selected row %s: got %v, want %v", tc.name, got, tc.want)
			}
		}
	})
}
