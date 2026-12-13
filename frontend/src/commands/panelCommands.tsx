import { PanelsTopLeft } from 'lucide-react'
import { create } from 'zustand'
import { useChatStore } from '../stores/useChatStore'
import { onChatIdentityInvalidate } from '../utils/chatIdentity'
import { activePluginPanels, pluginRemoved } from './defaultPlugins'
import type { PanelDefinition } from '../api/skills'
import type { CommandDefinition } from './types'

export type PanelSession = {
  command: string
  panel: PanelDefinition
  task: string
  conversation: string
  runId?: string
}

export const usePanelSessions = create<Record<string, PanelSession | undefined>>(() => ({}))
let unsubscribe: (() => void) | undefined

export function panelCommands(): CommandDefinition[] {
  return activePluginPanels().map(({ command, description, panel }) => ({
    command, description, icon: <PanelsTopLeft size={16} />, modes: ['multi-agent'], source: 'builtin',
    validate: ctx => {
      const meta = useChatStore.getState().chatTabs[ctx.activeTabId]?.metadata
      if (!meta?.agentProfileConversationKey || meta.agentProfileId !== 'work' || meta.isViewOnly || meta.agentProfileTabCanWrite === false || meta.isScheduledRun || meta.isBotRun) return 'Open your own project chat.'
      if (pluginRemoved(command, ctx.activeTabId)) return 'This plugin was removed.'
      if (usePanelSessions.getState()[ctx.activeTabId]) return 'Finish or close the current plugin first.'
      return null
    },
    execute: ctx => {
      const conversation = useChatStore.getState().chatTabs[ctx.activeTabId]?.metadata?.agentProfileConversationKey
      if (conversation && panel && !usePanelSessions.getState()[ctx.activeTabId]) {
        unsubscribe ??= onChatIdentityInvalidate(() => usePanelSessions.setState({}, true))
        usePanelSessions.setState({ [ctx.activeTabId]: { command, panel, conversation, task: ctx.beforeSlash.trim() } })
      }
    },
  }))
}
