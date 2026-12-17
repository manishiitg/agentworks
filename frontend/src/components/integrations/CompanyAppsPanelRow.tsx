import { useState } from 'react'
import { ChevronRight } from 'lucide-react'
import type { PersonCompanyApp } from '../../api/companyApps'
import { CompanyAppIcon } from './CompanyAppIcon'
import { SignInCopyIconButton, logGoogleConnectLinkCopied } from './SignInLinkRow'
import type { useCompanyApps } from './useCompanyApps'

const MAX_ROWS = 6

/**
 * "Company services" on the project panel (#6340, owner's pick A + B, 8 Dec): the company's apps that need one click from
 * this person (Connect, Sign in again, Use here), right on the panel instead of only inside Connections. An app leaves
 * the row once it works here; with nothing left, the row is gone. Hide for me hides the row for this person only; the apps stay
 * in Connections and the plug button keeps its dot. The server decides which apps need the person.
 *
 * It starts folded to one line with connected/total (owner, 9 Dec); a click opens it, and the choice is kept for this
 * person on this device (openKey). Open, it lists the apps that need the person first, then the connected ones
 * (teammate, 9 Dec: "show which apps are connected also"); apps waiting for an admin stay in Connections.
 */
export function CompanyAppsPanelRow({ companyApps, onOpenConnections, onHidden, openKey }: {
  companyApps: ReturnType<typeof useCompanyApps>
  onOpenConnections: () => void
  onHidden?: () => void
  openKey: string
}) {
  const { data, pending, signInUrls, error, reportError, note, connect, saveView } = companyApps
  const [open, setOpen] = useState(() => { try { return localStorage.getItem(openKey) === '1' } catch { return false } })
  const toggle = () => {
    const next = !open
    setOpen(next)
    try { if (next) localStorage.setItem(openKey, '1'); else localStorage.removeItem(openKey) } catch { /* private mode: not kept */ }
  }
  if (!data || data.panel_hidden) return null
  const needs = data.apps.filter(app => app.needs_you)
  const working = data.apps.filter(app => app.state === 'connected')
  const asked = data.apps.filter(app => app.state === 'asked' && !app.hidden)
  if (needs.length === 0 && working.length === 0 && asked.length === 0) return null
  const listed = [...needs, ...asked, ...working]
  const shown = listed.slice(0, MAX_ROWS)
  const connected = working.length
  const action = (app: PersonCompanyApp) => {
    if (app.state === 'connected') return null
    if (app.state === 'asked') return <span className="text-muted-foreground">Asked</span>
    const step = pending[app.name]
    if (step === 'working') return <span className="text-muted-foreground">Connecting…</span>
    if (step === 'signing_in') return (
      <span className="inline-flex items-center gap-1 text-muted-foreground">
        <span>Finish signing in…</span>
        {signInUrls[app.name] && (
          <SignInCopyIconButton
            url={signInUrls[app.name]}
            appName={app.name}
            onCopied={() => { if (app.name.toLowerCase() === 'google') logGoogleConnectLinkCopied('organization_panel') }}
            onCopyError={reportError}
          />
        )}
      </span>
    )
    return <button type="button" onClick={() => void connect(app)} className="rounded-md bg-primary px-2 py-0.5 font-medium text-primary-foreground hover:bg-primary/90">
      {app.state === 'sign_in_again' ? 'Sign in' : app.state === 'use_here' ? 'Use here' : app.state === 'ask_access' ? 'Ask for access' : 'Connect'}
    </button>
  }
  const detail = (app: PersonCompanyApp) => {
    const base = app.state === 'connected' ? <span className="text-emerald-600 dark:text-emerald-400">{app.company_account ? 'Connected · organization account' : 'Connected'}</span>
      : app.state === 'ask_access' ? <span className="text-amber-600 dark:text-amber-400">You don’t have access yet</span>
      : app.state === 'asked' ? 'Waiting for an admin'
      : app.state === 'use_here' && app.company_account ? 'Organization account, not used here yet'
      : app.state === 'use_here' && app.name === 'Brain' ? 'You can read it, not used here yet'
      : app.state === 'sign_in_again' ? <span className="text-amber-600 dark:text-amber-400">Signed out</span>
      : app.state === 'use_here' ? 'Connected, not used here yet' : 'Not connected'
    if (!app.linked_key) return base
    return <>{base}<span> · Key: {app.linked_key}</span></>
  }
  // Same title row as Team (owner, 14 Dec): name and "N of M" on the left, the caret on the right. "Hide for
  // me" sits inside the open section instead of an × on the title row.
  return <section aria-label="Organization" data-testid="company-apps-panel-row" className="space-y-0.5 border-t border-border pt-1.5">
    <button type="button" aria-expanded={open} onClick={toggle} title={`${connected} of ${data.apps.length} connected · ${data.to_connect ?? needs.length} to connect`}
      className="flex w-full min-w-0 items-center gap-1.5 px-1 py-1 text-left">
      <span className="min-w-0 truncate text-xs font-medium hover:text-primary">Organization</span>
      <span className="shrink-0 text-[11px] tabular-nums text-muted-foreground">{connected} of {data.apps.length}</span>
      <span className="ml-auto inline-flex shrink-0 items-center gap-1 text-[10px] text-muted-foreground">
        {needs.length > 0 && <span className="text-amber-700 dark:text-amber-300">{needs.length} to connect</span>}
        <ChevronRight aria-hidden="true" className={`h-3 w-3 ${open ? 'rotate-90' : ''}`}/>
      </span>
    </button>
    {open && shown.map(app => <div key={app.name} data-testid={`company-app-panel-${app.name}`} className="flex items-center gap-2 rounded-md px-1 py-1 text-sm">
      <span aria-hidden="true" className="shrink-0"><CompanyAppIcon name={app.name} size="xs" /></span>
      <span className="min-w-0 flex-1 leading-tight">
        <span className="block truncate">{app.name}</span>
        <span className="block truncate text-[11px] text-muted-foreground">{detail(app)}</span>
      </span>
      <span className="shrink-0 text-xs">{action(app)}</span>
    </div>)}
    {open && <div className="flex items-center gap-3 px-1 py-0.5 text-xs text-muted-foreground">
      {listed.length > shown.length && <button type="button" onClick={onOpenConnections} className="hover:text-foreground">+{listed.length - shown.length} more</button>}
      <button type="button" aria-label="Hide organization on this panel" onClick={() => { void saveView({ panel_hidden: true }); onHidden?.() }} className="ml-auto hover:text-foreground">Hide for me</button>
    </div>}
    {note && <p role="status" className="px-1 text-[11px] text-muted-foreground">{note}</p>}
    {error && <p role="alert" className="px-1 text-[11px] text-destructive">{error}</p>}
  </section>
}
