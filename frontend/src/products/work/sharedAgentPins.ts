import { useCallback, useEffect, useMemo } from 'react'
import { create } from 'zustand'
import type { TeamTabView } from '../../generated/team'
import type { TeamTarget } from './teamApi'
import * as terminalSelection from './terminalConversationSelection'

export const ORG_SHARED_PIN_PROJECT = 'org'

const STORAGE_PREFIX = 'agentworks.sharedAgentPins.v1:'
const EMPTY_PINS: PinnedAskAgent[] = []

export type SharedPinScope = {
  viewer: string
  server: string
  project: string
}

export type SharedAgentPinScope = SharedPinScope

export interface PinnedAskAgentFunction {
  name: string
  description?: string
  input_keys?: string[]
}

export interface PinnedAskAgent {
  id: string
  address: string
  name: string
  ownerId?: string
  ownerName?: string
  avatarUrl?: string
  avatarColor?: string
  avatarIcon?: string
  purpose?: string
  examples?: string[]
  questionsOnly?: boolean
  functions?: PinnedAskAgentFunction[]
  online?: boolean
  place?: string
  projectId?: string
  projectName?: string
  connection?: string
  source: 'team' | 'org'
}

export type DirectAskAgentLike = Omit<PinnedAskAgent, 'source'> & {
  source?: 'team' | 'org'
  working?: boolean
  initialQuestion?: string
}

export function resolveSharedPinScope(input: {
  viewer?: string | null
  server?: string | null
  project?: string | null
}): SharedPinScope {
  return {
    viewer: (input.viewer || '').trim(),
    server: (input.server || '').trim(),
    project: (input.project || '').trim(),
  }
}

export function sharedPinScopeKey(scope?: SharedPinScope | null): string {
  if (!scope) return ''
  const viewer = scope.viewer.trim()
  const server = scope.server.trim()
  const project = scope.project.trim()
  if (!viewer || !server || !project) return ''
  return `${STORAGE_PREFIX}${JSON.stringify([viewer, server, project])}`
}

function safeStorage(): Storage | undefined {
  try {
    return typeof window !== 'undefined' ? window.localStorage : undefined
  } catch {
    return undefined
  }
}

function sanitizePin(raw: unknown): PinnedAskAgent | null {
  if (!raw || typeof raw !== 'object') return null
  const r = raw as Record<string, unknown>
  const id = typeof r.id === 'string' ? r.id.trim() : ''
  const address = typeof r.address === 'string' ? r.address.trim() : ''
  const name = typeof r.name === 'string' ? r.name.trim() : ''
  if (!id || !address || !name) return null
  const source = r.source === 'org' ? 'org' : 'team'
  const examples = Array.isArray(r.examples)
    ? r.examples.filter((item): item is string => typeof item === 'string' && item.trim().length > 0)
    : undefined
  const functions = Array.isArray(r.functions)
    ? r.functions
        .filter((fn): fn is Record<string, unknown> => Boolean(fn && typeof fn === 'object' && typeof (fn as Record<string, unknown>).name === 'string'))
        .map(fn => ({
          name: String(fn.name),
          ...(typeof fn.description === 'string' ? { description: fn.description } : {}),
          ...(Array.isArray(fn.input_keys) ? { input_keys: fn.input_keys.filter((k): k is string => typeof k === 'string') } : {}),
        }))
    : undefined
  return {
    id,
    address,
    name,
    ...(typeof r.ownerId === 'string' && r.ownerId ? { ownerId: r.ownerId } : {}),
    ...(typeof r.ownerName === 'string' && r.ownerName ? { ownerName: r.ownerName } : {}),
    ...(typeof r.avatarUrl === 'string' && r.avatarUrl ? { avatarUrl: r.avatarUrl } : {}),
    ...(typeof r.avatarColor === 'string' && r.avatarColor ? { avatarColor: r.avatarColor } : {}),
    ...(typeof r.avatarIcon === 'string' && r.avatarIcon ? { avatarIcon: r.avatarIcon } : {}),
    ...(typeof r.purpose === 'string' && r.purpose ? { purpose: r.purpose } : {}),
    ...(examples && examples.length > 0 ? { examples } : {}),
    ...(typeof r.questionsOnly === 'boolean' ? { questionsOnly: r.questionsOnly } : {}),
    ...(functions && functions.length > 0 ? { functions } : {}),
    ...(typeof r.online === 'boolean' ? { online: r.online } : {}),
    ...(typeof r.place === 'string' && r.place ? { place: r.place } : {}),
    ...(typeof r.projectId === 'string' && r.projectId ? { projectId: r.projectId } : {}),
    ...(typeof r.projectName === 'string' && r.projectName ? { projectName: r.projectName } : {}),
    ...(typeof r.connection === 'string' && r.connection ? { connection: r.connection } : {}),
    source,
  }
}

function readScopePins(key: string): PinnedAskAgent[] {
  if (!key) return EMPTY_PINS
  const storage = safeStorage()
  if (!storage) return EMPTY_PINS
  try {
    const raw = storage.getItem(key)
    if (!raw) return EMPTY_PINS
    const parsed: unknown = JSON.parse(raw)
    if (!Array.isArray(parsed)) return EMPTY_PINS
    const seen = new Set<string>()
    const out: PinnedAskAgent[] = []
    for (const item of parsed) {
      const clean = sanitizePin(item)
      if (!clean || seen.has(clean.id)) continue
      seen.add(clean.id)
      out.push(clean)
    }
    return out.length > 0 ? out : EMPTY_PINS
  } catch {
    return EMPTY_PINS
  }
}

function writeScopePins(key: string, pins: PinnedAskAgent[]): void {
  if (!key) return
  const storage = safeStorage()
  if (!storage) return
  try {
    if (pins.length === 0) storage.removeItem(key)
    else storage.setItem(key, JSON.stringify(pins))
  } catch {
    /* Keep in-memory state if storage is unavailable. */
  }
}

function matchesPin(pin: PinnedAskAgent, idOrAddress: string): boolean {
  return pin.id === idOrAddress || pin.address === idOrAddress
}

function pinsEqual(a: PinnedAskAgent[], b: PinnedAskAgent[]): boolean {
  if (a.length !== b.length) return false
  return JSON.stringify(a) === JSON.stringify(b)
}

export interface ReconcilePinsOptions {
  updates?: ReadonlyMap<string, Partial<PinnedAskAgent>>
  source?: 'team' | 'org'
}

interface SharedAgentPinsState {
  byScope: Record<string, PinnedAskAgent[]>
  hydrate: (scope: SharedPinScope) => PinnedAskAgent[]
  pinsFor: (scope?: SharedPinScope | null) => PinnedAskAgent[]
  isPinned: (scope: SharedPinScope | undefined | null, idOrAddress: string) => boolean
  pin: (scope: SharedPinScope, item: PinnedAskAgent) => void
  unpin: (scope: SharedPinScope, idOrAddress: string) => void
  togglePin: (scope: SharedPinScope, item: PinnedAskAgent) => boolean
  reconcile: (scope: SharedPinScope, liveIds: ReadonlySet<string>, options?: ReconcilePinsOptions) => void
  syncKey: (key: string) => void
  reset: () => void
}

export const useSharedAgentPinsStore = create<SharedAgentPinsState>((set, get) => ({
  byScope: {},
  hydrate: scope => {
    const key = sharedPinScopeKey(scope)
    if (!key) return EMPTY_PINS
    const existing = get().byScope[key]
    if (existing !== undefined) return existing
    const loaded = readScopePins(key)
    set(state => (state.byScope[key] !== undefined ? state : { byScope: { ...state.byScope, [key]: loaded } }))
    return loaded
  },
  pinsFor: scope => {
    const key = sharedPinScopeKey(scope)
    if (!key) return EMPTY_PINS
    const cached = get().byScope[key]
    return cached !== undefined ? cached : readScopePins(key)
  },
  isPinned: (scope, idOrAddress) => {
    if (!idOrAddress) return false
    return get().pinsFor(scope).some(item => matchesPin(item, idOrAddress))
  },
  pin: (scope, item) => {
    const key = sharedPinScopeKey(scope)
    const clean = sanitizePin(item)
    if (!key || !clean) return
    const current = get().byScope[key] ?? readScopePins(key)
    const index = current.findIndex(existing => matchesPin(existing, clean.id) || matchesPin(existing, clean.address))
    const next = index >= 0
      ? current.map((existing, i) => (i === index ? { ...existing, ...clean } : existing))
      : [...current, clean]
    if (pinsEqual(current, next) && get().byScope[key] !== undefined) return
    writeScopePins(key, next)
    set(state => ({ byScope: { ...state.byScope, [key]: next } }))
    if (index < 0) {
      console.info('[TEAM_SHARE] event=pin_toggled', { project: scope.project, agent: clean.id, source: clean.source, pinned: true })
    }
  },
  unpin: (scope, idOrAddress) => {
    const key = sharedPinScopeKey(scope)
    if (!key || !idOrAddress) return
    const current = get().byScope[key] ?? readScopePins(key)
    const next = current.filter(existing => !matchesPin(existing, idOrAddress))
    if (next.length === current.length) return
    writeScopePins(key, next)
    set(state => ({ byScope: { ...state.byScope, [key]: next } }))
    console.info('[TEAM_SHARE] event=pin_toggled', { project: scope.project, agent: idOrAddress, pinned: false })
  },
  togglePin: (scope, item) => {
    if (get().isPinned(scope, item.id) || get().isPinned(scope, item.address)) {
      get().unpin(scope, item.id)
      return false
    }
    get().pin(scope, item)
    return true
  },
  reconcile: (scope, liveIds, options) => {
    const key = sharedPinScopeKey(scope)
    if (!key) return
    const current = get().byScope[key] ?? readScopePins(key)
    if (current.length === 0) return
    const sourceFilter = options?.source
    const updates = options?.updates
    let removed = 0
    const next: PinnedAskAgent[] = []
    for (const item of current) {
      if (sourceFilter && item.source !== sourceFilter) {
        next.push(item)
        continue
      }
      if (!liveIds.has(item.id) && !liveIds.has(item.address)) {
        removed++
        continue
      }
      const patch = updates?.get(item.id) ?? updates?.get(item.address)
      if (patch) {
        const merged = sanitizePin({ ...item, ...patch, id: item.id, address: patch.address || item.address, source: item.source })
        next.push(merged || item)
      } else {
        next.push(item)
      }
    }
    if (removed === 0 && pinsEqual(current, next)) return
    writeScopePins(key, next)
    set(state => ({ byScope: { ...state.byScope, [key]: next } }))
    if (removed > 0) {
      console.info('[TEAM_SHARE] event=pins_reconciled', { project: scope.project, removed, remaining: next.length })
    }
  },
  syncKey: key => {
    if (!key.startsWith(STORAGE_PREFIX)) return
    const loaded = readScopePins(key)
    set(state => {
      if (state.byScope[key] === undefined) return state
      if (pinsEqual(state.byScope[key], loaded)) return state
      return { byScope: { ...state.byScope, [key]: loaded } }
    })
  },
  reset: () => set({ byScope: {} }),
}))

let storageSyncBound = false
function ensureStorageSync(): void {
  if (storageSyncBound || typeof window === 'undefined') return
  storageSyncBound = true
  window.addEventListener('storage', event => {
    if (event.key && event.key.startsWith(STORAGE_PREFIX)) {
      useSharedAgentPinsStore.getState().syncKey(event.key)
    }
  })
}

/** Single viewer/server/project-scoped pin hook shared across Left sidebar, Right Team Agents, Direct Ask header, and Org directory (#8903). */
export function useSharedAgentPins(scope?: SharedPinScope | null) {
  const scopeKey = sharedPinScopeKey(scope)
  const viewer = scope?.viewer || ''
  const server = scope?.server || ''
  const project = scope?.project || ''
  const stableScope = useMemo<SharedPinScope>(
    () => ({ viewer: viewer.trim(), server: server.trim(), project: project.trim() }),
    [viewer, server, project],
  )

  const cached = useSharedAgentPinsStore(state => (scopeKey ? state.byScope[scopeKey] : undefined))

  useEffect(() => {
    ensureStorageSync()
    if (scopeKey) useSharedAgentPinsStore.getState().hydrate(stableScope)
  }, [scopeKey, stableScope])

  const pins = useMemo(() => {
    if (!scopeKey) return EMPTY_PINS
    return cached !== undefined ? cached : readScopePins(scopeKey)
  }, [scopeKey, cached])

  const isPinned = useCallback(
    (idOrAddress: string) => Boolean(idOrAddress) && pins.some(item => matchesPin(item, idOrAddress)),
    [pins],
  )
  const pin = useCallback(
    (item: PinnedAskAgent) => { if (scopeKey) useSharedAgentPinsStore.getState().pin(stableScope, item) },
    [scopeKey, stableScope],
  )
  const unpin = useCallback(
    (idOrAddress: string) => { if (scopeKey) useSharedAgentPinsStore.getState().unpin(stableScope, idOrAddress) },
    [scopeKey, stableScope],
  )
  const togglePin = useCallback(
    (item: PinnedAskAgent) => (scopeKey ? useSharedAgentPinsStore.getState().togglePin(stableScope, item) : false),
    [scopeKey, stableScope],
  )
  const reconcile = useCallback(
    (liveIds: ReadonlySet<string>, options?: ReconcilePinsOptions) => {
      if (scopeKey) useSharedAgentPinsStore.getState().reconcile(stableScope, liveIds, options)
    },
    [scopeKey, stableScope],
  )
  const pinsFor = useCallback(
    (targetScope?: SharedPinScope | null) => useSharedAgentPinsStore.getState().pinsFor(targetScope),
    [],
  )

  return { pins, isPinned, pin, unpin, togglePin, reconcile, pinsFor }
}

/** Feature gate provided by the server on TeamTabView behind unified_share StageTest (#8903). */
export function isUnifiedShareEnabled(view?: TeamTabView | null): boolean {
  return Boolean(view?.unified_share)
}

/** Optional server-enforced pair_expires_at (RFC 3339) on a teammate's pair state (#8903). */
export function pairExpiresAtFor(row?: unknown): string | undefined {
  if (!row || typeof row !== 'object') return undefined
  const record = row as { pair?: { expires_at?: unknown } | null; pair_expires_at?: unknown }
  const fromPair = typeof record.pair?.expires_at === 'string' ? record.pair.expires_at : ''
  const topLevel = typeof record.pair_expires_at === 'string' ? record.pair_expires_at : ''
  return (fromPair || topLevel).trim() || undefined
}

export function isPairExpired(expiresAt?: string, now = Date.now()): boolean {
  if (!expiresAt) return false
  const ts = Date.parse(expiresAt)
  return Number.isFinite(ts) && ts <= now
}

/** Compact remaining countdown for timed full-chat sessions (e.g. "28m", "1h 5m", "<1m"). */
export function formatRemainingMinutes(expiresAt?: string, now = Date.now()): string | null {
  if (!expiresAt) return null
  const ts = Date.parse(expiresAt)
  if (!Number.isFinite(ts) || ts <= now) return null
  const remainingMs = ts - now
  const mins = Math.ceil(remainingMs / 60_000)
  if (mins <= 1 && remainingMs < 60_000) return '<1m'
  if (mins < 60) return `${mins}m`
  const hours = Math.floor(mins / 60)
  const rem = mins % 60
  return rem > 0 ? `${hours}h ${rem}m` : `${hours}h`
}

/**
 * Single opener for Direct Ask across Right -> Team Agents, Left -> Shared with you (pinned Ask),
 * and Organization -> Agents (#8903), delegating directly to terminalConversationSelection.openAskAgent.
 */
export function launchDirectAskAgent(projectId: string, target: TeamTarget, agent: terminalSelection.DirectAskAgent): void {
  terminalSelection.openAskAgent(projectId, target, agent)
}

export function isDirectAskAgentShown(
  shown: terminalSelection.TerminalConversationSelection | undefined,
  agentId: string,
): boolean {
  if (!shown || !agentId) return false
  return shown.kind === 'ask' && shown.agent.id === agentId
}
