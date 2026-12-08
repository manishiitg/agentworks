import { X } from 'lucide-react'
import type { PersonCompanyApp } from '../../api/companyApps'
import ConnectionIcon from '../connectors/ConnectionIcon'
import { brandSlugFor } from '../connectors/brandSlug'
import type { useCompanyApps } from './useCompanyApps'

const MAX_ROWS = 3

/**
 * "Company apps" on the project panel (#6340, owner's pick A + B, 8 Dec): the company's apps that need one click from
 * this person (Connect, Sign in again, Use here), right on the panel instead of only inside Connections. An app leaves
 * the row once it works here; with nothing left, the row is gone. × hides the row for this person only; the apps stay
 * in Connections and the plug button keeps its dot. The server decides which apps need the person.
 */
export function CompanyAppsPanelRow({ companyApps, onOpenConnections, onHidden }: {
  companyApps: ReturnType<typeof useCompanyApps>
  onOpenConnections: () => void
  onHidden?: () => void
}) {
  const { data, pending, error, note, connect, saveView } = companyApps
  if (!data || data.panel_hidden) return null
  const needs = data.apps.filter(app => app.needs_you)
  if (needs.length === 0) return null
  const shown = needs.slice(0, MAX_ROWS)
  const action = (app: PersonCompanyApp) => {
    const step = pending[app.name]
    if (step === 'working') return <span className="text-muted-foreground">Connecting…</span>
    if (step === 'signing_in') return <span className="text-muted-foreground">Finish signing in…</span>
    return <button type="button" onClick={() => void connect(app)} className="rounded-md bg-primary px-2 py-0.5 font-medium text-primary-foreground hover:bg-primary/90">
      {app.state === 'sign_in_again' ? 'Sign in' : app.state === 'use_here' ? 'Use here' : 'Connect'}
    </button>
  }
  const detail = (app: PersonCompanyApp) => app.state === 'sign_in_again' ? <span className="text-amber-600 dark:text-amber-400">Signed out</span>
    : app.state === 'use_here' ? 'Connected, not used here yet' : 'Not connected'
  return <section aria-label="Company apps" data-testid="company-apps-panel-row" className="space-y-0.5 border-t border-border pt-1.5">
    <div className="flex items-center gap-1.5 px-1 text-[11px] font-medium text-muted-foreground">
      <span>Company apps</span>
      <span className="text-amber-600 dark:text-amber-400">· {data.to_connect ?? needs.length} to connect</span>
      <button type="button" title="Hide for me" aria-label="Hide company apps on this panel" onClick={() => { void saveView({ panel_hidden: true }); onHidden?.() }}
        className="ml-auto grid h-5 w-5 place-items-center rounded hover:bg-muted hover:text-foreground"><X aria-hidden="true" className="h-3 w-3"/></button>
    </div>
    {shown.map(app => <div key={app.name} data-testid={`company-app-panel-${app.name}`} className="flex items-center gap-2 rounded-md px-1 py-1 text-sm">
      <span aria-hidden="true" className="shrink-0"><ConnectionIcon icon={brandSlugFor(app.name)} name={app.name} size="xs" /></span>
      <span className="min-w-0 flex-1 leading-tight">
        <span className="block truncate">{app.name}</span>
        <span className="block truncate text-[11px] text-muted-foreground">{detail(app)}</span>
      </span>
      <span className="shrink-0 text-xs">{action(app)}</span>
    </div>)}
    {needs.length > shown.length && <button type="button" onClick={onOpenConnections} className="px-1 py-0.5 text-xs text-muted-foreground hover:text-foreground">+{needs.length - shown.length} more</button>}
    {note && <p role="status" className="px-1 text-[11px] text-muted-foreground">{note}</p>}
    {error && <p role="alert" className="px-1 text-[11px] text-destructive">{error}</p>}
  </section>
}
