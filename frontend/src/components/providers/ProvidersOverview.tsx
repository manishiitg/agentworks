import { useEffect, useState } from 'react'
import { openOnServerWebsite } from '../../utils/openOnServerWebsite'
import { Download, KeyRound, Loader2, Plus, Power, RefreshCw, Server, Terminal } from 'lucide-react'
import api from '../../services/api'
import { desktopRequest, getSSHMachineHealth, restartSSHMachine, type DesktopConnection, type SSHMachineHealth, type SSHSandboxStatus } from '../../services/desktopConnections'
import { SSHSandboxBadge, SSHSandboxFixDrawer } from '../../products/work/SSHSandboxStatusCard'
import { SSHMachineHealthMetrics, SSHMachineLogsDrawer, formatBytesGB } from '../../products/work/SSHMachineHealthSection'
import { MachineAIAccountsModal } from '../../products/work/MachineAITools'
import { MachineChatsImportPanel, type MachineChatsScan } from '../../products/work/MachineChatsImportPanel'
import type { ProviderManifestEntry } from '../../services/llm-config-api'
import { codingProviderName } from '../../utils/codingProviderName'
import { takePendingServerAddress } from '../workspace/ConnectedServersMenuItem'
import { serversChanged, useDesktopSignIn } from '../../hooks/useDesktopSignIn'
import { getRawActiveWorkspaceId } from '../../utils/desktopConnection'
import { desktopLabels } from '../../utils/desktopPlatform'

/** One box of the overview, as the Mac's backend decides it (desktop_overview.go). */
type OverviewCell = { state: 'ready' | 'sign_in' | 'off' | 'absent'; use?: string; detail?: string; action?: string }
type OverviewPlace = {
  id: string
  name: string
  kind?: 'server' | 'ssh' | string
  target?: string
  signed_in_as?: string
  /** The server's address (organization servers), for Sign in again. */
  server?: string
  accent_color?: string
  /** The server answered at all (any status). */
  reachable: boolean
  /** What the card says, decided by the backend (desktop_overview.go overviewServerStatus). */
  status?: 'connected' | 'sign_in' | 'status_unavailable' | 'unreachable'
  sandbox?: SSHSandboxStatus
}
type Overview = { places: OverviewPlace[]; cells: Record<string, Record<string, OverviewCell>> }

function useOverview(providers: ProviderManifestEntry[]) {
  const [overview, setOverview] = useState<Overview | null>(null)
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(false)
  const ids = providers.map(provider => provider.id).join(',')
  const load = () => {
    if (!ids) return
    setLoading(true); setError('')
    desktopRequest<Overview>(`/overview?providers=${encodeURIComponent(ids)}`)
      .then(setOverview)
      .catch(loadError => setError(loadError instanceof Error ? loadError.message : 'Could not load.'))
      .finally(() => setLoading(false))
  }
  useEffect(load, [ids])
  useEffect(() => {
    window.addEventListener('provider-connections-changed', load)
    return () => window.removeEventListener('provider-connections-changed', load)
  }, [ids])
  return { overview, error, loading, reload: load }
}

/** The connected servers, one card each: who you are there and the AI accounts that are on there for you. Servers
 *  are connected and disconnected right here. */
export function ServersOverview({ providers }: { providers: ProviderManifestEntry[] }) {
  const { overview, error, loading, reload } = useOverview(providers)
  const servers = (overview?.places ?? []).filter(place => place.id !== 'local')
  const name = (id: string) => codingProviderName(providers.find(provider => provider.id === id) ?? { id, display_name: id } as ProviderManifestEntry)
  const [actionError, setActionError] = useState('')
  // Disconnect asks on the card itself (a browser confirm can be blocked in the app window).
  const [confirming, setConfirming] = useState<string | null>(null)
  const [expandedSandbox, setExpandedSandbox] = useState<Record<string, boolean>>({})
  const [sandboxOverrides, setSandboxOverrides] = useState<Record<string, SSHSandboxStatus>>({})
  const [sshHealth, setSSHHealth] = useState<Record<string, SSHMachineHealth>>({})
  const [sshChatCounts, setSSHChatCounts] = useState<Record<string, number>>({})
  const [chatsImportOpen, setChatsImportOpen] = useState<Record<string, boolean>>({})
  const [logsOpen, setLogsOpen] = useState<Record<string, boolean>>({})
  const [accountsModalServer, setAccountsModalServer] = useState<DesktopConnection | null>(null)
  const [confirmRestart, setConfirmRestart] = useState<string | null>(null)
  const [restarting, setRestarting] = useState<Record<string, boolean>>({})

  const onlineSSHIds = servers.filter(s => s.kind === 'ssh' && s.reachable).map(s => s.id).join(',')
  const loadSSHHealth = () => {
    const ids = onlineSSHIds ? onlineSSHIds.split(',') : []
    for (const id of ids) {
      void getSSHMachineHealth(id)
        .then(data => setSSHHealth(prev => ({ ...prev, [id]: data })))
        .catch(() => {})
      void api.get<MachineChatsScan>('/api/agent-profiles/work/machine-chats', { connection: id })
        .then(({ data }) => setSSHChatCounts(prev => ({ ...prev, [id]: data?.total_chats || 0 })))
        .catch(() => {})
    }
  }
  useEffect(loadSSHHealth, [onlineSSHIds])

  const doRestart = async (id: string) => {
    setConfirmRestart(null)
    setActionError('')
    setRestarting(prev => ({ ...prev, [id]: true }))
    try {
      await restartSSHMachine(id)
      serversChanged()
      void getSSHMachineHealth(id)
        .then(data => setSSHHealth(prev => ({ ...prev, [id]: data })))
        .catch(() => {})
    } catch (cause) {
      setActionError(cause instanceof Error ? cause.message : 'Could not restart the service.')
    } finally {
      setRestarting(prev => ({ ...prev, [id]: false }))
    }
  }
  const disconnect = async (id: string) => {
    setConfirming(null); setActionError('')
    try {
      await desktopRequest(`/${encodeURIComponent(id)}`, 'DELETE')
      if (getRawActiveWorkspaceId() === id) void window.electronAPI?.openDesktopConnection?.('local', '/')
      serversChanged()
    }
    catch (disconnectError) { setActionError(disconnectError instanceof Error ? disconnectError.message : 'Could not disconnect.') }
  }
  return (
    <div>
      <h2 className="text-xl font-semibold text-gray-950 dark:text-white">Servers</h2>
      <p className="mt-1 mb-5 text-sm text-muted-foreground">The organization servers this {desktopLabels().shortName === 'Mac' ? 'Mac' : 'desktop'} app is connected to. Their projects show in your project list with a cloud next to the name.</p>
      {(error || actionError) && <p role="alert" className="mb-4 rounded-lg bg-red-50 px-3 py-2 text-xs text-red-700 dark:bg-red-500/10 dark:text-red-300">{actionError || error}</p>}
      {!overview && loading && <p className="flex items-center gap-2 text-sm text-gray-500"><Loader2 className="h-4 w-4 animate-spin" />Checking your servers…</p>}
      <div className="grid gap-4">
        {servers.map(server => {
          const isSSH = server.kind === 'ssh'
          const sandbox = sandboxOverrides[server.id] ?? server.sandbox
          const isReducedSandbox = isSSH && Boolean(sandbox) && sandbox!.level !== 'full'
          const drawerOpen = Boolean(expandedSandbox[server.id])
          const health = isSSH ? sshHealth[server.id] : undefined
          const unimportedChats = isSSH ? sshChatCounts[server.id] : undefined
          const isChatsOpen = Boolean(chatsImportOpen[server.id])
          const isRestarting = Boolean(restarting[server.id])
          const isLogsOpen = Boolean(logsOpen[server.id])
          const on = Object.entries(overview?.cells ?? {})
            .map(([id, byPlace]) => ({ id, cell: byPlace[server.id] }))
            .filter(entry => entry.cell?.state === 'ready')
          return (
            <section key={server.id} className="rounded-xl border border-border p-4">
              <div className="flex flex-wrap items-center gap-3">
                <span className="relative grid h-9 w-9 place-items-center rounded-lg bg-muted text-muted-foreground">
                  <Server className="h-4 w-4" />
                  {server.accent_color && (
                    <span className="absolute -right-0.5 -top-0.5 h-2.5 w-2.5 rounded-full ring-2 ring-background" style={{ backgroundColor: server.accent_color }} aria-hidden="true" />
                  )}
                </span>
                <div className="min-w-0">
                  <div className="flex flex-wrap items-center gap-2">
                    <p className="font-semibold text-foreground">{server.name}</p>
                    {isSSH && sandbox && <SSHSandboxBadge sandbox={sandbox} />}
                    {isSSH && server.reachable && health && health.disk_used_percent >= 90 && (
                      <span className="inline-flex items-center rounded-full border border-destructive/30 bg-destructive/10 px-2 py-0.5 text-[11px] font-medium text-destructive">
                        Low disk ({formatBytesGB(health.disk_free_bytes)} free)
                      </span>
                    )}
                  </div>
                  <p className="text-xs text-muted-foreground">
                    {isRestarting
                      ? <span className="text-primary">● Restarting service…</span>
                      : server.status === 'connected'
                        ? <span className="text-emerald-600 dark:text-emerald-400">● Connected</span>
                        : server.status === 'sign_in'
                          ? <span className="text-amber-600 dark:text-amber-400">● Signed out</span>
                          : server.status === 'status_unavailable'
                            ? <span className="text-amber-600 dark:text-amber-400">● Connected, AI account status unavailable</span>
                            : <span className="text-amber-600 dark:text-amber-400">● {isSSH ? 'Offline' : 'Cannot reach'}</span>}
                    {!isRestarting && server.status === 'sign_in' && server.server && (
                      <button type="button" onClick={() => window.dispatchEvent(new CustomEvent(SIGN_IN_AGAIN_EVENT, { detail: { server: server.server, id: server.id } }))} className="ml-1.5 font-medium text-primary hover:underline">
                        Sign in again
                      </button>
                    )}
                    {!isRestarting && server.status !== 'connected' && server.status !== 'sign_in' && (
                      <button type="button" disabled={loading} onClick={reload} className="ml-1.5 font-medium text-primary hover:underline disabled:opacity-50">
                        {loading ? 'Checking…' : 'Check again'}
                      </button>
                    )}
                    {isSSH ? (
                      <>
                        {server.target && <> · {server.target}</>}
                        {health?.version && <> · {health.version}</>}
                        {sandbox && <> · {sandbox.level === 'full' ? 'Commands & files sandboxed' : 'File limits only'}</>}
                      </>
                    ) : (
                      server.signed_in_as && <> · {server.status === 'sign_in' ? 'was' : ''} signed in as {server.signed_in_as}</>
                    )}
                  </p>
                </div>
                <div className="ml-auto flex flex-wrap gap-2">
                  {isSSH && (
                    <>
                      <button
                        type="button"
                        disabled={isRestarting}
                        data-testid={`ssh-import-chats-${server.id}`}
                        onClick={() => setChatsImportOpen(prev => ({ ...prev, [server.id]: !prev[server.id] }))}
                        className={`inline-flex items-center gap-1 rounded-lg px-2.5 py-1.5 text-xs font-medium disabled:opacity-50 ${
                          server.reachable && unimportedChats && unimportedChats > 0 && !isChatsOpen
                            ? 'bg-primary text-primary-foreground hover:opacity-90'
                            : 'border border-border bg-background text-foreground hover:bg-muted'
                        }`}
                      >
                        <Download className="h-3.5 w-3.5" aria-hidden="true" />
                        {unimportedChats && unimportedChats > 0 ? `Import chats (${unimportedChats})` : unimportedChats === 0 ? 'Chats synced' : 'Import chats'}
                      </button>
                      <button
                        type="button"
                        disabled={!server.reachable || isRestarting}
                        onClick={() => setAccountsModalServer({ id: server.id, name: server.name, server: '', kind: 'ssh' })}
                        className="inline-flex items-center gap-1 rounded-lg border border-border bg-background px-2.5 py-1.5 text-xs font-medium text-foreground hover:bg-muted disabled:opacity-50"
                      >
                        <KeyRound className="h-3.5 w-3.5" aria-hidden="true" />
                        AI accounts
                      </button>
                      <button
                        type="button"
                        disabled={!server.reachable || isRestarting}
                        onClick={() => setLogsOpen(prev => ({ ...prev, [server.id]: !prev[server.id] }))}
                        className="inline-flex items-center gap-1 rounded-lg border border-border bg-background px-2.5 py-1.5 text-xs font-medium text-foreground hover:bg-muted disabled:opacity-50"
                      >
                        <Terminal className="h-3.5 w-3.5" aria-hidden="true" />
                        {isLogsOpen ? 'Hide logs' : 'Logs'}
                      </button>
                      <button
                        type="button"
                        disabled={!server.reachable || isRestarting}
                        onClick={() => setConfirmRestart(confirmRestart === server.id ? null : server.id)}
                        className="inline-flex items-center gap-1 rounded-lg border border-border bg-background px-2.5 py-1.5 text-xs font-medium text-foreground hover:bg-muted disabled:opacity-50"
                      >
                        {isRestarting ? <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" /> : <Power className="h-3.5 w-3.5" aria-hidden="true" />}
                        Restart
                      </button>
                      <button
                        type="button"
                        disabled={!server.reachable || isRestarting}
                        title={`Refresh health for ${server.name}`}
                        aria-label={`Refresh health for ${server.name}`}
                        onClick={() => void getSSHMachineHealth(server.id).then(data => setSSHHealth(prev => ({ ...prev, [server.id]: data }))).catch(() => {})}
                        className="inline-flex items-center justify-center rounded-lg border border-border bg-background px-2 py-1.5 text-xs text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"
                      >
                        <RefreshCw className="h-3.5 w-3.5" aria-hidden="true" />
                      </button>
                    </>
                  )}
                  {isReducedSandbox && (
                    <button
                      type="button"
                      onClick={() => setExpandedSandbox(prev => ({ ...prev, [server.id]: !prev[server.id] }))}
                      className="rounded-lg border border-amber-500/40 bg-background px-3 py-1.5 text-xs font-medium text-foreground hover:bg-muted"
                    >
                      {drawerOpen ? 'Hide fix' : 'Fix sandbox'}
                    </button>
                  )}
                  {!isSSH && (
                    <button type="button" onClick={() => void openOnServerWebsite(server.id)} className="rounded-lg border border-border px-3 py-1.5 text-xs">Open website</button>
                  )}
                  {confirming === server.id
                    ? <>
                      <button type="button" onClick={() => void disconnect(server.id)} className="rounded-lg bg-destructive px-3 py-1.5 text-xs font-medium text-destructive-foreground hover:opacity-90">Disconnect {server.name}</button>
                      <button type="button" onClick={() => setConfirming(null)} className="rounded-lg border border-border px-3 py-1.5 text-xs">Cancel</button>
                    </>
                    : <button type="button" onClick={() => setConfirming(server.id)} className="rounded-lg border border-border px-3 py-1.5 text-xs text-muted-foreground hover:text-destructive">Disconnect</button>}
                </div>
              </div>
              {isSSH && server.reachable && !isRestarting && health && (
                <SSHMachineHealthMetrics health={health} />
              )}
              {isSSH && confirmRestart === server.id && (
                <div data-testid="ssh-restart-confirm" className="mt-3 flex flex-wrap items-center justify-between gap-2 rounded-lg border border-amber-500/35 bg-amber-500/10 px-3 py-2 text-xs">
                  <span className="text-foreground">
                    Restart AgentWorks service on <strong>{server.name}</strong>? {health && health.active_chats > 0 ? `${health.active_chats} active chats will briefly pause and reconnect.` : 'Takes a few seconds.'}
                  </span>
                  <div className="flex items-center gap-1.5">
                    <button type="button" onClick={() => void doRestart(server.id)} className="rounded-md bg-destructive px-2.5 py-1 text-xs font-medium text-destructive-foreground hover:opacity-90">Restart service</button>
                    <button type="button" onClick={() => setConfirmRestart(null)} className="rounded-md border border-border bg-background px-2.5 py-1 text-xs hover:bg-muted">Cancel</button>
                  </div>
                </div>
              )}
              {isSSH && isChatsOpen && (
                <div className="mt-3 border-t border-border pt-3">
                  <MachineChatsImportPanel
                    connectionId={server.id}
                    machineName={server.name}
                    online={server.reachable}
                    onReconnect={reload}
                    onImported={res => {
                      if (res.errors.length === 0) {
                        setSSHChatCounts(prev => ({ ...prev, [server.id]: 0 }))
                      }
                    }}
                  />
                </div>
              )}
              {isSSH && server.reachable && isLogsOpen && (
                <SSHMachineLogsDrawer connectionId={server.id} machineName={server.name} />
              )}
              {isReducedSandbox && drawerOpen && sandbox && (
                <SSHSandboxFixDrawer
                  connectionId={server.id}
                  machineName={server.name}
                  online={server.reachable}
                  sandbox={sandbox}
                  onUpdated={next => {
                    setSandboxOverrides(prev => ({ ...prev, [server.id]: next }))
                    if (next.level === 'full') {
                      setExpandedSandbox(prev => ({ ...prev, [server.id]: false }))
                    }
                  }}
                />
              )}
              {on.length > 0 && <div className="mt-4 flex flex-wrap gap-2">
                {on.map(entry => <span key={entry.id} className="rounded-lg border border-border px-2.5 py-1.5 text-xs"><strong className="font-medium">{name(entry.id)}</strong> <span className="text-emerald-600 dark:text-emerald-400">✓ {entry.cell!.use === 'Yours' ? 'your account' : entry.cell!.use === 'Company + yours' ? 'company + yours' : 'company'}</span></span>)}
              </div>}
            </section>
          )
        })}
        <ConnectServerForm />
      </div>
      {accountsModalServer && (
        <MachineAIAccountsModal
          server={accountsModalServer}
          onClose={() => setAccountsModalServer(null)}
          onChanged={() => serversChanged()}
        />
      )}
    </div>
  )
}

/** A signed-out server card asks the Connect form to sign in to that address again (same server and person: the
 *  saved connection is replaced, not duplicated). */
const SIGN_IN_AGAIN_EVENT = 'servers-sign-in-again'

/** Connect a server: its address, then sign in in the browser; the server's card appears when that finishes. */
export function ConnectServerForm({ onConnected }: { onConnected?: () => void } = {}) {
  const [server, setServer] = useState(() => takePendingServerAddress())
  const { busy, pending, error, connect } = useDesktopSignIn(() => { setServer(''); onConnected?.() })
  useEffect(() => {
    const prefill = (event: Event) => { const address = (event as CustomEvent<{ server?: string }>).detail?.server; if (address) setServer(address) }
    window.addEventListener('show-servers-page', prefill)
    return () => window.removeEventListener('show-servers-page', prefill)
  }, [])
  // Sign in again from a signed-out server card: start the browser sign-in for that address right away.
  useEffect(() => {
    const again = (event: Event) => {
      const { server: address, id } = (event as CustomEvent<{ server?: string; id?: string }>).detail ?? {}
      if (address && !pending && !busy) { setServer(address); void connect(address, id) }
    }
    window.addEventListener(SIGN_IN_AGAIN_EVENT, again)
    return () => window.removeEventListener(SIGN_IN_AGAIN_EVENT, again)
  })
  return (
    <form noValidate onSubmit={event => { event.preventDefault(); if (server.trim()) void connect(server) }} className="rounded-xl border border-dashed border-border p-4">
      <p className="flex items-center gap-2 text-sm font-medium text-foreground"><Plus className="h-4 w-4" />Connect a server</p>
      <p className="mt-1 text-xs text-muted-foreground">Paste any link from your server's website, then sign in in your browser.</p>
      <div className="mt-3 flex flex-wrap gap-2">
        <input type="url" value={server} onChange={event => setServer(event.target.value)} placeholder="https://agents.example.com" disabled={busy || !!pending} aria-label="Server address"
          className="min-w-64 flex-1 rounded-lg border border-input bg-background px-3 py-2 text-sm text-foreground" />
        <button disabled={busy || !!pending || !server.trim()} className="rounded-lg bg-primary px-3 py-2 text-sm font-medium text-primary-foreground hover:bg-primary/90 disabled:opacity-50">{pending ? 'Waiting for sign-in…' : busy ? 'Opening…' : 'Sign in with browser'}</button>
      </div>
      {pending && <p role="status" className="mt-2 text-xs text-muted-foreground">Finish signing in in your browser; this updates by itself.</p>}
      {error && <p role="alert" className="mt-2 text-xs text-destructive">{error}</p>}
    </form>
  )
}
