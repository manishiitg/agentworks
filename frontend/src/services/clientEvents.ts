import api from './api'

export type ClientEventKind = 'network_offline' | 'network_online' | 'page_hidden' | 'page_visible' | 'reconnect_attempt' | 'reconnect_gave_up' | 'send_stuck' | 'file_open_failed' | 'mac_off_notice' | 'app_reloaded' | 'screen_error'

/** Tells the server's log what this device saw on a chat's connection (PLAT-856-509): IDs and short codes only,
 * never message text. The server decides nothing from it; a lost report is fine. */
export function reportClientEvent(kind: ClientEventKind, ids: { project?: string; conversation?: string; submission?: string; detail?: string } = {}) {
  void api.post('/api/client-events', { kind, ...ids }).catch(() => {})
}

/** Tells the server's log about a screen crash or uncaught error: where it was caught, the error's message, the top of
 * its stack and the page path (no query). On the Mac app this goes to the Mac, which forwards it to its server. */
export function reportScreenError(source: string, message: string, stack?: string) {
  void api.post('/api/client-events', { kind: 'screen_error', detail: source.toLowerCase().replace(/[^a-z0-9_.-]/g, '').slice(0, 64), message: message.slice(0, 300), stack: (stack ?? '').split('\n').slice(0, 4).join('\n').slice(0, 800), route: window.location.pathname.slice(0, 200) }).catch(() => {})
}
