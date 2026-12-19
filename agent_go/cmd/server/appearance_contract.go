package server

import "slices"

// Enough room for personal SVG art and expressive CSS, still bounded per theme.
// The HTTP envelope also allows JSON escaping of every CSS byte plus metadata.
const appearanceCSSMaxBytes = 128 << 10
const appearanceRequestMaxBytes = 8 * appearanceCSSMaxBytes

// A GLSL shader background, inline or from shader_file.
const appearanceShaderMaxBytes = 16 << 10

// One documented selector inventory. Values describe presentation only: they
// never expose identifiers or create an execution/permission state machine.
var appearanceHookGuide = map[string]string{
	"[data-theme-chat-row]":                    "Measured core transcript content row; responsive reading column. Never restyle the virtualizer scroll/measurement wrappers.",
	"[data-theme-decoration=ID]":               "Personal inert div nodes, supplied by decorations. Style CSS 3D/art here; never app controls, HTML or scripts.",
	"[data-theme-script]":                      "Opaque sandbox canvas background. Personal code runs in a separate Worker, never in app DOM; no network, account or chat data. Never hide controls.",
	"[data-theme-shader]":                      "Personal full-window WebGL background behind UI. No theme interaction; CSS fallback when compilation/context/budget fails.",
	"[data-app-main]":                          "The main workspace; personal background art may be static here.",
	"html[data-right-panel-open]":              "Whether the right workspace panel is shown, true/false. Absent outside a project. Presentation only.",
	"[data-app-ambient]":                       "Empty full-window decorative layer. Pointer-events none; use pseudo-elements, not scripts or controls.",
	"html[data-appearance-visible=\"true\"]":   "Document visibility, not focus or execution. Pause custom motion unless this is true.",
	"[data-theme-surface]":                     "Core app/main/sidebar, panel, composer/composer-band, chat, tool, code, terminal, dialog, menu, popover, empty, inbox-card, next-card, thinking, goal-bar, and turn-rail surfaces. Legacy dialogs/menus also expose their native role selectors below.",
	"[data-workspace-context-card]":            "Floating right-hand project menu card (also carries data-theme-surface=\"panel\" and bg-surface-panel). Style this selector instead of [data-app-main] + aside.",
	"[data-theme-sidebar-section]":             "Left menu regions: header, pinned, projects, threads, team, or footer.",
	"[data-theme-row]":                         "Core navigation/project/group/agent rows. Agent rows also carry data-nested=\"true\" for worker sub-chats. No agent IDs or messages in the hook.",
	"[data-theme-tree-guide]":                  "Vertical connector line beside nested worker rows in the left menu.",
	"[data-theme-agent-dot]":                   "Left menu agent status dot span (carries data-theme-agent-state). Style via theme.sidebar.running_indicator or subtle halos.",
	"[data-theme-chat-header]":                 "Top chat header bar carrying the active agent title, badges, and actions.",
	"[data-theme-card]":                        "Shared Card primitive, still using surface=panel. No new wrapper.",
	"[data-theme-control]":                     "Shared standalone button/input/textarea/select controls (excludes the borderless chat composer textarea). Use native :disabled, :focus-visible and aria-* attributes for their existing state.",
	"[data-theme-action]":                      "Composer send, stop, attach, microphone and composer-menu. Presentation only; never hide or cover an action.",
	"[data-theme-composer-controls]":           "The shared composer actions band.",
	"[data-theme-composer-dock]":               "Outer bottom band holding the chat composer card.",
	"[data-theme-composer-toolbar]":            "Composer bottom toolbar row (also carries data-theme-composer-controls).",
	"[data-theme-composer-chip]":               "Compact composer chips/selectors (model, mode, effort, place).",
	"[data-theme-composer-attachments]":        "Composer attached-files strip above the textarea.",
	"[data-theme-composer-state]":              "Live composer presentation state on [data-chat-composer-card]: idle, typing, working, recording, or dragging.",
	"[data-theme-message-role]":                "Transcript user, teammate, assistant, and system-activity containers. Renderer role only, NOT proof who sent a message.",
	"[data-theme-message-body]":                "Text/Markdown message body, separate from delivery receipts and actions.",
	"[data-theme-message-meta]":                "Message timestamp, delivery receipts, and inline hover actions row.",
	"[data-theme-agent-state]":                 "Existing menu rows or state glyphs: running (working), waiting (needs you), awaiting (worker waiting on parent), failed (unseen error), done (unread reply), or quiet (rows only; no dot). Keep status on the dot and selection on the row; unread failed/done clear on opening, visual holds remain.",
	"[data-theme-agent-selected]":              "Existing selected agent boolean, true/false.",
	"[data-theme-team-working]":                "Existing viewer-admitted Team summary boolean; no separate browser query or count.",
	"[data-theme-team-waiting]":                "Existing viewer-admitted Team waiting boolean, not necessarily an alert.",
	"[data-theme-turn-live]":                   "Existing live working-group boolean. Absence (virtualized or unmounted) is unknown.",
	"[data-theme-tools-running]":               "Existing live-and-running tool group boolean. Gate tool effects on true, not historical tool status alone.",
	"[data-theme-tool-state]":                  "Tool card's existing running/ok/error display status. Historical unless inside a live tools/turn group.",
	"[data-theme-loader]":                      "Shared decorative loading glyph; caller owns actual status/lifetime. Paused when hidden/reduced motion.",
	"svg.lucide":                               "Existing Lucide outline icon family (stable library class). Personal stroke/scale/colour fields exclude authored report, code and terminal islands; logos and loading glyphs are separate.",
	"[data-chat-composer-card]":                "Existing composer card hook remains stable. Style composer borders and :focus-within here; never draw an inner outline or border on the composer textarea.",
	"[data-chat-find-scope]":                   "Existing transcript region; do not change scroll/virtualizer geometry blindly.",
	".conversation-markdown":                   "Existing conversation Markdown body hook remains stable.",
	"[data-testid=\"transcript-user-bubble\"]": "Existing short user bubble hook remains stable.",
	"[data-product-settings]":                  "Existing account/settings menu region.",
	"nav[aria-label=\"Workspace navigation\"]": "Existing primary navigation hook.",
	"[role=\"dialog\"]":                        "All existing semantic dialogs, including feature-specific legacy surfaces.",
	"[role=\"menu\"]":                          "All existing semantic menus; role=menuitem selects their rows.",
}

func appearanceHookSelectors() []string {
	hooks := make([]string, 0, len(appearanceHookGuide))
	for hook := range appearanceHookGuide {
		hooks = append(hooks, hook)
	}
	slices.Sort(hooks)
	return hooks
}
