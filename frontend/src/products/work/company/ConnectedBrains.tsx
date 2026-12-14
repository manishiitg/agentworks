import { useEffect, useState } from 'react'
import { ExternalLink } from 'lucide-react'
import api, { type AuthUser } from '../../../services/api'
import { connectedLocations, useConnectedWorkStore } from '../../../stores/useConnectedWorkStore'
import { BrainMark } from '../../knowledgebase/BrainMark'

const lastReason = new Map<string, string>()

// The Mac's own /auth/me and the saved connection's login snapshot cannot
// decide whether this person has Brain on a particular company server.
function ServerBrain({ id, label, connected, className }: {
  id: string; label: string; connected: boolean; className: string
}) {
  const [shown, setShown] = useState(false)
  const [failed, setFailed] = useState(false)
  useEffect(() => {
    const controller = new AbortController()
    const update = (reason: string) => {
      if (controller.signal.aborted) return
      const visible = reason === 'allowed'
      setShown(visible)
      if (lastReason.get(id) === reason) return
      lastReason.set(id, reason)
      console.info(`[PRODUCT_SURFACE] event=brain_entry connection=${id} shown=${visible} reason=${reason}`)
    }
    if (!connected) update('disconnected')
    else void api.get<AuthUser>('/api/auth/me', { connection: id, skipSessionContext: true, signal: controller.signal })
      .then(({ data }) => update(data.brain_available === true ? 'allowed' : 'not_available'))
      .catch(() => update('unreachable'))
    return () => controller.abort()
  }, [connected, id])

  if (!connected || !shown) return null
  return <>
    <button type="button" className={className} onClick={() => {
      void window.electronAPI?.openDesktopConnection?.(id, '/brain').catch(() => setFailed(true))
    }}><BrainMark className="h-3.5 w-3.5" />{label}<ExternalLink aria-hidden="true" className="h-3 w-3 opacity-60" /></button>
    {failed && <span role="alert" className="text-xs">Could not open Brain. Restart the Mac app and try again.</span>}
  </>
}

export function ConnectedBrains({ className }: { className: string }) {
  const servers = useConnectedWorkStore(connectedLocations).filter(c => c.id !== 'local' && c.kind !== 'ssh' && !c.ssh)
  const inventory = useConnectedWorkStore(state => state.inventory)
  return <>{servers.map(c => <ServerBrain key={c.id + ':' + c.user?.id} id={c.id} className={className}
    connected={inventory[c.id]?.status === 'connected'} label={servers.length > 1 ? 'Brain · ' + (c.name || c.server) : 'Brain'} />)}</>
}
