import { useState } from 'react'
import { Check, Copy, Loader2, Lock, ShieldCheck, Smartphone, TriangleAlert } from 'lucide-react'
import {
  type DirectRemoteDevice,
  type DirectRemoteMethod,
  type DirectRemoteStatusResponse,
} from '../../services/api'
import { Button } from '../../components/ui/Button'

export function directMethodLabel(method: DirectRemoteMethod, domainHost?: string): string {
  if (method === 'tailscale') return 'Tailscale (private)'
  if (method === 'domain') return domainHost || 'Your own domain'
  return 'Instant link (free)'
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

interface DirectLinkRouteRowProps {
  isDirectOn: boolean
  reachHost: string
  activeMethod: DirectRemoteMethod
  domainHost: string
  showOptions: boolean
  onToggleOptions: () => void
}

export function DirectLinkRouteRow({
  isDirectOn,
  reachHost,
  activeMethod,
  domainHost,
  showOptions,
  onToggleOptions,
}: DirectLinkRouteRowProps) {
  const label = directMethodLabel(activeMethod, domainHost)
  return (
    <div className="flex flex-wrap items-center gap-1.5 rounded-lg border border-border bg-muted/25 px-2.5 py-1.5 text-xs">
      <span className="text-muted-foreground">Link</span>
      <span className="min-w-0 flex-1 truncate font-medium text-foreground" title={isDirectOn && reachHost ? reachHost : label}>
        {isDirectOn && reachHost ? <span className="font-mono">{reachHost}</span> : label}
      </span>
      {isDirectOn && (
        <span className="inline-flex items-center gap-1 rounded-full bg-emerald-500/15 px-2 py-0.5 text-[10.5px] font-medium text-emerald-700 dark:text-emerald-300">
          <ShieldCheck aria-hidden="true" className="h-3 w-3" />
          QR-only
        </span>
      )}
      <button
        type="button"
        className="font-medium text-primary hover:underline"
        onClick={onToggleOptions}
      >
        {showOptions ? 'Hide' : 'Change'}
      </button>
    </div>
  )
}

interface DirectMethodPickerProps {
  selectedMethod: DirectRemoteMethod
  onSelectMethod: (method: DirectRemoteMethod) => void
  domainUrl: string
  onDomainUrlChange: (url: string) => void
  domainToken: string
  onDomainTokenChange: (token: string) => void
  hasDomainToken: boolean
  isDirectOn: boolean
  isStarting: boolean
  onClose: () => void
  onStartDirect: (method: DirectRemoteMethod, opts?: { domainUrl?: string; domainToken?: string }) => void
}

const DIRECT_METHOD_OPTIONS: { id: DirectRemoteMethod; title: string; badge?: string; desc: string }[] = [
  {
    id: 'instant',
    title: 'Instant link',
    badge: 'Free',
    desc: 'Zero setup via Cloudflare. New link after restart.',
  },
  {
    id: 'tailscale',
    title: 'Tailscale (private)',
    desc: 'Stable *.ts.net link for your own Tailscale devices.',
  },
  {
    id: 'domain',
    title: 'Your own domain',
    desc: 'Permanent URL using a Cloudflare Named Tunnel token.',
  },
]

export function DirectMethodPicker({
  selectedMethod,
  onSelectMethod,
  domainUrl,
  onDomainUrlChange,
  domainToken,
  onDomainTokenChange,
  hasDomainToken,
  isDirectOn,
  isStarting,
  onClose,
  onStartDirect,
}: DirectMethodPickerProps) {
  return (
    <div role="radiogroup" aria-label="Direct link method" className="space-y-1.5">
      {DIRECT_METHOD_OPTIONS.map(opt => {
        const selected = selectedMethod === opt.id
        return (
          <button
            key={opt.id}
            type="button"
            role="radio"
            aria-checked={selected}
            onClick={() => onSelectMethod(opt.id)}
            className={`flex w-full items-start gap-2.5 rounded-lg border px-2.5 py-2 text-left transition-colors ${
              selected ? 'border-primary bg-primary/5' : 'border-border bg-card hover:bg-muted/50'
            }`}
          >
            <span className={`mt-0.5 grid h-3.5 w-3.5 shrink-0 place-items-center rounded-full border ${selected ? 'border-primary' : 'border-input'}`}>
              {selected && <span className="h-1.5 w-1.5 rounded-full bg-primary" />}
            </span>
            <span className="min-w-0 flex-1">
              <span className="flex flex-wrap items-center gap-1.5 text-xs font-semibold text-foreground">
                {opt.title}
                {opt.badge && <span className="rounded-full bg-muted px-1.5 py-0.5 text-[10px] font-medium text-muted-foreground">{opt.badge}</span>}
              </span>
              <span className="mt-0.5 block text-[11px] text-muted-foreground">{opt.desc}</span>
            </span>
          </button>
        )
      })}

      {selectedMethod === 'domain' ? (
        <div className="space-y-2 rounded-lg border border-border bg-muted/30 p-2.5">
          <div className="space-y-1">
            <label htmlFor="direct-domain-url" className="block text-[11px] font-medium text-muted-foreground">Public URL</label>
            <input
              id="direct-domain-url"
              type="url"
              value={domainUrl}
              onChange={e => onDomainUrlChange(e.target.value)}
              placeholder="https://mac.example.com"
              className="h-8 w-full rounded-md border border-input bg-background px-2.5 text-xs text-foreground focus:border-primary focus:outline-none"
            />
          </div>
          <div className="space-y-1">
            <label htmlFor="direct-domain-token" className="block text-[11px] font-medium text-muted-foreground">Cloudflare tunnel token</label>
            <input
              id="direct-domain-token"
              type="password"
              value={domainToken}
              onChange={e => onDomainTokenChange(e.target.value)}
              placeholder={hasDomainToken ? 'Saved (paste to replace)' : 'Stored encrypted on this computer'}
              className="h-8 w-full rounded-md border border-input bg-background px-2.5 font-mono text-xs text-foreground focus:border-primary focus:outline-none"
            />
          </div>
          <div className="flex items-center gap-1.5">
            <Button
              type="button"
              size="sm"
              className="h-7 rounded-full px-3 text-xs"
              disabled={isStarting || !domainUrl.trim() || (!domainToken.trim() && !hasDomainToken)}
              onClick={() => onStartDirect('domain', { domainUrl, domainToken })}
            >
              Save &amp; turn on
            </Button>
            <Button type="button" size="sm" variant="outline" className="h-7 rounded-full px-3 text-xs" onClick={onClose}>
              Cancel
            </Button>
          </div>
        </div>
      ) : (
        <div className="flex justify-end gap-1.5 pt-1">
          <Button type="button" size="sm" variant="outline" className="h-7 rounded-full px-3 text-xs" onClick={onClose}>
            Done
          </Button>
          {isDirectOn && (
            <Button type="button" size="sm" className="h-7 rounded-full px-3 text-xs" disabled={isStarting} onClick={() => onStartDirect(selectedMethod)}>
              Apply &amp; reconnect
            </Button>
          )}
        </div>
      )}
    </div>
  )
}

interface DirectLocalStatusAlertsProps {
  directStatus: DirectRemoteStatusResponse['status']
  remote: DirectRemoteStatusResponse | null
  selectedMethod: DirectRemoteMethod
  isStarting: boolean
  busy: boolean
  hasServers: boolean
  onStartDirect: (method: DirectRemoteMethod) => void
  onStopDirect: () => void
  onSelectTailscale: () => void
  onSwitchToServerMode: () => void
}

export function DirectLocalStatusAlerts({
  directStatus,
  remote,
  selectedMethod,
  isStarting,
  busy,
  hasServers,
  onStartDirect,
  onStopDirect,
  onSelectTailscale,
  onSwitchToServerMode,
}: DirectLocalStatusAlertsProps) {
  const [copiedBrew, setCopiedBrew] = useState(false)

  const copyBrewCommand = () => {
    void navigator.clipboard?.writeText('brew install cloudflared').then(() => {
      setCopiedBrew(true)
      window.setTimeout(() => setCopiedBrew(false), 1800)
    }).catch(() => {})
  }

  return (
    <>
      {isStarting && (
        <div className="flex items-center justify-between gap-2">
          <span className="inline-flex items-center gap-1.5 text-xs text-muted-foreground">
            <Loader2 aria-hidden="true" className="h-3.5 w-3.5 animate-spin text-primary" />
            {directStatus === 'installing' ? 'Installing cloudflared…' : 'Connecting…'}
          </span>
          <Button size="sm" variant="outline" className="h-7 rounded-full px-3 text-xs" onClick={onStopDirect}>
            Cancel
          </Button>
        </div>
      )}

      {directStatus === 'needs_helper' && (
        <div role="status" className="space-y-2 rounded-lg border border-amber-500/35 bg-amber-500/10 p-2.5 text-xs">
          <p className="flex items-center gap-1.5 font-semibold text-foreground">
            <TriangleAlert aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-amber-600 dark:text-amber-400" />
            One-time helper needed
          </p>
          <p className="text-muted-foreground">
            {remote?.error || 'Uses Cloudflare’s free cloudflared helper to open a safe link.'}
          </p>
          <div className="flex items-center gap-2 rounded-md border border-border bg-muted/60 px-2.5 py-1.5 font-mono text-[11px]">
            <code className="flex-1 truncate">brew install cloudflared</code>
            <Button size="sm" variant="outline" className="h-6 rounded-full px-2 text-[11px]" onClick={copyBrewCommand}>
              {copiedBrew ? <Check aria-hidden="true" className="mr-1 h-3 w-3 text-emerald-500" /> : <Copy aria-hidden="true" className="mr-1 h-3 w-3" />}
              {copiedBrew ? 'Copied' : 'Copy'}
            </Button>
          </div>
          <div className="flex flex-wrap gap-1.5">
            <Button size="sm" className="h-7 rounded-full px-3 text-xs" disabled={busy} onClick={() => onStartDirect(selectedMethod)}>
              Install automatically
            </Button>
            <Button size="sm" variant="outline" className="h-7 rounded-full px-3 text-xs" disabled={busy} onClick={onSelectTailscale}>
              Use Tailscale
            </Button>
          </div>
        </div>
      )}

      {directStatus === 'error' && (
        <div role="alert" className="space-y-2 rounded-lg border border-destructive/35 bg-destructive/10 p-2.5 text-xs">
          <p className="flex items-center gap-1.5 font-semibold text-foreground">
            <TriangleAlert aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-destructive" />
            Couldn&apos;t start link
          </p>
          <p className="text-muted-foreground">
            {remote?.error || "Couldn't open a secure link right now. Check your internet connection, then try again."}
          </p>
          <div className="flex flex-wrap gap-1.5">
            <Button size="sm" className="h-7 rounded-full px-3 text-xs" disabled={busy} onClick={() => onStartDirect(selectedMethod)}>
              Try again
            </Button>
            {hasServers ? (
              <Button size="sm" variant="outline" className="h-7 rounded-full px-3 text-xs" onClick={onSwitchToServerMode}>
                Use server instead
              </Button>
            ) : (
              <Button size="sm" variant="outline" className="h-7 rounded-full px-3 text-xs" disabled={busy} onClick={onSelectTailscale}>
                Use Tailscale
              </Button>
            )}
          </div>
        </div>
      )}

      {directStatus === 'refused' && (
        <div role="alert" className="space-y-2 rounded-lg border border-amber-500/35 bg-amber-500/10 p-2.5 text-xs">
          <p className="flex items-center gap-1.5 font-semibold text-foreground">
            <Lock aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-amber-600 dark:text-amber-400" />
            Not allowed here
          </p>
          <p className="text-muted-foreground">
            {remote?.refusal_reason || 'Direct links are disabled by your workspace policy. Use Via server instead.'}
          </p>
          <Button size="sm" className="h-7 rounded-full px-3 text-xs" onClick={onSwitchToServerMode}>
            Use Via server
          </Button>
        </div>
      )}
    </>
  )
}

interface DirectSignedInDevicesProps {
  devices: DirectRemoteDevice[]
  busy: boolean
  onRevokeDevice: (sessionId?: string) => void
}

export function DirectSignedInDevices({ devices, busy, onRevokeDevice }: DirectSignedInDevicesProps) {
  if (devices.length === 0) return null
  return (
    <div aria-label="Signed-in devices" className="space-y-1.5 border-t border-border pt-2.5">
      <div className="flex items-center justify-between gap-2">
        <p className="text-xs font-medium text-muted-foreground">Signed-in devices ({devices.length})</p>
        {devices.length > 1 && (
          <button
            type="button"
            disabled={busy}
            onClick={() => onRevokeDevice()}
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
              <div className="flex flex-wrap items-center gap-1.5">
                <p className="truncate text-xs font-medium text-foreground" title={dev.name}>{dev.name}</p>
                <span
                  data-testid={dev.pwa ? 'device-pwa-badge' : 'device-browser-badge'}
                  className={`inline-flex shrink-0 items-center rounded-full px-1.5 py-0.5 text-[10px] font-medium ${
                    dev.pwa
                      ? 'bg-emerald-500/15 text-emerald-700 dark:text-emerald-300'
                      : 'bg-muted text-muted-foreground'
                  }`}
                >
                  {dev.pwa ? 'Home Screen app' : 'Browser tab'}
                </span>
              </div>
              <p className="text-[11px] text-muted-foreground">{formatRelativeSeen(dev.seen_at)}</p>
            </div>
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={busy}
              className="h-6 rounded-full border-destructive/30 px-2.5 text-[11px] text-destructive hover:bg-destructive/10"
              onClick={() => onRevokeDevice(dev.id)}
            >
              Sign out
            </Button>
          </li>
        ))}
      </ul>
    </div>
  )
}

export interface DirectRemoteProjectChoice {
  id: string
  title: string
}

interface DirectAllowedProjectsSectionProps {
  currentProjectId: string
  allowedIds: string[]
  projects: DirectRemoteProjectChoice[]
  manageOpen: boolean
  busy: boolean
  onToggleManage: () => void
  onToggleProject: (projectId: string, nextAllowed: boolean) => void
  onStopAll: () => void
}

export function DirectAllowedProjectsSection({
  currentProjectId,
  allowedIds,
  projects,
  manageOpen,
  busy,
  onToggleManage,
  onToggleProject,
  onStopAll,
}: DirectAllowedProjectsSectionProps) {
  const allowedSet = new Set(allowedIds)
  const totalAllowed = allowedIds.length
  const totalCount = projects.length
  const summaryLabel = totalCount > 0
    ? `${totalAllowed} of ${totalCount} ${totalCount === 1 ? 'project' : 'projects'}`
    : `${totalAllowed} ${totalAllowed === 1 ? 'project' : 'projects'}`

  const rows: DirectRemoteProjectChoice[] = projects.length > 0
    ? projects
    : allowedIds.map(id => ({ id, title: id }))

  return (
    <div className="space-y-2" data-testid="direct-allowed-projects">
      <div className="flex items-center gap-2 rounded-lg border border-border bg-muted/25 px-2.5 py-1.5 text-xs">
        <span className="shrink-0 text-muted-foreground">On phone</span>
        <span className="min-w-0 flex-1 truncate font-medium text-foreground">{summaryLabel}</span>
        <button
          type="button"
          disabled={busy}
          className="shrink-0 font-medium text-primary hover:underline disabled:opacity-50"
          onClick={onToggleManage}
        >
          {manageOpen ? 'Done' : 'Manage'}
        </button>
      </div>

      {manageOpen && (
        <div className="overflow-hidden rounded-lg border border-border bg-muted/20 text-xs">
          <div className="flex items-center justify-between gap-2 border-b border-border px-2.5 py-2">
            <span className="font-semibold text-foreground">Projects reachable on phone</span>
            <span className="text-muted-foreground">{totalAllowed} selected</span>
          </div>
          <div className="max-h-[210px] divide-y divide-border overflow-y-auto">
            {rows.map(project => {
              const checked = allowedSet.has(project.id)
              const isCurrent = project.id === currentProjectId
              return (
                <label
                  key={project.id}
                  className="flex cursor-pointer items-center gap-2 px-2.5 py-2 hover:bg-muted/40"
                >
                  <input
                    type="checkbox"
                    checked={checked}
                    disabled={busy}
                    onChange={e => onToggleProject(project.id, e.target.checked)}
                    className="h-3.5 w-3.5 shrink-0 cursor-pointer accent-primary"
                  />
                  <span className="min-w-0 flex-1 truncate text-foreground" title={project.title}>
                    {project.title}
                  </span>
                  {isCurrent && (
                    <span className="shrink-0 rounded-full bg-muted px-1.5 py-0.5 text-[10px] font-medium text-muted-foreground">
                      This project
                    </span>
                  )}
                </label>
              )
            })}
          </div>
          <div className="flex items-center justify-between gap-2 border-t border-border px-2.5 py-1.5 text-[11px] text-muted-foreground">
            <span>Unchecked projects stay hidden and blocked.</span>
            {totalAllowed > 1 && (
              <button
                type="button"
                disabled={busy}
                onClick={onStopAll}
                className="shrink-0 font-medium text-destructive hover:underline disabled:opacity-50"
              >
                Stop all
              </button>
            )}
          </div>
        </div>
      )}
    </div>
  )
}
