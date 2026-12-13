import { useRef } from 'react'
import { useChatStore, type ChatTab } from '../stores/useChatStore'

function sameTabDisplayState(tabA: ChatTab, tabB: ChatTab, ignoreLastAccessedAt = false): boolean {
  if (tabA === tabB) return true
  return (
    tabA.sessionId === tabB.sessionId &&
    tabA.name === tabB.name &&
    tabA.isStreaming === tabB.isStreaming &&
    tabA.isCompleted === tabB.isCompleted &&
    tabA.hasRunningBgAgents === tabB.hasRunningBgAgents &&
    tabA.hasUnreadCompletion === tabB.hasUnreadCompletion &&
    tabA.lastStreamingStartedAt === tabB.lastStreamingStartedAt &&
    (ignoreLastAccessedAt || tabA.lastAccessedAt === tabB.lastAccessedAt) &&
    tabA.metadata === tabB.metadata
  )
}

function sameChatTabsIgnoringConfig(a: Record<string, ChatTab>, b: Record<string, ChatTab>): boolean {
  if (a === b) return true
  const keysA = Object.keys(a)
  const keysB = Object.keys(b)
  if (keysA.length !== keysB.length) return false
  for (const key of keysA) {
    const tabA = a[key]
    const tabB = b[key]
    if (!tabB) return false
    if (!sameTabDisplayState(tabA, tabB)) return false
  }
  return true
}

export function sameFilteredChatTabsIgnoringConfig(
  a: Record<string, ChatTab>,
  b: Record<string, ChatTab>,
  includeTab: (tab: ChatTab, tabId: string) => boolean,
  ignoreLastAccessedAt = false,
): boolean {
  if (a === b) return true
  let matchedInA = 0
  for (const key of Object.keys(a)) {
    const tabA = a[key]
    if (!includeTab(tabA, key)) continue
    matchedInA++
    const tabB = b[key]
    if (!tabB || !includeTab(tabB, key)) return false
    if (!sameTabDisplayState(tabA, tabB, ignoreLastAccessedAt)) return false
  }
  let matchedInB = 0
  for (const key of Object.keys(b)) {
    if (includeTab(b[key], key)) matchedInB++
  }
  return matchedInA === matchedInB
}

/**
 * Subscribes to chatTabs while ignoring config-only updates (such as per-keystroke
 * draft inputText / composerRevision mutations), preventing unrelated chrome and
 * monitors from re-rendering while the user types in the composer.
 */
export function useChatTabsWithoutDrafts(): Record<string, ChatTab> {
  const prevRef = useRef<Record<string, ChatTab> | null>(null)
  const prevRawRef = useRef<Record<string, ChatTab> | null>(null)
  return useChatStore((state) => {
    if (prevRawRef.current === state.chatTabs && prevRef.current) {
      return prevRef.current
    }
    prevRawRef.current = state.chatTabs
    if (prevRef.current && sameChatTabsIgnoringConfig(prevRef.current, state.chatTabs)) {
      return prevRef.current
    }
    prevRef.current = state.chatTabs
    return state.chatTabs
  })
}

/**
 * Subscribes only to the subset of chatTabs matched by `includeTab`, ignoring
 * draft/config churn and tabs belonging to other projects (#7609).
 */
export function useFilteredChatTabsWithoutDrafts(
  includeTab: (tab: ChatTab, tabId: string) => boolean,
  options?: { ignoreLastAccessedAt?: boolean },
): Record<string, ChatTab> {
  const ignoreLastAccessedAt = options?.ignoreLastAccessedAt === true
  const prevRef = useRef<Record<string, ChatTab> | null>(null)
  const prevRawRef = useRef<Record<string, ChatTab> | null>(null)
  const prevIncludeRef = useRef(includeTab)
  return useChatStore((state) => {
    if (
      prevIncludeRef.current === includeTab &&
      prevRawRef.current === state.chatTabs &&
      prevRef.current
    ) {
      return prevRef.current
    }
    prevRawRef.current = state.chatTabs
    if (
      prevIncludeRef.current === includeTab &&
      prevRef.current &&
      sameFilteredChatTabsIgnoringConfig(prevRef.current, state.chatTabs, includeTab, ignoreLastAccessedAt)
    ) {
      return prevRef.current
    }
    prevIncludeRef.current = includeTab
    prevRef.current = state.chatTabs
    return state.chatTabs
  })
}
