import { useEffect, useState } from 'react'
import { getWorkspaceScopedStorageKey } from '../../stores/useWorkspaceConnectionStore'
import type { TeamTabView, TeamTarget } from './teamApi'

export type Change = { id: string; name: string; at: number; since: number; agents: string[] }
const changed = 'team-catch-up-seen'
function read(key: string) {
  try { return Number(localStorage.getItem(key)) || 0 } catch { return 0 }
}

// Only metadata from the viewer-specific server projection. Never copy last_message into the digest UI or prompt.
export function changedPeople(view: TeamTabView, viewer: string, since: (id: string) => number) {
  const people = new Map<string, Change>()
  for (const row of view.reachable || []) {
    const id = row.person_id
    if (!id || id === viewer || !row.agent_id || !row.chat_readable || row.chat_share === 'private') continue
    const at = Date.parse(row.last_message_at || '')
    const prior = since(id)
    if (!(at > prior)) continue
    const person = people.get(id) || { id, name: row.person || view.people.find(p => p.user_id === id)?.name || 'Teammate', at, since: prior, agents: [] as string[] }
    person.at = Math.max(at, person.at)
    if (!person.agents.includes(row.agent_id)) person.agents.push(row.agent_id)
    people.set(id, person)
  }
  return [...people.values()].sort((a, b) => b.at - a.at)
}

export function useCatchUpActivity(view?: TeamTabView, target?: TeamTarget) {
  const viewer = view?.people.find(person => person.you)?.user_id
  const key = viewer && target
    ? getWorkspaceScopedStorageKey('team-caught-up:' + JSON.stringify([target.connection, target.sshConnection, target.project, viewer]))
    : undefined
  const [memory, update] = useState<Record<string, number>>({})
  useEffect(() => {
    if (!key) return
    const sync = () => update(old => ({ ...old }))
    window.addEventListener(changed, sync)
    window.addEventListener('storage', sync)
    return () => { window.removeEventListener(changed, sync); window.removeEventListener('storage', sync) }
  }, [key])
  const people = key && view && viewer ? changedPeople(view, viewer, id =>
    Math.max(read(key), read(key + ':' + id), memory[key + ':' + id] || 0)) : []
  function markSeen(rows: Change[]) {
    if (!key) return
    const next: Record<string, number> = {}
    for (const row of rows) {
      const k = key + ':' + row.id
      next[k] = Math.max(read(k), row.at, memory[k] || 0)
      try { localStorage.setItem(k, String(next[k])) } catch { /* Session-only fallback */ }
    }
    update(old => ({ ...old, ...next }))
    window.dispatchEvent(new Event(changed))
  }
  return { key, viewer, people, fresh: people.length > 0, markSeen }
}
