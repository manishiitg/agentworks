import { useCallback, useEffect, useState } from 'react'
import { CheckCircle2, Copy, ExternalLink } from 'lucide-react'
import api from '../../services/api'
import { useAuthStore } from '../../stores/useAuthStore'
import { Button } from '../ui/Button'
import { Input } from '../ui/Input'
import { SecretField } from '../ui/SecretField'
import { slackErrorText } from '../workflow/bots/SlackSlugsSection'

type SignInApp = { key: string; configured: boolean; client_id?: string; scopes?: string[] }
type Setup = { apps: SignInApp[]; redirect_uri: string }

/** The existing administrator API, shared with sign_in_apps in chat/MCP. */
export function SlackSignInSetup({ onSaved, ready, hasAccount }: { onSaved: () => Promise<void>; ready?: boolean; hasAccount?: boolean }) {
  const admin = useAuthStore(state => state.user?.is_admin === true)
  const [setup, setSetup] = useState<Setup | null>(null)
  const [clientID, setClientID] = useState('')
  const [secret, setSecret] = useState('')
  const [expanded, setExpanded] = useState<boolean | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const load = useCallback(async () => {
    try {
      const { data } = await api.get<Setup>('/api/admin/mcp-apps')
      setSetup(data)
      setClientID(data.apps.find(app => app.key === 'slack')?.client_id || '')
      setError('')
    } catch (cause) { setError(slackErrorText(cause, 'Could not load Slack sign-in setup.')) }
  }, [])
  useEffect(() => { if (admin) void load() }, [admin, load])
  if (!admin) return null
  const app = setup?.apps.find(item => item.key === 'slack')
  const isOpen = expanded ?? !app?.configured
  const canSave = !busy && !!clientID.trim() && !!secret.trim()
  const copyCallback = async () => {
    if (!setup?.redirect_uri) return
    try { await navigator.clipboard.writeText(setup.redirect_uri); setNotice('Redirect URL copied.') }
    catch { setError('Could not copy. Select the redirect URL below and copy it.') }
  }
  const save = async () => {
    if (!app || !canSave) return
    setBusy(true); setError(''); setNotice('')
    try {
      await api.put('/api/admin/mcp-apps/slack', { client_id: clientID.trim(), client_secret: secret.trim() })
      setSecret('')
      await load()
      await onSaved()
      setExpanded(false)
      setNotice(
        hasAccount
          ? 'Default sign-in setup saved. To sign in with this app, use Connect another Slack or Account settings → Reconnect above.'
          : 'Default sign-in setup saved. Choose Connect my Slack above, then approve access in Slack.',
      )
    } catch (cause) { setError(slackErrorText(cause, 'Could not save Slack sign-in setup.')) }
    finally { setBusy(false) }
  }
  return <section aria-label="Slack sign-in setup" className="space-y-3">
    {error && <p role="alert" className="text-xs text-destructive">{error} <button type="button" className="underline" onClick={() => void load()}>Retry</button></p>}
    {notice && <p role="status" className="flex items-start gap-2 rounded-md border border-emerald-500/30 bg-emerald-500/10 px-3 py-2 text-xs text-emerald-700 dark:text-emerald-300"><CheckCircle2 className="mt-0.5 h-3.5 w-3.5 shrink-0"/><span>{notice}</span></p>}
    {!setup && !error && <p className="text-xs text-muted-foreground">Loading sign-in setup…</p>}
    {setup && !app && ready !== true && <p className="text-xs text-muted-foreground">There are no Slack app settings to edit here. Ask in chat to check this server’s Slack sign-in setup.</p>}
    {app && setup && <details open={isOpen} className="rounded-lg border border-border p-4">
      <summary className="cursor-pointer text-sm font-medium" onClick={event => { event.preventDefault(); setExpanded(!isOpen) }}>{app.configured ? 'Default Slack sign-in app · Ready' : 'Set up default Slack sign-in app'}</summary>
      <form className="mt-4 space-y-4 text-sm" aria-label="Slack sign-in app" onSubmit={event => { event.preventDefault(); void save() }}>
        <p className="text-xs text-muted-foreground">Used by default when anyone connects Slack. Connecting another internal Slack workspace can use its own app credentials above without changing this default.</p>
        <a href="https://api.slack.com/apps" target="_blank" rel="noreferrer" className="inline-flex items-center gap-1.5 text-xs text-primary">Open Slack app settings<ExternalLink className="h-3.5 w-3.5"/></a>
        <div className="space-y-2 text-xs">
          <p>In <b>OAuth &amp; Permissions → Redirect URLs</b>, add this address:</p>
          <div className="flex items-start gap-2 rounded-md border border-border p-2"><code className="min-w-0 flex-1 break-all">{setup.redirect_uri}</code><Button type="button" variant="ghost" size="xs" aria-label="Copy Slack redirect URL" onClick={() => void copyCallback()}><Copy className="h-3.5 w-3.5"/>Copy</Button></div>
          <p>Under <b>Agents</b>, enable <b>Slack MCP Server</b>. Add its <b>User Token Scopes</b> and install the app in your workspace. <a href="https://docs.slack.dev/ai/slack-mcp-server/#oauth-scopes-needed-on-user-token-for-different-tools" target="_blank" rel="noreferrer" className="text-primary underline">Slack’s setup guide</a></p>
          {!!app.scopes?.length && <details><summary className="cursor-pointer text-muted-foreground">Required user permissions</summary><div className="mt-2 flex flex-wrap gap-1.5">{app.scopes.map(scope => <code key={scope} className="rounded bg-muted px-1.5 py-1 text-[11px]">{scope}</code>)}</div></details>}
        </div>
        <label className="block text-xs font-medium">Client ID<Input aria-label="Slack client ID" value={clientID} disabled={busy} onChange={event => setClientID(event.target.value)} autoComplete="off"/></label>
        <SecretField label="Client secret" value={secret} onChange={setSecret} disabled={busy} placeholder={app.configured ? 'Saved — enter client secret to update' : 'From App Credentials'} hint={<>Find both values in your Slack app’s <b>Basic Information → App Credentials</b>. These are different from the bot and app tokens.</>}/>
        <div className="flex flex-wrap items-center gap-3">
          <Button type="submit" size="sm" disabled={!canSave}>{busy ? 'Saving…' : 'Save sign-in setup'}</Button>
          {app.configured && !secret.trim() && <span className="text-xs text-muted-foreground">Already saved. Enter the client secret to save changes.</span>}
        </div>
      </form>
    </details>}
  </section>
}
