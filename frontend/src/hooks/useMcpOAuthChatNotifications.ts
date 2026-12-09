import { useEffect } from 'react'
import { agentApi } from '../services/api'
import type { PollingEvent } from '../services/api-types'
import { liveFeed } from '../services/liveFeed'
import { useChatStore } from '../stores/useChatStore'
import { durableStreamStartCursor } from '../utils/forwardCursor'
import { isExecutionConversationTab } from '../utils/sessionEventSource'
import { sendWorkspacePaneMessageToChat } from '../utils/workspacePaneChat'
import { MCP_OAUTH_STARTED_EVENT, isWatchingMcpOAuth, finishMcpOAuthNotifications } from '../utils/mcpOAuthNotification'

const inFlight = new Set<string>()
const FOCUS_CHECK_COOLDOWN_MS = 15_000

/** Deliver OAuth outcomes through the same durable queue as every right-pane action. */
export async function deliverMcpOAuthChatNotifications(tabId: string, sessionId: string) {
  const key = `${tabId}:${sessionId}`
  if (inFlight.has(key)) return
  inFlight.add(key)
  try {
    const store = useChatStore.getState()
    const initialTab = store.getTab(tabId)
    if (initialTab?.sessionId !== sessionId) return
    // Read-only paired-mac tabs cannot deliver local OAuth prompts and must not
    // poll /events over the relay tunnel on tab switch or window focus (#6319).
    if (sessionId.startsWith('paired-mac-') && (initialTab.metadata?.isViewOnly || initialTab.metadata?.agentProfileTabCanWrite === false)) {
      return
    }
    const durableChat = !isExecutionConversationTab(initialTab)
    const cachedEvents = store.getTabEvents?.(sessionId) ?? []
    const storedCursor = store.getTabLastEventIndex?.(sessionId) ?? -1
    const resumeCursor = durableChat ? durableStreamStartCursor(storedCursor, cachedEvents) : 0
    // Interactive chats read incrementally via since=<cursor> whenever a durable
    // cursor is already loaded; cold starts read the newest 50 durable rows.
    const response = durableChat
      ? resumeCursor > 0
        ? await agentApi.getSessionEvents(sessionId, resumeCursor, {
            durableChat: true,
            workingSet: 'all',
          })
        : await agentApi.getSessionEvents(sessionId, undefined, {
            limit: 50,
            durableChat: true,
            workingSet: 'all',
          })
      : await agentApi.getSessionEvents(sessionId, undefined, {
          limit: 50,
          offset: 0,
          workingSet: 'all',
        })
    if (sessionId.startsWith('paired-mac-')) {
      console.info(`[MCP OAuth] [PAIRED_MAC_EVENTS] mode=${resumeCursor > 0 ? 'cursor_poll' : 'cold_tail'} session=${sessionId} since=${resumeCursor} events=${response.events?.length ?? 0}`)
    }
    const tab = useChatStore.getState().getTab(tabId)
    if (tab?.sessionId !== sessionId) return
    let delivered = 0
    for (const event of response.events ?? []) {
      if (event.type !== 'synthetic_turn_ready' || event.session_id !== sessionId) continue
      const wrapper = event.data as { data?: { agent_id?: string; name?: string; status?: string; message?: string } }
      const fields = wrapper?.data
      if (!fields || !/^(vault|private)-oauth:/.test(fields.agent_id ?? '') || !event.id) continue
      if (fields.status !== 'completed' && fields.status !== 'failed') continue
      if (useChatStore.getState().getTab(tabId)?.config.mcpOAuthNotificationIDs?.includes(event.id)) continue
      // Older callbacks may already have injected their model turn. Do not repeat it.
      const knownEvents = [...cachedEvents, ...(response.events ?? [])]
      const alreadySent = knownEvents.some((item: PollingEvent) => {
        if (item.type !== 'user_message' || !fields.message) return false
        const data = item.data as { content?: string; data?: { content?: string } }
        return (data?.data?.content ?? data?.content ?? '').includes(fields.message)
      })
      const vault = fields.agent_id?.startsWith('vault-oauth:')
      const message = `[AUTO-NOTIFICATION] [MCP sign-in ${event.id}] ${fields.name || 'MCP server'} ${fields.status === 'completed'
        ? (vault ? 'is signed in to Vault and its tools were discovered. No group access was assigned. Tell me briefly that it is connected.' : 'finished private sign-in. Verify its connection through the API bridge and tell me briefly what I can do with it. This does not grant Vault group access.')
        : 'did not finish signing in. Tell me briefly and offer to retry.'}`
      useChatStore.getState().addTabEvents(sessionId, [event])
      if (alreadySent) {
        const store = useChatStore.getState()
        const receipts = store.getTabConfig(tabId)?.mcpOAuthNotificationIDs ?? []
        store.setTabConfig(tabId, { mcpOAuthNotificationIDs: [...receipts, event.id].slice(-100) })
      } else {
        await sendWorkspacePaneMessageToChat({ tabId, message, notificationId: event.id })
      }
      delivered++
    }
    finishMcpOAuthNotifications(sessionId, delivered)
  } finally {
    inFlight.delete(key)
  }
}

export function useMcpOAuthChatNotifications(tabId: string | null | undefined) {
  const sessionId = useChatStore(state => tabId ? state.chatTabs[tabId]?.sessionId : undefined)
  useEffect(() => {
    if (!tabId || !sessionId) return
    let disposed = false
    let timer: ReturnType<typeof setInterval> | undefined
    let blurred = false
    let lastCheckedAt = 0
    const refresh = () => {
      if (disposed) return
      lastCheckedAt = Date.now()
      void deliverMcpOAuthChatNotifications(tabId, sessionId).catch(error => console.warn('[MCP OAuth] Could not deliver chat notification', error))
    }
    const watch = () => {
      if (!isWatchingMcpOAuth(sessionId) || timer) return
      timer = setInterval(() => {
        refresh()
        if (!isWatchingMcpOAuth(sessionId) && timer) { clearInterval(timer); timer = undefined }
      }, 2000)
    }
    const started = (event: Event) => { if ((event as CustomEvent).detail === sessionId) watch() }
    // Initial check recovers a completed callback from an idle or restored chat,
    // and live-feed vault_connections notices wake immediately on OAuth completion.
    refresh()
    watch()
    const unsubscribeLive = liveFeed.subscribe(['vault_connections'], null, refresh)
    const onBlur = () => { blurred = true }
    // Single debounced check when returning after blur (no 30s polling interval
    // on ordinary window focus when no OAuth sign-in is being watched).
    const onFocus = () => {
      if (isWatchingMcpOAuth(sessionId)) {
        refresh()
        watch()
        return
      }
      if (!blurred) return
      blurred = false
      if (Date.now() - lastCheckedAt >= FOCUS_CHECK_COOLDOWN_MS) {
        refresh()
      }
    }
    window.addEventListener('blur', onBlur)
    window.addEventListener('focus', onFocus)
    window.addEventListener(MCP_OAUTH_STARTED_EVENT, started)
    return () => {
      disposed = true
      if (timer) clearInterval(timer)
      unsubscribeLive()
      window.removeEventListener('blur', onBlur)
      window.removeEventListener('focus', onFocus)
      window.removeEventListener(MCP_OAUTH_STARTED_EVENT, started)
    }
  }, [tabId, sessionId])
}
