import { useState, type ReactNode } from 'react'
import { Building2, X } from 'lucide-react'
import type { PersonCompanyApp } from '../../api/companyApps'
import { useAuthStore } from '../../stores/useAuthStore'
import { useWorkspaceConnectionStore } from '../../stores/useWorkspaceConnectionStore'
import { usePanelSwitcherStore } from '../../stores/usePanelSwitcherStore'
import { useCompanyApps } from './useCompanyApps'

/** Asks the project panel to open an app's setup screen (Google apps, Slack as me). The panel sets handled when it can. */
export const OPEN_COMPANY_APP_SETUP_EVENT = 'agentworks:open-company-app-setup'
export type CompanyAppSetupRequest = { screen: string; handled: boolean }

export function openCompanyAppSetup(screen: string): boolean {
  const detail: CompanyAppSetupRequest = { screen, handled: false }
  window.dispatchEvent(new CustomEvent(OPEN_COMPANY_APP_SETUP_EVENT, { detail }))
  if (detail.handled) return true
  // The project panel isn't showing (another screen is open on the right): open the setup screen the way ⌘K does.
  const entry = usePanelSwitcherStore.getState().entries.work
  const opened = !!entry?.panels.some(panel => panel.id === screen)
  console.info('[COMPANY_APPS]', { event: 'chat_notice_open_setup', screen, via: opened ? 'toolbar' : 'none', reason: opened ? undefined : 'screen_not_in_project' })
  if (!opened) return false
  usePanelSwitcherStore.getState().setToolbarMinimized(false)
  entry!.open(screen)
  return true
}

const MAX_BUTTONS = 3

/** The apps worth a chat notice: ones the person can connect with one click. Brain is built in, so it stays on the panel. */
export function companyAppsToOffer(apps?: PersonCompanyApp[]): PersonCompanyApp[] {
  if (!Array.isArray(apps)) return []
  return apps.filter(app => app.needs_you && !app.hidden && app.name.trim().toLowerCase() !== 'brain'
    && (app.state === 'connect' || app.state === 'sign_in_again' || app.state === 'use_here'))
}

const names = (apps: PersonCompanyApp[]) => apps.length <= 2 ? apps.map(app => app.name).join(' and ')
  : `${apps.slice(0, 2).map(app => app.name).join(', ')} and ${apps.length - 2} more`

/**
 * Organization apps in the chat's notice slot (owner, 14 Dec): when the organization has Slack, Google or another MCP on
 * and this person hasn't connected it in this project, the chat offers one-click Connect, like the plugin and Team
 * onboarding notices. One notice at a time: with nothing to offer, or once dismissed, the next notice (children) shows.
 * Dismissing remembers the apps offered; a new app brings it back.
 */
export function CompanyAppsChatNotice({ workspacePath, children }: { workspacePath?: string; children: ReactNode }) {
  const person = useAuthStore(s => s.user?.id)
  const server = useWorkspaceConnectionStore(s => s.activeWorkspaceId)
  const { data, pending, error, note, connect } = useCompanyApps(workspacePath || '', !!workspacePath, screen => openCompanyAppSetup(screen))
  const [memory, setMemory] = useState<{ key: string; ids: string[] }>()
  const [closed, setClosed] = useState('')
  const key = JSON.stringify(['company-apps-chat-notice', person, server, workspacePath])
  const offer = data && !data.panel_hidden ? companyAppsToOffer(data.apps) : []
  const ids = offer.map(app => `${app.name}:${app.state}`)
  let dismissed = memory?.key === key ? memory.ids : []
  try {
    const stored = JSON.parse(localStorage.getItem(key) || 'null')
    if (Array.isArray(stored)) dismissed = stored
  } catch { /* Storage may be disabled. */ }
  const busy = Object.keys(pending).length > 0
  // Keep the notice while a Connect is in flight or has something to say, even after its last app connects.
  const fresh = ids.some(id => !dismissed.includes(id))
  if (!fresh && (closed === key || (!busy && !note && !error))) return <>{children}</>

  const dismiss = () => {
    setMemory({ key, ids })
    setClosed(key)
    try { localStorage.setItem(key, JSON.stringify(ids)) } catch { /* In-memory only. */ }
    console.info('[COMPANY_APPS]', { event: 'chat_notice_dismissed', count: ids.length })
  }
  const label = (app: PersonCompanyApp) => pending[app.name] === 'working' ? 'Connecting…'
    : pending[app.name] === 'signing_in' ? 'Finish signing in…'
    : app.state === 'sign_in_again' ? `Sign in to ${app.name}` : app.state === 'use_here' ? `Use ${app.name} here` : `Connect ${app.name}`
  return <div role="region" aria-label="Organization apps" data-testid="company-apps-chat-notice" className="mx-3 mb-1.5 flex flex-wrap items-center gap-2 rounded-lg border border-border bg-card px-3 py-2 text-xs">
    <Building2 className="h-4 w-4 shrink-0 text-primary" aria-hidden />
    <div className="min-w-[min(100%,140px)] flex-1">
      <span className="font-medium">{offer.length > 0 ? `Your organization uses ${names(offer)}` : 'Organization apps'}</span>
      <p className="text-[11px] text-muted-foreground">{error ? <span role="alert" className="text-destructive">{error}</span>
        : note ? <span role="status">{note}</span>
        : 'Connect so agents in this project can use them.'}</p>
    </div>
    <div className="flex flex-wrap items-center gap-2">
      {offer.slice(0, MAX_BUTTONS).map(app => <button key={app.name} type="button" disabled={pending[app.name] === 'working'} onClick={() => void connect(app)}
        className="rounded-md bg-primary px-2.5 py-1 font-medium text-primary-foreground hover:bg-primary/90 disabled:opacity-70">
        {label(app)}
      </button>)}
      <button type="button" aria-label="Dismiss organization apps notice" className="p-1 text-muted-foreground hover:text-foreground" onClick={dismiss}><X className="h-4 w-4" /></button>
    </div>
  </div>
}
