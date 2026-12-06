import { useEffect, useId, useRef, useState } from 'react'
import { ChevronDown, MoreHorizontal } from 'lucide-react'
import ConnectionIcon from '../../components/connectors/ConnectionIcon'
import type { GmailConnection } from '../../services/api-types'
import { changeGoogleAccountAccess, GOOGLE_ACCESS_SERVICES, googleAccessLabel, googleAccessLevels, googleAccessShortLabel, googleGrantedAccess } from './googleAccountAccess'

/**
 * Google accounts across products: compact summaries, with one permission comparison open at a time.
 * Change access opens the same form, retaining the existing connection.
 * Less common actions sit in a More menu.
 */
export function GoogleAccountList({ connections, activeId, busyId, readOnly, canRemove, onSendTest, onToggle, onReconnect, onRemove, onSetDefault, workspacePath, onChangeAccess }: {
  onChangeAccess?: (conn: GmailConnection) => void
  connections: GmailConnection[]
  activeId?: string | null
  busyId: string | null
  readOnly?: boolean
  canRemove?: (conn: GmailConnection) => boolean
  onSendTest: (conn: GmailConnection) => void
  onToggle: (conn: GmailConnection) => void
  onReconnect: (conn: GmailConnection) => void
  onRemove: (conn: GmailConnection) => void
  onSetDefault?: (conn: GmailConnection) => void
  workspacePath?: string | null
}) {
  const [expandedId, setExpandedId] = useState<string | null>(null)
  const listId = useId()
  return (
    <ul className="space-y-2.5" data-testid="google-account-list">
      {connections.map(conn => {
        const ready = conn.ready !== false && conn.enabled
        const busy = busyId === conn.id
        const manageAllowed = !readOnly && conn.can_manage !== false
        const reconnectAllowed = manageAllowed && conn.can_reconnect !== false
        const removalAllowed = canRemove ? canRemove(conn) : !readOnly
        const access = googleAccessLevels(conn)
        const scopes = conn.auth?.scopes
        const granted = scopes ? googleGrantedAccess(scopes) : null
        const expanded = expandedId === conn.id
        const permissionsId = `${listId}-${conn.id}-permissions`
        const displayEmail = conn.email || conn.display_name
        const isUsedHere = Boolean(activeId && activeId === conn.id)
        const roleLabel = conn.personal ? 'Personal' : conn.is_default ? 'Company default' : 'Company account'
        const statusDotClass = !conn.enabled ? 'bg-muted-foreground/50' : ready ? 'bg-success' : 'bg-warning'
        const statusLabel = !conn.enabled ? 'Turned off' : conn.ready === false ? 'Needs sign-in' : 'Connected'
        const enabledServices = GOOGLE_ACCESS_SERVICES.filter(service => {
          const level = service.key === 'gmail' ? access.gmail : access.levels[service.key] ?? 'off'
          return level !== 'off'
        })
        const missingGrant = granted && GOOGLE_ACCESS_SERVICES.some(service => {
          const requested = service.key === 'gmail' ? access.gmail : access.levels[service.key] ?? 'off'
          const actual = service.key === 'gmail' ? granted.gmail : granted.levels[service.key] ?? 'off'
          if (service.key === 'gmail') return (conn.allow_read_access && !granted.gmailRead) || (conn.allow_agent_write_access && !granted.gmailWrite)
          return requested !== 'off' && (actual === 'off' || (requested === 'write' && actual !== 'write'))
        })
        return (
          <li key={conn.id} className="min-w-0 rounded-xl border border-border bg-card p-3.5">
            <div className="flex flex-wrap items-center gap-2.5">
              <div className="flex h-7 w-7 shrink-0 items-center justify-center rounded-md bg-muted">
                <ConnectionIcon icon="google" name="Google" size="sm" />
              </div>
              <div className="min-w-0 flex-1 basis-40">
                <div className="truncate text-sm font-medium text-foreground" title={displayEmail}>{displayEmail}</div>
                <div className="mt-0.5 flex flex-wrap items-center gap-1.5 text-xs text-muted-foreground">
                  <span className={`h-1.5 w-1.5 shrink-0 rounded-full ${statusDotClass}`} />
                  <span>{statusLabel}</span>
                  <span aria-hidden="true">·</span>
                  <span>{roleLabel}</span>
                  {isUsedHere && <span className="rounded-full border border-success/35 bg-success/10 px-1.5 py-0.5 text-[10px] font-medium leading-none text-success">Used here</span>}
                </div>
              </div>
              <div className="ml-auto flex shrink-0 items-center gap-1">
                <button type="button" disabled={!(conn.ready === false ? reconnectAllowed : manageAllowed) || busy} onClick={() => { setExpandedId(null); if (conn.ready === false) onReconnect(conn); else if (onChangeAccess) onChangeAccess(conn); else changeGoogleAccountAccess(conn, workspacePath) }}
                  className={`rounded-md border px-2.5 py-1 text-xs font-medium focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-50 ${conn.ready === false ? 'border-primary bg-primary text-primary-foreground hover:opacity-95' : 'border-border text-foreground hover:bg-muted'}`}>
                  {conn.ready === false ? 'Sign in again' : 'Change access'}
                </button>
                <MoreMenu disabled={busy || (readOnly && !removalAllowed)} label={`More for ${displayEmail}`} items={[
                  { label: 'Send a test email', disabled: !manageAllowed || busy, onSelect: () => onSendTest(conn) },
                  ...(onSetDefault ? [{ label: 'Make default', disabled: !manageAllowed || busy || conn.is_default || !conn.enabled || conn.personal, onSelect: () => onSetDefault(conn) }] : []),
                  { label: 'Reconnect', disabled: !reconnectAllowed || busy, onSelect: () => onReconnect(conn) },
                  { label: conn.enabled ? 'Turn off' : 'Turn on', disabled: !manageAllowed || busy, onSelect: () => onToggle(conn) },
                  { label: conn.personal && workspacePath ? 'Remove from this project' : 'Remove', disabled: !removalAllowed || busy, danger: true, onSelect: () => onRemove(conn) },
                ]} />
              </div>
            </div>
            {granted && access.gmail === 'off' && granted.gmailRead && <p className="mt-2.5 rounded-lg border border-warning/35 bg-warning/10 px-2.5 py-2 text-xs text-foreground">Gmail reading is granted by Google but disabled in AgentWorks. Use Change access to enable it.</p>}
            {missingGrant && <p className="mt-2.5 rounded-lg border border-warning/35 bg-warning/10 px-2.5 py-2 text-xs text-foreground">Some selected access isn’t approved in Google yet. Click Change access to approve it.</p>}
            <div className="mt-2.5 flex flex-wrap items-center gap-1.5 border-t border-border/65 pt-2.5" aria-label="Saved AgentWorks access">
              {enabledServices.length > 0 ? enabledServices.map(service => {
                const level = service.key === 'gmail' ? access.gmail : access.levels[service.key] ?? 'off'
                return <span key={service.key} title={`${service.label}: ${googleAccessLabel(service.key, level)}`} className="inline-flex items-center gap-1 rounded-md bg-muted/70 px-1.5 py-0.5 text-[11px] text-foreground/90">
                  <ConnectionIcon icon={service.icon} name={service.label} size="xs" />
                  <span>{service.label}</span>
                  <span className="text-[10px] text-muted-foreground">· {googleAccessShortLabel(service.key, level)}</span>
                </span>
              }) : <span className="text-xs text-muted-foreground">Notifications only</span>}
              <button type="button" aria-label={`${expanded ? 'Hide' : 'Show'} permissions for ${displayEmail}`} aria-expanded={expanded} aria-controls={permissionsId}
                onClick={() => setExpandedId(expanded ? null : conn.id)}
                className="ml-auto inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-xs text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
                Permissions <ChevronDown aria-hidden="true" className={`h-3.5 w-3.5 transition-transform ${expanded ? 'rotate-180' : ''}`} />
              </button>
            </div>
            {expanded && <div id={permissionsId} className="mt-2.5 border-t border-border/65 pt-2.5">
              {!ready && <p className="mb-2 text-xs text-muted-foreground">Saved settings · available after sign-in and enabling this account</p>}
              <table className="w-full table-fixed text-left text-xs">
                <caption className="sr-only">Permissions for {displayEmail}</caption>
                <thead><tr className="text-muted-foreground">
                  <th scope="col" className="w-[30%] pb-2 font-normal">App</th>
                  <th scope="col" className="pb-2 pr-2 font-normal">AgentWorks</th>
                  <th scope="col" className="pb-2 font-normal">Google</th>
                </tr></thead>
                <tbody>{GOOGLE_ACCESS_SERVICES.map(service => {
                  const level = service.key === 'gmail' ? access.gmail : access.levels[service.key] ?? 'off'
                  const googleLevel = granted ? service.key === 'gmail' ? granted.gmail : granted.levels[service.key] ?? 'off' : null
                  const mismatch = Boolean(granted && level !== 'off' && (googleLevel === 'off' || (level === 'write' && googleLevel !== 'write')))
                  return <tr key={service.key} className="border-t border-border/50">
                    <th scope="row" className="py-1.5 pr-2 font-normal text-foreground"><span className="flex items-center gap-1.5"><ConnectionIcon icon={service.icon} name={service.label} size="xs" />{service.label}</span></th>
                    <td className={`py-1.5 pr-2 ${level === 'off' ? 'text-muted-foreground' : 'text-foreground'}`}>{googleAccessLabel(service.key, level)}</td>
                    <td className={`py-1.5 ${mismatch ? 'font-medium text-warning' : 'text-muted-foreground'}`}>{googleLevel === null ? 'Not checked' : service.key === 'gmail' && granted ? [granted.gmailRead && 'Read', granted.gmailWrite && 'Drafts', granted.gmailSend && 'Send'].filter(Boolean).join(', ') || 'No access' : googleLevel === 'off' ? 'No access' : googleAccessLabel(service.key, googleLevel)}</td>
                  </tr>
                })}</tbody>
              </table>
              {conn.client_name && <p className="mt-2 break-all text-[10px] text-muted-foreground">Google sign-in app: {conn.client_name === 'platform' ? 'Company app' : conn.client_name}</p>}
            </div>}
          </li>
        )
      })}
    </ul>
  )
}

function MoreMenu({ label, items, disabled }: { label: string; items: { label: string; onSelect: () => void; danger?: boolean; disabled?: boolean }[]; disabled?: boolean }) {
  const [open, setOpen] = useState(false)
  const ref = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (!open) return
    const close = (event: MouseEvent) => { if (!ref.current?.contains(event.target as Node)) setOpen(false) }
    document.addEventListener('mousedown', close)
    return () => document.removeEventListener('mousedown', close)
  }, [open])
  return (
    <div ref={ref} className="relative">
      <button type="button" disabled={disabled} aria-label={label} aria-expanded={open} onClick={() => setOpen(value => !value)} className="rounded-md p-1.5 text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50">
        <MoreHorizontal className="h-4 w-4" />
      </button>
      {open && (
        <div role="menu" className="absolute right-0 z-20 mt-1 min-w-44 overflow-hidden rounded-md border border-border bg-card py-1 shadow-lg">
          {items.map(item => (
            <button key={item.label} role="menuitem" type="button" disabled={disabled || item.disabled} onClick={() => { setOpen(false); item.onSelect() }}
              className={`block w-full px-3 py-2 text-left text-xs hover:bg-muted disabled:opacity-50 ${item.danger ? 'text-destructive' : 'text-foreground'}`}>
              {item.label}
            </button>
          ))}
        </div>
      )}
    </div>
  )
}
