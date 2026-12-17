import api from './api'

export type ClientEventKind = 'network_offline' | 'network_online' | 'page_hidden' | 'page_visible' | 'reconnect_attempt' | 'reconnect_gave_up' | 'send_stuck' | 'file_open_failed' | 'mac_off_notice' | 'app_reloaded' | 'project_opened' | 'project_created' | 'project_menu_listed' | 'notify_open' | 'screen_error' | 'team_join' | 'team_invite_share'

/** Tells the server's log what this device saw on a chat's connection (PLAT-856-509): IDs and short codes only,
 * never message text. The server decides nothing from it; a lost report is fine. */
export function reportClientEvent(kind: ClientEventKind, ids: { project?: string; conversation?: string; submission?: string; detail?: string } = {}) {
  void api.post('/api/client-events', { kind, ...ids }).catch(() => {})
}

const MAX_STACK_LINES = 4
const MAX_STACK_CHARS = 800
const MAX_COMPONENT_NAMES = 8
const BROWSER_EXTENSION_URL = /\b(?:chrome|moz|safari|safari-web|edge|ms-browser)-extension:\/\//i
const STACK_URL = /\b[a-z][a-z0-9+.-]*:\/\/[^\s)"']+/gi

/** Returns true when an error comes exclusively from a third-party browser extension (no app frames). */
export function isBrowserExtensionError(stack?: string, filename?: string): boolean {
  const urls = stack ? stack.match(STACK_URL) : null
  if (urls && urls.length > 0) {
    return urls.every(url => BROWSER_EXTENSION_URL.test(url))
  }
  return Boolean(filename && BROWSER_EXTENSION_URL.test(filename))
}

function isVendorStackFrame(line: string): boolean {
  return /node_modules\/|react-dom|react_refresh|@vite\/client/.test(line)
}

/** Extracts React component names (skipping lowercase DOM tags) from ErrorInfo.componentStack. */
function extractComponentChain(componentStack?: string | null): string[] {
  if (!componentStack) return []
  const names: string[] = []
  for (const raw of componentStack.replace(/\r/g, '').split('\n')) {
    const match = /^\s*(?:at|in)\s+([A-Z][A-Za-z0-9_$.]*)/.exec(raw)
    if (!match) continue
    const name = match[1]
    if (names[names.length - 1] !== name) names.push(name)
    if (names.length >= MAX_COMPONENT_NAMES) break
  }
  return names
}

/** Packs React component chain + top throw frame + app frames into the 4-line / 800-char
 * screen_error budget so react-dom internals never hide the failing component in server logs. */
export function formatScreenErrorStack(stack?: string, componentStack?: string | null): string {
  const out: string[] = []
  const components = extractComponentChain(componentStack)
  if (components.length > 0) {
    out.push(`components: ${components.join(' < ')}`)
  }
  const rawLines = (stack ?? '').replace(/\r/g, '').split('\n').map(line => line.trim()).filter(Boolean)
  const frames = rawLines.filter(line => line.startsWith('at '))
  if (frames.length > 0) {
    const pushUnique = (line: string) => {
      if (out.length < MAX_STACK_LINES && !out.includes(line)) out.push(line)
    }
    pushUnique(frames[0])
    for (const frame of frames.slice(1)) {
      if (!isVendorStackFrame(frame)) pushUnique(frame)
    }
    for (const frame of frames.slice(1)) {
      pushUnique(frame)
    }
  } else {
    for (const line of rawLines) {
      if (out.length >= MAX_STACK_LINES) break
      out.push(line)
    }
  }
  return out.slice(0, MAX_STACK_LINES).join('\n').slice(0, MAX_STACK_CHARS)
}

/** Tells the server's log about a screen crash or uncaught error: where it was caught, the error's message, the top of
 * its stack (with React component chain when caught by ErrorBoundary) and the page path (no query). On the Mac app
 * this goes to the Mac, which forwards it to its server. */
export function reportScreenError(source: string, message: string, stack?: string, componentStack?: string | null) {
  if (!componentStack && isBrowserExtensionError(stack)) return
  void api.post('/api/client-events', {
    kind: 'screen_error',
    detail: source.toLowerCase().replace(/[^a-z0-9_.-]/g, '').slice(0, 64),
    message: message.slice(0, 300),
    stack: formatScreenErrorStack(stack, componentStack),
    route: window.location.pathname.slice(0, 200),
  }).catch(() => {})
}
