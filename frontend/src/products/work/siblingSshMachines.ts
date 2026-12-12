import api from '../../services/api'

export interface DesktopConnectionSummary {
  id: string
  name?: string
  kind?: string
  server?: string
}

export interface SshMachineIdentity {
  connectionId: string
  deviceId: string
  machineName: string
  companyServers: string[]
}

export interface SiblingSshMachine {
  connectionId: string
  deviceId: string
  machineName: string
  companyServer: string
}

export interface SiblingSshLookupResult {
  current: SshMachineIdentity | null
  siblings: SiblingSshMachine[]
}

const IDENTITY_CACHE_TTL_MS = 30_000
const identityCache = new Map<string, { fetchedAt: number; value: SshMachineIdentity | null }>()

export function normalizeCompanyServerHost(raw?: string | null): string {
  const trimmed = (raw || '').trim()
  if (!trimmed) return ''
  try {
    const parsed = new URL(trimmed.includes('://') ? trimmed : `https://${trimmed}`)
    return parsed.host.toLowerCase()
  } catch {
    return ''
  }
}

export function extractCompanyServerHosts(connections?: Array<{ kind?: string; server?: string }> | null): string[] {
  if (!Array.isArray(connections) || connections.length === 0) return []
  const seen = new Set<string>()
  const hosts: string[] = []
  for (const conn of connections) {
    if (conn.kind === 'ssh') continue
    const host = normalizeCompanyServerHost(conn.server)
    if (host && !seen.has(host)) {
      seen.add(host)
      hosts.push(host)
    }
  }
  return hosts
}

export function sharedCompanyServerHost(serversA: string[], serversB: string[]): string {
  if (serversA.length === 0 || serversB.length === 0) return ''
  const setB = new Set(serversB)
  for (const host of serversA) {
    if (host && setB.has(host)) return host
  }
  return ''
}

export function clearSiblingSshMachineCache(): void {
  identityCache.clear()
}

async function fetchSshMachineIdentity(conn: DesktopConnectionSummary): Promise<SshMachineIdentity | null> {
  const cached = identityCache.get(conn.id)
  if (cached && Date.now() - cached.fetchedAt < IDENTITY_CACHE_TTL_MS) {
    return cached.value
  }
  try {
    const { data } = await api.get<{
      device_id?: string
      machine_name?: string
      connections?: Array<{ kind?: string; server?: string }>
    }>('/api/desktop-connections', {
      connection: conn.id,
      skipSessionContext: true,
    })
    const deviceId = (data?.device_id || '').trim()
    if (!deviceId) {
      identityCache.set(conn.id, { fetchedAt: Date.now(), value: null })
      return null
    }
    const value: SshMachineIdentity = {
      connectionId: conn.id,
      deviceId,
      machineName: (conn.name || data?.machine_name || 'SSH machine').trim(),
      companyServers: extractCompanyServerHosts(data?.connections),
    }
    identityCache.set(conn.id, { fetchedAt: Date.now(), value })
    return value
  } catch {
    return cached?.value ?? null
  }
}

/**
 * Resolve sibling SSH machines that are signed in to the same company server as `currentConnId`.
 * Machines on different company servers (or without a shared company server) are excluded (#7411).
 */
export async function fetchSiblingSshMachines(
  currentConnId: string,
  connections: DesktopConnectionSummary[] | null | undefined,
): Promise<SiblingSshLookupResult> {
  const sshConns = (connections || []).filter(c => c.kind === 'ssh' && c.id)
  const currentConn = sshConns.find(c => c.id === currentConnId)
  if (!currentConn) {
    return { current: null, siblings: [] }
  }
  const otherConns = sshConns.filter(c => c.id !== currentConnId)
  if (otherConns.length === 0) {
    const current = await fetchSshMachineIdentity(currentConn)
    return { current, siblings: [] }
  }
  const [current, ...others] = await Promise.all([
    fetchSshMachineIdentity(currentConn),
    ...otherConns.map(c => fetchSshMachineIdentity(c)),
  ])
  if (!current || current.companyServers.length === 0) {
    return { current, siblings: [] }
  }
  const siblings: SiblingSshMachine[] = []
  for (const peer of others) {
    if (!peer || peer.deviceId === current.deviceId) continue
    const shared = sharedCompanyServerHost(current.companyServers, peer.companyServers)
    if (!shared) continue
    siblings.push({
      connectionId: peer.connectionId,
      deviceId: peer.deviceId,
      machineName: peer.machineName,
      companyServer: shared,
    })
  }
  return { current, siblings }
}
