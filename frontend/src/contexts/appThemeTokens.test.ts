// @vitest-environment happy-dom
import { readFileSync } from 'node:fs'
import { expect, it } from 'vitest'
import { actionForeground, appearanceTokens, applyAppearanceTokens } from './appThemeTokens'
import { defaultAppearance } from '../stores/appearanceTheme'
import { changedLineRanges, themeViolations } from '../../scripts/check-theme-contract.mjs'
import { appearanceControlCSS } from './appearanceControls'

// happy-dom serves module URLs over HTTP. Read the actual sidebar styles
// from the frontend test root rather than passing a browser URL to Node.
const materialsCss = readFileSync('src/components/appearance/appearanceMaterials.css', 'utf8')

it('keeps action labels legible on light custom accents and propagates shared control colours', () => {
  const theme = defaultAppearance()
  theme.colors.dark = { accent: '#aaffdd', foreground: '#ddeeff', border: '#112233' }
  const tokens = appearanceTokens(theme, 'dark')
  expect(actionForeground('#aaffdd')).toBe('#000000')
  expect(actionForeground('#001122')).toBe('#ffffff')
  expect(tokens['--primary-foreground']).toBe('0 0% 0%')
  expect(tokens['--secondary-foreground']).toBe(tokens['--foreground'])
  expect(tokens['--input']).toBe(tokens['--border'])
  expect(tokens['--ring']).toBe(tokens['--primary'])
})

it('audits added style literals including variants without treating comments or authored palettes as app colours', () => {
  const source = '// bg-zinc-900\nconst x = `hover:bg-zinc-900 ${active ? "text-white" : "text-foreground"}`'
  expect(themeViolations(source, 'src/components/ui/Example.tsx').length).toBe(2)
  expect(themeViolations(source, 'src/components/ui/Example.tsx', new Set([1]))).toEqual([])
  expect(themeViolations(source, 'src/components/appearance/Scene.tsx')).toEqual([])
  const changed = changedLineRanges('+++ b/frontend/src/Example.tsx\n@@ -2,1 +2,2 @@\n-old\n+one\n+two')
  expect([...changed.get('frontend/src/Example.tsx')!]).toEqual([2,3])
})

// Shared material tokens remain independent of personal artwork.
it('projects surface materials', () => {
  const theme = defaultAppearance()
  theme.materials = { sidebar: { opacity: 0.85 }, panel: { opacity: 0.9, blur: 12 }, composer: { blur: 0 } }
  const tokens = appearanceTokens(theme, 'dark')
  expect([tokens['--aw-sidebar-opacity'], tokens['--aw-panel-opacity'], tokens['--aw-panel-backdrop'], tokens['--aw-composer-backdrop']])
    .toEqual(['0.85', '0.9', 'blur(12px)', 'none'])
})

// PLAT-746-1040: a personal loader must be cleared on account/theme changes.
it('projects and clears personal loader and status roles without leaking the previous account', () => {
  const theme = defaultAppearance()
  theme.loader = { style: 'dots', duration_ms: 800 }
  theme.colors.dark = { working: '#123456', accent: '#eeeeff', waiting: '#654321', done: '#008800', error: '#aa0000', loader: '#abcdef' }
  const tokens = appearanceTokens(theme, 'dark')
  expect(tokens['--info']).toBeDefined()
  expect(tokens['--working-accent']).toBe(tokens['--info'])
  expect(tokens['--aw-loader-duration']).toBe('800ms')
  expect(tokens['--aw-loader-color']).toBe('#abcdef')
  expect(appearanceTokens(defaultAppearance(), 'dark')['--aw-loader-color']).toBeUndefined()
  const root = document.createElement('div')
  const cleanupDefault = applyAppearanceTokens(root, defaultAppearance(), 'dark')
  expect(root.dataset.appearanceLoader).toBe('sparkle')
  cleanupDefault()
  const cleanup = applyAppearanceTokens(root, theme, 'dark')
  expect(root.dataset.appearanceLoader).toBe('dots')
  cleanup()
  expect(root.dataset.appearanceLoader).toBeUndefined()
  expect(root.style.getPropertyValue('--aw-loader-color')).toBe('')
})

// PLAT-746-1040: saved controls must not leak across an account/theme switch or
// into authored documents. Existing state hooks alone choose running borders.
it('keeps control isolation guards, existing state targets and owned sheet cleanup', () => {
  const theme = defaultAppearance()
  theme.icons = { style: 'square', stroke_width: 1.5, scale: 1.25 }
  theme.borders = { panel: { width_px: 2, radius_px: 8 }, card: { radius_px: 18 }, input: { style: 'dotted' }, selected_agent: { width_px: 1 }, running_agent: { width_px: 3 } }
  theme.colors.dark = { icon: '#123456', panel_border: '#654321' }
  const sheet = new CSSStyleSheet()
  sheet.replaceSync(appearanceControlCSS(theme, 'dark'))
  // Happy DOM's :is/:where/:not engine matches only the first compound of
  // nested descendant arguments (SelectorItem.matchPseudo). Check the parsed
  // guard contract here; actual descendant isolation needs a browser check.
  for (const rule of sheet.cssRules as unknown as CSSStyleRule[]) {
    expect(rule.selectorText).toMatch(/\.force-light\s+\*/)
    expect(rule.selectorText).toMatch(/\[data-report-theme\]\s+\*/)
    expect(rule.selectorText).toContain('[data-theme-surface="code"]')
    expect(rule.selectorText).toContain('[data-theme-surface="terminal"]')
  }
  const declarations = (element: Element) => [...sheet.cssRules].filter((rule): rule is CSSStyleRule => 'selectorText' in rule && element.matches((rule as CSSStyleRule).selectorText)).map(rule => rule.style)
  const root = document.documentElement, previous = root.dataset.appearance
  const fixture = document.createElement('div'); document.body.append(fixture)
  root.dataset.appearance = 'dark'
  try {
    const card = document.createElement('div'); card.dataset.themeCard = ''; card.dataset.themeSurface = 'panel'
    const panel = document.createElement('div'); panel.dataset.themeSurface = 'dialog'
    const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg'); svg.setAttribute('class', 'lucide')
    fixture.append(card, panel, svg)
    expect(declarations(card).at(-1)?.borderRadius).toBe('18px')
    expect(declarations(card).at(-1)?.borderWidth).toBe('2px')
    expect(declarations(panel)[0].borderRadius).toBe('8px')
    expect(declarations(svg)[0].getPropertyValue('stroke-width')).toBe('1.5')
    const row = document.createElement('div'); row.dataset.themeRow = 'agent'; row.dataset.themeAgentSelected = 'true'; fixture.append(row)
    expect(declarations(row).at(-1)?.borderWidth).toBe('1px')
    const mark = document.createElement('span'); mark.dataset.themeAgentState = 'running'; row.append(mark)
    expect(declarations(row).at(-1)?.borderWidth).toBe('3px')
    mark.remove()
    const historical = document.createElement('span'); historical.dataset.themeToolState = 'running'; row.append(historical)
    expect(declarations(row).at(-1)?.borderWidth).toBe('1px')
    const before = [...document.adoptedStyleSheets]
    const cleanup = applyAppearanceTokens(root, theme, 'dark')
    expect(document.adoptedStyleSheets).toHaveLength(before.length + 1)
    cleanup()
    expect(document.adoptedStyleSheets).toEqual(before)
    expect(appearanceControlCSS(defaultAppearance(), 'dark')).toBe('')
  } finally {
    fixture.remove()
    if (previous === undefined) delete root.dataset.appearance
    else root.dataset.appearance = previous
  }
})

// #2768: typed geometry must affect content, not virtualizer wrappers or actions;
// role styling and cleanup remain in the same personal sheet as icons/borders.
it('projects responsive chat styles and density without leaving the previous theme behind', () => {
  const theme = defaultAppearance()
  theme.chat = {user_style:'plain',assistant_style:'card',spacing_px:0,reading_width_px:760}
  theme.layout = {density:'compact',sidebar_width_px:280,right_panel_open:false}
  theme.colors.dark = {user_foreground:'#123456',assistant_background:'#eeeeff'}
  const css=appearanceControlCSS(theme,'dark'), sheet=new CSSStyleSheet()
  sheet.replaceSync(css)
  const rules=[...sheet.cssRules].filter((r):r is CSSStyleRule=>'selectorText' in r)
  const reading=rules.find(r=>r.selectorText.includes('[data-theme-chat-row]'))!
  expect(reading.style.maxWidth).toBe('760px')
  expect(reading.style.width).toBe('100%')
  expect(reading.style.getPropertyValue('margin-inline')).toBe('auto')
  expect(css).not.toMatch(/data-virtuoso|overflow:|position:|display:none/)
  const user=rules.find(r=>r.selectorText.includes('role="user"')&&r.selectorText.includes('[data-theme-message-body]'))!
  const assistant=rules.find(r=>r.selectorText.includes('role="assistant"')&&r.selectorText.includes('[data-theme-message-body]'))!
  expect(user.style.backgroundColor).toBe('transparent')
  expect(user.style.color).toBe('#123456')
  expect(assistant.style.backgroundColor).toBe('#eeeeff')
  expect(assistant.style.borderRadius).toBe('8px')
  for(const r of rules) expect(r.selectorText).toContain('[data-report-theme]')
  expect(css).toContain('@media(min-width:768px)')
  const before=[...document.adoptedStyleSheets]
  const cleanup=applyAppearanceTokens(document.documentElement,theme,'dark')
  expect(document.adoptedStyleSheets).toHaveLength(before.length+1)
  cleanup()
  expect(document.adoptedStyleSheets).toEqual(before)
  expect(appearanceControlCSS(defaultAppearance(),'dark')).toBe('')
})

// #5658: sticky right-panel headers keep their bg-background surface under backdrop themes so scrolled content never bleeds behind them.
it('excludes sticky headers from backdrop .bg-background transparency override', () => {
  const backdropRule = materialsCss.split('\n').find(line => line.includes('[data-app-main] :is(.bg-background'))
  expect(backdropRule).toBeDefined()
  expect(backdropRule).toContain(':not(:where(.sticky,')
})

// #7199: sidebar agent row border colours must not implicitly box rows without an explicit positive width_px.
it('does not synthesize sidebar row borders from selected/running_agent_border colors alone', () => {
  const colorOnly = defaultAppearance()
  colorOnly.colors.dark = { selected_agent_border: '#d3ff54', running_agent_border: '#60dafa' }
  expect(appearanceControlCSS(colorOnly, 'dark')).toBe('')

  const explicitWidth = defaultAppearance()
  explicitWidth.colors.dark = { selected_agent_border: '#d3ff54' }
  explicitWidth.borders = { selected_agent: { width_px: 1, radius_px: 6 } }
  const css = appearanceControlCSS(explicitWidth, 'dark')
  expect(css).toContain('border-width:1px')
  expect(css).toContain('border-style:solid')
  expect(css).toContain('border-radius:6px')
  expect(css).toContain('border-color:#d3ff54')
})

// #7201: normal density keeps native compact sidebar rows; assistant/user foreground sets --aw-message-fg.
it('keeps native row sizing for normal density and exposes --aw-message-fg for prose', () => {
  const normal = defaultAppearance()
  normal.layout = { density: 'normal' }
  normal.colors.dark = { assistant_foreground: '#efe8dc' }
  const normalCss = appearanceControlCSS(normal, 'dark')
  expect(normalCss).not.toContain('min-height:')
  expect(normalCss).toContain('--aw-message-fg:#efe8dc')

  const compact = defaultAppearance()
  compact.layout = { density: 'compact' }
  expect(appearanceControlCSS(compact, 'dark')).toContain('padding-block:0px;min-height:24px')

  const roomy = defaultAppearance()
  roomy.layout = { density: 'roomy' }
  expect(appearanceControlCSS(roomy, 'dark')).toContain('padding-block:4px;min-height:34px')
})

// #7210: left menu must have one visible sidebar surface (bg-surface-sidebar on [data-theme-surface="sidebar"])
// with no opaque inner <aside aria-label="Projects"> override or double-stacked backdrop alpha.
it('keeps the left sidebar on a single theme surface without opaque inner overrides', () => {
  const indexCss = readFileSync('src/index.css', 'utf8')
  const appSidebar = readFileSync('src/components/workspace/AppSidebar.tsx', 'utf8')
  const chatsSidebar = readFileSync('src/components/workspace/WorkspaceChatsSidebar.tsx', 'utf8')

  expect(materialsCss).not.toContain('[data-app-sidebar] aside')
  expect(materialsCss).toContain(':where(html[data-appearance-backdrop] [data-theme-surface="sidebar"])')
  expect(indexCss).not.toContain('aside[aria-label="Projects"]')
  expect(appSidebar).toContain('data-theme-surface="sidebar"')
  expect(appSidebar).toContain('bg-surface-sidebar')
  expect(chatsSidebar).toContain('bg-transparent')
  expect(chatsSidebar).not.toContain('bg-muted/20')
  expect(chatsSidebar).not.toContain('bg-background/60')
})

// #7511: the shared backdrop used to assign main and sidebar the same z-index.
// DOM order then put the chat above every sidebar flyout, regardless of its own z-index.
it('reserves the shell stack for app UI and excludes floating controls from transparency', () => {
  const css = materialsCss
  expect(css).toMatch(/\[data-app-shell\] > \[data-app-main\]\s*\{\s*z-index: auto !important;/)
  expect(css).toMatch(/\[data-app-shell\] > \[data-app-sidebar\]\s*\{\s*z-index: 40 !important;/)
  expect(css).not.toMatch(/html\[data-appearance-[\w-]+\] \[data-app-(?:main|sidebar)\]\s*\{[^}]*z-index/)
  const excluded = css.split(':not(:where(.sticky,')[1].split('{background-color:transparent')[0]
  for (const role of ['menu', 'listbox', 'dialog', 'alertdialog', 'tooltip']) {
    expect(excluded).toContain(`[role="${role}"] *`)
  }
  expect(excluded).toContain('[data-radix-popper-content-wrapper] *')
})

// #9111: typed sidebar, chat layout/divider, and composer variants emit scoped rules without breaking virtualizer geometry.
it('emits scoped sidebar, editorial chat, and composer variant rules', () => {
  const theme = defaultAppearance()
  theme.sidebar = { selected_style: 'bar', running_indicator: 'ring' }
  theme.chat = { layout: 'editorial', turn_divider: 'hairline' }
  theme.composer = { variant: 'docked', send_style: 'pill' }
  const css = appearanceControlCSS(theme, 'dark')
  const sheet = new CSSStyleSheet()
  sheet.replaceSync(css)
  const rules = [...sheet.cssRules].filter((r): r is CSSStyleRule => 'selectorText' in r)
  expect(css).not.toMatch(/data-virtuoso|overflow:|position:|display:none/)
  for (const r of rules) expect(r.selectorText).toContain('[data-report-theme]')
  expect(css).toContain('--aw-row-accent-bar:hsl(var(--primary))')
  expect(css).toContain('--aw-row-active-ring:none')
  expect(css).toContain('[data-theme-agent-dot][data-theme-agent-state="running"]')
  expect(css).toContain('animation:aw-dot-spin')
  expect(css).toContain('margin-left:0;margin-right:auto')
  expect(css).toContain('[data-theme-composer-dock]')
  expect(css).toContain('--aw-send-radius:9999px')
})

// #9139: chat/code typography must not lock themes behind !important, and --aw-* slots must be wired directly into components.
it('keeps chat/code typography free of !important and wires --aw-* variable slots directly', () => {
  const indexCss = readFileSync('src/index.css', 'utf8')
  const tokensCss = readFileSync('src/themes/app-tokens.css', 'utf8')
  const sidebarLayout = readFileSync('src/components/workspace/sidebarAgentLayout.ts', 'utf8')
  const composer = readFileSync('src/components/chat/ChatComposer.tsx', 'utf8')
  const sendMode = readFileSync('src/components/chat/ChatSendModeButton.tsx', 'utf8')
  const transcript = readFileSync('src/components/TerminalEventTranscript.tsx', 'utf8')
  const codeBlock = readFileSync('src/components/ui/SyntaxHighlightedCode.tsx', 'utf8')
  const markdown = readFileSync('src/components/ui/MarkdownRenderer.tsx', 'utf8')

  // Drop desktop typography !important while keeping the mobile <768px iOS auto-zoom guard.
  expect(indexCss).not.toMatch(/font-family:[^;]*!important/)
  expect(indexCss).not.toMatch(/line-height:[^;]*!important/)
  const fontSizeImportants = [...indexCss.matchAll(/font-size:[^;]*!important/g)].map(m => m[0])
  expect(fontSizeImportants).toHaveLength(1)
  expect(fontSizeImportants[0]).toContain('max(16px')
  expect(indexCss).toContain('line-height: var(--aw-prose-line-height, calc(var(--app-font-size, 14px) * 1.72 * var(--chat-scale, 1)))')

  // Optional tokens stay unset on :root so Default keeps its dynamic scaled/code-surface fallbacks.
  expect(tokensCss).not.toMatch(/^\s*--aw-prose-line-height\s*:/m)
  expect(tokensCss).not.toMatch(/^\s*--aw-code-block-bg\s*:/m)
  expect(tokensCss).not.toMatch(/^\s*--aw-blockquote-border\s*:/m)

  // Components consume --aw-* directly so :root overrides are not beaten by Tailwind utilities or inline styles.
  expect(sidebarLayout).toContain('--aw-row-active-bg')
  expect(sidebarLayout).toContain('--aw-row-active-ring')
  expect(sidebarLayout).toContain('--aw-row-hover-bg')
  expect(sidebarLayout).toContain('--aw-row-radius')
  expect(composer).toContain('--aw-composer-radius')
  expect(composer).toContain('--aw-composer-shadow')
  expect(composer).toContain('--aw-send-radius')
  expect(composer).not.toContain('md:!text-sm')
  expect(sendMode).toContain('--aw-send-radius')
  expect(transcript).not.toContain('[&_p]:!leading-')
  expect(codeBlock).toContain('var(--aw-code-block-bg')
  expect(markdown).toContain('--aw-code-block-border')
  expect(markdown).toContain('--aw-blockquote-border')
})

// #9144: legacy palette remaps, semantic utilities, and prose tables must not use !important so custom themes override cleanly.
it('keeps legacy palette remaps, semantic utilities, and prose tables free of !important', () => {
  const indexCss = readFileSync('src/index.css', 'utf8')
  const stripped = indexCss.replace(/\/\*[\s\S]*?\*\//g, '')

  expect(stripped).not.toContain("vscode-light.css")
  expect(stripped).not.toContain('.dark-plus')
  expect(stripped).not.toContain('.llm-discovery-candidate')
  // Semantic Tailwind utilities (.text-primary, .bg-primary, .text-foreground, etc.) must not be overridden with !important.
  expect(stripped).not.toMatch(/\.(?:bg|text|border)-(?:primary|success|warning|info|destructive|foreground|muted-foreground)\s*\{[^}]*!important/)
  // No .dark palette or prose table rules may carry !important.
  expect(stripped).not.toMatch(/\.dark\b[^{]*\{[^}]*!important/)
  expect(stripped).not.toMatch(/\.markdown-content\.prose\s+table[^{]*\{[^}]*!important/)
})
