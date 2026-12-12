import { useCallback, useEffect, useRef, useState } from 'react'
import api from '../../services/api'
import { liveFeed } from '../../services/liveFeed'
import { useAuthStore } from '../../stores/useAuthStore'
import { isLocalDeployment } from '../productSurfaceConfig'
import type { DesktopConnectionSummary } from './siblingSshMachines'

export interface UnifiedLinkNode {
  host_kind: 'server' | 'device'
  device_id?: string
  project_id: string
}

export interface UnifiedLinkEdge {
  id: string
  from: UnifiedLinkNode
  to: UnifiedLinkNode
  agents?: string[]
  company_server: string
  created_at: string
  updated_at: string
}

export interface UnifiedDirectoryDevice {
  device_id: string
  machine_name?: string
  online: boolean
  agent_count: number
}

export interface UnifiedDirectoryProject {
  host_kind: 'server' | 'device'
  device_id?: string
  machine_name?: string
  project_id: string
  name: string
  workspace_path?: string
  company_server: string
  agent_count: number
}

export interface UnifiedDirectoryAgent {
  host_kind: 'server' | 'device'
  device_id?: string
  project_id: string
  agent_id: string
  name: string
  target: string
  conversation_id?: string
  device_tab?: string
  purpose?: string
  online: boolean
  yours: boolean
}

export interface UnifiedDirectoryResponse {
  company_server: string
  directory_version: number
  devices: UnifiedDirectoryDevice[]
  projects: UnifiedDirectoryProject[]
  agents: UnifiedDirectoryAgent[]
  links: UnifiedLinkEdge[]
}

export interface UnifiedHubRoute {
  /** Empty string / undefined means the current origin is the company server (Web / Mobile Remote). */
  connectionId?: string
}

interface CacheEntry {
  data: UnifiedDirectoryResponse | null
  etag: string
  version: number
  fetchedAt: number
  unavailableUntil?: number
}

const STORAGE_PREFIX = 'agentworks:unified-dir:v1:'
const STALE_MS = 15_000
const UNAVAILABLE_COOLDOWN_MS = 60_000
const LIVE_FEED_MIN_INTERVAL_MS = 2_000

const memoryCache = new Map<string, CacheEntry>()
const inflightRequests = new Map<string, Promise<UnifiedDirectoryResponse | null>>()
const cacheListeners = new Set<() => void>()

function notifyListeners(): void {
  for (const listener of cacheListeners) {
    listener()
  }
}

export function clearUnifiedDirectoryCache(): void {
  memoryCache.clear()
  inflightRequests.clear()
  if (typeof window !== 'undefined' && window.localStorage) {
    try {
      const toRemove: string[] = []
      for (let i = 0; i < window.localStorage.length; i++) {
        const key = window.localStorage.key(i)
        if (key && key.startsWith(STORAGE_PREFIX)) {
          toRemove.push(key)
        }
      }
      for (const key of toRemove) {
        window.localStorage.removeItem(key)
      }
    } catch {
      // Ignore storage errors in restricted environments.
    }
  }
  notifyListeners()
}

export function unifiedNodeKey(node: UnifiedLinkNode): string {
  const projectId = (node.project_id || '').trim()
  if (node.host_kind === 'device') {
    return `device:${(node.device_id || '').trim()}:${projectId}`
  }
  return `server::${projectId}`
}

export function canonicalUnifiedEdgeId(a: UnifiedLinkNode, b: UnifiedLinkNode): string {
  const ka = unifiedNodeKey(a)
  const kb = unifiedNodeKey(b)
  return ka <= kb ? `${ka}<->${kb}` : `${kb}<->${ka}`
}

export function unifiedProjectWorkspacePath(project: Pick<UnifiedDirectoryProject, 'host_kind' | 'device_id' | 'project_id' | 'workspace_path'>): string {
  if (project.host_kind === 'device' && project.device_id) {
    return `machine:device:${project.device_id}:${project.project_id}`
  }
  return (project.workspace_path || '').trim() || `Crew/${project.project_id}`
}

export function parseUnifiedNodeFromWorkspacePath(
  workspacePath: string,
  fallbackProjectId?: string,
  fallbackDeviceId?: string,
): UnifiedLinkNode | null {
  const trimmed = (workspacePath || '').trim()
  if (trimmed.startsWith('machine:device:')) {
    const rest = trimmed.slice('machine:device:'.length)
    const parts = rest.split(':')
    if (parts.length >= 2 && parts[0] && parts[1]) {
      return { host_kind: 'device', device_id: parts[0], project_id: parts[1] }
    }
    return null
  }
  if (trimmed.startsWith('machine:ssh:')) {
    if (fallbackDeviceId && fallbackProjectId) {
      return { host_kind: 'device', device_id: fallbackDeviceId, project_id: fallbackProjectId }
    }
    return null
  }
  if (fallbackDeviceId && fallbackProjectId) {
    return { host_kind: 'device', device_id: fallbackDeviceId, project_id: fallbackProjectId }
  }
  const projectId = (fallbackProjectId || '').trim()
  if (projectId) {
    return { host_kind: 'server', project_id: projectId }
  }
  return null
}

/**
 * Determine which connection hosts the unified company-server hub (`/api/unified-directory` + `/api/unified-links`).
 * - Web / Mobile Remote (`!localDeployment`): current origin is the company server (`{}`).
 * - Mac desktop (`localDeployment`): uses the active non-SSH company server connection if signed in;
 *   returns `null` for pure offline / no-server setups so callers fall back cleanly.
 */
export function resolveUnifiedHubRoute(
  connections: DesktopConnectionSummary[] | null | undefined,
  remoteConnId?: string,
  localDeployment = isLocalDeployment(),
): UnifiedHubRoute | null {
  if (!localDeployment) {
    return {}
  }
  const list = connections || []
  const remoteConn = remoteConnId ? list.find(c => c.id === remoteConnId) : undefined
  if (remoteConn && remoteConn.kind !== 'ssh' && remoteConn.server) {
    return { connectionId: remoteConn.id }
  }
  const serverConn = list.find(c => c.kind !== 'ssh' && Boolean(c.server) && Boolean(c.id))
  if (serverConn) {
    return { connectionId: serverConn.id }
  }
  return null
}

function cacheScopeKey(userId: string | undefined, connectionId: string | undefined): string {
  return `${(userId || '').trim()}:${(connectionId || '').trim() || 'self'}`
}

function hydrateEntry(scopeKey: string): CacheEntry | undefined {
  const existing = memoryCache.get(scopeKey)
  if (existing) return existing
  if (typeof window === 'undefined' || !window.localStorage) return undefined
  try {
    const raw = window.localStorage.getItem(STORAGE_PREFIX + scopeKey)
    if (!raw) return undefined
    const parsed = JSON.parse(raw) as CacheEntry
    if (!parsed || !parsed.data || typeof parsed.version !== 'number') return undefined
    const entry: CacheEntry = {
      data: parsed.data,
      etag: typeof parsed.etag === 'string' ? parsed.etag : '',
      version: parsed.version,
      fetchedAt: typeof parsed.fetchedAt === 'number' ? parsed.fetchedAt : 0,
    }
    memoryCache.set(scopeKey, entry)
    return entry
  } catch {
    return undefined
  }
}

function persistEntry(scopeKey: string, entry: CacheEntry): void {
  memoryCache.set(scopeKey, entry)
  if (typeof window === 'undefined' || !window.localStorage || !entry.data) return
  try {
    window.localStorage.setItem(
      STORAGE_PREFIX + scopeKey,
      JSON.stringify({
        data: entry.data,
        etag: entry.etag,
        version: entry.version,
        fetchedAt: entry.fetchedAt,
      }),
    )
  } catch {
    // Ignore quota / privacy mode errors.
  }
}

function readHeader(headers: unknown, name: string): string {
  if (!headers || typeof headers !== 'object') return ''
  const record = headers as Record<string, unknown>
  const direct = record[name] ?? record[name.toLowerCase()]
  if (typeof direct === 'string') return direct
  const getter = (headers as { get?: (k: string) => unknown }).get
  if (typeof getter === 'function') {
    const v = getter.call(headers, name)
    if (typeof v === 'string') return v
  }
  return ''
}

export async function fetchUnifiedDirectory(options: {
  userId?: string
  connectionId?: string
  force?: boolean
}): Promise<UnifiedDirectoryResponse | null> {
  const scopeKey = cacheScopeKey(options.userId, options.connectionId)
  const cached = hydrateEntry(scopeKey)
  const now = Date.now()
  if (!options.force && cached?.unavailableUntil && now < cached.unavailableUntil) {
    return cached.data
  }
  if (!options.force && cached?.data && now - cached.fetchedAt < STALE_MS) {
    return cached.data
  }
  const existingInflight = inflightRequests.get(scopeKey)
  if (existingInflight) {
    return existingInflight
  }

  const reqPromise = (async (): Promise<UnifiedDirectoryResponse | null> => {
    const startedAt = Date.now()
    try {
      const headers: Record<string, string> = {}
      const params: Record<string, string | number> = {}
      if (cached?.etag) {
        headers['If-None-Match'] = cached.etag
      }
      if (cached?.version && cached.version > 0) {
        params.since_version = cached.version
      }
      const response = await api.get<UnifiedDirectoryResponse>('/api/unified-directory', {
        skipSessionContext: true,
        ...(options.connectionId ? { connection: options.connectionId } : {}),
        ...(Object.keys(headers).length > 0 ? { headers } : {}),
        ...(Object.keys(params).length > 0 ? { params } : {}),
        validateStatus: status => (status >= 200 && status < 300) || status === 304,
      })

      const ms = Date.now() - startedAt
      if (response.status === 304 && cached?.data) {
        const cachedData = cached.data
        const nextEtag = readHeader(response.headers, 'etag') || cached.etag
        const updated: CacheEntry = {
          ...cached,
          data: cachedData,
          etag: nextEtag,
          fetchedAt: Date.now(),
          unavailableUntil: undefined,
        }
        persistEntry(scopeKey, updated)
        if (typeof console !== 'undefined' && console.debug) {
          console.debug('[DIRECTORY_SYNC] event=client_read reason=not_modified version=%d projects=%d agents=%d links=%d ms=%d',
            updated.version, cachedData.projects.length, cachedData.agents.length, cachedData.links.length, ms)
        }
        return cachedData
      }

      const payload = response.data
      if (!payload || typeof payload.directory_version !== 'number') {
        return cached?.data ?? null
      }
      const normalized: UnifiedDirectoryResponse = {
        company_server: payload.company_server || '',
        directory_version: payload.directory_version,
        devices: Array.isArray(payload.devices) ? payload.devices : [],
        projects: Array.isArray(payload.projects) ? payload.projects : [],
        agents: Array.isArray(payload.agents) ? payload.agents : [],
        links: Array.isArray(payload.links) ? payload.links : [],
      }
      const nextEntry: CacheEntry = {
        data: normalized,
        etag: readHeader(response.headers, 'etag') || `W/"udir-${normalized.directory_version}"`,
        version: normalized.directory_version,
        fetchedAt: Date.now(),
        unavailableUntil: undefined,
      }
      persistEntry(scopeKey, nextEntry)
      notifyListeners()
      if (typeof console !== 'undefined' && console.debug) {
        console.debug('[DIRECTORY_SYNC] event=client_read reason=fetched version=%d projects=%d agents=%d links=%d ms=%d',
          normalized.directory_version, normalized.projects.length, normalized.agents.length, normalized.links.length, ms)
      }
      return normalized
    } catch (cause: unknown) {
      const status = (cause as { response?: { status?: number } })?.response?.status
      if (status === 404 || status === 501) {
        memoryCache.set(scopeKey, {
          data: cached?.data ?? null,
          etag: cached?.etag ?? '',
          version: cached?.version ?? 0,
          fetchedAt: Date.now(),
          unavailableUntil: Date.now() + UNAVAILABLE_COOLDOWN_MS,
        })
        notifyListeners()
      }
      return cached?.data ?? null
    } finally {
      inflightRequests.delete(scopeKey)
    }
  })()

  inflightRequests.set(scopeKey, reqPromise)
  return reqPromise
}

export async function upsertUnifiedLink(options: {
  userId?: string
  connectionId?: string
  from: UnifiedLinkNode
  to: UnifiedLinkNode
  agents?: string[]
}): Promise<{ edge: UnifiedLinkEdge; directory_version: number }> {
  const { data } = await api.post<{ edge: UnifiedLinkEdge; directory_version: number }>(
    '/api/unified-links',
    {
      from: options.from,
      to: options.to,
      agents: options.agents && options.agents.length > 0 ? options.agents : undefined,
    },
    {
      skipSessionContext: true,
      ...(options.connectionId ? { connection: options.connectionId } : {}),
    },
  )
  const scopeKey = cacheScopeKey(options.userId, options.connectionId)
  const cached = hydrateEntry(scopeKey)
  if (cached?.data && data?.edge) {
    const nextLinks = [
      ...cached.data.links.filter(l => l.id !== data.edge.id),
      data.edge,
    ]
    const nextVersion = Math.max(cached.version, data.directory_version || cached.version)
    persistEntry(scopeKey, {
      data: {
        ...cached.data,
        directory_version: nextVersion,
        links: nextLinks,
      },
      etag: `W/"udir-${nextVersion}"`,
      version: nextVersion,
      fetchedAt: Date.now(),
    })
    notifyListeners()
  }
  return data
}

export async function deleteUnifiedLink(options: {
  userId?: string
  connectionId?: string
  from: UnifiedLinkNode
  to: UnifiedLinkNode
}): Promise<{ deleted: boolean; directory_version: number }> {
  const edgeId = canonicalUnifiedEdgeId(options.from, options.to)
  const { data } = await api.delete<{ deleted: boolean; directory_version: number }>(
    '/api/unified-links',
    {
      skipSessionContext: true,
      ...(options.connectionId ? { connection: options.connectionId } : {}),
      params: { id: edgeId },
    },
  )
  const scopeKey = cacheScopeKey(options.userId, options.connectionId)
  const cached = hydrateEntry(scopeKey)
  if (cached?.data) {
    const nextLinks = cached.data.links.filter(l => l.id !== edgeId)
    const nextVersion = Math.max(cached.version, data?.directory_version || cached.version)
    persistEntry(scopeKey, {
      data: {
        ...cached.data,
        directory_version: nextVersion,
        links: nextLinks,
      },
      etag: `W/"udir-${nextVersion}"`,
      version: nextVersion,
      fetchedAt: Date.now(),
    })
    notifyListeners()
  }
  return data
}

/**
 * Subscribe to the company server's versioned unified directory with 0ms SWR hydration,
 * ETag `304 Not Modified` validation, and `crew_panel` live-feed push invalidation.
 */
export function useUnifiedDirectory(options: {
  enabled: boolean
  route: UnifiedHubRoute | null
}): {
  data: UnifiedDirectoryResponse | null
  version: number
  available: boolean
  refresh: (force?: boolean) => Promise<UnifiedDirectoryResponse | null>
} {
  const userId = useAuthStore(state => state.user?.id)
  const connectionId = options.route?.connectionId
  const scopeKey = options.route ? cacheScopeKey(userId, connectionId) : ''
  const [, setTick] = useState(0)
  const lastLiveRefreshRef = useRef(0)

  useEffect(() => {
    const listener = () => setTick(v => v + 1)
    cacheListeners.add(listener)
    return () => {
      cacheListeners.delete(listener)
    }
  }, [])

  const refresh = useCallback(
    (force = false) => {
      if (!options.route) return Promise.resolve(null)
      return fetchUnifiedDirectory({ userId, connectionId, force })
    },
    [options.route, userId, connectionId],
  )

  useEffect(() => {
    if (!options.enabled || !options.route) return
    void fetchUnifiedDirectory({ userId, connectionId })
    const unsubscribe = liveFeed.subscribe(['crew_panel'], null, () => {
      const now = Date.now()
      if (now - lastLiveRefreshRef.current < LIVE_FEED_MIN_INTERVAL_MS) return
      lastLiveRefreshRef.current = now
      void fetchUnifiedDirectory({ userId, connectionId, force: true })
    })
    return () => {
      unsubscribe()
    }
  }, [options.enabled, options.route, userId, connectionId])

  const entry = scopeKey ? hydrateEntry(scopeKey) : undefined
  const available = Boolean(options.route) && !(entry?.unavailableUntil && Date.now() < entry.unavailableUntil)
  return {
    data: options.route ? (entry?.data ?? null) : null,
    version: entry?.version ?? 0,
    available,
    refresh,
  }
}
