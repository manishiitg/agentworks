import { useCallback, useEffect, useRef, useState } from 'react'
import { ChevronDown, ChevronRight, Minus } from 'lucide-react'
import { companyAppsApi, safeSignInURL, type PersonCompanyApp, type PersonCompanyApps } from '../../api/companyApps'
import { errorText } from '../../products/work/company/signInApps'
import ConnectionIcon from '../connectors/ConnectionIcon'
import { brandSlugFor } from '../connectors/brandSlug'

/**
 * "Your company's apps" in a project's Connections list (#6340): the apps an administrator picked, each with a
 * one-click Connect that signs the person in with their own account and uses it in this project. The server decides
 * each app's state. Each person can minimize the list for themselves (fold it, or hide single apps under "Hidden");
 * that is saved on their account for every project and never disconnects anything.
 */
export function CompanyAppsConnections({ workspacePath }: { workspacePath: string }) {
  const [data, setData] = useState<PersonCompanyApps | null>(null)
  const [pending, setPending] = useState<Record<string, 'working' | 'signing_in'>>({})
  const [showHidden, setShowHidden] = useState(false)
  const [error, setError] = useState('')
  const [note, setNote] = useState('')
  const alive = useRef(true)
  const load = useCallback(async () => {
    try {
      const next = await companyAppsApi.mine(workspacePath)
      if (!alive.current) return
      setData(next)
      // A sign-in that finished elsewhere shows here as soon as the server says so.
      setPending(current => Object.fromEntries(Object.entries(current).filter(([name, step]) => step === 'working' || next.apps.find(app => app.name === name)?.state !== 'connected')))
    } catch (cause) {
      // No Vault access or no project access: the list is simply not offered here.
      console.info('[COMPANY_APPS]', { event: 'list_unavailable', workspace: workspacePath, reason: errorText(cause, 'unavailable') })
      if (alive.current) setData({ apps: [], collapsed: false })
    }
  }, [workspacePath])
  useEffect(() => { alive.current = true; void load(); return () => { alive.current = false } }, [load])
  const signingIn = Object.values(pending).includes('signing_in')
  useEffect(() => {
    if (!signingIn) return
    const refresh = () => { if (document.visibilityState === 'visible') void load() }
    window.addEventListener('focus', refresh)
    document.addEventListener('visibilitychange', refresh)
    return () => { window.removeEventListener('focus', refresh); document.removeEventListener('visibilitychange', refresh) }
  }, [signingIn, load])

  if (!data || data.apps.length === 0) return null
  const saveView = async (change: { name?: string; hidden?: boolean; collapsed?: boolean }) => {
    setData(current => current && {
      collapsed: change.collapsed ?? current.collapsed,
      apps: current.apps.map(app => change.name === app.name && change.hidden !== undefined ? { ...app, hidden: change.hidden } : app),
    })
    try { await companyAppsApi.view(change) }
    catch (cause) { setError(errorText(cause, 'Could not save that change.')); void load() }
  }
  const connect = async (app: PersonCompanyApp) => {
    setError(''); setNote('')
    setPending(current => ({ ...current, [app.name]: 'working' }))
    try {
      const result = await companyAppsApi.connect(workspacePath, app.name)
      const signIn = safeSignInURL(result.auth_url)
      if (signIn) {
        window.open(signIn, '_blank', 'noopener,noreferrer')
        setPending(current => ({ ...current, [app.name]: 'signing_in' }))
        setNote(`${app.name} sign-in opened in a new tab. Sign in, then come back here.`)
      } else {
        setPending(current => { const next = { ...current }; delete next[app.name]; return next })
        if (result.setup) setError(result.setup.message || `${app.name} needs its company app before you can connect.`)
        else if (result.connected) setNote(`${app.name} connected and added to this project.`)
      }
      await load()
    } catch (cause) {
      setPending(current => { const next = { ...current }; delete next[app.name]; return next })
      setError(errorText(cause, `Could not connect ${app.name}. Try again.`))
      void load()
    }
  }

  const shown = data.apps.filter(app => !app.hidden)
  const hidden = data.apps.filter(app => app.hidden)
  const connected = data.apps.filter(app => app.state === 'connected').length
  const row = (app: PersonCompanyApp, isHidden: boolean) => {
    const step = pending[app.name]
    let right
    if (isHidden) right = <button type="button" className="font-medium text-primary" onClick={() => void saveView({ name: app.name, hidden: false })}>Show</button>
    else if (step === 'working') right = <span className="text-muted-foreground">Connecting…</span>
    else if (step === 'signing_in' && app.state !== 'connected') right = <span className="text-muted-foreground">Finish signing in…</span>
    else if (app.state === 'connected') right = <span className="text-success">Connected</span>
    else if (app.state === 'waiting_for_admin') right = <span className="text-muted-foreground" title="Your admin is setting this app up">Waiting for your admin</span>
    else right = <button type="button" className="font-medium text-primary" onClick={() => void connect(app)}>
      {app.state === 'sign_in_again' ? 'Sign in again' : app.state === 'use_here' ? 'Use here' : 'Connect'}</button>
    return <div key={app.name} data-testid={`company-app-row-${app.name}`} className={`group/company flex items-center gap-2 rounded-md px-2 py-1.5 text-sm ${isHidden ? 'opacity-70' : ''}`}>
      <span aria-hidden="true" className="shrink-0"><ConnectionIcon icon={brandSlugFor(app.name)} name={app.name} size="xs" /></span>
      <span className="min-w-0 flex-1 truncate">{app.name}</span>
      <span className="shrink-0 text-xs">{right}</span>
      {!isHidden && <button type="button" title="Hide for me" aria-label={`Hide ${app.name} for me`} onClick={() => void saveView({ name: app.name, hidden: true })}
        className="grid h-5 w-5 shrink-0 place-items-center rounded text-muted-foreground opacity-0 hover:bg-muted hover:text-foreground focus-visible:opacity-100 group-hover/company:opacity-100 [@media(hover:none)]:opacity-100"><Minus aria-hidden="true" className="h-3 w-3"/></button>}
    </div>
  }
  return <div className="mt-1.5 border-t border-border pt-1.5" aria-label="Your company's apps">
    <div className="flex items-center justify-between px-2 py-1 text-[11px] font-medium text-muted-foreground">
      <button type="button" aria-expanded={!data.collapsed} onClick={() => void saveView({ collapsed: !data.collapsed })} className="inline-flex items-center gap-1 hover:text-foreground">
        {data.collapsed ? <ChevronRight aria-hidden="true" className="h-3 w-3"/> : <ChevronDown aria-hidden="true" className="h-3 w-3"/>}Your company’s apps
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
    {note && <p role="status" className="px-2 pt-1 text-[11px] text-muted-foreground">{note}</p>}
    {error && <p role="alert" className="px-2 pt-1 text-[11px] text-destructive">{error}</p>}
    {!data.collapsed && <p className="px-2 pt-1 text-[11px] text-muted-foreground">Each account is your own. Teammates in this project can’t use it.</p>}
  </div>
}
