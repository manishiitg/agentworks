package server

import (
	"errors"
	"slices"
)

// Optional personal presentation only. Nil restores the app's existing defaults.
type appearanceChat struct {
	UserStyle      string `json:"user_style,omitempty"`
	AssistantStyle string `json:"assistant_style,omitempty"`
	SpacingPX      *int   `json:"spacing_px,omitempty"`
	ReadingWidthPX *int   `json:"reading_width_px,omitempty"`
	Layout         string `json:"layout,omitempty"`
	TurnDivider    string `json:"turn_divider,omitempty"`
}
type appearanceLayout struct {
	Density        string `json:"density,omitempty"`
	SidebarWidthPX *int   `json:"sidebar_width_px,omitempty"`
	RightPanelOpen *bool  `json:"right_panel_open,omitempty"`
}
type appearanceSidebar struct {
	SelectedStyle    string `json:"selected_style,omitempty"`
	RunningIndicator string `json:"running_indicator,omitempty"`
}
type appearanceComposer struct {
	Variant   string `json:"variant,omitempty"`
	SendStyle string `json:"send_style,omitempty"`
}

func validAppearanceLayout(t appearanceTheme) error {
	if c := t.Chat; c != nil {
		for _, style := range []string{c.UserStyle, c.AssistantStyle} {
			if style != "" && !slices.Contains([]string{"bubble", "plain", "card"}, style) {
				return errors.New("Choose bubble, plain or card for each message style.")
			}
		}
		if c.SpacingPX != nil && (*c.SpacingPX < 0 || *c.SpacingPX > 32) {
			return errors.New("Message spacing must be 0–32 px.")
		}
		if c.ReadingWidthPX != nil && (*c.ReadingWidthPX < 480 || *c.ReadingWidthPX > 1600) {
			return errors.New("Reading width must be 480–1600 px; clear chat to restore full width.")
		}
		if c.Layout != "" && !slices.Contains([]string{"split", "editorial"}, c.Layout) {
			return errors.New("Choose split or editorial for chat.layout.")
		}
		if c.TurnDivider != "" && !slices.Contains([]string{"none", "hairline"}, c.TurnDivider) {
			return errors.New("Choose none or hairline for chat.turn_divider.")
		}
	}
	if l := t.Layout; l != nil {
		if l.Density != "" && !slices.Contains([]string{"compact", "normal", "roomy"}, l.Density) {
			return errors.New("Choose compact, normal or roomy density.")
		}
		if l.SidebarWidthPX != nil && (*l.SidebarWidthPX < 220 || *l.SidebarWidthPX > 360) {
			return errors.New("Sidebar width must be 220–360 px.")
		}
	}
	if s := t.Sidebar; s != nil {
		if s.SelectedStyle != "" && !slices.Contains([]string{"card", "tint", "bar", "underline"}, s.SelectedStyle) {
			return errors.New("Choose card, tint, bar or underline for sidebar.selected_style.")
		}
		if s.RunningIndicator != "" && !slices.Contains([]string{"pulse", "ring", "bar", "sparkle"}, s.RunningIndicator) {
			return errors.New("Choose pulse, ring, bar or sparkle for sidebar.running_indicator.")
		}
	}
	if cp := t.Composer; cp != nil {
		if cp.Variant != "" && !slices.Contains([]string{"floating", "docked", "minimal", "terminal"}, cp.Variant) {
			return errors.New("Choose floating, docked, minimal or terminal for composer.variant.")
		}
		if cp.SendStyle != "" && !slices.Contains([]string{"circle", "pill", "square"}, cp.SendStyle) {
			return errors.New("Choose circle, pill or square for composer.send_style.")
		}
	}
	return nil
}
