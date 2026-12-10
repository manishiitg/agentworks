import { useEffect, useMemo } from 'react'
import { useQueries, useQuery, useQueryClient } from '@tanstack/react-query'
import { create } from 'zustand'
import { agentApi } from '../../services/api'
import type { AgentProfileEffectiveChatModel, PresetLLMConfig } from '../../services/api-types'
import type { ProviderConnection, ProviderManifestEntry } from '../../services/llm-config-api'
import type { AgentProfileProviderOption } from '../../utils/agentProfileCapabilities'
import { chatModelChangedEvent, useChatStore } from '../../stores/useChatStore'
import { belongsToWorkProject } from './workTabs'
import { useAuthStore } from '../../stores/useAuthStore'
import { useWorkspaceConnectionStore } from '../../stores/useWorkspaceConnectionStore'
import { captureChatIdentity, isChatIdentityCurrent } from '../../utils/chatIdentity'

export type MacProjectModelSources = {
  options: AgentProfileProviderOption[]
  accounts: ProviderConnection[]
  providerManifest: ProviderManifestEntry[]
}

export const useMacProjectModelSourcesStore = create<{
  byProject: Record<string, MacProjectModelSources>
  setForProject: (projectId: string, sources: MacProjectModelSources) => void
}>(set => ({
  byProject: {},
  setForProject: (projectId, sources) => set(state => ({ byProject: { ...state.byProject, [projectId]: sources } })),
}))

export const workChatModelsQueryKey = (profileId: string, projectId: string) => ['project-chat-models', profileId, projectId] as const

// Project only server-issued runtime metadata. No inheritance, provider or
// account choice is resolved in the browser.
export function applyWorkChatModels(profileId: string, projectId: string, models: AgentProfileEffectiveChatModel[], canOpenModels = false) {
  const store = useChatStore.getState()
  for (const tab of Object.values(store.chatTabs)) {
    const key = tab.metadata?.agentProfileConversationKey
    if (!belongsToWorkProject(tab, projectId) || tab.metadata?.agentProfileId !== profileId || !key || key.startsWith(`${projectId}:chat:agent-`) || tab.metadata?.isViewOnly) continue
    const model = models.find(item => item.conversation_key === key)
    if (!model) continue
    if (model.error) {
      // Drop the earlier guess so the chat box shows the server's "Model unavailable", not a stale model.
      store.setTabMetadata(tab.tabId, { agentProfileChatModelLabel: model.display_label, agentProfileChatModelOverride: model.own_model, agentProfileCanOpenModels: canOpenModels, agentProfileModelUnavailable: true, agentProfileEngine: undefined, agentProfileModelID: undefined, agentProfileReasoningEffort: undefined, agentProfileConnectionID: undefined })
      continue
    }
    const changed = tab.metadata?.agentProfileConnectionID !== model.connection_id || tab.metadata?.agentProfileEngine !== model.engine || tab.metadata?.agentProfileModelID !== model.model_id || tab.metadata?.agentProfileReasoningEffort !== model.reasoning_effort
    if (!changed && tab.metadata?.agentProfileChatModelOverride === model.own_model && tab.metadata?.agentProfileChatModelLabel === model.display_label && tab.metadata?.agentProfileCanOpenModels === canOpenModels) continue
    store.setTabMetadata(tab.tabId, {
      agentProfileChatModelOverride: model.own_model, agentProfileEngine: model.engine, agentProfileConnectionID: model.connection_id,
      agentProfileModelID: model.model_id, agentProfileReasoningEffort: model.reasoning_effort,
      agentProfileChatModelLabel: model.display_label, agentProfileModelUnavailable: undefined,
      agentProfileCanOpenModels: canOpenModels,
      ...(changed ? { agentProfileRuntimeDirty: Boolean(tab.sessionId) } : {}),
    })
  }
}

export function useWorkChatModels(profileId: string, projectId: string | undefined, config: PresetLLMConfig | undefined) {
  const account = useAuthStore(state => state.user?.id)
  const workspace = useWorkspaceConnectionStore(state => state.activeWorkspaceId)
  const queryClient = useQueryClient()
  // Re-read every chat's saved model when the server reports a change, so the chat box follows it at once.
  useEffect(() => {
    const refresh = () => { void queryClient.invalidateQueries({ queryKey: ['project-chat-models', profileId] }) }
    window.addEventListener(chatModelChangedEvent, refresh)
    return () => window.removeEventListener(chatModelChangedEvent, refresh)
  }, [queryClient, profileId])
  const identity = captureChatIdentity()
  const tabKeys = useChatStore(state => Object.values(state.chatTabs).filter(tab => projectId && belongsToWorkProject(tab, projectId)).map(tab => tab.tabId).sort().join('|'))
  // Online agent tabs live inside a Mac project but run on a server project (#4121 / #5435);
  // fetch each distinct online project's chat models from its server too.
  const onlineProjectsKey = useChatStore(state => {
    if (!projectId) return ''
    const seen = new Map<string, string>()
    for (const tab of Object.values(state.chatTabs)) {
      if (!belongsToWorkProject(tab, projectId)) continue
      const online = tab.metadata?.agentProfileOnlineProject
      if (online?.id && online.id !== projectId && !seen.has(online.id)) {
        seen.set(online.id, online.connection || '')
      }
    }
    return [...seen.entries()].sort((a, b) => a[0].localeCompare(b[0])).map(([id, conn]) => `${id}\0${conn}`).join('|')
  })
  const onlineProjects = useMemo(
    () => onlineProjectsKey ? onlineProjectsKey.split('|').map(item => {
      const [id, connection] = item.split('\0')
      return { id, connection: connection || undefined }
    }) : [],
    [onlineProjectsKey],
  )
  const models = useQuery({
    queryKey: [...workChatModelsQueryKey(profileId, projectId || ''), account, workspace, identity, config ?? null, tabKeys],
    queryFn: async () => {
      const data = await agentApi.getAgentProfileChatModelState(profileId, projectId!)
      if (!isChatIdentityCurrent(identity)) throw new Error('Chat account changed.')
      return data
    },
    enabled: Boolean(projectId),
    refetchOnWindowFocus: true,
  })
  const onlineModels = useQueries({
    queries: onlineProjects.map(online => ({
      queryKey: [...workChatModelsQueryKey(profileId, online.id), account, workspace, identity, online.connection ?? null, tabKeys],
      queryFn: async () => {
        const data = await agentApi.getAgentProfileChatModelState(profileId, online.id, online.connection)
        if (!isChatIdentityCurrent(identity)) throw new Error('Chat account changed.')
        return data
      },
      enabled: Boolean(projectId && online.id),
      refetchOnWindowFocus: true,
    })),
  })
  // Opening a Crew writes the Crew's model onto its main tab, sometimes after the server's per-chat
  // answer arrived; re-apply the server's answer whenever a tab's model changes so the chat box matches Models.
  const tabModels = useChatStore(state => Object.values(state.chatTabs).filter(tab => projectId && belongsToWorkProject(tab, projectId))
    .map(tab => `${tab.tabId}=${tab.metadata?.agentProfileEngine}/${tab.metadata?.agentProfileModelID}/${tab.metadata?.agentProfileReasoningEffort}/${tab.metadata?.agentProfileConnectionID}`).sort().join('|'))
  useEffect(() => {
    if (projectId && models.data && isChatIdentityCurrent(identity)) {
      if (models.data.mac_models) {
        useMacProjectModelSourcesStore.getState().setForProject(projectId, {
          options: Array.isArray(models.data.mac_models.options) ? models.data.mac_models.options as AgentProfileProviderOption[] : [],
          accounts: Array.isArray(models.data.mac_models.accounts) ? models.data.mac_models.accounts as ProviderConnection[] : [],
          providerManifest: Array.isArray(models.data.mac_models.provider_manifest) ? models.data.mac_models.provider_manifest as ProviderManifestEntry[] : [],
        })
      }
      applyWorkChatModels(profileId, projectId, models.data.effective_chat_models, models.data.can_open_models)
    }
  }, [profileId, projectId, models.data, tabKeys, tabModels, identity])
  const onlineModelsStamp = onlineModels.map(q => q.dataUpdatedAt).join('|')
  useEffect(() => {
    if (!isChatIdentityCurrent(identity)) return
    onlineProjects.forEach((online, index) => {
      const data = onlineModels[index]?.data
      if (data) applyWorkChatModels(profileId, online.id, data.effective_chat_models, data.can_open_models)
    })
  }, [profileId, onlineProjectsKey, onlineModelsStamp, tabKeys, tabModels, identity])
}
