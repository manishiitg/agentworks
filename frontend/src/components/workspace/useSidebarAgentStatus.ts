import { type CrewAgentRow } from '../chat/AgentCard'
import { latestTime } from '../chat/AgentIcon'
import { useAgentMenuState, type AgentMenuState } from '../chat/agentMenuState'
import { useChatStore } from '../../stores/useChatStore'
import { chatSessionInfo, chatSessionRuntime, pickFresherRuntime } from '../../utils/chatSessionInfo'
import { hasActiveSessionWork } from '../../utils/activitySessions'
import { runtimeNeedsUserInput } from '../../utils/runtimeActivity'
import { type SessionPendingDrafts } from './SidebarWatchMarks'

/** One state resolver for both live tabs and loaded rows from other projects (local or remote). */
export function useSidebarAgentState(projectId: string, agent: CrewAgentRow): AgentMenuState {
  const sessionId = agent.sessionId
  const resolvedTabId = useChatStore(state => {
    if (state.chatTabs[agent.tabId]) return agent.tabId
    if (!sessionId) return undefined
    return Object.values(state.chatTabs).find(tab => tab.sessionId === sessionId && tab.metadata?.agentProfileProjectId === projectId)?.tabId
  })
  const localState = useAgentMenuState(
    resolvedTabId || (sessionId ? `sidebar:${projectId}:${sessionId}` : agent.tabId),
    agent.activity || undefined,
    !resolvedTabId && sessionId ? { sessionId } : undefined,
  )
  if (localState || !agent.remote) return localState
  if (agent.activity === 'waiting' || runtimeNeedsUserInput(agent.session)) return 'waiting'
  if (agent.activity === 'running' || (agent.session && hasActiveSessionWork(agent.session))) return 'running'
  return null
}

export function useSidebarAgentStatus(projectId: string, agent: CrewAgentRow, status: string, teamProvider?: string, pendingDrafts?: SessionPendingDrafts, pairJoin?: 'live' | 'joined' | 'offline' | 'hosting' | 'view') {
  const baseState = useSidebarAgentState(projectId, agent)
  const state: AgentMenuState = pendingDrafts && pendingDrafts.count > 0 ? 'waiting' : baseState
  // An idle row shows when it was last active, from the active-session list the app already holds (nothing new is read).
  const tabLastActivity = useChatStore(store => {
    const sessionId = store.chatTabs[agent.tabId]?.sessionId
    return chatSessionInfo(store, sessionId)?.last_activity
  })
  const lastActivity = tabLastActivity || agent.session?.last_activity
  // A worker's question counting down to its parent (#6139), from the same session status.
  const sessionId = useChatStore(store => store.chatTabs[agent.tabId]?.sessionId || agent.sessionId)
  const tabRuntime = useChatStore(store => chatSessionRuntime(store, sessionId))
  const effectiveRuntime = pickFresherRuntime(tabRuntime, agent.session?.runtime_state)
  const forwardAt = effectiveRuntime?.forward_at
  // Its last reply ends with a next card nobody picked yet: the row says so for any chat you can answer
  // (own chats, or a teammate chat where live pairing lets you write; hide Pick on view-only/offline rows).
  // Only a high-priority card raises Pick; the backend sets next_card_waiting for those alone, while a low card shows
  // only inside the chat (owner, 14 Dec; card source of truth #7443).
  const canPickNext = !agent.ownerId || pairJoin === 'live' || pairJoin === 'joined'
  const nextPick = canPickNext && effectiveRuntime?.next_card_waiting === true
  const shownStatus = state ? '' : status
  // After a restart no session is live yet: the saved last message keeps the time (#3406).
  const lastAt = !state && !agent.asking && !shownStatus ? latestTime(lastActivity, agent.lastMessageAt) : undefined
  // The program the chat runs now: for teammate rows prefer the live Team row over stale local tab metadata (#5962).
  const tabProvider = useChatStore(store => { const meta = store.chatTabs[agent.tabId]?.metadata; return meta?.agentProfileEngine || meta?.agentProfileChatProvider })
  const provider = teamProvider || tabProvider || agent.provider
  return { state, forwardAt, nextPick, shownStatus, lastAt, provider }
}
