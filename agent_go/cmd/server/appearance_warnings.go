package server

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var (
	appearanceMenuFocusRe        = regexp.MustCompile(`(?i)\[role\s*=\s*["']?menuitem["']?\]\s*:focus(?:\s|[{,:])`)
	appearanceStaleRowBtnRe      = regexp.MustCompile(`(?i)\[data-theme-row\s*=\s*["']?agent["']?\]\s*>\s*button`)
	appearanceSiblingRightPaneRe = regexp.MustCompile(`(?i)\[data-app-main\]\s*\+\s*aside`)
	appearanceCSSCommentRe       = regexp.MustCompile(`/\*[\s\S]*?\*/`)
	appearanceCSSAttrRe          = regexp.MustCompile(`\[[^\]]*\]`)
	appearanceCSSNotPreRe        = regexp.MustCompile(`(?i):not\(\s*pre\s*\)`)
	appearanceCSSCodeElemRe        = regexp.MustCompile(`(?i)(?:^|[\s>+~(,])code(?:$|[\s>+~),.:#])`)
	appearanceCSSPreCodeRe         = regexp.MustCompile(`(?i)(?:^|[\s>+~(,])pre(?:[\s>+~]|$)`)
	appearanceRunningDotPseudoRe   = regexp.MustCompile(`(?i)\[data-theme-agent-state\s*=\s*["']?running["']?\]\s*::?(?:before|after)`)
	appearanceSelectedRowPseudoRe  = regexp.MustCompile(`(?i)\[data-theme-row\s*=\s*["']?agent["']?\](?:\[data-theme-agent-selected\s*=\s*["']?true["']?\])?\s*::?(?:before|after)`)
	appearanceSelectedRowDirectRe  = regexp.MustCompile(`(?i)\[data-theme-row\s*=\s*["']?agent["']?\]\[data-theme-agent-selected\s*=\s*["']?true["']?\]`)
	appearanceClearBoxShadowDeclRe = regexp.MustCompile(`(?i)(?:^|;)\s*box-shadow\s*:\s*none(?:\s*!important)?\s*(?:;|$)`)
)

// appearanceThemeWarnings returns non-blocking design warnings for common
// contrast, status-dot, performance, and CSS pitfalls so theme-building agents
// can fix them before presenting a theme (#7205).
func appearanceThemeWarnings(t appearanceTheme) []string {
	var warnings []string
	defaults := map[string]struct{ bg, fg, card string }{
		"dark":  {bg: "#121417", fg: "#e5e8ec", card: "#1a1d22"},
		"light": {bg: "#f6f7f9", fg: "#21252b", card: "#ffffff"},
	}

	for _, mode := range []string{"dark", "light"} {
		palette := t.Colors[mode]
		if len(palette) == 0 {
			continue
		}
		def := defaults[mode]
		bg := firstNonEmptyAppearanceHex(palette["background"], def.bg)
		fg := firstNonEmptyAppearanceHex(palette["foreground"], def.fg)
		card := firstNonEmptyAppearanceHex(palette["card"], def.card)

		if palette["foreground"] != "" || palette["background"] != "" {
			if ratio, ok := appearanceContrastRatio(fg, bg); ok && ratio < 4.5 {
				warnings = append(warnings, fmt.Sprintf("colors.%s: foreground (%s) on background (%s) has low contrast (%.1f:1; aim for >= 4.5:1, ideally >= 7:1).", mode, fg, bg, ratio))
			}
		}
		if (palette["foreground"] != "" || palette["card"] != "") && !strings.EqualFold(card, bg) {
			if ratio, ok := appearanceContrastRatio(fg, card); ok && ratio < 4.5 {
				warnings = append(warnings, fmt.Sprintf("colors.%s: foreground (%s) on card (%s) has low contrast (%.1f:1; aim for >= 4.5:1).", mode, fg, card, ratio))
			}
		}
		if muted := palette["muted_foreground"]; muted != "" {
			if ratio, ok := appearanceContrastRatio(muted, bg); ok && ratio < 3.0 {
				warnings = append(warnings, fmt.Sprintf("colors.%s: muted_foreground (%s) on background (%s) has low contrast (%.1f:1; aim for >= 3.0:1).", mode, muted, bg, ratio))
			}
		}
		if working, done := palette["working"], palette["done"]; working != "" && done != "" {
			if appearanceColorsTooClose(working, done, 65, 28) {
				warnings = append(warnings, fmt.Sprintf("colors.%s: working (%s) and done (%s) look too close at 8px dot size; keep working cool (blue/cyan/violet) and done clearly green.", mode, working, done))
			}
		}
		if waiting, errColor := palette["waiting"], palette["error"]; waiting != "" && errColor != "" {
			if appearanceColorsTooClose(waiting, errColor, 55, 20) {
				warnings = append(warnings, fmt.Sprintf("colors.%s: waiting (%s) and error (%s) look too close at 8px dot size; keep waiting clearly amber and error clearly red.", mode, waiting, errColor))
			}
		}
	}

	if t.BackgroundVideo != nil || t.BackgroundShader != nil || t.BackgroundScript != nil {
		surfaces := make([]string, 0, len(t.Materials))
		for surface := range t.Materials {
			surfaces = append(surfaces, surface)
		}
		sort.Strings(surfaces)
		for _, surface := range surfaces {
			if mat := t.Materials[surface]; mat.Blur != nil && *mat.Blur > 0 {
				warnings = append(warnings, fmt.Sprintf("materials.%s.blur is %dpx over a moving background; set blur to 0 and use opacity 0.68–0.88 to avoid GPU jank.", surface, *mat.Blur))
			}
		}
	}

	if t.Chat != nil && t.Chat.ReadingWidthPX != nil && *t.Chat.ReadingWidthPX < 1200 {
		warnings = append(warnings, fmt.Sprintf("chat.reading_width_px is %dpx, which narrows the transcript inside empty left/right gutters while the header and composer stay full width; omit reading_width_px unless explicitly asked.", *t.Chat.ReadingWidthPX))
	}

	for _, surface := range []string{"selected_agent", "running_agent"} {
		if border, ok := t.Borders[surface]; ok && border.WidthPX != nil && *border.WidthPX > 0 {
			warnings = append(warnings, fmt.Sprintf("borders.%s sets width_px=%d, which draws a full box around sidebar rows; prefer a subtle background tint or thin ::before left strip unless boxed rows were requested.", surface, *border.WidthPX))
		}
	}

	if appearanceMenuFocusRe.MatchString(t.CSS) {
		warnings = append(warnings, `CSS uses [role="menuitem"]:focus; prefer :focus-visible so mouse clicks (such as expanding Appearance) do not leave a stuck focus mark.`)
	}
	if appearanceStaleRowBtnRe.MatchString(t.CSS) {
		warnings = append(warnings, `CSS targets [data-theme-row="agent"] > button, which misses nested open-project rows; style [data-theme-row="agent"][data-theme-agent-selected="true"] directly.`)
	}
	if appearanceSiblingRightPaneRe.MatchString(t.CSS) {
		warnings = append(warnings, `CSS targets [data-app-main] + aside, which misses the real floating right workspace panel; style [data-workspace-context-card] or [data-theme-surface="panel"] instead.`)
	}
	if appearanceHasBoxedInlineCode(t.CSS) {
		warnings = append(warnings, `CSS adds a border or outline to inline <code> spans; keep inline code borderless with a subtle translucent tint (e.g. hsl(var(--foreground) / 0.06)) so dense replies stay calm and readable.`)
	}
	if appearanceHasRunningDotPseudoRing(t.CSS) {
		warnings = append(warnings, `CSS attaches a ::before/::after ring to [data-theme-agent-state="running"]; keep the 8px pulsing dot clean (with at most a subtle box-shadow halo) instead of wrapping an outer spinning crescent that crowds adjacent icons.`)
	}
	if appearanceHasSelectedRowStripRingClash(t.CSS) {
		warnings = append(warnings, `CSS draws a ::before/::after strip on selected sidebar rows without clearing box-shadow: none on [data-theme-row="agent"][data-theme-agent-selected="true"], causing the strip to collide with the built-in inset ring.`)
	}

	return warnings
}

func appearanceHasRunningDotPseudoRing(css string) bool {
	if !strings.Contains(strings.ToLower(css), "running") {
		return false
	}
	clean := appearanceCSSCommentRe.ReplaceAllString(css, "")
	return appearanceRunningDotPseudoRe.MatchString(clean)
}

func appearanceHasSelectedRowStripRingClash(css string) bool {
	if !strings.Contains(strings.ToLower(css), "data-theme-row") {
		return false
	}
	clean := appearanceCSSCommentRe.ReplaceAllString(css, "")
	hasStrip := false
	clearsRing := false
	for pos := 0; pos < len(clean); {
		open := strings.IndexByte(clean[pos:], '{')
		if open < 0 {
			break
		}
		open += pos
		closeIdx := strings.IndexByte(clean[open+1:], '}')
		if closeIdx < 0 {
			break
		}
		closeIdx += open + 1
		if inner := strings.IndexByte(clean[open+1:closeIdx], '{'); inner >= 0 {
			pos = open + 1
			continue
		}
		headerStart := strings.LastIndexAny(clean[:open], "{};")
		selectorList := strings.TrimSpace(clean[headerStart+1 : open])
		body := clean[open+1 : closeIdx]
		for _, raw := range strings.Split(selectorList, ",") {
			sel := strings.TrimSpace(raw)
			if sel == "" || strings.HasPrefix(sel, "@") {
				continue
			}
			if appearanceSelectedRowPseudoRe.MatchString(sel) {
				hasStrip = true
			} else if appearanceSelectedRowDirectRe.MatchString(sel) && !strings.Contains(sel, "::") && appearanceClearBoxShadowDeclRe.MatchString(body) {
				clearsRing = true
			}
		}
		pos = closeIdx + 1
	}
	return hasStrip && !clearsRing
}

func appearanceHasBoxedInlineCode(css string) bool {
	if !strings.Contains(strings.ToLower(css), "code") {
		return false
	}
	clean := appearanceCSSCommentRe.ReplaceAllString(css, "")
	for pos := 0; pos < len(clean); {
		open := strings.IndexByte(clean[pos:], '{')
		if open < 0 {
			break
		}
		open += pos
		closeIdx := strings.IndexByte(clean[open+1:], '}')
		if closeIdx < 0 {
			break
		}
		closeIdx += open + 1
		// Nested block (e.g. @media { ... { ... } }): advance into the inner rules.
		if inner := strings.IndexByte(clean[open+1:closeIdx], '{'); inner >= 0 {
			pos = open + 1
			continue
		}
		headerStart := strings.LastIndexAny(clean[:open], "{};")
		selectorList := strings.TrimSpace(clean[headerStart+1 : open])
		body := clean[open+1 : closeIdx]
		if appearanceSelectorTargetsInlineCode(selectorList) && appearanceDeclDrawsBorder(body) {
			return true
		}
		pos = closeIdx + 1
	}
	return false
}

func appearanceSelectorTargetsInlineCode(selectorList string) bool {
	for _, raw := range strings.Split(selectorList, ",") {
		sel := strings.TrimSpace(raw)
		if sel == "" || strings.HasPrefix(sel, "@") {
			continue
		}
		// Strip attribute brackets so [data-theme-surface="code"] is ignored, and
		// strip :not(pre) so pre-descendant exclusion does not reject :not(pre) > code.
		stripped := appearanceCSSAttrRe.ReplaceAllString(sel, "")
		withoutNotPre := appearanceCSSNotPreRe.ReplaceAllString(stripped, "")
		if !appearanceCSSCodeElemRe.MatchString(withoutNotPre) {
			continue
		}
		if appearanceCSSPreCodeRe.MatchString(withoutNotPre) {
			continue
		}
		return true
	}
	return false
}

func appearanceDeclDrawsBorder(body string) bool {
	for _, decl := range strings.Split(body, ";") {
		prop, val, ok := strings.Cut(decl, ":")
		if !ok {
			continue
		}
		prop = strings.ToLower(strings.TrimSpace(prop))
		switch prop {
		case "border", "border-top", "border-right", "border-bottom", "border-left", "border-width", "outline":
		default:
			continue
		}
		val = strings.ToLower(strings.TrimSpace(strings.ReplaceAll(val, "!important", "")))
		if val == "" || val == "0" || val == "0px" || val == "none" || val == "transparent" {
			continue
		}
		fields := strings.Fields(val)
		if len(fields) > 0 && (fields[0] == "0" || fields[0] == "0px" || fields[0] == "none") {
			continue
		}
		return true
	}
	return false
}

func firstNonEmptyAppearanceHex(primary, fallback string) string {
	if primary != "" {
		return primary
	}
	return fallback
}

func parseAppearanceHexRGB(hex string) (r, g, b float64, ok bool) {
	if !appearanceHex.MatchString(hex) {
		return 0, 0, 0, false
	}
	rv, err1 := strconv.ParseUint(hex[1:3], 16, 8)
	gv, err2 := strconv.ParseUint(hex[3:5], 16, 8)
	bv, err3 := strconv.ParseUint(hex[5:7], 16, 8)
	if err1 != nil || err2 != nil || err3 != nil {
		return 0, 0, 0, false
	}
	return float64(rv), float64(gv), float64(bv), true
}

func appearanceRelativeLuminance(hex string) (float64, bool) {
	r, g, b, ok := parseAppearanceHexRGB(hex)
	if !ok {
		return 0, false
	}
	lin := func(channel float64) float64 {
		c := channel / 255.0
		if c <= 0.04045 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(r) + 0.7152*lin(g) + 0.0722*lin(b), true
}

func appearanceContrastRatio(a, b string) (float64, bool) {
	la, oka := appearanceRelativeLuminance(a)
	lb, okb := appearanceRelativeLuminance(b)
	if !oka || !okb {
		return 0, false
	}
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05), true
}

func appearanceHexHSL(hex string) (h, s, l float64, ok bool) {
	r8, g8, b8, parsed := parseAppearanceHexRGB(hex)
	if !parsed {
		return 0, 0, 0, false
	}
	r, g, b := r8/255.0, g8/255.0, b8/255.0
	hi := math.Max(r, math.Max(g, b))
	lo := math.Min(r, math.Min(g, b))
	l = (hi + lo) / 2
	d := hi - lo
	if d == 0 {
		return 0, 0, l, true
	}
	s = d / (1 - math.Abs(2*l-1))
	switch hi {
	case r:
		h = math.Mod((g-b)/d, 6)
	case g:
		h = (b-r)/d + 2
	default:
		h = (r-g)/d + 4
	}
	h = math.Mod(h*60+360, 360)
	return h, s, l, true
}

func appearanceColorsTooClose(a, b string, minRGBDist, minHueDeg float64) bool {
	r1, g1, b1, ok1 := parseAppearanceHexRGB(a)
	r2, g2, b2, ok2 := parseAppearanceHexRGB(b)
	if !ok1 || !ok2 {
		return false
	}
	dist := math.Sqrt((r1-r2)*(r1-r2) + (g1-g2)*(g1-g2) + (b1-b2)*(b1-b2))
	if dist < minRGBDist {
		return true
	}
	h1, s1, _, okh1 := appearanceHexHSL(a)
	h2, s2, _, okh2 := appearanceHexHSL(b)
	if !okh1 || !okh2 || s1 < 0.25 || s2 < 0.25 {
		return false
	}
	diff := math.Abs(h1 - h2)
	if diff > 180 {
		diff = 360 - diff
	}
	return diff < minHueDeg
}
