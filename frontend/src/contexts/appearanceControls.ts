import type { AppearanceBorder, AppearanceBorderSurface, AppearanceProfile, AppearanceTheme } from '../stores/appearanceTheme'

// One projection for shared primitives; no per-screen state subscriptions or DOM
// scans. Authored documents, native terminal content and code keep their design.
const excluded = ':not(:where(.force-light,.force-light *,[data-report-theme],[data-report-theme] *,[data-theme-surface="code"],[data-theme-surface="code"] *,[data-theme-surface="terminal"],[data-theme-surface="terminal"] *))'
const scope = (selector: string) => `:where(html[data-appearance]) ${selector}${excluded}`
const borderTargets: Record<AppearanceBorderSurface, string> = {
  panel: ':is([data-theme-surface="panel"],[data-theme-surface="dialog"],[data-theme-surface="menu"],[data-theme-surface="popover"]):not([data-theme-card])',
  card: '[data-theme-card]',
  composer: '[data-chat-composer-card]',
  input: ':is([data-theme-control="input"],[data-theme-control="textarea"],[data-theme-control="select"])',
  selected_agent: '[data-theme-row="agent"][data-theme-agent-selected="true"]',
  running_agent: '[data-theme-row="agent"]:is([data-theme-agent-state="running"],:has([data-theme-agent-state="running"]))',
}

/** Values come from the same validated appearance document as colours/materials. */
export function appearanceControlCSS(theme: AppearanceTheme, profile: AppearanceProfile): string {
  const rules: string[] = []
  const colors = theme.colors[profile] ?? {}
  const icon = theme.icons
  const iconStyle: string[] = []
  if (icon?.stroke_width !== undefined) iconStyle.push(`stroke-width:${icon.stroke_width}`)
  if (icon?.scale !== undefined) iconStyle.push(`scale:${icon.scale}`)
  if (icon?.style) iconStyle.push(`stroke-linecap:${icon.style === 'round' ? 'round' : 'square'}`, `stroke-linejoin:${icon.style === 'round' ? 'round' : 'miter'}`)
  if (colors.icon) iconStyle.push(`color:${colors.icon}`)
  if (iconStyle.length) rules.push(`${scope('svg.lucide')}{${iconStyle.join(';')}}`)
  // An icon on a filled button (send, primary, destructive) keeps the button's own text colour, so it stays readable.
  if (colors.icon) rules.push(`${scope(':is([data-theme-action="send"],.bg-primary,.bg-destructive) svg.lucide')}{color:currentColor}`)

  for (const [surface, target] of Object.entries(borderTargets) as [AppearanceBorderSurface, string][]) {
    const border: AppearanceBorder = surface === 'card'
      ? { ...theme.borders?.panel, ...theme.borders?.card }
      : theme.borders?.[surface] ?? {}
    const color = colors[`${surface}_border`] ?? (surface === 'card' ? colors.panel_border : undefined)
    // Sidebar agent rows have no default border; only draw a box when the theme explicitly sets a positive width (#7199).
    const isAgentRow = surface === 'selected_agent' || surface === 'running_agent'
    const hasBorder = !isAgentRow || (border.width_px ?? 0) > 0
    const declarations: string[] = []
    if (border.width_px !== undefined) {
      declarations.push(`border-width:${border.width_px}px`)
      if (border.width_px > 0 && !border.style) declarations.push('border-style:solid')
    }
    if (border.radius_px !== undefined) declarations.push(`border-radius:${border.radius_px}px`)
    if (border.style && hasBorder) declarations.push(`border-style:${border.style}`)
    if (color && hasBorder) declarations.push(`border-color:${color}`)
    if (declarations.length) rules.push(`${scope(target)}{${declarations.join(';')}}`)
  }
  const density = theme.layout?.density
  const chat = theme.chat
  // Keep the virtualizer's scrolling/measuring element full-width: only its
  // measured content row gets a responsive reading column.
  if (chat?.reading_width_px !== undefined) rules.push(`${scope('[data-theme-chat-row]')}{max-width:${chat.reading_width_px}px;width:100%;margin-inline:auto}`)
  const spacing = chat?.spacing_px ?? (density === 'compact' ? 4 : density === 'roomy' ? 20 : density === 'normal' ? 12 : undefined)
  if (spacing !== undefined) rules.push(`${scope('[data-theme-message-role]')}{margin-block:${spacing}px}`)
  for (const role of ['user', 'assistant'] as const) {
    const style = chat?.[`${role}_style`]
    const background = colors[`${role}_background`]
    const foreground = colors[`${role}_foreground`]
    if (!style && !background && !foreground) continue
    // Long user messages have a pre-existing outer card; keep one surface, not
    // a card inside a card. Attachments/actions remain outside the styled body.
    if (role === 'user' && style) rules.push(`${scope('[data-theme-message-role="user"]')}{background-color:transparent;border-width:0;padding:0}`)
    const declarations: string[] = []
    if (style) {
      declarations.push(`border-radius:${style === 'bubble' ? 18 : style === 'card' ? 8 : 0}px`,
        `padding:${style === 'plain' ? '0' : '12px 16px'}`,
        `border:${style === 'card' ? '1px solid hsl(var(--border))' : '0'}`,
        `background-color:${style === 'plain' ? 'transparent' : background ?? (role === 'user' ? 'hsl(var(--muted))' : 'hsl(var(--card))')}`)
    } else if (background) declarations.push(`background-color:${background}`)
    if (foreground) declarations.push(`color:${foreground}`, `--aw-message-fg:${foreground}`)
    rules.push(`${scope(`[data-theme-message-role="${role}"] [data-theme-message-body]`)}{${declarations.join(';')}}`)
  }
  // Keep native compact sidebar row heights for "normal"; only override for explicit compact/roomy (#7201).
  if (density === 'compact' || density === 'roomy') {
    const [gap, height] = density === 'compact' ? [0, 24] : [4, 34]
    // Never shrink phone tap targets or resize authored report/terminal islands.
    rules.push(`@media(min-width:768px){${scope(':is([data-theme-row="navigation"],[data-theme-row="project"],[data-theme-row="agent"],[role="menuitem"])')}{padding-block:${gap}px;min-height:${height}px}}`)
  }
  if (chat?.layout === 'editorial') {
    rules.push(`${scope('[data-theme-message-role="user"]')}{margin-left:0;margin-right:auto;align-items:flex-start;text-align:left;max-width:100%}`)
  }
  if (chat?.turn_divider === 'hairline') {
    rules.push(`${scope('[data-theme-chat-row]:has([data-theme-message-role="user"],[data-theme-message-role="teammate"])')}{border-top:1px solid hsl(var(--border) / 0.55);padding-top:8px;margin-top:8px}`)
  }
  const sidebar = theme.sidebar
  if (sidebar?.selected_style) {
    const selectedVars: Record<NonNullable<typeof sidebar.selected_style>, string> = {
      card: '--aw-row-active-bg:hsl(var(--card));--aw-row-active-ring:inset 0 0 0 1px hsl(var(--border) / 0.75),0 1px 2px hsl(var(--shadow-color) / 0.08);--aw-row-accent-bar:transparent',
      tint: '--aw-row-active-bg:hsl(var(--primary) / 0.14);--aw-row-active-ring:none;--aw-row-accent-bar:transparent',
      bar: '--aw-row-active-bg:hsl(var(--primary) / 0.12);--aw-row-active-ring:none;--aw-row-accent-bar:hsl(var(--primary))',
      underline: '--aw-row-active-bg:transparent;--aw-row-active-ring:inset 0 -2px 0 hsl(var(--primary));--aw-row-accent-bar:transparent',
    }
    rules.push(`${scope('[data-theme-row="agent"][data-theme-agent-selected="true"]')}{${selectedVars[sidebar.selected_style]};background-color:var(--aw-row-active-bg);box-shadow:var(--aw-row-active-ring)}`)
  }
  if (sidebar?.running_indicator) {
    const dotTarget = scope('[data-theme-agent-dot][data-theme-agent-state="running"]')
    if (sidebar.running_indicator === 'pulse') {
      rules.push(`${dotTarget}{box-shadow:0 0 0 2px hsl(var(--info) / 0.22)}`)
    } else if (sidebar.running_indicator === 'ring') {
      rules.push(`${dotTarget}{background-color:transparent;width:10px;height:10px;border:1.5px solid hsl(var(--info) / 0.28);border-top-color:hsl(var(--info));animation:aw-dot-spin 0.85s linear infinite}`)
    } else if (sidebar.running_indicator === 'bar') {
      rules.push(`${dotTarget}{width:12px;height:4px;border-radius:9999px}`)
    } else if (sidebar.running_indicator === 'sparkle') {
      rules.push(`${dotTarget}{border-radius:2px;transform:rotate(45deg);box-shadow:0 0 6px hsl(var(--info) / 0.55)}`)
    }
  }
  const composer = theme.composer
  if (composer?.variant) {
    if (composer.variant === 'floating') {
      rules.push(`${scope('[data-chat-composer-card]')}{--aw-composer-radius:16px;--aw-composer-shadow:0 4px 18px hsl(var(--shadow-color) / 0.14);border-radius:var(--aw-composer-radius);box-shadow:var(--aw-composer-shadow)}`)
    } else if (composer.variant === 'docked') {
      rules.push(`${scope('[data-theme-composer-dock]')}{padding-inline:0;padding-bottom:0}`)
      rules.push(`${scope('[data-chat-composer-card]')}{--aw-composer-radius:0px;--aw-composer-shadow:none;border-radius:0px;box-shadow:none;border-left-width:0;border-right-width:0;border-bottom-width:0}`)
    } else if (composer.variant === 'minimal') {
      rules.push(`${scope('[data-chat-composer-card]')}{--aw-composer-radius:8px;--aw-composer-shadow:none;border-radius:8px;box-shadow:none;background-color:transparent;border-color:hsl(var(--border) / 0.6)}`)
    } else if (composer.variant === 'terminal') {
      rules.push(`${scope('[data-chat-composer-card]')}{--aw-composer-radius:2px;--aw-composer-shadow:none;border-radius:2px;box-shadow:none;border-left-width:3px;border-left-color:hsl(var(--primary))}`)
    }
  }
  if (composer?.send_style) {
    if (composer.send_style === 'circle') {
      rules.push(`${scope('[data-theme-action="send"]')}{--aw-send-radius:9999px;border-radius:9999px}`)
    } else if (composer.send_style === 'pill') {
      rules.push(`${scope('[data-theme-action="send"]')}{--aw-send-radius:9999px;border-radius:9999px;padding-inline:10px;width:auto}`)
    } else if (composer.send_style === 'square') {
      rules.push(`${scope('[data-theme-action="send"]')}{--aw-send-radius:4px;border-radius:4px}`)
    }
  }
  return rules.join('\n')
}
