import { useEffect, useRef, useState } from 'react'
import { AlertTriangle, ArrowLeft, Check, CheckCircle2, KeyRound, Loader2, ShieldAlert, ShieldCheck, Terminal, UserPlus, X } from 'lucide-react'
import ModalPortal from '../../components/ui/ModalPortal'
import {
  getSSHAuthSession,
  getSSHBootstrapJob,
  listSSHHosts,
  probeSSHHost,
  sendSSHAuthInput,
  startSSHAuthSession,
  startSSHBootstrap,
  stopSSHAuthSession,
  type DesktopConnection,
  type SSHAuthSession,
  type SSHBootstrapJob,
  type SSHConfigHost,
  type SSHProbeResult,
} from '../../services/desktopConnections'
import { useConnectedWorkStore } from '../../stores/useConnectedWorkStore'

type Stage = 'pick' | 'auth' | 'review' | 'progress'

export function ConnectSSHModal({ onConnected, onClose }: {
  onConnected: (connection: DesktopConnection) => void
  onClose: () => void
}) {
  const [stage, setStage] = useState<Stage>('pick')
  const [hosts, setHosts] = useState<SSHConfigHost[]>([])
  const [sshAvailable, setSSHAvailable] = useState(true)
  const [loadingHosts, setLoadingHosts] = useState(true)

  const [target, setTarget] = useState('')
  const [port, setPort] = useState('')
  const [displayName, setDisplayName] = useState('')
  const [probing, setProbing] = useState(false)
  const [probe, setProbe] = useState<SSHProbeResult | null>(null)
  const [error, setError] = useState('')

  // Root VPS bootstrap options
  const [rootMode, setRootMode] = useState<'create_user' | 'use_existing'>('create_user')
  const [linuxUser, setLinuxUser] = useState('agentworks')
  const [existingUser, setExistingUser] = useState('')
  const [installDeps, setInstallDeps] = useState(true)

  // Interactive PTY auth session state (host key / password / 2FA)
  const [authSession, setAuthSession] = useState<SSHAuthSession | null>(null)
  const [authInput, setAuthInput] = useState('')
  const [sendingAuth, setSendingAuth] = useState(false)
  const authSessionRef = useRef<string | null>(null)

  // Bootstrap job progress
  const [job, setJob] = useState<SSHBootstrapJob | null>(null)

  useEffect(() => {
    let active = true
    void listSSHHosts()
      .then(res => {
        if (!active) return
        setHosts(res.hosts || [])
        setSSHAvailable(res.ssh_available !== false)
      })
      .catch(() => {
        if (active) setHosts([])
      })
      .finally(() => {
        if (active) setLoadingHosts(false)
      })
    return () => { active = false }
  }, [])

  // Cleanup active auth PTY if modal closes early.
  useEffect(() => () => {
    if (authSessionRef.current) {
      void stopSSHAuthSession(authSessionRef.current).catch(() => {})
      authSessionRef.current = null
    }
  }, [])

  const parsedPort = () => {
    const trimmed = port.trim()
    if (!trimmed) return undefined
    const n = Number(trimmed)
    return Number.isInteger(n) && n > 0 && n <= 65535 ? n : undefined
  }

  const runProbe = async (overrideTarget?: string, overridePort?: number) => {
    const chosenTarget = (overrideTarget ?? target).trim()
    if (!chosenTarget) {
      setError('Choose a host from ~/.ssh/config or enter user@host.')
      return
    }
    setProbing(true)
    setError('')
    try {
      const res = await probeSSHHost({ target: chosenTarget, port: overridePort ?? parsedPort() })
      setProbe(res)
      if (res.status === 'ready') {
        if (!displayName.trim() && res.suggested_name) setDisplayName(res.suggested_name)
        if (res.is_root) {
          setLinuxUser(res.default_new_user || 'agentworks')
          setExistingUser(res.existing_users?.[0]?.username || '')
          setRootMode('create_user')
          setInstallDeps((res.missing_deps?.length || 0) > 0)
        }
        setStage('review')
      } else if (res.status === 'auth_required') {
        setStage('auth')
        const started = await startSSHAuthSession({ target: chosenTarget, port: overridePort ?? parsedPort() })
        authSessionRef.current = started.id
        setAuthSession(started)
      } else {
        setError(res.error || 'Could not reach this SSH machine.')
      }
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not check this SSH machine.')
    } finally {
      setProbing(false)
    }
  }

  // Poll interactive SSH auth PTY output.
  useEffect(() => {
    if (stage !== 'auth' || !authSession?.id || authSession.status !== 'running') return
    let active = true
    const timer = window.setInterval(() => {
      void getSSHAuthSession(authSession.id).then(next => {
        if (!active) return
        setAuthSession(next)
        if (next.status === 'done') {
          authSessionRef.current = null
          void runProbe()
        }
      }).catch(() => {})
    }, 500)
    return () => { active = false; window.clearInterval(timer) }
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [stage, authSession?.id, authSession?.status])

  const submitAuthLine = async (value: string) => {
    if (!authSession?.id || sendingAuth) return
    setSendingAuth(true)
    try {
      await sendSSHAuthInput(authSession.id, value + '\n')
      setAuthInput('')
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not send input to SSH.')
    } finally {
      setSendingAuth(false)
    }
  }

  const startSetup = async () => {
    setError('')
    const effectiveLinuxUser = probe?.is_root
      ? (rootMode === 'use_existing' ? existingUser.trim() : linuxUser.trim() || 'agentworks')
      : undefined
    if (probe?.is_root && !effectiveLinuxUser) {
      setError('Choose or enter a non-root Linux username.')
      return
    }
    try {
      const started = await startSSHBootstrap({
        target: target.trim(),
        port: parsedPort(),
        name: displayName.trim() || undefined,
        ...(probe?.is_root ? { root_mode: rootMode, linux_user: effectiveLinuxUser, install_deps: installDeps } : {}),
      })
      setJob(started)
      setStage('progress')
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not start setup.')
    }
  }

  // Poll bootstrap job status.
  useEffect(() => {
    if (stage !== 'progress' || !job?.job_id || job.status !== 'running') return
    let active = true
    const timer = window.setInterval(() => {
      void getSSHBootstrapJob(job.job_id).then(async next => {
        if (!active) return
        setJob(next)
        if (next.status === 'done' && next.connection) {
          await useConnectedWorkStore.getState().refresh(true)
          if (active) onConnected(next.connection)
        }
      }).catch(() => {})
    }, 600)
    return () => { active = false; window.clearInterval(timer) }
  }, [stage, job?.job_id, job?.status, onConnected])

  const busy = probing || (stage === 'progress' && job?.status === 'running')

  return (
    <ModalPortal>
      <div
        role="dialog"
        aria-modal="true"
        aria-labelledby="connect-ssh-title"
        className="fixed inset-0 z-[100] flex items-center justify-center bg-background/70 p-4 backdrop-blur-sm"
        onMouseDown={event => { if (event.target === event.currentTarget && !busy) onClose() }}
        onKeyDown={event => { if (event.key === 'Escape' && !busy) { event.stopPropagation(); onClose() } }}
      >
        <div className="flex max-h-[88vh] w-full max-w-lg flex-col overflow-hidden rounded-xl border border-border bg-popover text-popover-foreground shadow-xl">
          <header className="flex items-start justify-between gap-3 border-b border-border px-5 py-4">
            <div className="flex items-center gap-2.5">
              <div className="flex h-8 w-8 items-center justify-center rounded-lg border border-border bg-muted/60">
                <Terminal className="h-4 w-4 text-foreground" />
              </div>
              <div>
                <h2 id="connect-ssh-title" className="text-base font-semibold">Connect SSH machine</h2>
                <p className="text-xs text-muted-foreground">Run AgentWorks and your Linux coding CLIs over a private SSH tunnel</p>
              </div>
            </div>
            <button type="button" aria-label="Close" disabled={busy} onClick={onClose} className="rounded-md p-1.5 text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-40">
              <X className="h-4 w-4" />
            </button>
          </header>

          <div className="min-h-0 flex-1 space-y-4 overflow-y-auto px-5 py-4">
            {!sshAvailable && (
              <div role="alert" className="flex gap-2.5 rounded-lg border border-destructive/30 bg-destructive/5 p-3 text-xs text-destructive">
                <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" />
                <span>OpenSSH (<code>/usr/bin/ssh</code>) was not found on this computer.</span>
              </div>
            )}

            {stage === 'pick' && (
              <>
                {loadingHosts ? (
                  <p className="flex items-center gap-2 text-xs text-muted-foreground"><Loader2 className="h-3.5 w-3.5 animate-spin" />Reading ~/.ssh/config…</p>
                ) : hosts.length > 0 && (
                  <div>
                    <p className="mb-1.5 text-xs font-medium text-muted-foreground">From ~/.ssh/config</p>
                    <div className="max-h-44 space-y-1 overflow-y-auto rounded-lg border border-border p-1.5">
                      {hosts.map(host => {
                        const selected = target.trim() === host.alias
                        return (
                          <button
                            key={host.alias}
                            type="button"
                            onClick={() => {
                              setTarget(host.alias)
                              setPort(host.port ? String(host.port) : '')
                              setDisplayName(host.alias)
                              setError('')
                            }}
                            className={`flex w-full items-center gap-2.5 rounded-md px-2.5 py-2 text-left text-sm ${selected ? 'bg-primary/10 text-foreground ring-1 ring-primary/40' : 'hover:bg-muted'}`}
                          >
                            <Terminal className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
                            <span className="min-w-0 flex-1">
                              <span className="block truncate font-medium">{host.alias}</span>
                              <span className="block truncate text-xs text-muted-foreground">
                                {[host.user && `${host.user}@`, host.hostname].filter(Boolean).join('') || 'SSH config alias'}
                                {host.port ? ` :${host.port}` : ''}
                                {host.proxy_jump ? ` · via ${host.proxy_jump}` : ''}
                              </span>
                            </span>
                            {host.user === 'root' && (
                              <span className="shrink-0 rounded-full border border-amber-500/40 bg-amber-500/10 px-2 py-0.5 text-[10px] font-medium text-amber-600 dark:text-amber-400">root</span>
                            )}
                            {selected && <Check className="h-4 w-4 shrink-0 text-primary" />}
                          </button>
                        )
                      })}
                    </div>
                  </div>
                )}

                <div className="space-y-3">
                  <div>
                    <label htmlFor="ssh-target-input" className="mb-1 block text-xs font-medium text-foreground">SSH host or alias</label>
                    <div className="flex gap-2">
                      <input
                        id="ssh-target-input"
                        autoFocus
                        value={target}
                        onChange={event => { setTarget(event.target.value); setError('') }}
                        onKeyDown={event => { if (event.key === 'Enter' && target.trim() && !probing) { event.preventDefault(); void runProbe() } }}
                        placeholder="devbox or user@203.0.113.10"
                        className="min-w-0 flex-1 rounded-lg border border-border bg-background px-3 py-2 text-sm outline-none focus:ring-2 focus:ring-ring"
                      />
                      <input
                        aria-label="Port (optional)"
                        value={port}
                        onChange={event => setPort(event.target.value.replace(/[^0-9]/g, ''))}
                        placeholder="Port"
                        className="w-20 rounded-lg border border-border bg-background px-2.5 py-2 text-sm outline-none focus:ring-2 focus:ring-ring"
                      />
                    </div>
                  </div>

                  <div>
                    <label htmlFor="ssh-name-input" className="mb-1 block text-xs font-medium text-foreground">Display name (optional)</label>
                    <input
                      id="ssh-name-input"
                      value={displayName}
                      onChange={event => setDisplayName(event.target.value)}
                      placeholder="e.g. Dev GPU Box"
                      className="w-full rounded-lg border border-border bg-background px-3 py-2 text-sm outline-none focus:ring-2 focus:ring-ring"
                    />
                  </div>
                </div>

                <div className="flex items-start gap-2 rounded-lg border border-border bg-muted/40 p-3 text-xs text-muted-foreground">
                  <ShieldCheck className="mt-0.5 h-4 w-4 shrink-0 text-emerald-600 dark:text-emerald-400" />
                  <span>Uses your system <code>ssh</code>, <code>~/.ssh/config</code>, <code>ssh-agent</code>, and <code>known_hosts</code>. No SSH keys or passwords are stored, and no firewall ports are opened on the Linux machine.</span>
                </div>
              </>
            )}

            {stage === 'auth' && (
              <div className="space-y-3">
                <div className="flex items-start gap-2.5 rounded-lg border border-amber-500/30 bg-amber-500/10 p-3 text-xs text-foreground">
                  <KeyRound className="mt-0.5 h-4 w-4 shrink-0 text-amber-600 dark:text-amber-400" />
                  <div>
                    <p className="font-medium">{probe?.auth_reason === 'host_key' ? 'Verify host key fingerprint' : 'Interactive SSH sign-in needed'}</p>
                    <p className="mt-0.5 text-muted-foreground">{probe?.error || 'Complete the prompt from /usr/bin/ssh below. Your input goes straight to ssh and is never saved.'}</p>
                  </div>
                </div>

                <pre className="max-h-44 overflow-y-auto whitespace-pre-wrap break-words rounded-lg border border-border bg-muted p-3 font-mono text-xs text-foreground">
                  {authSession?.output || 'Connecting to SSH host…'}
                </pre>

                {authSession?.status === 'running' ? (
                  <form className="flex gap-2" onSubmit={event => { event.preventDefault(); void submitAuthLine(authInput) }}>
                    <input
                      autoFocus
                      type={probe?.auth_reason === 'host_key' ? 'text' : 'password'}
                      value={authInput}
                      onChange={event => setAuthInput(event.target.value)}
                      placeholder={probe?.auth_reason === 'host_key' ? 'Type yes to trust fingerprint' : 'Enter password, passphrase, or 2FA code'}
                      className="min-w-0 flex-1 rounded-lg border border-border bg-background px-3 py-2 text-sm outline-none focus:ring-2 focus:ring-ring"
                    />
                    <button type="submit" disabled={sendingAuth} className="rounded-lg bg-primary px-3 py-2 text-xs font-medium text-primary-foreground disabled:opacity-50">
                      Send
                    </button>
                  </form>
                ) : authSession?.status === 'failed' ? (
                  <p role="alert" className="text-xs text-destructive">{authSession.error || 'SSH sign-in failed.'}</p>
                ) : null}

                {probe?.auth_reason === 'host_key' && authSession?.status === 'running' && (
                  <button type="button" disabled={sendingAuth} onClick={() => void submitAuthLine('yes')} className="rounded-lg border border-border px-3 py-1.5 text-xs hover:bg-muted">
                    Trust host key (send &ldquo;yes&rdquo;)
                  </button>
                )}
              </div>
            )}

            {stage === 'review' && probe && (
              <div className="space-y-4">
                <div className="rounded-lg border border-border bg-muted/40 p-3 text-xs">
                  <div className="flex items-center justify-between gap-2">
                    <span className="font-medium text-foreground">{probe.user}@{probe.hostname || target}</span>
                    <span className="rounded-full border border-border bg-background px-2 py-0.5 text-[11px] text-muted-foreground">{probe.os} · {probe.go_arch}</span>
                  </div>
                  <div className="mt-2 flex flex-wrap gap-1.5 text-[11px] text-muted-foreground">
                    {probe.detected_clis?.length ? probe.detected_clis.map(cli => (
                      <span key={cli} className="rounded-full border border-emerald-500/30 bg-emerald-500/10 px-2 py-0.5 text-emerald-700 dark:text-emerald-300">{cli} ready</span>
                    )) : <span>No coding CLI detected yet (you can install or sign in after connecting)</span>}
                    {probe.service_mgr === 'systemd' ? <span className="rounded-full border border-border bg-background px-2 py-0.5">systemd --user</span>
                      : probe.service_mgr === 'tmux' ? <span className="rounded-full border border-border bg-background px-2 py-0.5">tmux background</span> : null}
                    {probe.socket_exists && probe.installed && <span className="rounded-full border border-primary/40 bg-primary/10 px-2 py-0.5 text-primary">AgentWorks already running</span>}
                  </div>
                </div>

                {probe.is_root ? (
                  <div className="space-y-3 rounded-lg border border-amber-500/30 bg-amber-500/5 p-3.5">
                    <div className="flex items-start gap-2">
                      <ShieldAlert className="mt-0.5 h-4 w-4 shrink-0 text-amber-600 dark:text-amber-400" />
                      <div className="text-xs">
                        <p className="font-medium text-foreground">Root login detected — one-time VPS bootstrap</p>
                        <p className="mt-0.5 text-muted-foreground">AgentWorks and Claude Code never run as <code>root</code>. We&apos;ll prepare a normal Linux user, copy your SSH keys, enable <code>loginctl enable-linger</code>, and drop root permanently.</p>
                      </div>
                    </div>

                    <div className="space-y-2 text-xs">
                      <label className="flex cursor-pointer items-center gap-2">
                        <input type="radio" name="root-mode" checked={rootMode === 'create_user'} onChange={() => setRootMode('create_user')} className="accent-primary" />
                        <UserPlus className="h-3.5 w-3.5 text-muted-foreground" />
                        <span className="font-medium">Create a new Linux user</span>
                      </label>
                      {rootMode === 'create_user' && (
                        <input
                          value={linuxUser}
                          onChange={event => setLinuxUser(event.target.value.toLowerCase().replace(/[^a-z0-9_-]/g, ''))}
                          placeholder="agentworks"
                          aria-label="New Linux username"
                          className="ml-6 w-56 rounded-md border border-border bg-background px-2.5 py-1.5 font-mono text-xs outline-none focus:ring-2 focus:ring-ring"
                        />
                      )}

                      {probe.existing_users && probe.existing_users.length > 0 && (
                        <>
                          <label className="flex cursor-pointer items-center gap-2 pt-1">
                            <input type="radio" name="root-mode" checked={rootMode === 'use_existing'} onChange={() => setRootMode('use_existing')} className="accent-primary" />
                            <span className="font-medium">Use an existing normal user</span>
                          </label>
                          {rootMode === 'use_existing' && (
                            <select
                              value={existingUser}
                              onChange={event => setExistingUser(event.target.value)}
                              aria-label="Existing Linux user"
                              className="ml-6 w-56 rounded-md border border-border bg-background px-2.5 py-1.5 text-xs outline-none focus:ring-2 focus:ring-ring"
                            >
                              {probe.existing_users.map(u => <option key={u.username} value={u.username}>{u.username} ({u.home})</option>)}
                            </select>
                          )}
                        </>
                      )}

                      {probe.missing_deps && probe.missing_deps.length > 0 && (
                        <label className="flex cursor-pointer items-center gap-2 pt-1.5 text-muted-foreground">
                          <input type="checkbox" checked={installDeps} onChange={event => setInstallDeps(event.target.checked)} className="h-3.5 w-3.5 accent-primary" />
                          Install missing packages: <code className="text-foreground">{probe.missing_deps.join(', ')}</code>
                        </label>
                      )}
                    </div>
                  </div>
                ) : (
                  <div className="space-y-1.5 rounded-lg border border-border p-3 text-xs text-muted-foreground">
                    <p className="font-medium text-foreground">{probe.recommended_mode === 'connect_existing' ? 'Ready to connect' : 'Normal-user setup (no root required)'}</p>
                    <ul className="list-disc space-y-1 pl-4">
                      {probe.recommended_mode === 'connect_existing' ? (
                        <li>AgentWorks is already running on its private Unix socket — opens your SSH tunnel right away.</li>
                      ) : (
                        <>
                          <li>Installs static Linux binaries into <code>~/.local/share/agentworks/</code> with SHA-256 verification.</li>
                          <li>Starts a persistent single-user service (keeps running when this Mac sleeps).</li>
                        </>
                      )}
                      <li>Reuses existing repos, Claude/Codex logins, and chat history on this machine.</li>
                    </ul>
                  </div>
                )}

                <div>
                  <label htmlFor="ssh-review-name" className="mb-1 block text-xs font-medium text-foreground">Machine name in AgentWorks</label>
                  <input
                    id="ssh-review-name"
                    value={displayName}
                    onChange={event => setDisplayName(event.target.value)}
                    placeholder={probe.suggested_name || target}
                    className="w-full rounded-lg border border-border bg-background px-3 py-1.5 text-sm outline-none focus:ring-2 focus:ring-ring"
                  />
                </div>
              </div>
            )}

            {stage === 'progress' && job && (
              <div className="space-y-3">
                <div className="space-y-2">
                  {job.steps.map(step => (
                    <div key={step.id} className="flex items-start gap-2.5 rounded-lg border border-border/70 px-3 py-2.5 text-sm">
                      <span className="mt-0.5 shrink-0">
                        {step.status === 'done' || step.status === 'skipped' ? <CheckCircle2 className="h-4 w-4 text-emerald-600 dark:text-emerald-400" />
                          : step.status === 'running' ? <Loader2 className="h-4 w-4 animate-spin text-primary" />
                          : step.status === 'failed' ? <AlertTriangle className="h-4 w-4 text-destructive" />
                          : <span className="block h-4 w-4 rounded-full border border-border" />}
                      </span>
                      <div className="min-w-0 flex-1">
                        <p className="font-medium text-foreground">{step.label}</p>
                        {step.detail && <p className={`mt-0.5 text-xs ${step.status === 'failed' ? 'text-destructive' : 'text-muted-foreground'}`}>{step.detail}</p>}
                      </div>
                    </div>
                  ))}
                </div>
              </div>
            )}

            {error && (
              <div role="alert" className="flex items-start gap-2 rounded-lg border border-destructive/30 bg-destructive/5 p-3 text-xs text-destructive">
                <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" />
                <span>{error}</span>
              </div>
            )}
          </div>

          <footer className="flex items-center justify-between gap-2 border-t border-border px-5 py-3.5">
            {stage === 'pick' ? (
              <>
                <button type="button" onClick={onClose} className="rounded-lg border border-border px-3 py-1.5 text-xs hover:bg-muted">Cancel</button>
                <button
                  type="button"
                  disabled={!target.trim() || probing || !sshAvailable}
                  onClick={() => void runProbe()}
                  className="inline-flex items-center gap-1.5 rounded-lg bg-primary px-3.5 py-1.5 text-xs font-medium text-primary-foreground disabled:opacity-50"
                >
                  {probing && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                  Check machine
                </button>
              </>
            ) : stage === 'auth' ? (
              <>
                <button type="button" onClick={() => {
                  if (authSessionRef.current) { void stopSSHAuthSession(authSessionRef.current).catch(() => {}); authSessionRef.current = null }
                  setAuthSession(null); setStage('pick')
                }} className="inline-flex items-center gap-1 rounded-lg border border-border px-3 py-1.5 text-xs hover:bg-muted">
                  <ArrowLeft className="h-3.5 w-3.5" />Back
                </button>
                {authSession?.status === 'failed' && (
                  <button type="button" onClick={() => void runProbe()} className="rounded-lg bg-primary px-3.5 py-1.5 text-xs font-medium text-primary-foreground">
                    Try again
                  </button>
                )}
              </>
            ) : stage === 'review' ? (
              <>
                <button type="button" onClick={() => { setStage('pick'); setError('') }} className="inline-flex items-center gap-1 rounded-lg border border-border px-3 py-1.5 text-xs hover:bg-muted">
                  <ArrowLeft className="h-3.5 w-3.5" />Back
                </button>
                <button type="button" onClick={() => void startSetup()} className="rounded-lg bg-primary px-3.5 py-1.5 text-xs font-medium text-primary-foreground">
                  {probe?.is_root ? 'Set up user & connect' : probe?.recommended_mode === 'connect_existing' ? 'Connect now' : 'Set up & connect'}
                </button>
              </>
            ) : (
              <>
                {job?.status === 'failed' ? (
                  <>
                    <button type="button" onClick={() => setStage('review')} className="inline-flex items-center gap-1 rounded-lg border border-border px-3 py-1.5 text-xs hover:bg-muted">
                      <ArrowLeft className="h-3.5 w-3.5" />Back
                    </button>
                    <button type="button" onClick={() => void startSetup()} className="rounded-lg bg-primary px-3.5 py-1.5 text-xs font-medium text-primary-foreground">
                      Retry setup
                    </button>
                  </>
                ) : (
                  <p className="text-xs text-muted-foreground">Setting up your SSH machine…</p>
                )}
              </>
            )}
          </footer>
        </div>
      </div>
    </ModalPortal>
  )
}
