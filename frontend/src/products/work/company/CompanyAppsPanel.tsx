import { useCallback, useEffect, useState } from 'react'
import { CheckCircle2, Copy, Search } from 'lucide-react'
import { Button } from '../../../components/ui/Button'
import { Input } from '../../../components/ui/Input'
import { SecretField } from '../../../components/ui/SecretField'
import ConfirmationDialog from '../../../components/ui/ConfirmationDialog'
import { CompanyAppIcon } from '../../../components/integrations/CompanyAppIcon'
import { companyAppsApi, type AdminCompanyApp, type AdminCompanyApps, type CompanyVaultItem } from '../../../api/companyApps'
import { errorText } from './signInApps'
import { CompanyVaultSharedTable } from './CompanyVaultSharedTable'
import { SignInAppsPanel } from './SignInAppsPanel'

/**
 * Company › Connections (#6340): an administrator picks the apps the company uses. They show in every project's Connections
 * list, where each person connects their own account with one click. Apps that need a company OAuth app get its setup
 * form here; until it is saved, people see "Waiting for your admin". The server decides who may change the list.
 */
export function CompanyAppsPanel() {
  const [data, setData] = useState<AdminCompanyApps | null>(null)
  const [loadError, setLoadError] = useState('')
  const [adding, setAdding] = useState(false)
  const [query, setQuery] = useState('')
  const [open, setOpen] = useState<string | null>(null)
  const [notice, setNotice] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState('')
  const [removing, setRemoving] = useState<string | null>(null)
  const load = useCallback(async () => {
    try { setData(await companyAppsApi.adminList()); setLoadError('') }
    catch (cause) { setLoadError(errorText(cause, 'Could not load the organization’s connections.')) }
  }, [])
  useEffect(() => { void load() }, [load])

  const add = async (name: string, needsApp: boolean) => {
    setBusy(name); setError(''); setNotice('')
    try {
      await companyAppsApi.add(name)
      await load()
      setNotice(needsApp ? `${name} added. Set up its organization app below so people can connect.` : `${name} added. It now shows in every project’s Connections list.`)
      if (needsApp) setOpen(name)
    } catch (cause) { setError(errorText(cause, `Could not add ${name}.`)) }
    finally { setBusy('') }
  }
  const closeRequest = async (id: string) => {
    setBusy(id); setError('')
    try { await companyAppsApi.closeRequest(id); await load() }
    catch (cause) { setError(errorText(cause, 'Could not close that request.')) }
    finally { setBusy('') }
  }
  const remove = async () => {
    if (!removing) return
    setBusy(removing); setError('')
    try {
      await companyAppsApi.remove(removing)
      setNotice(`${removing} removed from the organization’s connections. Accounts people already connected keep working.`)
      if (open === removing) setOpen(null)
      await load()
    } catch (cause) { setError(errorText(cause, `Could not remove ${removing}.`)) }
    finally { setBusy(''); setRemoving(null) }
  }

  const q = query.trim().toLowerCase()
  const offered = (data?.catalog || []).filter(app => !q || app.name.toLowerCase().includes(q))
  return <section aria-label="Organization connections">
    {notice && <p role="status" className="mb-4 flex items-start gap-2 rounded-md border border-emerald-500/30 bg-emerald-500/10 px-3 py-2 text-xs text-emerald-700 dark:text-emerald-300"><CheckCircle2 aria-hidden="true" className="mt-0.5 h-3.5 w-3.5 shrink-0"/><span>{notice}</span></p>}
    <div className="flex flex-wrap items-center gap-2">
      <h2 className="flex-1 text-base font-semibold">Connections</h2>
      {data && <Button size="sm" variant={adding ? 'outline' : 'default'} onClick={() => { setAdding(!adding); setQuery('') }}>{adding ? 'Done' : 'Add connection'}</Button>}
    </div>
    <p className="mb-4 mt-1 text-sm text-muted-foreground">Choose services for your projects. Each person connects their own account where required.</p>
    {loadError && <p role="alert" className="mb-4 text-xs text-destructive">{loadError} <button type="button" className="underline" onClick={() => void load()}>Try again</button></p>}
    {error && <p role="alert" className="mb-4 text-xs text-destructive">{error}</p>}
    {!data && !loadError && <p role="status" className="text-sm text-muted-foreground">Loading…</p>}
    {data && adding && <div className="mb-5">
      <label className="relative mb-3 block">
        <Search aria-hidden="true" className="pointer-events-none absolute left-2.5 top-2.5 h-3.5 w-3.5 text-muted-foreground"/>
        <Input aria-label="Search services" className="pl-8" placeholder="Search services" value={query} onChange={event => setQuery(event.target.value)} autoFocus/>
      </label>
      {offered.length === 0 ? <p className="text-xs text-muted-foreground">{data.catalog.length ? 'No more services match.' : 'Every service in the catalog is already on the list.'}</p>
        : <div className="grid grid-cols-[repeat(auto-fill,minmax(180px,1fr))] gap-2">
          {offered.map(app => <button key={app.name} type="button" disabled={!!busy} onClick={() => void add(app.name, app.needs_company_app)}
            className="flex items-center gap-2.5 rounded-lg border border-border bg-card p-2.5 text-left hover:border-primary disabled:opacity-60">
            <AppMark name={app.name}/>
            <span className="min-w-0"><span className="block truncate text-sm font-medium">{busy === app.name ? 'Adding…' : app.name}</span>
              <span className="block text-[11px] text-muted-foreground">{app.needs_company_app ? 'Needs an organization app' : 'Ready right away'}</span></span>
          </button>)}
        </div>}
    </div>}
    {data && !!data.requests?.length && <div className="mb-5 rounded-lg border border-amber-500/40 bg-amber-500/5 p-3" aria-label="Access requests">
      <p className="mb-1 text-[11px] font-semibold uppercase tracking-wide text-amber-700 dark:text-amber-300">Asked for access · {data.requests.length}</p>
      <p className="mb-2 text-xs text-muted-foreground">Give access in Brain or the organization Vault, then mark it done. A request also closes on its own once the person has access.</p>
      {data.requests.map(request => <div key={request.id} data-testid={`company-app-request-${request.id}`} className="flex flex-wrap items-center gap-2 py-1 text-sm">
        <AppMark name={request.app}/>
        <span className="min-w-0 flex-1"><b>{request.person}</b> asked for <b>{request.app}</b>{request.project ? <span className="text-muted-foreground"> from {request.project}</span> : null}</span>
        <Button size="sm" variant="outline" disabled={busy === request.id} onClick={() => void closeRequest(request.id)}>{busy === request.id ? 'Saving…' : 'Done'}</Button>
      </div>)}
    </div>}
    {data && <>
      <p className="mb-2 text-[11px] font-semibold uppercase tracking-wide text-muted-foreground">Built in</p>
      {/* Google, Slack and GitHub: one row each, with their set-up inside the row (#7339). */}
      <SignInAppsPanel rowsOnly/>
      {(data.builtins || []).filter(app => app.kind === 'brain').map(app => <div key={app.name} data-testid={`company-builtin-${app.name}`} className="mb-2 flex flex-wrap items-center gap-3 rounded-lg border border-border bg-card p-3">
        <AppMark name={app.name}/>
        <div className="min-w-[160px] flex-1">
          <p className="text-sm font-medium">{app.name}</p>
          <p className="mt-0.5 text-xs text-muted-foreground">{app.kind === 'brain' ? 'Organization knowledge. People read the folders their Brain role allows; give access in Brain.'
            : app.ready ? 'Sign-in app set · each person signs in with their own account.' : 'Set up its sign-in app on the Sign-in apps tab to offer it.'}</p>
        </div>
        <span className={`rounded-full border px-2 py-0.5 text-[11px] font-medium ${app.kind === 'brain' ? 'border-border text-muted-foreground' : app.ready ? 'border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300' : 'border-amber-500/40 bg-amber-500/10 text-amber-700 dark:text-amber-300'}`}>
          {app.kind === 'brain' ? 'Brain access' : app.ready ? 'Each person signs in' : 'Needs setup'}</span>
      </div>)}
    </>}
    {data && data.apps.length === 0 && !adding && <div className="mt-4 rounded-lg border border-dashed border-border p-6 text-center">
      <p className="text-sm font-medium">No connections yet</p>
      <p className="mt-1 text-xs text-muted-foreground">Choose Add connection to offer services such as Linear, Notion or Jira.</p>
    </div>}
    {data && data.apps.length > 0 && <>
      <p className="mb-2 mt-4 text-[11px] font-semibold uppercase tracking-wide text-muted-foreground">Picked by you · {data.apps.length}</p>
      {data.apps.map(app => <CompanyAppRow key={app.name} app={app} open={open === app.name} redirectURI={data.redirect_uri || ''} busy={busy === app.name}
        onOpen={() => { setNotice(''); setOpen(app.name) }} onCancel={() => setOpen(null)} onRemove={() => setRemoving(app.name)}
        onSaved={async () => { setOpen(null); await load(); setNotice(`${app.name} app saved. People can now connect ${app.name} in any project.`) }}
        onSignInSaved={async (message: string) => { setOpen(null); await load(); setNotice(message) }}/>)}
    </>}
    {data && <CompanyVaultSharedTable/>}
    <ConfirmationDialog isOpen={removing !== null} onClose={() => setRemoving(null)} onConfirm={() => void remove()} isLoading={!!removing && busy === removing} loadingText="Removing…"
      title={`Remove ${removing ?? ''} from the organization’s connections?`} confirmText="Remove"
      message="It stops showing in projects’ Connections lists. Accounts people already connected keep working."/>
  </section>
}

/** The app's logo, the same one the rest of the app shows (a tinted initial when it has none; Brain's own mark). */
function AppMark({ name }: { name: string }) {
  return <span aria-hidden="true" className="shrink-0"><CompanyAppIcon name={name} size="sm" /></span>
}

function CompanyAppRow({ app, open, redirectURI, busy, onOpen, onCancel, onRemove, onSaved, onSignInSaved }: {
  app: AdminCompanyApp; open: boolean; redirectURI: string; busy: boolean
  onOpen: () => void; onCancel: () => void; onRemove: () => void; onSaved: () => Promise<void>; onSignInSaved: (message: string) => Promise<void>
}) {
  const [choosing, setChoosing] = useState(false)
  const company = app.signs_in === 'company'
  const needsSetup = !company && app.needs_company_app && !app.ready
  const canSetUp = !company && app.needs_company_app && !!app.app_key
  const line = company ? `One organization account from the organization Vault: ${app.vault_label || app.vault_item}. People it is shared with use it; others can ask for access.`
    : !app.in_catalog ? 'People can’t connect it on this server: its catalog entry has no sign-in. Fix the entry, or remove it here.'
    : !app.needs_company_app ? 'People sign in with their own account. Nothing to set up.'
      : needsSetup ? 'Needs an organization app before people can connect.' : 'Organization app set · people sign in with their own account.'
  return <div data-testid={`company-app-${app.name}`} className={`mb-2.5 rounded-lg border bg-card ${open ? 'border-primary' : 'border-border'}`}>
    <div className="flex flex-wrap items-center gap-3 p-3.5">
      <AppMark name={app.name}/>
      <div className="min-w-[160px] flex-1">
        <p className="flex flex-wrap items-center gap-2 text-sm font-medium">{app.name}
          {needsSetup || !app.in_catalog ? <span className="rounded-full border border-amber-500/40 bg-amber-500/10 px-2 py-0.5 text-[11px] font-medium text-amber-700 dark:text-amber-300">Needs setup</span>
            : <span className="rounded-full border border-emerald-500/30 bg-emerald-500/10 px-2 py-0.5 text-[11px] font-medium text-emerald-700 dark:text-emerald-300">Ready</span>}</p>
        <p className="mt-0.5 text-xs text-muted-foreground">{line}</p>
      </div>
      <span className={`rounded-full border px-2 py-0.5 text-[11px] font-medium ${company ? 'border-sky-500/40 bg-sky-500/10 text-sky-700 dark:text-sky-300' : 'border-border text-muted-foreground'}`}>{company ? 'One organization account' : 'Each person signs in'}</span>
      {!choosing && <Button size="sm" variant="outline" onClick={() => setChoosing(true)}>Who signs in</Button>}
      {canSetUp && !open && <Button size="sm" variant={needsSetup ? 'default' : 'outline'} onClick={onOpen}>{needsSetup ? 'Set up' : 'Change'}</Button>}
      <Button size="sm" variant="ghost" className="text-destructive" disabled={busy} onClick={onRemove}>Remove</Button>
    </div>
    {choosing && <WhoSignsIn app={app} onCancel={() => setChoosing(false)} onSaved={async message => { setChoosing(false); await onSignInSaved(message) }}/>}
    {open && app.app_key && <AppSetupForm name={app.name} appKey={app.app_key} configured={app.ready} redirectURI={redirectURI} onSaved={onSaved} onCancel={onCancel}/>}
  </div>
}

function AppSetupForm({ name, appKey, configured, redirectURI, onSaved, onCancel }: { name: string; appKey: string; configured: boolean; redirectURI: string; onSaved: () => Promise<void>; onCancel: () => void }) {
  const [clientID, setClientID] = useState('')
  const [secret, setSecret] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [copied, setCopied] = useState('')
  const canSave = !busy && !!clientID.trim() && !!secret.trim()
  const save = async () => {
    if (!canSave) return
    setBusy(true); setError('')
    try { await companyAppsApi.saveApp(appKey, clientID.trim(), secret.trim()); setSecret(''); await onSaved() }
    catch (cause) { setError(errorText(cause, `Could not save the ${name} app.`)) }
    finally { setBusy(false) }
  }
  const copy = async () => {
    try { await navigator.clipboard.writeText(redirectURI); setCopied('Copied.') } catch { setCopied('Could not copy. Select the address and copy it.') }
  }
  return <form aria-label={`${name} organization app`} className="space-y-3 border-t border-border p-3.5 text-sm" onSubmit={event => { event.preventDefault(); void save() }}>
    <ol className="list-decimal space-y-2 pl-5 text-xs leading-5">
      <li>Create an OAuth app in {name}’s developer settings and add this redirect address:
        {redirectURI && <div className="mt-1.5 flex items-start gap-2 rounded-md border border-border p-2"><code className="min-w-0 flex-1 break-all text-xs">{redirectURI}</code><Button type="button" variant="ghost" size="xs" aria-label={`Copy ${name} redirect URL`} onClick={() => void copy()}><Copy aria-hidden="true" className="h-3.5 w-3.5"/>Copy</Button></div>}
        {copied && <p role="status" className="mt-1 text-[11px] text-muted-foreground">{copied}</p>}</li>
      <li>Paste the app’s client ID and secret.</li>
    </ol>
    <label className="block text-xs font-medium">Client ID<Input aria-label={`${name} client ID`} value={clientID} disabled={busy} onChange={event => setClientID(event.target.value)} autoComplete="off"/></label>
    <SecretField label="Client secret" value={secret} onChange={setSecret} disabled={busy} placeholder={configured ? 'Saved · enter a new secret to change it' : 'Never shown again after saving'}/>
    {error && <p role="alert" className="text-xs text-destructive">{error}</p>}
    <div className="flex flex-wrap items-center gap-3"><Button type="submit" size="sm" disabled={!canSave}>{busy ? 'Saving…' : `Save ${name} app`}</Button><Button type="button" size="sm" variant="ghost" onClick={onCancel}>Cancel</Button></div>
  </form>
}

/** Who signs in to a company app (owner, 9 Dec): each person with their own account, or one company account from the
 * company Vault, which the Vault shares to the people and groups it chooses. */
function WhoSignsIn({ app, onCancel, onSaved }: { app: AdminCompanyApp; onCancel: () => void; onSaved: (message: string) => Promise<void> }) {
  const [company, setCompany] = useState(app.signs_in === 'company')
  const [items, setItems] = useState<CompanyVaultItem[] | null>(null)
  const [choice, setChoice] = useState(app.vault_kind && app.vault_item ? `${app.vault_kind}:${app.vault_item}` : '')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  useEffect(() => {
    if (!company || items) return
    companyAppsApi.vaultItems().then(setItems).catch(cause => { setItems([]); setError(errorText(cause, 'Could not read the organization Vault.')) })
  }, [company, items])
  const picked = items?.find(item => `${item.kind}:${item.id}` === choice)
  const canSave = !busy && (!company || !!picked)
  const save = async () => {
    if (!canSave) return
    setBusy(true); setError('')
    try {
      if (company && picked) {
        await companyAppsApi.add(app.name, { signs_in: 'company', vault_kind: picked.kind, vault_item: picked.id })
        await onSaved(`${app.name} now uses one organization account (${picked.label}). People it is shared with in the Vault use it with one click.`)
      } else {
        await companyAppsApi.add(app.name, { signs_in: 'each' })
        await onSaved(`${app.name}: each person now signs in with their own account.`)
      }
    } catch (cause) { setError(errorText(cause, 'Could not save who signs in.')) }
    finally { setBusy(false) }
  }
  const option = (value: boolean, title: string, text: string) => <label className={`flex cursor-pointer gap-2 rounded-md border p-2.5 ${company === value ? 'border-primary' : 'border-border'}`}>
    <input type="radio" name={`signs-in-${app.name}`} checked={company === value} onChange={() => setCompany(value)} className="mt-0.5"/>
    <span><span className="block text-sm font-medium">{title}</span><span className="block text-xs text-muted-foreground">{text}</span></span>
  </label>
  return <form aria-label={`Who signs in to ${app.name}`} className="space-y-2 border-t border-border p-3.5" onSubmit={event => { event.preventDefault(); void save() }}>
    {option(false, 'Each person', `Everyone connects their own ${app.name} account with one click. Their work shows as them.`)}
    {option(true, 'One organization account', 'Everyone it is shared with in the organization Vault uses that account. Nobody signs in, and its key is never shown.')}
    {company && <div className="pl-6">
      {items === null ? <p role="status" className="text-xs text-muted-foreground">Reading the organization Vault…</p>
        : items.length === 0 ? <p className="text-xs text-muted-foreground">The organization Vault has no connections or keys yet. Add one in Vault first.</p>
          : <select aria-label="Organization Vault item" value={choice} onChange={event => setChoice(event.target.value)} className="w-full rounded-md border border-border bg-background p-1.5 text-sm">
            <option value="">Choose a connection or key…</option>
            {items.map(item => <option key={`${item.kind}:${item.id}`} value={`${item.kind}:${item.id}`}>{item.label} · {item.kind === 'mcp' ? 'connection' : 'key'}</option>)}
          </select>}
      <p className="mt-1 text-[11px] text-muted-foreground">Who may use it follows the Vault’s sharing. People without it see Ask for access.</p>
    </div>}
    {error && <p role="alert" className="text-xs text-destructive">{error}</p>}
    <div className="flex gap-2"><Button type="submit" size="sm" disabled={!canSave}>{busy ? 'Saving…' : 'Save'}</Button><Button type="button" size="sm" variant="ghost" onClick={onCancel}>Cancel</Button></div>
  </form>
}
