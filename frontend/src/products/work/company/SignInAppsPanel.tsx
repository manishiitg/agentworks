import { useCallback, useEffect, useState, type ChangeEvent, type ReactNode } from 'react'
import { CheckCircle2, Copy, ExternalLink, Upload } from 'lucide-react'
import api from '../../../services/api'
import { Button } from '../../../components/ui/Button'
import { Input } from '../../../components/ui/Input'
import { SecretField } from '../../../components/ui/SecretField'
import ConfirmationDialog from '../../../components/ui/ConfirmationDialog'
import { errorText, parseGoogleClientFile } from './signInApps'

/** One provider's sign-in app as GET /api/admin/mcp-apps lists it (never the secret). */
export type SignInApp = { key: string; label?: string; configured: boolean; client_id?: string; updated_at?: string; set_during_deploy?: boolean; scopes?: string[] }
type Setup = { apps: SignInApp[]; redirect_uri: string }
type Key = 'google' | 'slack' | 'github'

const LABELS: Record<Key, string> = { google: 'Google', slack: 'Slack', github: 'GitHub' }
const USES: Record<Key, string> = {
  google: 'Used when people connect Gmail, Drive, Calendar, Docs, Sheets or Slides',
  slack: 'Used when people connect their own Slack',
  github: 'Used when people connect their own GitHub for Git work, issues and pull requests',
}

function savedLine(app: SignInApp): string {
  const when = app.updated_at ? new Date(app.updated_at) : null
  const date = when && !Number.isNaN(when.getTime()) ? ` · ${when.toLocaleDateString(undefined, { day: 'numeric', month: 'short', year: 'numeric' })}` : ''
  return `${app.set_during_deploy ? 'Set during deployment' : 'Saved by an administrator'}${date}`
}

/**
 * Company › Sign-in apps (#6306): an administrator sets the company's Google and Slack apps once, and everyone then
 * connects their own account with one click in Settings › Apps. The server decides who may open it, which apps are
 * listed, the redirect URL and Slack's permissions; secrets are never read back. Also from chat: the sign_in_apps tool.
 */
export function SignInAppsPanel({ embedded = false }: { embedded?: boolean } = {}) {
  const [setup, setSetup] = useState<Setup | null>(null)
  const [loadError, setLoadError] = useState('')
  const [open, setOpen] = useState<Key | null>(null)
  const [notice, setNotice] = useState('')
  const [removing, setRemoving] = useState<Key | null>(null)
  const [removeBusy, setRemoveBusy] = useState(false)
  const load = useCallback(async () => {
    try {
      const { data } = await api.get<Setup>('/api/admin/mcp-apps')
      setSetup(data)
      setLoadError('')
    } catch (cause) { setLoadError(errorText(cause, 'Could not load the sign-in apps.')) }
  }, [])
  useEffect(() => { void load() }, [load])
  const app = (key: Key) => setup?.apps.find(item => item.key === key)
  const saved = async (key: Key) => {
    setOpen(null)
    await load()
    setNotice(`${LABELS[key]} app saved. People can now connect ${LABELS[key]} in Settings › Apps without uploading anything.`)
  }
  const remove = async () => {
    if (!removing) return
    setRemoveBusy(true)
    try {
      await api.delete(`/api/admin/mcp-apps/${removing}`)
      setNotice(`${LABELS[removing]} app removed.`)
      setOpen(null)
      await load()
    } catch (cause) { setLoadError(errorText(cause, `Could not remove the ${LABELS[removing]} app.`)) }
    finally { setRemoveBusy(false); setRemoving(null) }
  }
  const none = !!setup && !app('google')?.configured && !app('slack')?.configured
  return <section aria-label="Sign-in apps" className={embedded ? 'mt-8 border-t border-border pt-6' : 'min-h-0 flex-1 overflow-y-auto px-4 py-5 sm:px-7'}>
    {notice && <p role="status" className="mb-4 flex items-start gap-2 rounded-md border border-emerald-500/30 bg-emerald-500/10 px-3 py-2 text-xs text-emerald-700 dark:text-emerald-300"><CheckCircle2 aria-hidden="true" className="mt-0.5 h-3.5 w-3.5 shrink-0"/><span>{notice}</span></p>}
    <h2 className="text-base font-semibold">Sign-in apps</h2>
    <p className="mb-4 mt-1 text-sm text-muted-foreground">{none ? 'Set these up once. Then everyone connects their own Gmail and Slack with one click, with no files to upload.' : 'Everyone connects their own account through these apps. Each person signs in as themselves; the agent never sees passwords.'}</p>
    {loadError && <p role="alert" className="mb-4 text-xs text-destructive">{loadError} <button type="button" className="underline" onClick={() => void load()}>Try again</button></p>}
    {!setup && !loadError && <p role="status" className="text-sm text-muted-foreground">Loading…</p>}
    {setup && (['google', 'slack', 'github'] as Key[]).map(key => {
      const item = app(key)
      return <AppRow key={key} appKey={key} app={item} open={open === key} onOpen={() => { setNotice(''); setOpen(key) }}
        onRemove={() => setRemoving(key)}>
        {key === 'google' ? <GoogleForm app={item} redirectURI={setup.redirect_uri} onSaved={() => saved('google')} onCancel={() => setOpen(null)}/>
          : key === 'slack' ? <SlackForm app={item} redirectURI={setup.redirect_uri} onSaved={() => saved('slack')} onCancel={() => setOpen(null)}/>
            : <GitHubForm app={item} redirectURI={setup.redirect_uri} onSaved={() => saved('github')} onCancel={() => setOpen(null)}/>}
      </AppRow>
    })}
    {setup && <p className="mt-4 text-xs text-muted-foreground">People connect in <b>Settings › Apps</b>. Only administrators see this tab. Each one set up here also shows in every project’s company apps. Also from chat: ask an agent to set up the Google, Slack or GitHub sign-in app.</p>}
    <ConfirmationDialog isOpen={removing !== null} onClose={() => setRemoving(null)} onConfirm={() => void remove()} isLoading={removeBusy} loadingText="Removing…"
      title={`Remove the ${removing ? LABELS[removing] : ''} app?`} confirmText="Remove"
      message={`Nobody can connect ${removing ? LABELS[removing] : ''} until an app is set up again. Accounts already connected may need to sign in again.`}/>
  </section>
}

function AppRow({ appKey, app, open, onOpen, onRemove, children }: { appKey: Key; app?: SignInApp; open: boolean; onOpen: () => void; onRemove: () => void; children: ReactNode }) {
  const label = LABELS[appKey]
  if (!app) {
    // The server lists Slack only when its Slack server is in this installation's catalog.
    return <div data-testid={`sign-in-app-${appKey}`} className="mb-3 rounded-lg border border-border p-4 text-sm"><span className="font-medium">{label}</span><p className="mt-1 text-xs text-muted-foreground">{label} sign-in isn’t used on this server.</p></div>
  }
  return <div data-testid={`sign-in-app-${appKey}`} className={`mb-3 rounded-lg border bg-card ${open ? 'border-primary' : 'border-border'}`}>
    <div className="flex flex-wrap items-center gap-3 p-4">
      <div className="min-w-[180px] flex-1">
        <p className="flex flex-wrap items-center gap-2 text-sm font-medium">{label}
          {app.configured ? <span className="rounded-full border border-emerald-500/30 bg-emerald-500/10 px-2 py-0.5 text-[11px] font-medium text-emerald-700 dark:text-emerald-300">Ready</span>
            : <span className="rounded-full border border-border px-2 py-0.5 text-[11px] font-medium text-muted-foreground">Not set up</span>}</p>
        <p className="mt-0.5 text-xs text-muted-foreground">{app.configured ? savedLine(app) : USES[appKey]}</p>
      </div>
      {!open && <Button size="sm" variant={app.configured ? 'outline' : 'default'} onClick={onOpen}>{app.configured ? 'Change' : 'Set up'}</Button>}
      {open && app.configured && <Button size="sm" variant="ghost" className="text-destructive" onClick={onRemove}>Remove</Button>}
    </div>
    {open && <div className="border-t border-border p-4">{children}</div>}
  </div>
}

function RedirectURL({ uri, label }: { uri: string; label: string }) {
  const [copied, setCopied] = useState('')
  const copy = async () => {
    try { await navigator.clipboard.writeText(uri); setCopied('Copied.') } catch { setCopied('Could not copy. Select the address and copy it.') }
  }
  return <div className="mt-1.5">
    <div className="flex items-start gap-2 rounded-md border border-border p-2"><code className="min-w-0 flex-1 break-all text-xs">{uri}</code><Button type="button" variant="ghost" size="xs" aria-label={`Copy ${label} redirect URL`} onClick={() => void copy()}><Copy aria-hidden="true" className="h-3.5 w-3.5"/>Copy</Button></div>
    {copied && <p role="status" className="mt-1 text-[11px] text-muted-foreground">{copied}</p>}
  </div>
}

function GoogleForm({ app, redirectURI, onSaved, onCancel }: { app?: SignInApp; redirectURI: string; onSaved: () => Promise<void>; onCancel: () => void }) {
  const [file, setFile] = useState<{ name: string; client_id: string; client_secret: string; project_id?: string } | null>(null)
  const [clientID, setClientID] = useState('')
  const [secret, setSecret] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const pick = async (event: ChangeEvent<HTMLInputElement>) => {
    const chosen = event.target.files?.[0]
    event.target.value = ''
    if (!chosen) return
    try { setFile({ name: chosen.name, ...parseGoogleClientFile(await chosen.text()) }); setError('') }
    catch (cause) { setFile(null); setError(errorText(cause, 'Could not read this file.')) }
  }
  const body = file ? { client_id: file.client_id, client_secret: file.client_secret, ...(file.project_id ? { project_id: file.project_id } : {}) } : { client_id: clientID.trim(), client_secret: secret.trim() }
  const canSave = !busy && !!body.client_id && !!body.client_secret
  const changesApp = !!app?.configured && !!app.client_id && !!body.client_id && body.client_id !== app.client_id
  const save = async () => {
    if (!canSave) return
    setBusy(true); setError('')
    try { await api.put('/api/admin/mcp-apps/google', body); setFile(null); setSecret(''); await onSaved() }
    catch (cause) { setError(errorText(cause, 'Could not save the Google app.')) }
    finally { setBusy(false) }
  }
  return <form aria-label="Google sign-in app" className="space-y-4 text-sm" onSubmit={event => { event.preventDefault(); void save() }}>
    <ol className="list-decimal space-y-3 pl-5 text-xs leading-5">
      <li>In <b>Google Cloud</b>, open <b>Google Auth Platform → Audience</b> and choose <b>Internal</b>. Then only your company’s Google accounts can sign in, and Google doesn’t need to review the app. <a href="https://console.cloud.google.com/auth/audience" target="_blank" rel="noreferrer" className="inline-flex items-center gap-1 text-primary">Open Google Cloud<ExternalLink aria-hidden="true" className="h-3 w-3"/></a></li>
      <li>Under <b>Clients</b>, create a <b>Web application</b> client and add this address under <b>Authorized redirect URIs</b>:<RedirectURL uri={redirectURI} label="Google"/></li>
      <li>Download the client file and add it here.</li>
    </ol>
    {file ? <div className="rounded-lg border border-emerald-500/40 bg-emerald-500/5 p-3 text-xs">
      <p className="flex items-center gap-1.5 font-medium"><CheckCircle2 aria-hidden="true" className="h-3.5 w-3.5 text-emerald-600"/>{file.name}</p>
      <p className="mt-1 text-muted-foreground">Client ID {file.client_id}. The secret is read from the file and never shown.</p>
      <button type="button" className="mt-1 text-primary underline" onClick={() => setFile(null)}>Choose another file</button>
    </div> : <>
      <label className="flex cursor-pointer flex-col items-center gap-1 rounded-lg border border-dashed border-border p-4 text-center text-xs hover:border-primary">
        <Upload aria-hidden="true" className="h-4 w-4 text-muted-foreground"/><span><b>Choose the client file</b></span>
        <span className="text-muted-foreground">The .json file Google gives you (client_secret_….json)</span>
        <input type="file" accept=".json,application/json" aria-label="Google client file" className="sr-only" disabled={busy} onChange={event => void pick(event)}/>
      </label>
      <p className="text-center text-[11px] text-muted-foreground">or enter the values yourself</p>
      <label className="block text-xs font-medium">Client ID<Input aria-label="Google client ID" value={clientID} disabled={busy} onChange={event => setClientID(event.target.value)} placeholder="….apps.googleusercontent.com" autoComplete="off"/></label>
      <SecretField label="Client secret" value={secret} onChange={setSecret} disabled={busy} placeholder={app?.configured ? 'Saved · enter a new secret to change it' : 'From the client’s details page'}/>
    </>}
    {changesApp && <p role="note" className="rounded-md border border-amber-500/40 bg-amber-500/10 px-3 py-2 text-xs text-amber-800 dark:text-amber-200">This is a <b>different</b> Google app. Everyone connected through the current one will need to connect Google again. A new secret for the <b>same</b> app keeps everyone connected.</p>}
    {error && <p role="alert" className="text-xs text-destructive">{error}</p>}
    <div className="flex flex-wrap items-center gap-3"><Button type="submit" size="sm" disabled={!canSave}>{busy ? 'Saving…' : 'Save Google app'}</Button><Button type="button" size="sm" variant="ghost" onClick={onCancel}>Cancel</Button></div>
  </form>
}

function SlackForm({ app, redirectURI, onSaved, onCancel }: { app?: SignInApp; redirectURI: string; onSaved: () => Promise<void>; onCancel: () => void }) {
  const [clientID, setClientID] = useState(app?.client_id || '')
  const [secret, setSecret] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const canSave = !busy && !!clientID.trim() && !!secret.trim()
  const save = async () => {
    if (!canSave) return
    setBusy(true); setError('')
    try { await api.put('/api/admin/mcp-apps/slack', { client_id: clientID.trim(), client_secret: secret.trim() }); setSecret(''); await onSaved() }
    catch (cause) { setError(errorText(cause, 'Could not save the Slack app.')) }
    finally { setBusy(false) }
  }
  return <form aria-label="Slack sign-in app" className="space-y-4 text-sm" onSubmit={event => { event.preventDefault(); void save() }}>
    <ol className="list-decimal space-y-3 pl-5 text-xs leading-5">
      <li>Create an app for your workspace at <a href="https://api.slack.com/apps" target="_blank" rel="noreferrer" className="inline-flex items-center gap-1 text-primary">api.slack.com/apps<ExternalLink aria-hidden="true" className="h-3 w-3"/></a></li>
      <li>In <b>OAuth &amp; Permissions → Redirect URLs</b>, add this address:<RedirectURL uri={redirectURI} label="Slack"/></li>
      <li>Under <b>Agents</b>, turn on <b>Slack MCP Server</b>, add its <b>User Token Scopes</b>, then install the app in your workspace. <a href="https://docs.slack.dev/ai/slack-mcp-server/#oauth-scopes-needed-on-user-token-for-different-tools" target="_blank" rel="noreferrer" className="text-primary underline">Slack’s setup guide</a>
        {!!app?.scopes?.length && <details className="mt-1"><summary className="cursor-pointer text-muted-foreground">Permissions to add ({app.scopes.length})</summary><div className="mt-2 flex flex-wrap gap-1.5">{app.scopes.map(scope => <code key={scope} className="rounded bg-muted px-1.5 py-1 text-[11px]">{scope}</code>)}</div></details>}</li>
      <li>Copy the two values from <b>Basic Information → App Credentials</b>. They are not the bot or app tokens.</li>
    </ol>
    <label className="block text-xs font-medium">Client ID<Input aria-label="Slack client ID" value={clientID} disabled={busy} onChange={event => setClientID(event.target.value)} autoComplete="off"/></label>
    <SecretField label="Client secret" value={secret} onChange={setSecret} disabled={busy} placeholder={app?.configured ? 'Saved · enter a new secret to change it' : 'From App Credentials'}/>
    {error && <p role="alert" className="text-xs text-destructive">{error}</p>}
    <div className="flex flex-wrap items-center gap-3"><Button type="submit" size="sm" disabled={!canSave}>{busy ? 'Saving…' : 'Save Slack app'}</Button><Button type="button" size="sm" variant="ghost" onClick={onCancel}>Cancel</Button></div>
  </form>
}

function GitHubForm({ app, redirectURI, onSaved, onCancel }: { app?: SignInApp; redirectURI: string; onSaved: () => Promise<void>; onCancel: () => void }) {
  const [clientID, setClientID] = useState(app?.client_id || '')
  const [secret, setSecret] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const canSave = !busy && !!clientID.trim() && !!secret.trim()
  const save = async () => {
    if (!canSave) return
    setBusy(true); setError('')
    try { await api.put('/api/admin/mcp-apps/github', { client_id: clientID.trim(), client_secret: secret.trim() }); setSecret(''); await onSaved() }
    catch (cause) { setError(errorText(cause, 'Could not save the GitHub app.')) }
    finally { setBusy(false) }
  }
  return <form aria-label="GitHub sign-in app" className="space-y-4 text-sm" onSubmit={event => { event.preventDefault(); void save() }}>
    <ol className="list-decimal space-y-3 pl-5 text-xs leading-5">
      <li>In your GitHub organization, open <b>Settings → Developer settings → OAuth Apps → New OAuth App</b>. <a href="https://github.com/settings/applications/new" target="_blank" rel="noreferrer" className="inline-flex items-center gap-1 text-primary">Open GitHub<ExternalLink aria-hidden="true" className="h-3 w-3"/></a> An app owned by the organization lets its own settings decide which repositories members reach.</li>
      <li>Set <b>Authorization callback URL</b> to this address:<RedirectURL uri={redirectURI} label="GitHub"/></li>
      <li>Create it, then <b>Generate a new client secret</b> and copy the Client ID and the secret.</li>
    </ol>
    <label className="block text-xs font-medium">Client ID<Input aria-label="GitHub client ID" value={clientID} disabled={busy} onChange={event => setClientID(event.target.value)} autoComplete="off"/></label>
    <SecretField label="Client secret" value={secret} onChange={setSecret} disabled={busy} placeholder={app?.configured ? 'Saved · enter a new secret to change it' : 'From the OAuth App'}/>
    {error && <p role="alert" className="text-xs text-destructive">{error}</p>}
    <div className="flex flex-wrap items-center gap-3"><Button type="submit" size="sm" disabled={!canSave}>{busy ? 'Saving…' : 'Save GitHub app'}</Button><Button type="button" size="sm" variant="ghost" onClick={onCancel}>Cancel</Button></div>
  </form>
}
