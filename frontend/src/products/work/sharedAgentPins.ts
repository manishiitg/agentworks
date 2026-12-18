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
  machine?: string
  folder?: string
}

export type SharedAgentPinScope = SharedPinScope

export type TeammateAccessLevel = 'collaborate' | 'view' | 'ask'

export const TEAMMATE_ACCESS_LABEL: Record<TeammateAccessLevel, string> = {
  collaborate: 'Read & reply',
  view: 'View only',
  ask: 'Ask',
}

export interface PinnedAskAgentFunction {
  name: string
  description?: string
  input_keys?: string[]
}

export interface PinnedAskAgent {
  id: string
  address: string
  name: string
  watchKey?: string
  projectTab?: string
  terminal?: boolean
  access?: TeammateAccessLevel
  pairExpiresAt?: string
  coOwnerRead?: boolean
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
  machineName?: string
  machineKind?: string
  folderIdentity?: string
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
  machine?: string | null
  folder?: string | null
}): SharedPinScope {
  const machine = (input.machine || '').trim()
  const folder = (input.folder || '').trim()
  return {
    viewer: (input.viewer || '').trim(),
    server: (input.server || '').trim(),
    project: (input.project || '').trim(),
    ...(machine ? { machine } : {}),
    ...(folder ? { folder } : {}),
  }
}

export function sharedPinScopeKey(scope?: SharedPinScope | null): string {
  if (!scope) return ''
  const viewer = scope.viewer.trim()
  const server = scope.server.trim()
  const project = scope.project.trim()
  if (!viewer || !server || !project) return ''
  const machine = (scope.machine || '').trim()
  const folder = (scope.folder || '').trim()
  if (!machine && !folder) {
    // Preserve exact v1 key format so existing explicit pins remain intact.
    return `${STORAGE_PREFIX}${JSON.stringify([viewer, server, project])}`
  }
  return `${STORAGE_PREFIX}${JSON.stringify([viewer, server, project, machine, folder])}`
}

function safeStorage(): Storage | undefined {
  try {
    return typeof window !== 'undefined' ? window.localStorage : undefined
  } catch {
    return undefined
  }
}

function normalizeAccess(raw: unknown): TeammateAccessLevel | undefined {
  return raw === 'collaborate' || raw === 'view' || raw === 'ask' ? raw : undefined
}

function sanitizePin(raw: unknown): PinnedAskAgent | null {
  if (!raw || typeof raw !== 'object') return null
  const r = raw as Record<string, unknown>
  const id = typeof r.id === 'string' ? r.id.trim() : ''
  const address = typeof r.address === 'string' ? r.address.trim() : ''
  const watchKey = typeof r.watchKey === 'string' ? r.watchKey.trim() : ''
  const projectTab = typeof r.projectTab === 'string' ? r.projectTab.trim() : ''
  const terminal = r.terminal === true
  const name = typeof r.name === 'string' ? r.name.trim() : ''
  if (!id || !name) return null
  if (!address && !watchKey && !projectTab && !terminal) return null
  const source = r.source === 'org' ? 'org' : 'team'
  const access = normalizeAccess(r.access)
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
    ...(watchKey ? { watchKey } : {}),
    ...(projectTab ? { projectTab } : {}),
    ...(terminal ? { terminal: true } : {}),
    ...(access ? { access } : {}),
    ...(typeof r.pairExpiresAt === 'string' && r.pairExpiresAt.trim() ? { pairExpiresAt: r.pairExpiresAt.trim() } : {}),
    ...(r.coOwnerRead === true ? { coOwnerRead: true } : {}),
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
    ...(typeof r.machineName === 'string' && r.machineName ? { machineName: r.machineName } : {}),
    ...(typeof r.machineKind === 'string' && r.machineKind ? { machineKind: r.machineKind } : {}),
    ...(typeof r.folderIdentity === 'string' && r.folderIdentity ? { folderIdentity: r.folderIdentity } : {}),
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

function pinLookupKeys(pin: Pick<PinnedAskAgent, 'id' | 'address' | 'watchKey' | 'projectTab'>): string[] {
  const keys: string[] = []
  if (pin.id) keys.push(pin.id)
  if (pin.address) keys.push(pin.address)
  if (pin.watchKey) keys.push(pin.watchKey)
  if (pin.projectTab) keys.push(pin.projectTab)
  return keys
}

function matchesPin(pin: PinnedAskAgent, idOrKey: string): boolean {
  if (!idOrKey) return false
  return (
    pin.id === idOrKey ||
    (Boolean(pin.address) && pin.address === idOrKey) ||
    (Boolean(pin.watchKey) && pin.watchKey === idOrKey) ||
    (Boolean(pin.projectTab) && pin.projectTab === idOrKey)
  )
}

function pinsOverlap(a: PinnedAskAgent, b: Pick<PinnedAskAgent, 'id' | 'address' | 'watchKey' | 'projectTab'>): boolean {
  return pinLookupKeys(b).some(key => matchesPin(a, key))
}

function pinsEqual(a: PinnedAskAgent[], b: PinnedAskAgent[]): boolean {
  if (a.length !== b.length) return false
  return JSON.stringify(a) === JSON.stringify(b)
}

export interface ReconcilePinsOptions {
  updates?: ReadonlyMap<string, Partial<PinnedAskAgent>>
  source?: 'team' | 'org'
  keep?: (pin: PinnedAskAgent) => boolean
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
    const index = current.findIndex(existing => pinsOverlap(existing, clean))
    const next = index >= 0
      ? current.map((existing, i) => (i === index ? { ...existing, ...clean } : existing))
      : [...current, clean]
    if (pinsEqual(current, next) && get().byScope[key] !== undefined) return
    writeScopePins(key, next)
    set(state => ({ byScope: { ...state.byScope, [key]: next } }))
    if (index < 0) {
      console.info('[TEAM_SHARE] event=pin_toggled', { project: scope.project, agent: clean.id, source: clean.source, access: clean.access || 'ask', pinned: true })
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
    const keys = pinLookupKeys(item)
    const matchedKey = keys.find(k => get().isPinned(scope, k))
    if (matchedKey) {
      get().unpin(scope, matchedKey)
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
    const keep = options?.keep
    let removed = 0
    const next: PinnedAskAgent[] = []
    for (const item of current) {
      if (sourceFilter && item.source !== sourceFilter) {
        next.push(item)
        continue
      }
      const keys = pinLookupKeys(item)
      const isLive = keys.some(k => liveIds.has(k))
      if (!isLive) {
        if (keep?.(item)) {
          next.push(item)
        } else {
          removed++
        }
        continue
      }
      const patch =
        updates?.get(item.id) ??
        (item.watchKey ? updates?.get(item.watchKey) : undefined) ??
        (item.address ? updates?.get(item.address) : undefined) ??
        (item.projectTab ? updates?.get(item.projectTab) : undefined)
      if (patch) {
        const mergedRaw: PinnedAskAgent = {
          ...item,
          ...patch,
          id: patch.id || item.id,
          address: patch.address !== undefined ? patch.address : item.address,
          source: item.source,
        }
        if ('pairExpiresAt' in patch && !patch.pairExpiresAt) {
          delete mergedRaw.pairExpiresAt
        }
        const merged = sanitizePin(mergedRaw)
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

/** Single viewer/server/project/machine/folder-scoped pin hook shared across Left menu, Right Team Agents, Direct Ask header, and Org directory (#8903, #9006). */
export function useSharedAgentPins(scope?: SharedPinScope | null) {
  const scopeKey = sharedPinScopeKey(scope)
  const viewer = scope?.viewer || ''
  const server = scope?.server || ''
  const project = scope?.project || ''
  const machine = scope?.machine || ''
  const folder = scope?.folder || ''
  const stableScope = useMemo<SharedPinScope>(
    () => resolveSharedPinScope({ viewer, server, project, machine, folder }),
    [viewer, server, project, machine, folder],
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

/**
 * Highest effective access a viewer holds on a teammate's agent under Unified Share (#9006):
 * Read & reply ('collaborate') > View only ('view') > Ask ('ask'), with automatic fallback
 * to inherited Co-owner read or independent Ask when a timed Pair grant expires.
 */
export function teammateAccessLevel(
  row?: {
    mine?: boolean
    can_pair_write?: boolean
    chat_invited?: boolean
    chat_readable?: boolean
    co_owner_read?: boolean
    projectTab?: string
    project_tab?: string
    can_message?: boolean
    shared?: boolean
    org_shared?: boolean
    address?: string
    chat_private_line?: string
    pair_expires_at?: string
    pair?: { expires_at?: string } | null
    access?: string
  } | null,
  now = Date.now(),
): TeammateAccessLevel | null {
  if (!row || row.mine) return null
  const expiresAt = pairExpiresAtFor(row)
  const pairExpired = isPairExpired(expiresAt, now)
  if (!pairExpired) {
    if (row.can_pair_write || row.access === 'type') return 'collaborate'
    if (row.chat_invited || row.chat_readable || row.access === 'view' || Boolean(row.projectTab || row.project_tab)) {
      return 'view'
    }
  }
  // Inherited Project Co-owner read persists even if an optional temporary Pair grant expires.
  if (row.co_owner_read) return 'view'
  // Independent Ask access (Whole Team, Org, or named AskPeople where shared=false).
  const hasAddress = Boolean(row.address && row.address.trim())
  if (
    hasAddress &&
    (row.can_message === true ||
      row.access === 'ask' ||
      (row.can_message !== false && (row.shared === true || row.org_shared === true || Boolean(row.chat_private_line))))
  ) {
    return 'ask'
  }
  return null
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
