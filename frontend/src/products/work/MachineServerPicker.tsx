import { useEffect, useRef, useState } from 'react'
import { desktopMachineRequest, startSSHServerSignIn } from '../../services/desktopConnections'
import { useConnectedWorkStore } from '../../stores/useConnectedWorkStore'
import { openConnectedServers } from '../../components/workspace/ConnectedServersMenuItem'
import { desktopLabels } from '../../utils/desktopPlatform'

function hostOf(server: string) {
  try { return new URL(server).host } catch { return server }
}

/**
 * An SSH machine's one company server: picked from this Mac's own servers (no address to type),
 * then the machine signs in as the person in their browser, so it keeps working with the Mac off.
 */
export function MachineServerPicker({ sshConnectionId, machineName, projectServer, onLinked }: {
  sshConnectionId: string
  machineName: string
  /** The company server the project it is added from uses: the machine signs in to that one, with no choice (#6753). */
  projectServer?: string
  onLinked?: () => void
}) {
  const allConnections = useConnectedWorkStore(state => state.connections)
  const servers = allConnections.filter(item => item.id !== 'local' && item.kind !== 'ssh' && item.server)
  const [server, setServer] = useState('')
  const [pending, setPending] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const [linkedTo, setLinkedTo] = useState('')
  const [error, setError] = useState('')
  const picked = projectServer || server || servers[0]?.server || ''
  const linkedRef = useRef(onLinked)
  linkedRef.current = onLinked
  // What the machine is already signed in to. Unread (an older or busy machine) just leaves the sign-in to press.
  const [checking, setChecking] = useState(Boolean(projectServer))
  const [otherServer, setOtherServer] = useState('')
  useEffect(() => {
    if (!projectServer) return
    let disposed = false
    void desktopMachineRequest<{ connections?: Array<{ server?: string; kind?: string }> }>(sshConnectionId)
      .then(data => {
        if (disposed) return
        const hosts = (data.connections || []).filter(item => item.kind !== 'ssh' && item.server).map(item => hostOf(item.server!))
        const same = hosts.includes(hostOf(projectServer))
        if (same) { setLinkedTo(projectServer); linkedRef.current?.() }
        else if (hosts.length > 0) setOtherServer(hosts[0])
        console.info('[CREW_PLACE]', { event: 'machine_server', connection: sshConnectionId, project_server: hostOf(projectServer), state: same ? 'already_signed_in' : hosts.length > 0 ? 'other_server' : 'needs_sign_in' })
      })
      .catch(() => { if (!disposed) console.info('[CREW_PLACE]', { event: 'machine_server', connection: sshConnectionId, project_server: hostOf(projectServer), state: 'unread' }) })
      .finally(() => { if (!disposed) setChecking(false) })
    return () => { disposed = true }
  }, [sshConnectionId, projectServer])

  useEffect(() => {
    if (!pending) return
    let disposed = false
    let timer: ReturnType<typeof setTimeout>
    const check = async () => {
      try {
        const data = await desktopMachineRequest<{ connection_id: string; error: string }>(sshConnectionId, `/sign-in/${pending}`)
        if (disposed) return
        if (data.error) throw new Error(data.error)
        if (data.connection_id) { setPending(null); setLinkedTo(picked); linkedRef.current?.(); return }
        timer = setTimeout(() => void check(), 1500)
      } catch (cause) {
        if (!disposed) { setPending(null); setError(`${machineName} didn't finish signing in to ${hostOf(picked)}. Approve it in your browser, or press ${projectServer ? 'Sign in' : 'Link'} again. (${(cause as Error).message})`) }
      }
    }
    void check()
    return () => { disposed = true; clearTimeout(timer) }
  }, [pending, sshConnectionId, machineName, picked])

  const link = async () => {
    if (!picked) return
    setBusy(true); setError('')
    try {
      const result = await startSSHServerSignIn(sshConnectionId, picked)
      setPending(result.state)
      if (window.electronAPI?.openExternal) await window.electronAPI.openExternal(result.url)
      else window.open(result.url, '_blank', 'noopener,noreferrer')
    } catch (cause) { setError((cause as Error).message) }
    finally { setBusy(false) }
  }

  if (linkedTo) return <p className="text-xs text-muted-foreground">Linked to {hostOf(linkedTo)}. Every project on {machineName} can use it.</p>
  if (checking) return <p className="text-xs text-muted-foreground">Checking…</p>
  if (otherServer && projectServer) return <p className="text-xs text-muted-foreground">{machineName} uses {otherServer}. This project uses {hostOf(projectServer)}, so its chats can't run on {machineName}.</p>
  if (!projectServer && servers.length === 0) {
    return <p className="text-xs text-muted-foreground">
      {desktopLabels().ThisComputer} isn't linked to an organization server yet, so {machineName} works on its own.{' '}
      <button type="button" className="text-primary hover:underline" onClick={() => openConnectedServers()}>Connect {desktopLabels().thisComputer} to a server</button>
    </p>
  }
  return <div className="space-y-1.5">
    <div className="flex items-center gap-2">
      {projectServer ? <span className="min-w-0 flex-1 truncate text-sm">{hostOf(projectServer)}</span> : <select aria-label={`Organization server for ${machineName}`} value={picked} onChange={event => setServer(event.target.value)} disabled={busy || !!pending}
        className="min-w-0 flex-1 rounded-lg border border-border bg-background px-2 py-1.5 text-sm">
        {servers.map(item => <option key={item.id} value={item.server}>{hostOf(item.server)}</option>)}
      </select>}
      <button type="button" disabled={busy || !!pending || !picked} onClick={() => void link()}
        className="shrink-0 rounded-lg bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground hover:bg-primary/90 disabled:opacity-50">
        {pending ? 'Waiting…' : busy ? 'Opening…' : projectServer ? 'Sign in' : 'Link'}
      </button>
    </div>
    <p role={pending ? 'status' : undefined} className="text-xs text-muted-foreground">
      {pending ? 'Approve in your browser. This updates by itself.' : `${machineName} signs in as you, so Team and your phone work with this Mac off.`}
    </p>
    {error && <p role="alert" className="text-xs text-red-600 dark:text-red-400">{error}</p>}
  </div>
}
