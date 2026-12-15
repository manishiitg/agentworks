import { useEffect, useRef, useState } from 'react'
import { useChatStore, type ChatTab } from '../../stores/useChatStore'
import { chatSessionInfo } from '../../utils/chatSessionInfo'
import { chatRuntimeActivity } from '../../utils/chatRuntimeActivity'
import { runtimeNeedsUserInput, runtimeTurnFailedUnseen } from '../../utils/runtimeActivity'
import { recordTabMarkTelemetry } from '../../utils/chatDeliveryTelemetry'

export type AgentMenuState = 'waiting' | 'running' | 'awaiting' | 'failed' | 'done' | null

/** The state in words, for the left menu's rows and the agent card's Now row. */
export const AGENT_STATE_WORD = { waiting: 'Needs you', running: 'Working', awaiting: 'Waiting on parent', failed: 'Stopped with an error', done: 'Finished' } as const

/** One chat tab's status, the single source for its tab pill, its left-menu row, its icon in the collapsed rail
 * (owner, 4 Nov: "the dots and loading we had before are important"): needs you, working, failed
 * (until opened), a reply not read yet, or nothing. workspaceActivity, when given (a Crew's Main), decides needs-you
 * and working for the whole Crew. given is the caller's own copy of the tab, read when the store does not hold it.
 * Working holds 1.2 s after it ends so a quick tool turn does not flicker. */
export function useAgentMenuState(tabId: string, workspaceActivity?: 'running' | 'waiting' | null, given?: Partial<Omit<ChatTab, 'sessionId'>> & { sessionId?: string | null }): AgentMenuState {
  const isActive = useChatStore(state => state.activeTabId === tabId)
  // The same signal as the activity monitor and the chat's own footer.
  const needsInput = useChatStore(state => {
    const sessionId = (state.chatTabs[tabId] ?? given)?.sessionId
    return !!sessionId && runtimeNeedsUserInput(chatSessionInfo(state, sessionId))
  })
  // Red only until the person opens the chat (the same last-opened time that clears the reply dot).
  const failed = useChatStore(state => {
    const tab = state.chatTabs[tabId] ?? given
    return !isActive && !!tab?.sessionId && runtimeTurnFailedUnseen(chatSessionInfo(state, tab.sessionId), tab.lastAccessedAt)
  })
  // The same server-status projection as the chat header and Stop button.
  // Transcript/generation events do not decide whether this mark stays on.
  const runningReason = useChatStore(state => {
    const stored = state.chatTabs[tabId] ?? given
    if (!stored) return null
    const session = chatSessionInfo(state, stored.sessionId)
    const activity = chatRuntimeActivity({
      isStreaming: stored.isStreaming,
      hasRunningBgAgents: stored.hasRunningBgAgents,
      isCompleted: stored.isCompleted,
    }, session)
    if (activity.state !== 'running') return null
    const where = state.chatTabs[tabId] ? '' : 'not_in_store:'
    if (stored.isStreaming) return `${where}tab_streaming_flag`
    if (stored.hasRunningBgAgents) return `${where}tab_background_flag`
    return `${where}server:${activity.label}`
  })
  const running = runningReason !== null
  const sessionId = useChatStore(state => (state.chatTabs[tabId] ?? given)?.sessionId) || ''
  useEffect(() => {
    if (!runningReason || workspaceActivity !== undefined) return
    recordTabMarkTelemetry(sessionId, tabId, 'on', runningReason)
    const timer = setTimeout(() => recordTabMarkTelemetry(sessionId, tabId, 'still_on', runningReason), 60_000)
    return () => clearTimeout(timer)
  }, [runningReason, sessionId, tabId, workspaceActivity])
  const done = useChatStore(state => !isActive && !!(state.chatTabs[tabId] ?? given)?.hasUnreadCompletion)
  // A worker chat whose question went to its parent chat waits on that chat, not the person (server: awaiting_from).
  const awaiting = useChatStore(state => {
    const sessionId = (state.chatTabs[tabId] ?? given)?.sessionId
    return !!sessionId && !!chatSessionInfo(state, sessionId)?.runtime_state?.awaiting_from
  })
  const waiting = workspaceActivity === undefined ? needsInput : needsInput || workspaceActivity === 'waiting'
  const working = workspaceActivity === undefined ? running : workspaceActivity === 'running'
  const raw: AgentMenuState = waiting ? 'waiting' : working ? 'running' : awaiting ? 'awaiting' : failed ? 'failed' : done ? 'done' : null
  const [state, setState] = useState(raw)
  useEffect(() => {
    if (raw === state) return
    if (state === 'running' && raw !== 'waiting') {
      const timer = setTimeout(() => setState(raw), 1200)
      return () => clearTimeout(timer)
    }
    setState(raw)
  }, [raw, state])
  // The left-menu mark itself was blind in the logs (only Working was recorded): log each shown change.
  const shown = useRef<AgentMenuState>(null)
  useEffect(() => {
    const before = shown.current
    shown.current = state
    if (workspaceActivity !== undefined || state === 'running' || state === before) return
    recordTabMarkTelemetry(sessionId, tabId, 'on', `shown:${state ?? 'none'}:was_${before ?? 'none'}`)
  }, [state, sessionId, tabId, workspaceActivity])
  return state
}
