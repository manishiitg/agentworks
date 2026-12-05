import { useCallback, useEffect, useRef, useState } from 'react'
import { Check, Copy, Loader2, Lock, ShieldCheck, Smartphone, TriangleAlert } from 'lucide-react'
import {
  directRemoteApi,
  type DirectRemoteMethod,
  type DirectRemoteStatusResponse,
} from '../../services/api'
import { Button } from '../../components/ui/Button'
import { Switch } from '../../components/ui/Switch'
import { ConnectServerForm } from '../../components/providers/ProvidersOverview'
import { AskButton, teamCard } from './TeamTab'
import { RemoteControlPhoneQr } from './RemoteControlPhoneQr'

function methodLabel(method: DirectRemoteMethod): string {
  if (method === 'tailscale') return 'Tailscale (private)'
  if (method === 'domain') return 'Your own domain'
  return 'Instant link'
}

function formatRelativeSeen(iso: string): string {
  const ms = Date.parse(iso)
  if (!Number.isFinite(ms)) return 'Active recently'
  const diffSec = Math.max(0, Math.floor((Date.now() - ms) / 1000))
  if (diffSec < 45) return 'Active just now'
  if (diffSec < 3600) return `Active ${Math.floor(diffSec / 60)}m ago`
  if (diffSec < 86400) return `Active ${Math.floor(diffSec / 3600)}h ago`
  return `Active ${Math.floor(diffSec / 86400)}d ago`
}

function extractErrorMessage(cause: unknown, fallback: string): string {
  const data = (cause as { response?: { data?: { error?: string } | string } } | null | undefined)?.response?.data
  if (typeof data === 'object' && data && typeof data.error === 'string' && data.error.trim()) {
    return data.error.trim()
  }
  if (typeof data === 'string' && data.trim() && !data.trim().startsWith('<')) {
    return data.trim()
  }
  if (cause instanceof Error && cause.message) return cause.message
  return fallback
}

export interface DirectRemoteControlCardProps {
  projectId: string
  onServerConnected: () => void
}

/**
 * Direct Remote Control without a server (approved mockup, #5756).
 * Lets a solo Mac user open this project from their phone in one click via a
 * QR-only loopback tunnel (Instant link, Tailscale, or Your own domain), while
 * keeping "Have a company or Team server?" available right below.
 */
export function DirectRemoteControlCard({ projectId, onServerConnected }: DirectRemoteControlCardProps) {
  const [remote, setRemote] = useState<DirectRemoteStatusResponse | null>(null)
  const [selectedMethod, setSelectedMethod] = useState<DirectRemoteMethod>('instant')
  const [domainUrl, setDomainUrl] = useState('')
  const [domainToken, setDomainToken] = useState('')
  const [showMethodPicker, setShowMethodPicker] = useState(false)
  const [showServerForm, setShowServerForm] = useState(false)
  const [showQr, setShowQr] = useState(false)
  const [busy, setBusy] = useState(false)
  const [localError, setLocalError] = useState('')
  const [copiedBrew, setCopiedBrew] = useState(false)

  const mountedRef = useRef(true)
  const busyRef = useRef(false)
  useEffect(() => {
    mountedRef.current = true
    return () => { mountedRef.current = false }
  }, [])
  useEffect(() => { busyRef.current = busy }, [busy])

  const refreshStatus = useCallback(async () => {
    if (busyRef.current) return
    try {
      const data = await directRemoteApi.getStatus()
      if (!mountedRef.current || busyRef.current) return
      setRemote(data)
      setSelectedMethod(prev => (data.status === 'on' || prev === 'instant' ? data.method : prev))
      if (data.domain_url) {
        setDomainUrl(prev => prev || data.domain_url || '')
      }
    } catch {
      // Keep last known state on transient poll errors.
    }
  }, [])

  useEffect(() => {
    let active = true
    const load = async () => {
      try {
        const data = await directRemoteApi.getStatus()
        if (!active) return
        setRemote(data)
        setSelectedMethod(data.method || 'instant')
        if (data.domain_url) setDomainUrl(data.domain_url)
      } catch (cause) {
        if (!active) return
        setLocalError(extractErrorMessage(cause, 'Could not load Remote Control status.'))
      }
    }
    void load()
    return () => { active = false }
  }, [])

  const remoteStatus = remote?.status
  useEffect(() => {
    // Fast-poll only while starting/installing; slow-poll when live; idle when off/refused (#5776).
    const intervalMs = remoteStatus === 'starting' || remoteStatus === 'installing'
      ? 5000
      : remoteStatus === 'on'
        ? 30_000
        : 0
    if (!intervalMs) return
    const timer = window.setInterval(() => { if (!document.hidden && !busyRef.current) void refreshStatus() }, intervalMs)
    return () => { window.clearInterval(timer) }
  }, [remoteStatus, refreshStatus])

  const startDirect = async (methodOverride?: DirectRemoteMethod, opts?: { domainUrl?: string; domainToken?: string }) => {
    const method = methodOverride || selectedMethod
    setBusy(true)
    setLocalError('')
    setShowMethodPicker(false)
    setRemote(prev => prev ? { ...prev, status: prev.helper_installed || method === 'tailscale' ? 'starting' : 'installing', method, error: '' } : prev)
    try {
      const res = await directRemoteApi.start({
        method,
        domain_url: method === 'domain' ? (opts?.domainUrl ?? domainUrl).trim() : undefined,
        domain_token: method === 'domain' && (opts?.domainToken ?? domainToken).trim() ? (opts?.domainToken ?? domainToken).trim() : undefined,
        auto_install: true,
      })
      setRemote(res)
      setSelectedMethod(res.method || method)
      if (res.status === 'on') {
        setShowQr(true)
        setDomainToken('')
      }
    } catch (cause) {
      setLocalError(extractErrorMessage(cause, "Couldn't start Remote Control. Try again."))
      await refreshStatus()
    } finally {
      setBusy(false)
    }
  }

  const stopDirect = async () => {
    setBusy(true)
    setLocalError('')
    try {
      const res = await directRemoteApi.stop()
      setRemote(res)
      setShowQr(false)
    } catch (cause) {
      setLocalError(extractErrorMessage(cause, "Couldn't stop Remote Control. Try again."))
    } finally {
      setBusy(false)
    }
  }

  const revokeDevice = async (sessionId?: string) => {
    setBusy(true)
    try {
      const res = sessionId
        ? await directRemoteApi.revokeDevice(sessionId)
        : await directRemoteApi.revokeAllDevices()
      setRemote(res)
    } catch (cause) {
      setLocalError(extractErrorMessage(cause, 'Could not sign out device.'))
    } finally {
      setBusy(false)
    }
  }

  const copyBrewCommand = () => {
    void navigator.clipboard?.writeText('brew install cloudflared').then(() => {
      setCopiedBrew(true)
      window.setTimeout(() => setCopiedBrew(false), 1800)
    }).catch(() => {})
  }

  const status = remote?.status || 'off'
  const macName = remote?.mac_name || 'this Mac'
  const isOn = status === 'on'
  const isStarting = status === 'starting' || status === 'installing' || busy
  const isRefused = status === 'refused'
  const activeMethod: DirectRemoteMethod = isOn && remote ? remote.method : selectedMethod
  const reachLink = isOn && remote?.url ? `${remote.url}/projects/${encodeURIComponent(projectId)}` : ''
  const devices = remote?.devices || []

  let statusTitle = `Only on ${macName}`
  let dotClass = 'bg-muted-foreground/60'
  if (isOn) {
    statusTitle = `Online · ${macName}`
    dotClass = 'bg-emerald-500 ring-2 ring-emerald-500/20'
  } else if (status === 'installing') {
    statusTitle = 'Installing secure link helper…'
    dotClass = 'bg-amber-500 ring-2 ring-amber-500/20 animate-pulse'
  } else if (status === 'starting' || busy) {
    statusTitle = 'Starting secure link…'
    dotClass = 'bg-amber-500 ring-2 ring-amber-500/20 animate-pulse'
  } else if (status === 'needs_helper') {
    statusTitle = 'Helper needed'
  } else if (status === 'error') {
    statusTitle = `Offline · ${macName}`
  } else if (isRefused) {
    statusTitle = 'Direct link disabled'
  }

  return (
    <div className="space-y-3">
      <section aria-label="This Mac" className={teamCard}>
        <div className="flex items-center gap-2">
          <h3 className="flex-1 font-semibold">This Mac</h3>
          <AskButton projectId={projectId} card="mac" />
        </div>

        <div className="flex items-center gap-2.5">
          <span aria-hidden="true" className={`h-2 w-2 shrink-0 rounded-full ${dotClass}`} />
          <span className="min-w-0 flex-1 truncate text-[15px] font-semibold" title={statusTitle}>
            {statusTitle}
          </span>
          {isRefused ? (
            <span className="inline-flex shrink-0 items-center gap-1.5 rounded-full border border-border px-2.5 py-0.5 text-xs text-muted-foreground">
              <Lock aria-hidden="true" className="h-3 w-3" />
              Managed
            </span>
          ) : (
            <Switch
              aria-label="Remote Control"
              checked={isOn || status === 'starting' || status === 'installing'}
              disabled={isStarting}
              onCheckedChange={(checked) => {
                if (!checked) {
                  void stopDirect()
                } else if (selectedMethod === 'domain' && !remote?.has_domain_token && !domainToken.trim()) {
                  setShowMethodPicker(true)
                } else {
                  void startDirect(selectedMethod)
                }
              }}
            />
          )}
        </div>

        {status === 'installing' && (
          <div className="flex items-center gap-2 text-xs text-muted-foreground">
            <Loader2 aria-hidden="true" className="h-3.5 w-3.5 animate-spin text-primary" />
            <span>Downloading Cloudflare’s free helper once and verifying integrity…</span>
          </div>
        )}

        {status === 'starting' && (
          <div className="space-y-2">
            <p className="text-xs text-muted-foreground">
              Opening a private link to this Mac (usually 2–3 seconds)…
            </p>
            <Button size="sm" variant="outline" className="h-7 rounded-full px-3 text-xs" onClick={() => { void stopDirect() }}>
              Cancel
            </Button>
          </div>
        )}

        {status === 'needs_helper' && (
          <div role="status" className="space-y-2 rounded-lg border border-amber-500/35 bg-amber-500/10 p-2.5 text-xs">
            <p className="flex items-center gap-1.5 font-semibold text-foreground">
              <TriangleAlert aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-amber-600 dark:text-amber-400" />
              One-time helper needed
            </p>
            <p className="text-muted-foreground">
              {remote?.error || 'AgentWorks uses Cloudflare’s free cloudflared helper to open a safe link to this Mac.'}
            </p>
            <div className="flex items-center gap-2 rounded-md border border-border bg-muted/60 px-2.5 py-1.5 font-mono text-[11px]">
              <code className="flex-1 truncate">brew install cloudflared</code>
              <Button size="sm" variant="outline" className="h-6 rounded-full px-2 text-[11px]" onClick={copyBrewCommand}>
                {copiedBrew ? <Check aria-hidden="true" className="mr-1 h-3 w-3 text-emerald-500" /> : <Copy aria-hidden="true" className="mr-1 h-3 w-3" />}
                {copiedBrew ? 'Copied' : 'Copy'}
              </Button>
            </div>
            <div className="flex flex-wrap gap-1.5">
              <Button size="sm" className="h-7 rounded-full px-3 text-xs" disabled={busy} onClick={() => { void startDirect(selectedMethod) }}>
                Install helper automatically
              </Button>
              <Button size="sm" variant="outline" className="h-7 rounded-full px-3 text-xs" disabled={busy} onClick={() => { setSelectedMethod('tailscale'); void startDirect('tailscale') }}>
                Use Tailscale instead
              </Button>
            </div>
          </div>
        )}

        {status === 'error' && (
          <div role="alert" className="space-y-2 rounded-lg border border-destructive/35 bg-destructive/10 p-2.5 text-xs">
            <p className="flex items-center gap-1.5 font-semibold text-foreground">
              <TriangleAlert aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-destructive" />
              Link couldn&apos;t start
            </p>
            <p className="text-muted-foreground">
              {remote?.error || "Couldn't open a secure link right now. Check your internet connection, then try again."}
            </p>
            <div className="flex flex-wrap gap-1.5">
              <Button size="sm" className="h-7 rounded-full px-3 text-xs" disabled={busy} onClick={() => { void startDirect(selectedMethod) }}>
                Try again
              </Button>
              {selectedMethod !== 'tailscale' && (
                <Button size="sm" variant="outline" className="h-7 rounded-full px-3 text-xs" disabled={busy} onClick={() => { setSelectedMethod('tailscale'); void startDirect('tailscale') }}>
                  Use Tailscale instead
                </Button>
              )}
              {selectedMethod === 'tailscale' && (
                <Button size="sm" variant="outline" className="h-7 rounded-full px-3 text-xs" disabled={busy} onClick={() => { setSelectedMethod('instant'); void startDirect('instant') }}>
                  Use Instant link instead
                </Button>
              )}
            </div>
          </div>
        )}

        {isRefused && (
          <div role="alert" className="space-y-2 rounded-lg border border-amber-500/35 bg-amber-500/10 p-2.5 text-xs">
            <p className="flex items-center gap-1.5 font-semibold text-foreground">
              <Lock aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-amber-600 dark:text-amber-400" />
              Not allowed here
            </p>
            <p className="text-muted-foreground">
              {remote?.refusal_reason || 'Direct links are disabled by your workspace policy. Sign in to your company server instead.'}
            </p>
            <Button size="sm" className="h-7 rounded-full px-3 text-xs" onClick={() => setShowServerForm(true)}>
              Sign in to a server
            </Button>
          </div>
        )}

        {status === 'off' && (
          <>
            <p className="text-[12.5px] text-muted-foreground">
              Your files and chats stay on this Mac. Turn on to open this project from your phone or another browser while this Mac is awake.
            </p>
            <div className="flex flex-wrap items-center gap-1.5 text-xs text-muted-foreground">
              <span>Connection:</span>
              <span className="inline-flex items-center rounded-full bg-muted px-2 py-0.5 font-medium text-foreground">
                {methodLabel(selectedMethod)}
              </span>
              <button
                type="button"
                className="font-medium text-primary hover:underline"
                onClick={() => setShowMethodPicker(v => !v)}
              >
                {showMethodPicker ? 'Hide' : 'Change'}
              </button>
            </div>
            {!showMethodPicker && (
              <Button
                type="button"
                className="h-9 w-full rounded-lg text-xs font-medium"
                disabled={isStarting}
                onClick={() => {
                  if (selectedMethod === 'domain' && !remote?.has_domain_token && !domainToken.trim()) {
                    setShowMethodPicker(true)
                    return
                  }
                  void startDirect(selectedMethod)
                }}
              >
                Turn on Remote Control
              </Button>
            )}
          </>
        )}

        {isOn && (
          <>
            <div className="flex flex-wrap items-center gap-1.5 text-xs text-muted-foreground">
              <span className="inline-flex items-center gap-1 rounded-full bg-emerald-500/15 px-2 py-0.5 font-medium text-emerald-700 dark:text-emerald-300">
                <ShieldCheck aria-hidden="true" className="h-3 w-3" />
                QR-only sign-in
              </span>
              <span className="break-all">
                {methodLabel(activeMethod)}
                {remote?.host ? <> · <span className="font-mono text-foreground">{remote.host}</span></> : null}
              </span>
              <button
                type="button"
                className="font-medium text-primary hover:underline"
                onClick={() => setShowMethodPicker(v => !v)}
              >
                {showMethodPicker ? 'Hide' : 'Change'}
              </button>
            </div>
            <p className="text-[12.5px] text-muted-foreground">
              Your files and chats stay on this Mac. This link closes automatically if you turn it off or quit AgentWorks.
            </p>
          </>
        )}

        {showMethodPicker && !isRefused && (
          <div role="radiogroup" aria-label="Connection method" className="space-y-1.5 border-t border-border pt-2.5">
            {([
              {
                id: 'instant' as const,
                title: 'Instant link',
                badge: 'Recommended',
                desc: 'Free temporary link via Cloudflare. No account needed; new link after Mac restarts.',
              },
              {
                id: 'tailscale' as const,
                title: 'Tailscale (private)',
                desc: 'Stable *.ts.net link reachable only from your own Tailscale devices.',
              },
              {
                id: 'domain' as const,
                title: 'Your own domain',
                desc: 'Permanent URL using a free Cloudflare Named Tunnel token.',
              },
            ]).map(opt => {
              const selected = selectedMethod === opt.id
              return (
                <button
                  key={opt.id}
                  type="button"
                  role="radio"
                  aria-checked={selected}
                  onClick={() => setSelectedMethod(opt.id)}
                  className={`flex w-full items-start gap-2.5 rounded-lg border px-2.5 py-2 text-left transition-colors ${
                    selected
                      ? 'border-primary bg-primary/5'
                      : 'border-border bg-card hover:bg-muted/50'
                  }`}
                >
                  <span className={`mt-0.5 grid h-3.5 w-3.5 shrink-0 place-items-center rounded-full border ${selected ? 'border-primary' : 'border-input'}`}>
                    {selected && <span className="h-1.5 w-1.5 rounded-full bg-primary" />}
                  </span>
                  <span className="min-w-0 flex-1">
                    <span className="flex flex-wrap items-center gap-1.5 text-xs font-semibold text-foreground">
                      {opt.title}
                      {opt.badge && (
                        <span className="rounded-full bg-muted px-1.5 py-0.5 text-[10px] font-medium text-muted-foreground">
                          {opt.badge}
                        </span>
                      )}
                    </span>
                    <span className="mt-0.5 block text-[11.5px] text-muted-foreground">{opt.desc}</span>
                  </span>
                </button>
              )
            })}

            {selectedMethod === 'domain' ? (
              <div className="space-y-2 rounded-lg border border-border bg-muted/30 p-2.5">
                <div className="space-y-1">
                  <label htmlFor="direct-domain-url" className="block text-[11.5px] font-medium text-muted-foreground">
                    Public URL
                  </label>
                  <input
                    id="direct-domain-url"
                    type="url"
                    value={domainUrl}
                    onChange={e => setDomainUrl(e.target.value)}
                    placeholder="https://mac.example.com"
                    className="h-8 w-full rounded-md border border-input bg-background px-2.5 text-xs text-foreground focus:border-primary focus:outline-none"
                  />
                </div>
                <div className="space-y-1">
                  <label htmlFor="direct-domain-token" className="block text-[11.5px] font-medium text-muted-foreground">
                    Cloudflare tunnel token
                  </label>
                  <input
                    id="direct-domain-token"
                    type="password"
                    value={domainToken}
                    onChange={e => setDomainToken(e.target.value)}
                    placeholder={remote?.has_domain_token ? 'Saved (paste to replace)' : 'Paste tunnel token'}
                    className="h-8 w-full rounded-md border border-input bg-background px-2.5 font-mono text-xs text-foreground focus:border-primary focus:outline-none"
                  />
                </div>
                <div className="flex items-center gap-1.5">
                  <Button
                    type="button"
                    size="sm"
                    className="h-7 rounded-full px-3 text-xs"
                    disabled={isStarting || !domainUrl.trim() || (!domainToken.trim() && !remote?.has_domain_token)}
                    onClick={() => { void startDirect('domain', { domainUrl, domainToken }) }}
                  >
                    Save &amp; turn on
                  </Button>
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    className="h-7 rounded-full px-3 text-xs"
                    onClick={() => setShowMethodPicker(false)}
                  >
                    Cancel
                  </Button>
                </div>
              </div>
            ) : (
              <div className="flex justify-end gap-1.5 pt-1">
                <Button type="button" size="sm" variant="outline" className="h-7 rounded-full px-3 text-xs" onClick={() => setShowMethodPicker(false)}>
                  Done
                </Button>
                {isOn && (
                  <Button type="button" size="sm" className="h-7 rounded-full px-3 text-xs" disabled={isStarting} onClick={() => { void startDirect(selectedMethod) }}>
                    Apply &amp; reconnect
                  </Button>
                )}
              </div>
            )}
          </div>
        )}

        {isOn && (
          <div aria-label="Who can reach this project" className="space-y-1">
            <p className="text-xs font-medium text-muted-foreground">Who can reach this project</p>
            <dl className="divide-y divide-border text-[12.5px]">
              <div className="grid grid-cols-[38%_1fr] gap-2 py-1.5">
                <dt className="font-medium">You, from phone</dt>
                <dd className="text-muted-foreground">
                  {activeMethod === 'tailscale'
                    ? 'From any device on your Tailscale network while this Mac is on.'
                    : 'Scan a one-time QR code below while this Mac is on.'}
                </dd>
              </div>
              <div className="grid grid-cols-[38%_1fr] gap-2 py-1.5">
                <dt className="font-medium">Everyone else</dt>
                <dd className="text-muted-foreground">Blocked. Passwordless local login is off on this link.</dd>
              </div>
              <div className="grid grid-cols-[38%_1fr] gap-2 py-1.5">
                <dt className="font-medium">Your Team</dt>
                <dd className="text-muted-foreground">
                  Needs a server.{' '}
                  <button type="button" className="text-primary hover:underline" onClick={() => setShowServerForm(true)}>
                    Sign in to a server
                  </button>
                </dd>
              </div>
            </dl>
          </div>
        )}

        <div aria-disabled={!reachLink} className={`border-t border-border ${reachLink ? '' : 'pointer-events-none opacity-50'}`}>
          <div className="flex flex-wrap items-center gap-x-2.5 gap-y-2 py-2.5 text-sm">
            <div className="min-w-0 flex-1">
              <p className="font-semibold">Website and phone</p>
              <p className="text-[12.5px] text-muted-foreground">Open this project in any browser</p>
            </div>
            <div className="flex flex-wrap items-center gap-1.5">
              <Button
                className="h-7 rounded-full px-3"
                size="sm"
                variant="outline"
                disabled={!reachLink}
                onClick={() => window.open(reachLink, '_blank', 'noopener,noreferrer')}
              >
                Open
              </Button>
              <Button
                className="h-7 rounded-full px-3"
                size="sm"
                variant="outline"
                disabled={!reachLink}
                aria-expanded={showQr}
                aria-controls={`direct-phone-code-${projectId}`}
                onClick={() => setShowQr(v => !v)}
              >
                {showQr ? 'Hide QR' : 'QR for phone'}
              </Button>
            </div>
          </div>

          {showQr && reachLink && (
            <div id={`direct-phone-code-${projectId}`}>
              <RemoteControlPhoneQr
                reachLink={reachLink}
                targetProjectId={projectId}
                directRemote
                onRedeemed={() => { void refreshStatus() }}
              />
            </div>
          )}
        </div>

        {isOn && devices.length > 0 && (
          <div aria-label="Signed-in devices" className="space-y-1.5 border-t border-border pt-2.5">
            <div className="flex items-center justify-between gap-2">
              <p className="text-xs font-medium text-muted-foreground">
                Signed-in devices ({devices.length})
              </p>
              {devices.length > 1 && (
                <button
                  type="button"
                  disabled={busy}
                  onClick={() => { void revokeDevice() }}
                  className="text-xs font-medium text-destructive hover:underline disabled:opacity-50"
                >
                  Sign out all
                </button>
              )}
            </div>
            <ul className="space-y-1.5">
              {devices.map(dev => (
                <li key={dev.id} className="flex items-center gap-2 rounded-lg border border-border bg-muted/30 px-2.5 py-1.5">
                  <Smartphone aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
                  <div className="min-w-0 flex-1">
                    <p className="truncate text-xs font-medium text-foreground" title={dev.name}>{dev.name}</p>
                    <p className="text-[11px] text-muted-foreground">{formatRelativeSeen(dev.seen_at)}</p>
                  </div>
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    disabled={busy}
                    className="h-6 rounded-full border-destructive/30 px-2.5 text-[11px] text-destructive hover:bg-destructive/10"
                    onClick={() => { void revokeDevice(dev.id) }}
                  >
                    Sign out
                  </Button>
                </li>
              ))}
            </ul>
          </div>
        )}

        {localError && <p role="alert" className="text-xs text-amber-600 dark:text-amber-400">{localError}</p>}
      </section>

      <section aria-label="Sign in to a server" className="space-y-2.5 rounded-xl border border-border p-3.5">
        <div className="flex items-center justify-between gap-2">
          <div className="min-w-0">
            <p className="text-[13px] font-semibold text-foreground">Have a company or Team server?</p>
            <p className="text-xs text-muted-foreground">
              Needed for a Team or agents that run when this Mac is off.
            </p>
          </div>
          <Button
            type="button"
            size="sm"
            variant="outline"
            className="h-7 shrink-0 rounded-full px-3 text-xs"
            onClick={() => setShowServerForm(v => !v)}
          >
            {showServerForm ? 'Hide' : 'Sign in'}
          </Button>
        </div>
        {showServerForm && (
          <div className="border-t border-border pt-2.5">
            <ConnectServerForm onConnected={onServerConnected} />
          </div>
        )}
      </section>
    </div>
  )
}
