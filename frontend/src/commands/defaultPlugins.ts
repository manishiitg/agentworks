import { useEffect } from 'react'
import { create } from 'zustand'
import { useChatStore } from '../stores/useChatStore'
import { cancelWakeRefresh, scheduleWakeRefresh } from '../utils/wakeStagger'
import type { PluginCatalog } from '../api/skills'

type State = { catalog?: PluginCatalog; saving?: boolean; error?: string }
const empty: State = {}
const useProjects = create<Record<string, State>>(() => ({}))
const key = (workspace?: string) => workspace?.replace(/\/+$/, '') ?? ''

function samePluginCatalog(a?: PluginCatalog, b?: PluginCatalog): boolean {
  if (a === b) return true
  if (!a || !b || a.plugins.length !== b.plugins.length) return false
  for (let i = 0; i < a.plugins.length; i++) {
    const left = a.plugins[i]
    const right = b.plugins[i]
    if (left.id !== right.id || left.command !== right.command || left.installed !== right.installed) return false
  }
  return true
}

// Keep one in-flight load per project. A slow GET must never undo a later save.
const pending = new Map<string, Promise<void>>()
export function refreshPlugins(workspace: string, change?: { id: string; installed: boolean }) {
  const path = key(workspace)
  const current = pending.get(path)
  if (current && (!change || useProjects.getState()[path]?.saving)) return current
  const prevState = useProjects.getState()[path]
  const before = prevState?.catalog
  // Only mark saving in Zustand when actually mutating (or clearing a stale error/saving flag)
  // so routine focus GETs do not force ChatInput to re-render before the fetch returns (#8306).
  if (change || prevState?.saving || prevState?.error) {
    useProjects.setState({ [path]: { catalog: before, saving: !!change } })
  }
  const request = import('../api/skills').then(({ skillsApi }) => skillsApi.defaultPlugins(path, change))
    .then(catalog => {
      if (pending.get(path) !== request) return
      const latest = useProjects.getState()[path]
      if (!latest?.saving && !latest?.error && samePluginCatalog(latest?.catalog, catalog)) return
      useProjects.setState({ [path]: { catalog } })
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
    const wakeKey = `default-plugins:${path}`
    const onFocus = () => { scheduleWakeRefresh(wakeKey, load, 280) }
    load()
    window.addEventListener('focus', onFocus)
    return () => {
      cancelWakeRefresh(wakeKey)
      window.removeEventListener('focus', onFocus)
    }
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
