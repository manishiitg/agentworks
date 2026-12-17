import { useCallback, useEffect, useState } from 'react'
import { getWorkspaceScopedStorageKey } from '../../stores/useWorkspaceConnectionStore'
import { BUILT_IN_CATCH_UP_PROMPT } from './catchUpDraft'
import { teamFailure, teamRequest, type TeamTabView, type TeamTarget } from './teamApi'

export type Change = { id: string; name: string; at: number; since: number; agents: string[] }

export type TeamCatchUpHelper = {
  key: string
  chat_key: string
  address?: string
}

export type TeamCatchUpState = {
  default_prompt: string
  team_prompt: string
  personal_prompt: string
  effective_prompt: string
  prompt_source: 'personal' | 'team' | 'default'
  can_edit_team: boolean
  seen: Record<string, number>
  private_helpers: TeamCatchUpHelper[]
  private_chat_keys: string[]
  new_chat_viewer_only: boolean
  private_helper_reason?: string
}

// Fail-closed until the server confirms strictly viewer-only helpers/chats (#8829, #8491).
export const DEFAULT_CATCH_UP_STATE: TeamCatchUpState = {
  default_prompt: BUILT_IN_CATCH_UP_PROMPT,
  team_prompt: '',
  personal_prompt: '',
  effective_prompt: BUILT_IN_CATCH_UP_PROMPT,
  prompt_source: 'default',
  can_edit_team: false,
  seen: {},
  private_helpers: [],
  private_chat_keys: [],
  new_chat_viewer_only: false,
}

const changed = 'team-catch-up-seen'
const stateCache = new Map<string, TeamCatchUpState>()
const inflight = new Map<string, Promise<TeamCatchUpState | undefined>>()

function read(key: string) {
  try { return Number(localStorage.getItem(key)) || 0 } catch { return 0 }
}

function broadcast() {
  if (typeof window !== 'undefined') window.dispatchEvent(new Event(changed))
}

function normalizeCatchUpState(data?: Partial<TeamCatchUpState> | null): TeamCatchUpState | undefined {
  if (!data || typeof data.effective_prompt !== 'string') return undefined
  return {
    ...DEFAULT_CATCH_UP_STATE,
    ...data,
    seen: data.seen && typeof data.seen === 'object' ? data.seen : {},
    private_helpers: Array.isArray(data.private_helpers) ? data.private_helpers : [],
    private_chat_keys: Array.isArray(data.private_chat_keys) ? data.private_chat_keys : [],
    new_chat_viewer_only: data.new_chat_viewer_only === true,
    private_helper_reason: typeof data.private_helper_reason === 'string' ? data.private_helper_reason : undefined,
  }
}

function fetchCatchUpState(key: string, target: TeamTarget, force = false): Promise<TeamCatchUpState | undefined> {
  if (!force) {
    const existing = inflight.get(key)
    if (existing) return existing
  }
  const req = teamRequest<TeamCatchUpState>(target, '/checklists', 'POST', { action: 'catch_up_get' }, false)
    .then(data => {
      const normalized = normalizeCatchUpState(data)
      if (normalized) {
        stateCache.set(key, normalized)
        broadcast()
        return normalized
      }
      return undefined
    })
    .catch(() => undefined)
    .finally(() => { if (!force) inflight.delete(key) })
  if (!force) inflight.set(key, req)
  return req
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

/** Readable non-private teammates for on-demand recaps (Today / Last 7 days) when already caught up. */
export function recapPeople(view: TeamTabView, viewer: string, sinceMs: number, untilMs: number): Change[] {
  const people = new Map<string, Change>()
  for (const row of view.reachable || []) {
    const id = row.person_id
    if (!id || id === viewer || !row.agent_id || !row.chat_readable || row.chat_share === 'private') continue
    const at = Math.max(Date.parse(row.last_message_at || '') || 0, untilMs)
    const person = people.get(id) || {
      id,
      name: row.person || view.people.find(p => p.user_id === id)?.name || 'Teammate',
      at,
      since: sinceMs,
      agents: [] as string[],
    }
    person.at = Math.max(person.at, at)
    if (!person.agents.includes(row.agent_id)) person.agents.push(row.agent_id)
    people.set(id, person)
  }
  return [...people.values()].sort((a, b) => a.name.localeCompare(b.name))
}

export function useCatchUpActivity(view?: TeamTabView, target?: TeamTarget) {
  const viewer = view?.people.find(person => person.you)?.user_id
  const key = viewer && target
    ? getWorkspaceScopedStorageKey('team-caught-up:' + JSON.stringify([target.connection, target.sshConnection, target.project, viewer]))
    : undefined
  const [memory, update] = useState<Record<string, number>>({})
  const [, bump] = useState(0)

  useEffect(() => {
    if (!key) return
    const sync = () => { update(old => ({ ...old })); bump(n => n + 1) }
    window.addEventListener(changed, sync)
    window.addEventListener('storage', sync)
    return () => { window.removeEventListener(changed, sync); window.removeEventListener('storage', sync) }
  }, [key])

  useEffect(() => {
    if (!key || !target) return
    void fetchCatchUpState(key, target, false)
  }, [key, target?.connection, target?.sshConnection, target?.project, target?.localProject, target?.folderId])

  const config = (key ? stateCache.get(key) : undefined) ?? DEFAULT_CATCH_UP_STATE

  const people = key && view && viewer ? changedPeople(view, viewer, id =>
    Math.max(config.seen[id] || 0, read(key), read(key + ':' + id), memory[key + ':' + id] || 0)) : []

  const recheck = useCallback(async (): Promise<TeamCatchUpState | undefined> => {
    if (!key || !target) return undefined
    return fetchCatchUpState(key, target, true)
  }, [key, target])

  const markSeen = useCallback((rows: Change[]) => {
    if (!key || !rows.length) return
    const next: Record<string, number> = {}
    const payload: Record<string, number> = {}
    for (const row of rows) {
      const k = key + ':' + row.id
      const at = Math.max(config.seen[row.id] || 0, read(k), row.at, memory[k] || 0)
      next[k] = at
      payload[row.id] = at
      try { localStorage.setItem(k, String(at)) } catch { /* Session-only fallback */ }
    }
    const cached = stateCache.get(key)
    if (cached) {
      stateCache.set(key, { ...cached, seen: { ...cached.seen, ...payload } })
    }
    update(old => ({ ...old, ...next }))
    broadcast()
    if (target) {
      void teamRequest<{ seen?: Record<string, number> }>(target, '/checklists', 'POST', { action: 'catch_up_mark_seen', seen: payload }, false)
        .then(res => {
          if (res?.seen && typeof res.seen === 'object') {
            const cur = stateCache.get(key) ?? DEFAULT_CATCH_UP_STATE
            stateCache.set(key, { ...cur, seen: { ...cur.seen, ...res.seen } })
            broadcast()
          }
        })
        .catch(() => { /* Keep optimistic local marker; retried on next catch up */ })
    }
  }, [key, target, config.seen, memory])

  const savePrompt = useCallback(async (scope: 'personal' | 'team', prompt: string): Promise<{ ok: true; config: TeamCatchUpState } | { ok: false; error: string }> => {
    if (!key || !target) return { ok: false, error: 'Team Catch up is not ready yet. Try again.' }
    try {
      const res = await teamRequest<TeamCatchUpState>(target, '/checklists', 'POST', { action: 'catch_up_save_prompt', scope, prompt })
      const saved = normalizeCatchUpState(res) ?? {
        ...DEFAULT_CATCH_UP_STATE,
        seen: stateCache.get(key)?.seen ?? {},
      }
      stateCache.set(key, saved)
      broadcast()
      return { ok: true, config: saved }
    } catch (err) {
      return { ok: false, error: teamFailure(err).message }
    }
  }, [key, target])

  return { key, viewer, people, fresh: people.length > 0, markSeen, config, savePrompt, recheck }
}
