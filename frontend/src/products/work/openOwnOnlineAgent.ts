import type { OrgSharedBot } from '../../api/orgAgents'
import { useChatStore } from '../../stores/useChatStore'
import { openAppProduct } from '../../utils/appNavigation'
import { openAgentTab } from '../../utils/openAgentTab'
import { openProjectInPlace } from '../../utils/openProjectInPlace'

/** The person's own agent in an online project the Team uses (#4121): its real chat tab, which this Mac project keeps
 * but no longer lists in the left menu (owner, 9 Dec). Matched by its chat key in that project, then by name. */
export function findOwnOnlineAgentTab(onlineProject: string, chatKey?: string, name?: string) {
  const pid = onlineProject.replace(/^project:/, '')
  const tabs = Object.values(useChatStore.getState().chatTabs || {}).filter(tab =>
    tab.metadata?.agentProfileOnlineProject?.id === pid && tab.metadata?.agentProfileTabCanWrite !== false)
  return (chatKey ? tabs.find(tab => tab.metadata?.agentProfileConversationKey === chatKey) : undefined)
    || (name ? tabs.find(tab => tab.name === name) : undefined)
}

/** Opens the person's own online agent's chat here (history, chat box, "Runs in … on the server"); false when this Mac
 * project has no tab for it yet, so the caller can open the online project instead. */
export function openOwnOnlineAgent(onlineProject: string, chatKey?: string, name?: string): boolean {
  const tab = findOwnOnlineAgentTab(onlineProject, chatKey, name)
  console.info('[TEAM_AGENT_CLICK]', { online_project: onlineProject.replace(/^project:/, ''), agent: chatKey || name, outcome: tab ? 'own_online_chat_opened' : 'own_online_tab_missing' })
  if (!tab) return false
  openAgentTab(tab.tabId)
  return true
}

/** A listed online agent that is the person's own opens as its normal chat (history, model, files), never the Ask
 * screen made for someone else's agent (#9057). False when it is not theirs. */
export function openListedOwnAgent(bot: OrgSharedBot): boolean {
  if (!bot.mine) return false
  if (openOwnOnlineAgent(bot.project_id, bot.chat_key)) return true
  const prefix = `${bot.project_id}:chat:`
  const route = { surface: 'work' as const, id: bot.project_id, agent: bot.chat_key.startsWith(prefix) ? bot.chat_key.slice(prefix.length) : undefined }
  if (bot.connection_id) openProjectInPlace(bot.connection_id, route, 'online_agents')
  else openAppProduct(route)
  return true
}
