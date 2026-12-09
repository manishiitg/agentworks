import { useChatStore } from '../../stores/useChatStore'
import { useCrewAgentsStore } from '../../components/chat/AgentCard'
import { openAgentTab } from '../../utils/openAgentTab'
import { queueTeammateAgent } from './queuedTeammateAgent'
export { queueTeammateAgent } from './queuedTeammateAgent'

/** Find an existing observed teammate tab, matching either the direct project key or a Mac-paired :team: suffix. */
export function findTeammateAgentTab(projectId: string | undefined, key: string, owner?: string) {
  return Object.values(useChatStore.getState()?.chatTabs || {}).find(item =>
    item.metadata?.agentProfileTabCanWrite === false && (!owner || item.metadata.agentProfileTabOwnerID === owner)
    && (((!projectId || item.metadata.agentProfileProjectId === projectId) && item.metadata.agentProfileConversationKey === key)
      || item.metadata.agentProfileConversationKey?.endsWith(`:team:${key}`)))
}

/** Reuse the existing observed teammate tab, never a maker's writable tab or their own agent's draft. */
export function openTeammateAgent(projectId: string, key: string, owner?: string) {
  const tab = findTeammateAgentTab(projectId, key, owner)
  if (tab) { openAgentTab(tab.tabId); return }
  const agents = useCrewAgentsStore.getState()
  const closed = agents.projectId === projectId && agents.closed.find(agent => agent.key === key)
  if (closed) { void closed.open(); return }
  // Kept as well as announced: right after a page loads the strip may not be listening yet (#6795).
  queueTeammateAgent({ projectId, key, owner })
  window.dispatchEvent(new CustomEvent('agentworks:open-team-agent', { detail: { projectId, key, owner } }))
}
