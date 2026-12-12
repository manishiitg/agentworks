import { useChatStore, type ChatTab } from '../stores/useChatStore'
import { useProductSurfaceStore } from '../stores/useProductSurfaceStore'
import { useCompanyPageStore } from '../products/work/company/companyPageStore'
import { queueWorkSession } from '../products/work/queuedWorkSession'
import { reportClientEvent } from '../services/clientEvents'
import { openAppPage, openAppProduct } from './appNavigation'
import { mobileCompanionTabFromSearch } from './mobileCompanion'
import { openAgentTab } from './openAgentTab'
import { currentProductRoute, parseProductRoute, productRoutePath, safeRelativeAppPath } from './productRoutes'
import { restoreSession } from './sessionRestore'

export interface NotifyOpenPayload {
  route?: string
  session?: string
  tappedAt?: number
}

const PREFETCH_COOLDOWN_MS = 2000
const lastPrefetchAt = new Map<string, number>()

function matchTabForNotification(
  chatTabs: Record<string, ChatTab>,
  opts: { session?: string; projectId?: string; agent?: string },
): ChatTab | undefined {
  const tabs = Object.values(chatTabs)
  if (opts.session) {
    const writable = tabs.find(t => t.sessionId === opts.session && !t.metadata?.isViewOnly)
    if (writable) return writable
    const anyMatch = tabs.find(t => t.sessionId === opts.session)
    if (anyMatch) return anyMatch
  }
  if (!opts.projectId || !opts.agent) return undefined
  const byProject = tabs.filter(
    t => t.metadata?.agentProfileId === 'work' && t.metadata?.agentProfileProjectId === opts.projectId,
  )
  if (opts.agent === 'main') {
    return byProject.find(
      t =>
        t.metadata?.agentProfileConversationKey === opts.projectId ||
        t.metadata?.agentProfileIsDefaultAgent === true,
    )
  }
  const chatKey = `${opts.projectId}:chat:${opts.agent}`
  const directKey = `${opts.projectId}:${opts.agent}`
  return byProject.find(
    t =>
      t.metadata?.agentProfileConversationKey === chatKey ||
      t.metadata?.agentProfileConversationKey === directKey,
  )
}

function clampElapsedMs(tappedAt?: number): number {
  if (typeof tappedAt !== 'number' || !Number.isFinite(tappedAt) || tappedAt <= 0) return 0
  return Math.max(0, Math.min(600_000, Math.round(Date.now() - tappedAt)))
}

/**
 * Handles a Service Worker notification tap inside the already-mounted SPA without triggering a
 * full document reload (#7462). Returns true when handled in-place so the SW skips tab.navigate().
 */
export function openNotificationRoute(payload: NotifyOpenPayload): boolean {
  const rawRoute = typeof payload.route === 'string' ? payload.route : '/'
  const safe = safeRelativeAppPath(rawRoute)
  if (!safe) return false

  const parsed = parseProductRoute(safe)
  const url = new URL(safe, window.location.origin)
  const requestedMobileTab = mobileCompanionTabFromSearch(url.search)
  const session = typeof payload.session === 'string' && payload.session.trim() ? payload.session.trim() : undefined

  window.dispatchEvent(new Event('close-app-sidebar'))
  useCompanyPageStore.getState?.().setOpen?.(false)

  const chatState = useChatStore.getState?.()
  const chatTabs = chatState?.chatTabs ?? {}
  const current = currentProductRoute()
  const selectedProjectId = useProductSurfaceStore.getState?.().selectedWorkProjectId ?? undefined

  // 1. Needs-you target (e.g. /?mobile_tab=needs or /projects/<id>?mobile_tab=needs)
  if (requestedMobileTab === 'needs') {
    const targetProjectId = parsed?.surface === 'work' && parsed.id ? parsed.id : selectedProjectId
    if (parsed?.surface === 'work' && parsed.id) {
      if (current?.surface !== 'work' || current.id !== parsed.id) {
        openAppProduct(parsed)
      } else {
        const nextPath = productRoutePath({ ...parsed, mobileTab: 'needs' })
        if (nextPath !== window.location.pathname + window.location.search) {
          window.history.replaceState({}, '', nextPath)
        }
      }
    } else if (window.location.pathname === '/projects') {
      if (targetProjectId) openAppProduct({ surface: 'work', id: targetProjectId, mobileTab: 'needs' })
      else openAppPage('/')
    }
    window.dispatchEvent(new CustomEvent('agentworks:open-mobile-tab', { detail: { tab: 'needs' } }))
    void chatState?.getActiveSessions?.(true)?.catch?.(() => [])
    const ms = clampElapsedMs(payload.tappedAt)
    reportClientEvent('notify_open', {
      project: targetProjectId,
      conversation: session,
      detail: `mode=spa_needs,ms=${ms}`,
    })
    return true
  }

  // 2. Project chat target (e.g. /projects/<id>?agent=<agent>&mobile_tab=chat)
  if (parsed?.surface === 'work' && parsed.id) {
    const matchedTab = matchTabForNotification(chatTabs, {
      session,
      projectId: parsed.id,
      agent: parsed.agent,
    })
    const resolvedSessionId = matchedTab?.sessionId || session
    const eventCount = resolvedSessionId ? (chatState?.getTabEvents?.(resolvedSessionId)?.length ?? 0) : 0
    const sameProject = current?.surface === 'work' && current.id === parsed.id

    let mode = 'spa_route'
    if (matchedTab && sameProject) {
      openAgentTab(matchedTab.tabId)
      mode = 'spa_chat_hit'
      // Keep the switch instant; run an incremental cursor catch-up and active-session refresh in background.
      if (resolvedSessionId) {
        void restoreSession(resolvedSessionId, { source: 'notify_open' }).catch(() => undefined)
      }
      void chatState?.getActiveSessions?.(true)?.catch?.(() => [])
    } else {
      if (resolvedSessionId) {
        queueWorkSession({ projectId: parsed.id, sessionId: resolvedSessionId })
      }
      openAppProduct(parsed)
      if (requestedMobileTab === 'chat') {
        window.dispatchEvent(new CustomEvent('agentworks:open-mobile-tab', { detail: { tab: 'chat' } }))
      }
    }

    const ms = clampElapsedMs(payload.tappedAt)
    reportClientEvent('notify_open', {
      project: parsed.id,
      conversation: resolvedSessionId,
      detail: `mode=${mode},ms=${ms},tab=${matchedTab ? 1 : 0},ev=${eventCount}`,
    })
    return true
  }

  // 3. Any other valid in-app route or root.
  if (parsed) {
    openAppProduct(parsed)
    reportClientEvent('notify_open', {
      conversation: session,
      detail: `mode=spa_other,ms=${clampElapsedMs(payload.tappedAt)}`,
    })
    return true
  }
  if (parsed === null) {
    openAppPage('/')
    reportClientEvent('notify_open', {
      conversation: session,
      detail: `mode=spa_root,ms=${clampElapsedMs(payload.tappedAt)}`,
    })
    return true
  }
  return false
}

/**
 * Pre-warms active sessions (and an unloaded matching chat's events) when a Web Push arrives
 * while the PWA is already open in the background, so tapping the banner lands on warm data.
 */
export function prefetchNotificationTarget(opts: { session?: string }): void {
  const now = Date.now()
  const key = opts.session?.trim() || '__global__'
  if (now - (lastPrefetchAt.get(key) ?? 0) < PREFETCH_COOLDOWN_MS) return
  lastPrefetchAt.set(key, now)
  if (lastPrefetchAt.size > 100) lastPrefetchAt.clear()

  const chatState = useChatStore.getState?.()
  void chatState?.getActiveSessions?.(true)?.catch?.(() => [])

  const session = opts.session?.trim()
  if (!session || !chatState?.chatTabs) return
  const matched = Object.values(chatState.chatTabs).find(t => t.sessionId === session)
  if (!matched) return
  // restoreSession deduplicates in-flight calls and does a lightweight cursor delta when events are already loaded.
  void restoreSession(session, { source: 'notify_prefetch' }).catch(() => undefined)
}

export function resetNotifyPrefetchCooldownForTest(): void {
  lastPrefetchAt.clear()
}
