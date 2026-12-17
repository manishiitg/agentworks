import { useEffect, useMemo, useState } from 'react'
import api, { type AuthUser } from '../../../services/api'
import { connectedLocations, useConnectedWorkStore } from '../../../stores/useConnectedWorkStore'
import { BrainMark } from '../../knowledgebase/BrainMark'
import { openOrganizationBrainPanel } from './companyPageStore'

export interface ConnectedBrainServer {
  id: string
  label: string
}

const lastReason = new Map<string, string>()

function logBrainEntry(id: string, reason: string) {
  if (lastReason.get(id) === reason) return
  lastReason.set(id, reason)
  console.info(`[PRODUCT_SURFACE] event=brain_entry connection=${id} shown=${reason === 'allowed'} reason=${reason}`)
}

/**
 * Brain always belongs to a connected network, never the local Mac runtime (owner, 17 Dec 2026).
 * Check each connected company server's /api/auth/me without switching the desktop session.
 */
export function useConnectedBrainServers(enabled: boolean): { servers: ConnectedBrainServer[]; loading: boolean; hasConnectedNetwork: boolean } {
  const allConnections = useConnectedWorkStore(connectedLocations)
  const inventory = useConnectedWorkStore(state => state.inventory)
  const candidates = useMemo(
    () => allConnections.filter(c => c.id !== 'local' && c.kind !== 'ssh' && !c.ssh),
    [allConnections],
  )
  const hasConnectedNetwork = useMemo(
    () => candidates.some(c => inventory[c.id]?.status === 'connected'),
    [candidates, inventory],
  )
  const probeKey = useMemo(
    () => candidates.map(c => `${c.id}:${c.user?.id || ''}:${inventory[c.id]?.status || ''}`).join('|'),
    [candidates, inventory],
  )
  const [allowedIds, setAllowedIds] = useState<Record<string, boolean>>({})
  const [loading, setLoading] = useState(false)

  useEffect(() => {
    if (!enabled) {
      setAllowedIds({})
      setLoading(false)
      return
    }
    const controller = new AbortController()
    const connected = candidates.filter(c => inventory[c.id]?.status === 'connected')
    for (const c of candidates) {
      if (inventory[c.id]?.status !== 'connected') logBrainEntry(c.id, 'disconnected')
    }
    if (connected.length === 0) {
      setAllowedIds({})
      setLoading(false)
      return
    }
    setLoading(true)
    void Promise.all(
      connected.map(async c => {
        try {
          const { data } = await api.get<AuthUser>('/api/auth/me', {
            connection: c.id,
            skipSessionContext: true,
            signal: controller.signal,
          })
          const allowed = data.brain_available === true
          if (!controller.signal.aborted) logBrainEntry(c.id, allowed ? 'allowed' : 'not_available')
          return [c.id, allowed] as const
        } catch {
          if (!controller.signal.aborted) logBrainEntry(c.id, 'unreachable')
          return [c.id, false] as const
        }
      }),
    ).then(results => {
      if (controller.signal.aborted) return
      const next: Record<string, boolean> = {}
      for (const [id, allowed] of results) next[id] = allowed
      setAllowedIds(next)
      setLoading(false)
    })
    return () => controller.abort()
  }, [enabled, probeKey])

  const servers = useMemo(
    () => candidates
      .filter(c => inventory[c.id]?.status === 'connected' && allowedIds[c.id] === true)
      .map(c => ({ id: c.id, label: c.name || c.server || c.id })),
    [candidates, inventory, allowedIds],
  )

  return { servers, loading, hasConnectedNetwork }
}

/** Standalone helper button: opens the network's Brain embedded inside Organization › Brain without leaving the app. */
export function ConnectedBrains({ className }: { className: string }) {
  const { servers } = useConnectedBrainServers(true)
  return <>{servers.map(server => (
    <button
      key={server.id}
      type="button"
      className={className}
      title="Open Brain inside Organization"
      onClick={() => {
        console.info(`[PRODUCT_SURFACE] event=brain_open connection=${server.id} target=organization_tab`)
        openOrganizationBrainPanel(undefined, undefined, server.id)
      }}
    >
      <BrainMark className="h-3.5 w-3.5" />
      {servers.length > 1 ? `Brain · ${server.label}` : 'Brain'}
    </button>
  ))}</>
}
