import { useEffect } from 'react'
import { create } from 'zustand'
import { useChatStore } from '../stores/useChatStore'
import type { PluginCatalog } from '../api/skills'

type State = { catalog?: PluginCatalog; saving?: boolean; error?: string }
const empty: State = {}
const useProjects = create<Record<string, State>>(() => ({}))
const key = (workspace?: string) => workspace?.replace(/\/+$/, '') ?? ''

// Keep one in-flight load per project. A slow GET must never undo a later save.
const pending = new Map<string, Promise<void>>()
export function refreshPlugins(workspace: string, change?: { id: string; installed: boolean }) {
  const path = key(workspace)
  const current = pending.get(path)
  if (current && (!change || useProjects.getState()[path]?.saving)) return current
  const before = useProjects.getState()[path]?.catalog
  useProjects.setState({ [path]: { catalog: before, saving: !!change } })
  const request = import('../api/skills').then(({ skillsApi }) => skillsApi.defaultPlugins(path, change))
    .then(catalog => {
      if (pending.get(path) === request) useProjects.setState({ [path]: { catalog } })
    }).catch(() => {
      if (pending.get(path) === request) useProjects.setState({ [path]: {
        catalog: before, error: change ? 'Could not save. Check your project access and try again.' : 'Could not load default plugins.',
      } })
    }).finally(() => {
      if (pending.get(path) === request) pending.delete(path)
    })
  pending.set(path, request)
  return request
}

export function useDefaultPlugins(workspace?: string) {
  const path = key(workspace)
  const state = useProjects(s => s[path] ?? empty)
  useEffect(() => {
    if (!path.startsWith('Crew/')) return
    const load = () => { void refreshPlugins(path) }
    load()
    window.addEventListener('focus', load)
    return () => window.removeEventListener('focus', load)
  }, [path])
  return state
}

function projectForTab(tabId?: string | null) {
  const chat = useChatStore.getState()
  const id = tabId === undefined ? chat.activeTabId : tabId
  return key(id ? chat.chatTabs[id]?.metadata?.agentProfileWorkspace : undefined)
}

function removed(state: State | undefined, command: string) {
  return state?.catalog?.plugins.some(p => p.command === command && !p.installed) ?? false
}

export function pluginRemoved(command: string, tabId?: string | null) {
  return removed(useProjects.getState()[projectForTab(tabId)], command)
}

export function useReviewRemoved(tabId?: string | null) {
  const path = projectForTab(tabId)
  return useProjects(s => removed(s[path], 'review'))
}

export function subscribePluginCatalog(listener: () => void) {
  return useProjects.subscribe((next, prev) => {
    const path = projectForTab()
    if (prev[path]?.catalog !== next[path]?.catalog) listener()
  })
}

export function activePluginPanels() {
  return useProjects.getState()[projectForTab()]?.catalog?.plugins.filter(p =>
    p.installed && p.panel?.version === 1 && p.panel.context === 'task_project_read'
    && ['question', 'findings'].includes(p.panel.output) && p.panel.roles.length >= 1 && p.panel.roles.length <= 2,
  ) ?? []
}
