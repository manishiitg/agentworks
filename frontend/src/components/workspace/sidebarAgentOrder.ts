import { useEffect, useSyncExternalStore } from 'react'
import { create } from 'zustand'
import { agentApi } from '../../services/api'
import { liveFeed } from '../../services/liveFeed'
import { useAuthStore } from '../../stores/useAuthStore'
import { useWorkspaceConnectionStore } from '../../stores/useWorkspaceConnectionStore'

const changed = 'agentworks-sidebar-agent-order'
function subscribe(update: () => void) {
  window.addEventListener(changed, update)
  window.addEventListener('storage', update)
  return () => {
    window.removeEventListener(changed, update)
    window.removeEventListener('storage', update)
  }
}

const useSidebarAgentOrderStore = create<{
  byKey: Record<string, string[]>
  setForKey: (storageKey: string, order: string[]) => void
}>(set => ({
  byKey: {},
  setForKey: (storageKey, order) => set(state => ({ byKey: { ...state.byKey, [storageKey]: order } })),
}))

const migratedLocalKeys = new Set<string>()

function readLocalOrder(key: string): string[] {
  if (!key) return []
  try {
    const raw = localStorage.getItem(key) ?? ''
    const value: unknown = JSON.parse(raw || '[]')
    if (Array.isArray(value)) return value.filter((item): item is string => typeof item === 'string')
  } catch { /* A broken preference does not prevent showing the list. */ }
  return []
}

function writeLocalOrder(key: string, next: string[]): boolean {
  if (!key) return false
  try {
    localStorage.setItem(key, JSON.stringify(next))
    window.dispatchEvent(new Event(changed))
    return true
  } catch { return false }
}

export function useSidebarAgentOrder(projectId?: string) {
  const person = useAuthStore(state => state.user?.id)
  const server = useWorkspaceConnectionStore(state => state.activeWorkspaceId)
  const key = projectId && person ? 'agentworks.sidebar.agent-order:' + JSON.stringify([server ?? 'local', person, projectId]) : ''
  const raw = useSyncExternalStore(subscribe, () => {
    try { return key ? localStorage.getItem(key) ?? '' : '' } catch { return '' }
  }, () => '')
  const synced = useSidebarAgentOrderStore(state => (key ? state.byKey[key] : undefined))

  useEffect(() => {
    if (!projectId || !key || typeof agentApi?.sidebarAgentOrder !== 'function') return
    let cancelled = false
    const load = () => {
      void agentApi.sidebarAgentOrder(projectId).then(remote => {
        if (cancelled) return
        if (remote.length > 0) {
          useSidebarAgentOrderStore.getState().setForKey(key, remote)
          writeLocalOrder(key, remote)
          return
        }
        // One-time migration: push an existing Mac/browser localStorage order to the backend so mobile sees it immediately (#6517).
        if (!migratedLocalKeys.has(key) && typeof agentApi?.saveSidebarAgentOrder === 'function') {
          const local = readLocalOrder(key)
          if (local.length > 0) {
            void agentApi.saveSidebarAgentOrder(projectId, local).then(() => {
              migratedLocalKeys.add(key)
            }).catch(() => undefined)
          }
        }
      }).catch(() => undefined)
    }
    load()
    window.addEventListener('focus', load)
    const unlive = typeof liveFeed?.subscribe === 'function'
      ? liveFeed.subscribe(['agent_groups'], null, load, projectId)
      : () => {}
    return () => {
      cancelled = true
      window.removeEventListener('focus', load)
      unlive()
    }
  }, [projectId, key])

  let localOrder: string[] = []
  try {
    const value: unknown = JSON.parse(raw || '[]')
    if (Array.isArray(value)) localOrder = value.filter((item): item is string => typeof item === 'string')
  } catch { /* A broken preference does not prevent showing the list. */ }
  const order = synced && synced.length > 0 ? synced : localOrder

  const save = (next: string[]) => {
    if (!key) return false
    useSidebarAgentOrderStore.getState().setForKey(key, next)
    const ok = writeLocalOrder(key, next)
    if (projectId && typeof agentApi?.saveSidebarAgentOrder === 'function') {
      void agentApi.saveSidebarAgentOrder(projectId, next).catch(() => undefined)
    }
    return ok
  }
  return { order, save }
}

/** Currently absent rows don't render; their slots stay saved for the next roster. */
export function sidebarRowsInOrder<T>(rows: { id: string; value: T }[], order: string[]) {
  const byId = new Map(rows.map(row => [row.id, row]))
  const ordered = order.flatMap(id => {
    const row = byId.get(id)
    byId.delete(id)
    return row ? [row] : []
  })
  return [...ordered, ...byId.values()]
}

export function moveSidebarRow(order: string[], visible: string[], id: string, before: string | null) {
  if (before === id || !visible.includes(id) || (before !== null && !visible.includes(before))) return order
  const next = visible.filter(key => key !== id)
  next.splice(before === null ? next.length : next.indexOf(before), 0, id)
  const shown = new Set(visible)
  const saved = [...new Set(order)].map(key => shown.has(key) ? next.shift()! : key)
  return [...saved, ...next]
}

export const sidebarGroupId = (name: string) => `group:${name}`
export const sidebarAgentId = (key: string) => `agent:${key}`
