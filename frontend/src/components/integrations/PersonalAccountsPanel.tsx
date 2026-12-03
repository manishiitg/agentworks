import { useCallback, useEffect, useState } from 'react'
import { Plus } from 'lucide-react'
import api, { getApiBaseUrl } from '../../services/api'
import { useAuthStore } from '../../stores/useAuthStore'
import type { GmailConnection } from '../../services/api-types'
import { Button } from '../ui/Button'
import ConnectionIcon from '../connectors/ConnectionIcon'
import { GoogleAccountConnect } from '../../products/work/GoogleAccountConnect'
import { SlackConnectForm, type SlackConnectPayload } from './SlackConnectForm'
import { changeGoogleAccountAccess, googleAccessSummary, googleAccessLevels, googleGrantedAccess, googleAccessLabel, GOOGLE_ACCESS_SERVICES } from '../../products/work/googleAccountAccess'

type Provider = 'google' | 'slack'
interface Account {
  id: string; owner: string; label: string; team_name?: string; team_domain?: string; user_name?: string; mine: boolean; selected: boolean; connected: boolean
  can_add: boolean; can_manage: boolean; can_reconnect: boolean; can_detach: boolean
  // Why it last failed to connect, in the service's own words (Slack).
  problem?: string
  google?: GmailConnection
}
interface Accounts { accounts: Account[]; can_connect: boolean; notice: string; sign_in_ready?: boolean; redirect_uri?: string; inbox_available?: boolean; in_use?: { id: string; email: string; company_default: boolean } }
const errorText = (cause: unknown) => {
  const data = (cause as { response?: { data?: { error?: string } | string } })?.response?.data
  return typeof data === 'string' ? data : data?.error || 'Could not update your accounts. Please try again.'
}

/** Personal records stay in their existing stores. Products only select those records. */
export default function PersonalAccountsPanel({ workspacePath, provider, onChanged, hideHeading = false, heading }: { heading?: string; hideHeading?: boolean; workspacePath?: string; provider?: Provider; onChanged?: () => void }) {
  const actor = useAuthStore(state => state.user?.id)
  const [managementOpen, setManagementOpen] = useState(false)
  return <section aria-label={workspacePath ? 'Saved personal accounts' : 'Your connected accounts'} className="space-y-4">
    {!workspacePath && !hideHeading && <div><h2 className="text-base font-semibold">Your connected accounts</h2><p className="mt-1 text-xs text-muted-foreground">Sign in once. Choose Use here in each product that should use an account. Choose which projects can use each account.</p></div>}
    {(['google', 'slack'] as Provider[]).filter(item => !provider || item === provider).map(item => <ProviderAccounts key={`${getApiBaseUrl()}:${actor}:${item}:${workspacePath || ''}`} provider={item} workspacePath={workspacePath} onChanged={onChanged} heading={heading} />)}
    {workspacePath && <div className="space-y-3"><Button variant="outline" size="sm" aria-expanded={managementOpen} onClick={() => setManagementOpen(open => !open)}>Connect or manage {provider === 'google' ? 'Google' : provider === 'slack' ? 'Slack' : 'your'} accounts</Button>{managementOpen && <PersonalAccountsPanel provider={provider} onChanged={onChanged} />}</div>}
  </section>
}

function ProviderAccounts({ provider, workspacePath, onChanged, heading }: { heading?: string; provider: Provider; workspacePath?: string; onChanged?: () => void }) {
  const [data, setData] = useState<Accounts | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const [message, setMessage] = useState<string | null>(null)
  const [authURL, setAuthURL] = useState('')
  const [slackAddOpen, setSlackAddOpen] = useState(false)
  const multiUser = useAuthStore(state => state.isMultiUserMode)
  const central = !workspacePath
  const endpoint = `/api/integrations/${provider}/accounts`
  const label = provider === 'google' ? 'Google' : 'Slack'
  const refresh = useCallback(async () => {
    try {
      const response = await api.get<Accounts>(endpoint, { params: { workspace_path: workspacePath || '' } })
      setData(response.data); setError(null)
    } catch (cause) { setError(errorText(cause)) }
  }, [endpoint, workspacePath])
  useEffect(() => { void refresh() }, [refresh])
  useEffect(() => {
    const focus = () => { void refresh(); onChanged?.() }
    window.addEventListener('focus', focus)
    return () => window.removeEventListener('focus', focus)
  }, [refresh, onChanged])
  useEffect(() => {
    if (!data?.accounts.some(account => account.google?.auth?.checking)) return
    const timer = window.setTimeout(() => { void refresh() }, 2000)
    return () => window.clearTimeout(timer)
  }, [data, refresh])
  const act = async (action: string, account?: Account, extra?: SlackConnectPayload) => {
    setBusy(true); setError(null); setMessage(null); setAuthURL('')
    try {
      const result = (await api.post(endpoint, { action, workspace_path: workspacePath || '', connection_id: account?.id, connection_owner: account?.owner, ...extra })).data
      if (result.auth_url) { setAuthURL(result.auth_url); window.open(result.auth_url, '_blank', 'noopener,noreferrer') }
      if (action === 'connect') setSlackAddOpen(false)
      setMessage(result.message || result.next || null)
      await refresh(); onChanged?.()
    } catch (cause) { setError(errorText(cause)) }
    finally { setBusy(false) }
  }
  const hasMineSlack = provider === 'slack' && !!data?.accounts.some(account => account.mine)
  const hasSelectedMineSlack = provider === 'slack' && !!data?.accounts.some(account => account.mine && account.selected)
  return <div aria-label={`${label} accounts`} className="space-y-3 rounded-lg border border-border p-4">
    <div className="flex items-center gap-2"><ConnectionIcon icon={provider} name={label} size="sm" /><h3 className="text-sm font-medium">{heading || label}</h3></div>
    {workspacePath && data?.notice && <p className="text-xs text-muted-foreground">{data.notice}</p>}
    {central && provider === 'google' && data?.inbox_available && <p className="text-xs text-muted-foreground">Choose one Gmail account for project inboxes. Your projects receive email by default; ask a project’s Builder to turn receiving off or back on. Only mail addressed to enabled projects is received. Gmail read access is required; disconnecting this account stops delivery to all your projects.</p>}
    {central && provider === 'slack' && <p className="text-xs text-muted-foreground">Connect as many personal Slack workspaces as you need, and choose one per Project under Integrations → Slack. Your personal Slack workspaces are only used on your own turns (your chats, schedules, Watchers, and own-agent messages).</p>}
    {error && <div role="alert" className="text-xs text-destructive">{error} <Button variant="ghost" size="xs" onClick={() => void refresh()}>Retry</Button></div>}
    {message && <p role="status" className="text-xs">{message}</p>}
    {authURL && <a href={authURL} target="_blank" rel="noreferrer" className="inline-flex text-xs text-primary underline">Continue sign-in in Slack</a>}
    {!data && !error && <p role="status" className="text-xs text-muted-foreground">Loading accounts…</p>}
    {!central && provider === 'google' && data?.in_use && <p role="status" className="text-xs">This project uses the Google account <strong>{data.in_use.email}</strong>{data.in_use.company_default ? ' (the company default account)' : ''} for its Google apps.</p>}
    {data?.accounts.length === 0 && <p className="text-xs text-muted-foreground">{central ? `No ${label} account saved yet.` : `No saved ${label} account available. Use Connect or manage accounts below.`}</p>}
    {data?.accounts.map(account => {
      const displayTitle = provider === 'slack'
        ? (account.team_name || account.label || `Your ${label}`)
        : (account.label || account.google?.display_name || `Your ${label}`)
      const handle = provider === 'slack' && account.user_name ? `@${account.user_name.replace(/^@/, '')}` : ''
      const statusParts = provider === 'slack'
        ? [account.team_domain, account.connected ? 'Connected' : 'Needs sign-in', !central ? (account.selected ? 'Used here' : 'Not used here') : ''].filter(Boolean).join(' · ')
        : `${account.google?.enabled === false ? 'Paused' : account.google?.auth?.checking ? 'Checking sign-in…' : account.connected ? 'Connected' : 'Needs sign-in'}${account.google?.personal === false ? ' · Company account' : ''}${!central ? (account.selected ? ' · Used here' : ' · Not used here') : ''}`
      return <div key={`${account.owner}:${account.id}`} className="rounded-md border border-border p-3">
        <div className="flex flex-wrap items-center gap-2">
          <div className="min-w-0 flex-1"><p className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5 break-all text-sm font-medium"><span>{displayTitle}</span>{handle && <span className="font-normal text-muted-foreground">{handle}</span>}</p><p className="mt-1 text-xs text-muted-foreground">{statusParts}</p></div>
          {!central && account.can_add && !account.selected && (provider !== 'slack' || account.connected) && <Button size="xs" variant="outline" disabled={busy} onClick={() => void act('attach', account)}>{hasSelectedMineSlack ? 'Switch here' : 'Use here'}</Button>}
          {!central && account.can_detach && <Button size="xs" variant="outline" disabled={busy} onClick={() => void act('detach', account)}>Remove here</Button>}
          {central && account.can_reconnect && <Button size="xs" variant="outline" disabled={busy} onClick={() => provider === 'google' && account.google ? changeGoogleAccountAccess(account.google, '') : void act('reconnect', account)}>{provider === 'google' ? 'Change access' : account.connected ? 'Reconnect' : 'Sign in again'}</Button>}
          {central && provider === 'google' && data?.inbox_available && account.mine && account.google?.personal && <Button size="xs" variant="outline" disabled={busy || account.google.agent_inbox} onClick={() => void act('set_inbox_account', account)}>{account.google.agent_inbox ? 'Project inbox account' : 'Use for project inboxes'}</Button>}
          {central && account.can_manage && <Button size="xs" variant="ghost" disabled={busy} onClick={() => void act('disconnect', account)}>Disconnect everywhere</Button>}
        </div>

        {account.problem && <p role="alert" className="mt-2 break-words text-xs text-destructive">Not working: {account.problem}</p>}
        {account.google && <><p className="mt-2 text-xs text-muted-foreground">{googleAccessSummary(account.google)}</p><GooglePermissions account={account.google} /></>}
      </div>
    })}
    {central && provider === 'google' && data && (data.can_connect || data.accounts.some(account => account.can_reconnect)) && <GoogleAccountConnect initiallyExpanded={data.accounts.length === 0} canConnect={data.can_connect} onChanged={() => { void refresh(); onChanged?.() }} />}
    {central && provider === 'slack' && data?.can_connect && !slackAddOpen && <Button variant="outline" size="sm" disabled={busy} onClick={() => setSlackAddOpen(true)}><Plus className="mr-1.5 h-4 w-4" />{hasMineSlack ? 'Connect another Slack' : 'Connect Slack account'}</Button>}
    {central && provider === 'slack' && data?.can_connect && slackAddOpen && <SlackConnectForm hasAccount={hasMineSlack} signInReady={data.sign_in_ready !== false} redirectURI={data.redirect_uri} busy={busy} onCancel={() => setSlackAddOpen(false)} onSubmit={payload => act('connect', undefined, payload)} />}
    {central && provider === 'slack' && data?.sign_in_ready === false && !slackAddOpen && <p className="text-xs text-muted-foreground">{multiUser ? 'The default Slack sign-in app is not set up on this server yet. You can still connect a workspace with its own Slack app above, or ask an administrator.' : 'The default Slack sign-in app is not set up on this device yet. You can connect a workspace with its own Slack app above, or set up the default app in a Project’s Slack settings.'}</p>}
  </div>
}

function GooglePermissions({ account }: { account: GmailConnection }) {
  const saved = googleAccessLevels(account)
  const granted = account.auth?.scopes?.length ? googleGrantedAccess(account.auth.scopes) : null
  return <details className="mt-2 text-xs">
    <summary className="cursor-pointer text-muted-foreground">Permissions</summary>
    <table className="mt-2 w-full text-left"><thead><tr><th className="py-1 font-medium">Service</th><th className="py-1 font-medium">Allowed in AgentWorks</th><th className="py-1 font-medium">Granted by Google</th></tr></thead><tbody>
      {GOOGLE_ACCESS_SERVICES.map(service => {
        const allowed = service.key === 'gmail' ? saved.gmail : saved.levels[service.key] || 'off'
        const actual = granted ? service.key === 'gmail' ? granted.gmail : granted.levels[service.key] || 'off' : null
        const actualLabel = actual === null ? 'Not checked yet' : service.key === 'gmail' && actual === 'off' && !granted?.gmailSend ? 'No access' : googleAccessLabel(service.key, actual)
        return <tr key={service.key} className="border-t border-border"><th className="py-2 font-normal">{service.label}</th><td className="py-2">{googleAccessLabel(service.key, allowed)}</td><td className="py-2">{actualLabel}</td></tr>
      })}
    </tbody></table>
    <p className="mt-1 text-muted-foreground">Use Change access under Connect or manage Google accounts to update AgentWorks permissions and approve them with Google.</p>
  </details>
}
