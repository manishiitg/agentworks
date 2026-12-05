import { useRef } from 'react'
import { useChatStore, type ChatTab } from '../stores/useChatStore'

function sameChatTabsIgnoringConfig(a: Record<string, ChatTab>, b: Record<string, ChatTab>): boolean {
  if (a === b) return true
  const keysA = Object.keys(a)
  const keysB = Object.keys(b)
  if (keysA.length !== keysB.length) return false
  for (const key of keysA) {
    const tabA = a[key]
    const tabB = b[key]
    if (!tabB) return false
    if (tabA === tabB) continue
    if (
      tabA.sessionId !== tabB.sessionId ||
      tabA.name !== tabB.name ||
      tabA.isStreaming !== tabB.isStreaming ||
      tabA.isCompleted !== tabB.isCompleted ||
      tabA.hasRunningBgAgents !== tabB.hasRunningBgAgents ||
      tabA.hasUnreadCompletion !== tabB.hasUnreadCompletion ||
      tabA.lastStreamingStartedAt !== tabB.lastStreamingStartedAt ||
      tabA.lastAccessedAt !== tabB.lastAccessedAt ||
      tabA.metadata !== tabB.metadata
    ) {
      return false
    }
  }
  return true
}

/**
 * Subscribes to chatTabs while ignoring config-only updates (such as per-keystroke
 * draft inputText / composerRevision mutations), preventing unrelated chrome and
 * monitors from re-rendering while the user types in the composer.
 */
export function useChatTabsWithoutDrafts(): Record<string, ChatTab> {
  const prevRef = useRef<Record<string, ChatTab> | null>(null)
  return useChatStore((state) => {
    if (prevRef.current && sameChatTabsIgnoringConfig(prevRef.current, state.chatTabs)) {
      return prevRef.current
    }
    prevRef.current = state.chatTabs
    return state.chatTabs
  })
}
