// Pure helpers of Code's terminal panel (CodeShellPanel), kept apart so they can be tested without a terminal.

export const SHELL_FONT_SIZE_MIN = 10
export const SHELL_FONT_SIZE_MAX = 22
export const SHELL_FONT_SIZE_KEY = 'code_terminal_font_size'
// A dropped connection (a deploy, a sleeping laptop) is retried a few times, quietly, before the panel asks the person to.
export const SHELL_RECONNECT_ATTEMPTS = 4
// The server could not start the terminal; the close reason says why (code_shell.go).
export const SHELL_START_FAILED_CLOSE = 4503

export function clampShellFontSize(value: number, fallback: number): number {
  if (!Number.isFinite(value)) return fallback
  return Math.min(SHELL_FONT_SIZE_MAX, Math.max(SHELL_FONT_SIZE_MIN, Math.round(value)))
}

export function readShellFontSize(fallback: number, storage: Pick<Storage, 'getItem'> | undefined): number {
  try {
    const raw = storage?.getItem(SHELL_FONT_SIZE_KEY)
    return raw == null ? fallback : clampShellFontSize(Number(raw), fallback)
  } catch {
    return fallback
  }
}

/** Delay before reconnect attempt number `attempt` (0-based): 1 s, 2 s, 4 s, 8 s. */
export function shellReconnectDelayMs(attempt: number): number {
  return Math.min(8000, 1000 * 2 ** Math.max(0, attempt))
}

export function shellStreamUrl(projectId: string, cols: number, rows: number, apiBase: string, token: string | null, tab = 1, profileId = 'work', client?: { kind: string; version: string }): string {
  // A leading / in new URL would discard the saved desktop connection.
  const url = new URL(`${apiBase.replace(/\/$/, '').replace(/^http/i, 'ws')}/api/agent-profiles/${encodeURIComponent(profileId)}/projects/${encodeURIComponent(projectId)}/shell/stream`)
  if (client) {
    url.searchParams.set('client_kind', client.kind)
    url.searchParams.set('client_version', client.version)
  }
  url.searchParams.set('cols', String(cols))
  url.searchParams.set('rows', String(rows))
  if (tab > 1) url.searchParams.set('tab', String(tab))
  if (token) url.searchParams.set('token', token)
  return url.toString()
}

/** A link in terminal output opens in a new tab, never in the app's own tab, and only http(s). */
export function isOpenableTerminalLink(uri: string): boolean {
  try {
    const protocol = new URL(uri).protocol
    return protocol === 'http:' || protocol === 'https:'
  } catch {
    return false
  }
}

// Terminal tabs: a person may open any number of terminals per project (no cap). Each tab holds one or more terminals stacked
// top to bottom (split down); every terminal is its own shell, numbered 1 up across the project. Shell 1 is the one a single
// terminal always had. `active` is the shell that has the keyboard; its tab is the one shown.
export const SHELL_TABS_KEY_PREFIX = 'code_terminal_tabs:'

export type ShellTabs = { tabs: number[][]; active: number; sizes?: Record<number, number> }

export const SHELL_PANE_MIN_HEIGHT = 72
export const SHELL_PANE_MIN_WIDTH = 160

const DEFAULT_TABS: ShellTabs = { tabs: [[1]], active: 1 }

/** The open tabs of one Code, as remembered in this browser; anything malformed falls back to one terminal. */
export function readShellTabs(projectId: string, storage: Pick<Storage, 'getItem'> | undefined): ShellTabs {
  try {
    const raw = storage?.getItem(SHELL_TABS_KEY_PREFIX + projectId)
    if (!raw) return DEFAULT_TABS
    const parsed = JSON.parse(raw) as Partial<ShellTabs>
    const seen = new Set<number>()
    const tabs = (Array.isArray(parsed.tabs) ? parsed.tabs : [])
      .map(group => (Array.isArray(group) ? group : []).filter((shell): shell is number => {
        if (!Number.isInteger(shell) || shell < 1 || seen.has(shell)) return false
        seen.add(shell)
        return true
      }))
      .filter(group => group.length > 0)
    if (!tabs.length) return DEFAULT_TABS
    const active = typeof parsed.active === 'number' && seen.has(parsed.active) ? parsed.active : tabs[0][0]
    const sizes: Record<number, number> = {}
    for (const [shell, weight] of Object.entries(parsed.sizes ?? {})) {
      if (seen.has(Number(shell)) && typeof weight === 'number' && Number.isFinite(weight) && weight > 0) sizes[Number(shell)] = weight
    }
    return { tabs, active, sizes }
  } catch {
    return DEFAULT_TABS
  }
}

export function writeShellTabs(projectId: string, value: ShellTabs, storage: Pick<Storage, 'setItem'> | undefined): void {
  try { storage?.setItem(SHELL_TABS_KEY_PREFIX + projectId, JSON.stringify(value)) } catch { /* private window */ }
}

/** The lowest free shell number; there is always one. */
export function nextShellTab(tabs: number[][]): number {
  const used = new Set(tabs.flat())
  let shell = 1
  while (used.has(shell)) shell += 1
  return shell
}

/** The tab holding `shell`, by position (-1 when none does). */
export function shellTabIndex(state: ShellTabs, shell: number): number {
  return state.tabs.findIndex(group => group.includes(shell))
}

/** A new tab with one fresh terminal, which takes the keyboard. */
export function addShellTab(state: ShellTabs): ShellTabs {
  const shell = nextShellTab(state.tabs)
  return { ...state, tabs: [...state.tabs, [shell]], active: shell }
}

/** A fresh terminal stacked right under the active one, in the same tab; it takes the keyboard. */
export function splitShellDown(state: ShellTabs): ShellTabs {
  const index = Math.max(0, shellTabIndex(state, state.active))
  const shell = nextShellTab(state.tabs)
  const tabs = state.tabs.map((group, i) => {
    if (i !== index) return group
    const at = group.indexOf(state.active)
    return [...group.slice(0, at + 1), shell, ...group.slice(at + 1)]
  })
  return { ...state, tabs, active: shell }
}

function withoutSizes(sizes: ShellTabs['sizes'], shells: number[]): ShellTabs['sizes'] {
  if (!sizes) return sizes
  const next = { ...sizes }
  for (const shell of shells) delete next[shell]
  return next
}

/** Closing one stacked terminal: the one above it (else below) takes the keyboard; a tab left empty goes too. The last
 * terminal of the project stays. */
export function closeShellPane(state: ShellTabs, shell: number): ShellTabs {
  const index = shellTabIndex(state, shell)
  if (index < 0 || state.tabs.flat().length <= 1) return state
  const group = state.tabs[index]
  if (group.length === 1) return closeShellTab(state, index)
  const at = group.indexOf(shell)
  const rest = group.filter(value => value !== shell)
  const tabs = state.tabs.map((value, i) => (i === index ? rest : value))
  const active = state.active === shell ? rest[Math.max(0, at - 1)] : state.active
  return { tabs, active, sizes: withoutSizes(state.sizes, [shell]) }
}

/** Closing a whole tab (every terminal in it); its left neighbour, else the first tab, is shown. The last tab stays. */
export function closeShellTab(state: ShellTabs, index: number): ShellTabs {
  if (state.tabs.length <= 1 || !state.tabs[index]) return state
  const closed = state.tabs[index]
  const tabs = state.tabs.filter((_, i) => i !== index)
  const active = closed.includes(state.active) ? tabs[Math.max(0, index - 1)][0] : state.active
  return { tabs, active, sizes: withoutSizes(state.sizes, closed) }
}

/** New sizes after dragging the line between two adjacent terminals by `delta` pixels: the pair keeps its combined weight and
 * neither gets smaller than the minimum. */
export function resizeShellPanes(weights: [number, number], spans: [number, number], delta: number, minSpan = SHELL_PANE_MIN_HEIGHT): [number, number] {
  const total = spans[0] + spans[1]
  const weight = weights[0] + weights[1]
  if (total <= 0 || weight <= 0) return weights
  const min = Math.min(minSpan, total / 2)
  const first = Math.min(total - min, Math.max(min, spans[0] + delta))
  const firstWeight = weight * first / total
  return [firstWeight, weight - firstWeight]
}

// Keyboard shortcuts of the terminal. They never take a key the shell needs: on a Mac they use ⌘ (shells do not see it); elsewhere
// Ctrl+C stays the shell's interrupt, so copy and paste are Ctrl+Shift+C/V like other terminals.
export type ShellAction =
  | 'search' | 'copy' | 'paste' | 'clear' | 'larger' | 'smaller' | 'fullscreen'
  | 'newTab' | 'split' | 'splitRight' | 'tab1' | 'tab2' | 'tab3'

export type ShellKey = { key: string; code?: string; ctrlKey: boolean; metaKey: boolean; shiftKey: boolean; altKey: boolean }

export function shellShortcut(event: ShellKey, isMac: boolean): ShellAction | null {
  const key = event.key.toLowerCase()
  const code = event.code || ''
  // Alt shortcuts read the physical key: on a Mac Option changes the character (⌥1 types ¡).
  if (event.altKey && !event.ctrlKey && !event.metaKey) {
    if (event.shiftKey && (code === 'KeyT' || key === 't')) return 'newTab'
    if (event.shiftKey && (code === 'KeyD' || key === 'd')) return 'splitRight'
    if (!event.shiftKey) {
      if (code === 'Digit1' || key === '1') return 'tab1'
      if (code === 'Digit2' || key === '2') return 'tab2'
      if (code === 'Digit3' || key === '3') return 'tab3'
    }
    return null
  }
  const mod = isMac ? event.metaKey && !event.ctrlKey : event.ctrlKey && !event.metaKey
  if (!mod || event.altKey) return null
  if (event.shiftKey && key === 'enter') return 'fullscreen'
  // ⌘⇧D / Ctrl+Shift+D stacks a new terminal under this one, as in other terminals (plain Ctrl+D is the shell's end of input).
  if (event.shiftKey && (code === 'KeyD' || key === 'd')) return 'split'
  if (isMac) {
    if (event.shiftKey) return null
    if (key === 'f') return 'search'
    if (key === 'c') return 'copy'
    if (key === 'v') return 'paste'
    if (key === 'k') return 'clear'
    if (code === 'KeyD' || key === 'd') return 'splitRight'
  } else {
    if (!event.shiftKey && key === 'f') return 'search'
    if (event.shiftKey && key === 'c') return 'copy'
    if (event.shiftKey && key === 'v') return 'paste'
    if (event.shiftKey && key === 'k') return 'clear'
  }
  if (!event.shiftKey && (key === '=' || key === '+')) return 'larger'
  if (event.shiftKey && key === '+') return 'larger'
  if (!event.shiftKey && key === '-') return 'smaller'
  return null
}

/** How a shortcut is written in the menu on this platform. */
export function shellShortcutLabel(action: ShellAction, isMac: boolean): string {
  const mod = isMac ? '⌘' : 'Ctrl+'
  const shiftMod = isMac ? '⌘' : 'Ctrl+Shift+'
  const alt = isMac ? '⌥' : 'Alt+'
  switch (action) {
    case 'search': return `${mod}F`
    case 'copy': return `${shiftMod}C`
    case 'paste': return `${mod}V`
    case 'clear': return `${shiftMod}K`
    case 'larger': return `${mod}=`
    case 'smaller': return `${mod}-`
    case 'fullscreen': return isMac ? '⌘⇧Enter' : 'Ctrl+Shift+Enter'
    case 'newTab': return isMac ? '⌥⇧T' : 'Alt+Shift+T'
    case 'split': return isMac ? '⌘⇧D' : 'Ctrl+Shift+D'
    case 'splitRight': return isMac ? '⌘D' : 'Alt+Shift+D'
    case 'tab1': return `${alt}1`
    case 'tab2': return `${alt}2`
    case 'tab3': return `${alt}3`
  }
}
