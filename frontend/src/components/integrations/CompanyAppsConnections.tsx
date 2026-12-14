import { useState } from 'react'
import { ChevronDown, ChevronRight, Minus } from 'lucide-react'
import type { PersonCompanyApp } from '../../api/companyApps'
import { useCompanyApps } from './useCompanyApps'
import { CompanyAppIcon } from './CompanyAppIcon'
import { CompanyVaultSharedList } from './CompanyVaultSharedList'
import { SignInCopyIconButton, logGoogleConnectLinkCopied } from './SignInLinkRow'

/**
 * "Your company's apps" in a project's Connections list (#6340): the apps an administrator picked, each with a
 * one-click Connect that signs the person in with their own account and uses it in this project. The server decides
 * each app's state. Each person can minimize the list for themselves (fold it, or hide single apps under "Hidden");
 * that is saved on their account for every project and never disconnects anything.
 */
export function CompanyAppsConnections({ workspacePath, onOpenSetup }: { workspacePath: string; onOpenSetup?: (screen: string) => boolean | void }) {
  const { data, pending, signInUrls, error, reportError, note, connect, saveView, addVaultItem } = useCompanyApps(workspacePath, true, onOpenSetup)
  const [showHidden, setShowHidden] = useState(false)
  if (!data) return null
  // The company Vault list shows whenever the server sends it (a project on a server with Vault), even with no apps.
  const vaultList = data.vault_shared ? <CompanyVaultSharedList items={data.vault_shared} pending={pending} onUse={item => void addVaultItem(item)}/> : null
  if (data.apps.length === 0) return vaultList && <div>{vaultList}{note && <p role="status" className="px-2 pt-1 text-[11px] text-muted-foreground">{note}</p>}{error && <p role="alert" className="px-2 pt-1 text-[11px] text-destructive">{error}</p>}</div>

  const shown = data.apps.filter(app => !app.hidden)
  const hidden = data.apps.filter(app => app.hidden)
  const connected = data.apps.filter(app => app.state === 'connected').length
  const row = (app: PersonCompanyApp, isHidden: boolean) => {
    const step = pending[app.name]
    let right
    if (isHidden) right = <button type="button" className="font-medium text-primary" onClick={() => void saveView({ name: app.name, hidden: false })}>Show</button>
    else if (step === 'working') right = <span className="text-muted-foreground">Connecting…</span>
    else if (step === 'signing_in' && app.state !== 'connected') right = (
      <span className="inline-flex items-center gap-1 text-muted-foreground">
        <span>Finish signing in…</span>
        {signInUrls[app.name] && (
          <SignInCopyIconButton
            url={signInUrls[app.name]}
            appName={app.name}
            onCopied={() => { if (app.name.toLowerCase() === 'google') logGoogleConnectLinkCopied('organization_connections') }}
            onCopyError={reportError}
          />
        )}
      </span>
    )
    else if (app.state === 'connected') right = <span className="text-success">Connected</span>
    else if (app.state === 'waiting_for_admin') right = <span className="text-muted-foreground" title="Your admin is setting this app up">Waiting for your admin</span>
    else if (app.state === 'asked') right = <span className="text-muted-foreground">Asked an admin</span>
    else if (app.state === 'not_here') right = <span className="text-muted-foreground" title="Online projects use their own Project vault">Not available here</span>
    else right = <button type="button" className="font-medium text-primary" onClick={() => void connect(app)}>
      {app.state === 'sign_in_again' ? 'Sign in again' : app.state === 'use_here' ? 'Use here' : app.state === 'ask_access' ? 'Ask for access' : 'Connect'}</button>
    return <div key={app.name} data-testid={`company-app-row-${app.name}`} className={`group/company flex items-center gap-2 rounded-md px-2 py-1.5 text-sm ${isHidden ? 'opacity-70' : ''}`}>
      <span aria-hidden="true" className="shrink-0"><CompanyAppIcon name={app.name} size="xs" /></span>
      <span className="min-w-0 flex-1 truncate">{app.name}{app.company_account && <span className="text-[11px] text-muted-foreground"> · organization account</span>}</span>
      <span className="shrink-0 text-xs">{right}</span>
      {!isHidden && <button type="button" title="Hide for me" aria-label={`Hide ${app.name} for me`} onClick={() => void saveView({ name: app.name, hidden: true })}
        className="grid h-5 w-5 shrink-0 place-items-center rounded text-muted-foreground opacity-0 hover:bg-muted hover:text-foreground focus-visible:opacity-100 group-hover/company:opacity-100 [@media(hover:none)]:opacity-100"><Minus aria-hidden="true" className="h-3 w-3"/></button>}
    </div>
  }
  return <div className="mt-1.5 border-t border-border pt-1.5" aria-label="Organization">
    <div className="flex items-center justify-between px-2 py-1 text-[11px] font-medium text-muted-foreground">
      <button type="button" aria-expanded={!data.collapsed} onClick={() => void saveView({ collapsed: !data.collapsed })} className="inline-flex items-center gap-1 hover:text-foreground">
        {data.collapsed ? <ChevronRight aria-hidden="true" className="h-3 w-3"/> : <ChevronDown aria-hidden="true" className="h-3 w-3"/>}Organization
      </button>
      <span className="tabular-nums">{connected}/{data.apps.length}</span>
    </div>
    {data.collapsed ? <p className="px-2 pb-1 text-xs text-muted-foreground">{connected} connected · {data.apps.length - connected} more · <button type="button" className="font-medium text-primary" onClick={() => void saveView({ collapsed: false })}>Show</button></p>
      : <>
        {shown.length ? shown.map(app => row(app, false)) : <p className="px-2 py-1 text-xs text-muted-foreground">You’ve hidden all of them.</p>}
        {hidden.length > 0 && <button type="button" aria-expanded={showHidden} onClick={() => setShowHidden(!showHidden)} className="flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-xs text-muted-foreground hover:bg-muted">
          {showHidden ? <ChevronDown aria-hidden="true" className="h-3 w-3"/> : <ChevronRight aria-hidden="true" className="h-3 w-3"/>}Hidden · {hidden.length}
        </button>}
        {showHidden && hidden.map(app => row(app, true))}
      </>}
    {!data.collapsed && <p className="px-2 pt-1 text-[11px] text-muted-foreground">Accounts you connect are your own; organization accounts are shared by your admin through the organization Vault.</p>}
    {vaultList}
    {note && <p role="status" className="px-2 pt-1 text-[11px] text-muted-foreground">{note}</p>}
    {error && <p role="alert" className="px-2 pt-1 text-[11px] text-destructive">{error}</p>}
  </div>
}
