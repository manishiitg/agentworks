import { agentApi } from '../../services/api'
import { useAuthStore } from '../../stores/useAuthStore'
import { useChatStore, type ChatTab } from '../../stores/useChatStore'
import { activateTab } from '../../utils/activateTab'
import { openAgentTab } from '../../utils/openAgentTab'
import { randomUUID } from '../../utils/randomUUID'
import { sendWorkspacePaneMessageToChat } from '../../utils/workspacePaneChat'
import { workSideChatKey } from './workTabs'

const TEAM_SETUP_CHAT_NAME = 'Team setup'

function pickProjectTemplateTab(projectId: string, activeTabId: string | null): ChatTab | undefined {
  const viewer = useAuthStore.getState().user?.id
  const own = Object.values(useChatStore.getState().chatTabs).filter(tab => {
    const meta = tab.metadata
    return meta?.agentProfileProjectId === projectId
      && !meta?.isViewOnly
      && meta?.agentProfileTabCanWrite !== false
      && meta?.agentProfileBuilder !== true
      && !meta?.isScheduledRun
      && !meta?.isBotRun
      && !meta?.isExecutionRun
      && (!viewer || !meta?.agentProfileTabOwnerID || meta.agentProfileTabOwnerID === viewer)
  })
  // Prefer the project's default tab or another non-active tab so we never inherit an imported chat's overrides.
  return own.find(tab => tab.metadata?.agentProfileIsDefaultAgent)
    || own.find(tab => tab.tabId !== activeTabId)
    || own[0]
}

/**
 * Opens a brand-new dedicated Team setup chat in this project and sends the Team setup prompt there (#7309).
 * Never reuses the active or last imported work chat, preserving the existing conversation untouched.
 */
export async function openTeamSetupChat(
  projectId: string,
  prompt: string,
  reason = 'team_setup_ask',
): Promise<{ tabId: string; sessionId: string; conversationKey: string } | null> {
  const cleanPrompt = prompt.trim()
  if (!projectId || !cleanPrompt) {
    console.info('[TEAM_SETUP_ROUTE]', {
      event: 'fresh_chat_refused',
      project: projectId || '',
      reason: !projectId ? 'missing_project' : 'empty_prompt',
    })
    return null
  }

  const store = useChatStore.getState()
  const previousTabId = store.activeTabId || ''
  const template = pickProjectTemplateTab(projectId, store.activeTabId)
  const templateMeta = template?.metadata
  const templateConfig = template ? store.getTabConfig(template.tabId) : undefined
  const profileId = templateMeta?.agentProfileId || 'work'
  const conversationKey = workSideChatKey(projectId, randomUUID().slice(0, 8))

  try {
    // Pass an explicit name and no trigger/opened_from so the server always allocates a fresh conversation.
    const conversation = await agentApi.resolveAgentProfileConversation(profileId, {
      conversation_key: conversationKey,
      name: TEAM_SETUP_CHAT_NAME,
    })
    const chatStore = useChatStore.getState()
    const tabId = await chatStore.createChatTab(TEAM_SETUP_CHAT_NAME, {
      mode: 'multi-agent',
      agentProfileId: profileId,
      agentProfileProjectId: projectId,
      ...(templateMeta?.agentProfileWorkspace ? { agentProfileWorkspace: templateMeta.agentProfileWorkspace } : {}),
      ...(templateMeta?.agentProfileFilesPath ? { agentProfileFilesPath: templateMeta.agentProfileFilesPath } : {}),
      ...(templateMeta?.agentProfileProjectTitle ? { agentProfileProjectTitle: templateMeta.agentProfileProjectTitle } : {}),
      agentProfileChatContract: 'profile-v1',
      agentProfileIsDefaultAgent: false,
      agentProfileBuilder: false,
      agentProfileChatLocation: conversation.chat_location,
      agentProfileTabOwnerID: conversation.tab_owner_id,
      agentProfileTabOwnerName: conversation.tab_owner_name,
      agentProfileTabCanWrite: conversation.can_write,
      agentProfileConversationKey: conversation.conversation_key,
      agentProfileConversationId: conversation.conversation_id,
      agentProfileMCPSelectionInitialized: true,
    }, conversation.session_id)
    chatStore.renameTab(tabId, TEAM_SETUP_CHAT_NAME)
    if (templateConfig && (templateConfig.selectedServers?.length || templateConfig.selectedSkills?.length)) {
      chatStore.setTabConfig(tabId, {
        ...(templateConfig.selectedServers?.length ? { selectedServers: templateConfig.selectedServers } : {}),
        ...(templateConfig.selectedSkills?.length ? { selectedSkills: templateConfig.selectedSkills } : {}),
      })
    }
    openAgentTab(tabId)
    activateTab(tabId)
    console.info('[TEAM_SETUP_ROUTE]', {
      event: 'fresh_chat_opened',
      project: projectId,
      reason,
      previous_tab: previousTabId,
      tab: tabId,
      conversation: conversation.conversation_key,
      session: conversation.session_id,
    })
    void sendWorkspacePaneMessageToChat({ tabId, message: cleanPrompt }).catch(() => {
      console.info('[TEAM_SETUP_ROUTE]', {
        event: 'fresh_chat_send_failed',
        project: projectId,
        reason,
        previous_tab: previousTabId,
        tab: tabId,
      })
    })
    if (typeof window !== 'undefined') window.dispatchEvent(new Event('agentworks:reveal-chat'))
    return { tabId, sessionId: conversation.session_id, conversationKey: conversation.conversation_key }
  } catch {
    console.info('[TEAM_SETUP_ROUTE]', {
      event: 'fresh_chat_failed',
      project: projectId,
      reason,
      previous_tab: previousTabId,
    })
    return null
  }
}
