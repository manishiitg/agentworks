import axios from 'axios'
import { useCallback, useEffect, useState } from 'react'
import { useChatStore } from '../stores/useChatStore'
import { hydrateTabEvents } from '../utils/sessionRestore'

const TRANSIENT_RETRY_DELAY_MS = 1500
const TRANSIENT_HTTP_STATUSES = new Set([408, 429, 502, 503, 504])
const FAILURE_MESSAGE = 'Could not load this conversation. Try again.'

type FailureState = {
  key: string
  message: string
  hadHistory: boolean
  eventCount: number
  lastEventIndex: number
  lastEventId: string | undefined
}

function isCancelledOrIdentityError(error: unknown): boolean {
  if (axios.isCancel(error)) return true
  if (error instanceof Error) {
    if (error.name === 'AbortError' || error.name === 'CanceledError') return true
    if (error.message === 'Chat account changed; operation cancelled') return true
  }
  if (error && typeof error === 'object' && 'code' in error && (error as { code?: unknown }).code === 'ERR_CANCELED') {
    return true
  }
  return false
}

export function isTransientHydrationError(error: unknown): boolean {
  if (isCancelledOrIdentityError(error)) return false
  if (axios.isAxiosError(error)) {
    const status = error.response?.status
    if (typeof status === 'number') return TRANSIENT_HTTP_STATUSES.has(status)
    return true
  }
  if (error && typeof error === 'object') {
    const status = (error as { response?: { status?: unknown }; status?: unknown }).response?.status
      ?? (error as { status?: unknown }).status
    if (typeof status === 'number') return TRANSIENT_HTTP_STATUSES.has(status)
    const code = (error as { code?: unknown }).code
    if (code === 'ECONNABORTED' || code === 'ERR_NETWORK' || code === 'ETIMEDOUT') return true
  }
  return error instanceof TypeError
}

function isProvisionalUserEvent(id: string | undefined): boolean {
  return Boolean(id && id.startsWith('user-message-'))
}

// Terminal sends bypass the composer. Refresh the durable transcript whenever
// chat becomes visible, including repeated visits to the same conversation.
export function useFormattedTranscriptHydration(
  sessionId: string | null | undefined,
  formatted: boolean,
  workspacePath: string | undefined,
  enabled: boolean,
) {
  const key = JSON.stringify([sessionId, workspacePath])
  const [failure, setFailure] = useState<FailureState | null>(null)
  const [attempt, setAttempt] = useState(0)
  const retry = useCallback(() => { setFailure(null); setAttempt(value => value + 1) }, [])

  useEffect(() => {
    if (!enabled || !formatted || !sessionId) return
    let cancelled = false
    let retryTimer: ReturnType<typeof setTimeout> | null = null
    setFailure(null)

    const run = (retried: boolean) => {
      // Match initial restore's per-tab projection. A full 100-event tool
      // window must not replace the initial compact 40-message history.
      void hydrateTabEvents(sessionId, {
        workspacePath,
        fallbackToChatHistory: true,
        preferChatHistory: true,
        includeUiEvents: true,
      }).then(() => {
        if (!cancelled) setFailure(null)
      }).catch(error => {
        if (cancelled || isCancelledOrIdentityError(error)) return
        if (!retried && isTransientHydrationError(error)) {
          console.info('[SessionRestore] Formatted transcript hydration transient failure; retrying once:', error)
          retryTimer = setTimeout(() => {
            retryTimer = null
            if (!cancelled) run(true)
          }, TRANSIENT_RETRY_DELAY_MS)
          return
        }
        const state = useChatStore.getState()
        const events = state.tabEvents[sessionId] || []
        const lastEventIndex = state.tabEventIndices[sessionId] ?? -1
        const lastEventId = events.length > 0 ? events[events.length - 1]?.id : undefined
        const hadHistory = events.length > 0 || Boolean(state.tabHistoryLoaded[sessionId])
        setFailure({ key, message: FAILURE_MESSAGE, hadHistory, eventCount: events.length, lastEventIndex, lastEventId })
        console.error('[SessionRestore] Formatted transcript hydration failed:', error)
      })
    }

    run(false)
    return () => {
      cancelled = true
      if (retryTimer !== null) clearTimeout(retryTimer)
    }
  }, [enabled, formatted, sessionId, workspacePath, key, attempt])

  const activeFailure = enabled && formatted && failure?.key === key ? failure : null

  useEffect(() => {
    if (!activeFailure || !sessionId) return
    const checkRecovery = (state: ReturnType<typeof useChatStore.getState>) => {
      const loaded = Boolean(state.tabHistoryLoaded[sessionId])
      const events = state.tabEvents[sessionId] || []
      const lastEventIndex = state.tabEventIndices[sessionId] ?? -1
      const tailId = events.length > 0 ? events[events.length - 1]?.id : undefined
      const cursorAdvanced = lastEventIndex > activeFailure.lastEventIndex
      const durableEventArrived = !isProvisionalUserEvent(tailId) && (
        events.length > activeFailure.eventCount ||
        (Boolean(tailId) && tailId !== activeFailure.lastEventId)
      )
      if (!activeFailure.hadHistory && loaded) {
        setFailure(current => (current?.key === activeFailure.key ? null : current))
        return
      }
      if (!cursorAdvanced && !durableEventArrived) return
      if (activeFailure.hadHistory) {
        setFailure(current => (current?.key === activeFailure.key ? null : current))
      } else {
        retry()
      }
    }
    checkRecovery(useChatStore.getState())
    const unsubscribe = useChatStore.subscribe(checkRecovery)
    const onOnline = () => retry()
    window.addEventListener('online', onOnline)
    return () => {
      unsubscribe()
      window.removeEventListener('online', onOnline)
    }
  }, [activeFailure, sessionId, retry])

  return { error: activeFailure?.message, retry }
}
