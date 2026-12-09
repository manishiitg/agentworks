import { useEffect, useState } from 'react'
import api from '../../services/api'
import { hasDesktopConnections } from '../../stores/useConnectedWorkStore'
import { captureChatIdentity, isChatIdentityCurrent, onChatIdentityInvalidate } from '../../utils/chatIdentity'
import { getRawActiveWorkspaceId } from '../../utils/desktopConnection'

export type MacCrewBinding = { connection_id?: string; peer_server?: string; peer_project_id: string; editing: 'local' | 'server'; pending_action?: 'update' | 'local' | 'download' }

const refusedMacCrewProjects = new Set<string>()
onChatIdentityInvalidate(() => { refusedMacCrewProjects.clear() })
if (typeof window !== 'undefined') {
  window.addEventListener('agentworks:team-updated', event => {
    const detail = (event as CustomEvent<{ own?: boolean; project?: string } | undefined>).detail
    if (!detail?.own) return
    if (detail.project) refusedMacCrewProjects.delete(`${captureChatIdentity()}:${detail.project}`)
    else refusedMacCrewProjects.clear()
  })
}

/** The Mac app's own copy of where this Crew lives (owner, 3 Nov): the server's pair says it; this only reads it. */
export function useMacCrew(projectId?: string, pollMs = 5000) {
  const [binding, setBinding] = useState<MacCrewBinding | null>()
  const [reload, setReload] = useState(0)
  const enabled = Boolean(projectId) && hasDesktopConnections() && getRawActiveWorkspaceId() === 'local'
  useEffect(() => {
    setBinding(undefined)
    if (!enabled || !projectId) return
    const abort = new AbortController()
    const identity = captureChatIdentity()
    const key = `${identity}:${projectId}`
    let timer: number | undefined
    let inFlight = false
    let stopped = refusedMacCrewProjects.has(key)
    const stopPolling = () => {
      stopped = true
      if (timer !== undefined) {
        window.clearInterval(timer)
        timer = undefined
      }
    }
    const load = () => {
      if (inFlight || stopped || !isChatIdentityCurrent(identity)) return
      inFlight = true
      void api.get<{ binding: MacCrewBinding | null }>(`/api/crew-sync/${encodeURIComponent(projectId)}`, { signal: abort.signal, skipSessionContext: true })
        .then(({ data }) => {
          if (!abort.signal.aborted && isChatIdentityCurrent(identity)) {
            refusedMacCrewProjects.delete(key)
            setBinding(data.binding)
          }
        })
        .catch((cause) => {
          const status = (cause as { response?: { status?: number }; status?: number } | null | undefined)?.response?.status
            ?? (cause as { status?: number } | null | undefined)?.status
          if (status === 401 || status === 403 || status === 404) {
            if (isChatIdentityCurrent(identity)) refusedMacCrewProjects.add(key)
            stopPolling()
          }
        })
        .finally(() => { inFlight = false })
    }
    if (!stopped) {
      load()
      if (!stopped) {
        timer = window.setInterval(() => { if (!document.hidden) load() }, pollMs)
      }
    }
    return () => { stopPolling(); abort.abort() }
  }, [enabled, projectId, pollMs, reload])
  const online = binding?.editing === 'server'
  return { enabled, binding, loaded: binding !== undefined, livesOnMac: enabled && binding !== undefined && !online, online, refresh: () => { if (projectId) refusedMacCrewProjects.delete(`${captureChatIdentity()}:${projectId}`); setReload(value => value + 1) } }
}

/** Functions, webhooks and dashboard links work only online (owner, 3 Nov). The whole-Crew move is removed (owner, 13 Nov), so
 * they need a Crew that lives on the server. */
export function OnlineOnlyNote({ projectId }: { projectId?: string }) {
  const { livesOnMac } = useMacCrew(projectId, 15000)
  if (!livesOnMac) return null
  return <div role="note" className="flex items-center gap-2 rounded-md border border-border bg-muted/40 p-2 text-xs">
    <span className="flex-1">Works only in a project on the server, not in a project on this Mac.</span>
  </div>
}
