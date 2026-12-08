import { useCallback, useEffect, useState } from 'react'
import { LockKeyhole, Plus } from 'lucide-react'
import api from '../../services/api'
import { folderConnection } from '../../utils/remoteSessions'
import { useAuthStore } from '../../stores/useAuthStore'
import { Button } from '../ui/Button'
import { SlackConnectForm, type SlackConnectPayload } from './SlackConnectForm'
import { SlackSignInSetup } from './SlackSignInSetup'
import { SignInLinkRow } from './SignInLinkRow'
import { slackErrorText } from '../workflow/bots/SlackSlugsSection'

type SlackAccount = { id: string; owner: string; label: string; team_name?: string; team_domain?: string; user_name?: string; mine: boolean; selected: boolean; connected: boolean; can_add: boolean; can_detach: boolean; can_manage: boolean; can_reconnect: boolean; problem?: string }
type SlackAccounts = { accounts: SlackAccount[]; can_connect: boolean; sign_in_ready?: boolean; redirect_uri?: string }
const key = (account: SlackAccount) => `${account.owner}:${account.id}`

/** Multiple personal Slack workspaces in your account, at most one active per Project. */
export default function SlackAccountsPanel({ workspacePath, noun = 'Project', embedded = false, savedBotNames = [], onStatus }: { workspacePath: string; noun?: string; tabId?: string; embedded?: boolean; savedBotNames?: string[]; onStatus?: (status: string) => void }) {
 const [saved, setSaved] = useState<SlackAccounts | null>(null)
 const [scoped, setScoped] = useState<SlackAccounts | null>(null)
 const [addOpen, setAddOpen] = useState(false)
 const [busy, setBusy] = useState(false)
 const [error, setError] = useState('')
 const [notice, setNotice] = useState('')
 const [authURL, setAuthURL] = useState('')
 const admin = useAuthStore(state => state.user?.is_admin === true)
 // A project on another machine (SSH or a server) keeps its Slack accounts there: every call goes to its server.
 const connection = folderConnection(workspacePath)
 const refresh = useCallback(async () => {
  try {
   const [all, here] = await Promise.all([api.get<SlackAccounts>('/api/integrations/slack/accounts', { params: { workspace_path: '' }, connection }), api.get<SlackAccounts>('/api/integrations/slack/accounts', { params: { workspace_path: workspacePath }, connection })])
   setSaved(all.data); setScoped(here.data); setError('')
   const active = here.data.accounts.find(account => account.selected && account.connected)
   onStatus?.(active ? `Using ${active.team_name || active.label || 'Slack'}` : all.data.accounts.some(account => account.connected) ? 'Choose a workspace' : all.data.sign_in_ready === false ? 'Sign-in setup needed' : 'Not connected')
  } catch (cause) { setError(slackErrorText(cause, 'Could not load Slack accounts.')); onStatus?.('Could not load') }
 }, [workspacePath, connection, onStatus])
 useEffect(() => { void refresh(); const focus = () => void refresh(); window.addEventListener('focus', focus); return () => window.removeEventListener('focus', focus) }, [refresh])
 const act = async (action: string, account?: SlackAccount, extra?: SlackConnectPayload) => {
  setBusy(true); setError(''); setNotice(''); setAuthURL('')
  try {
   const result = (await api.post('/api/integrations/slack/accounts', { action, workspace_path: action === 'attach' || action === 'detach' ? workspacePath : '', connection_id: account?.id, connection_owner: account?.owner, ...extra }, { connection })).data
   if (result.auth_url) { setAuthURL(result.auth_url); window.open(result.auth_url, '_blank', 'noopener,noreferrer') }
   if (action === 'connect') setAddOpen(false)
   const workspaceLabel = account?.team_name || account?.label
   if (action === 'attach' && workspaceLabel) {
    setNotice(result.switched ? `Switched this ${noun} to ${workspaceLabel}.` : `${workspaceLabel} is now used by this ${noun}.`)
   } else if (action === 'detach' && workspaceLabel) {
    setNotice(`Removed ${workspaceLabel} from this ${noun}.`)
   } else {
    setNotice(result.message || result.next || '')
   }
   await refresh()
  } catch (cause) { setError(slackErrorText(cause, 'Could not update your Slack account.')) }
  finally { setBusy(false) }
 }
 const scopedByKey = new Map((scoped?.accounts || []).map(account => [key(account), account]))
 const accounts = [...(saved?.accounts || []), ...(scoped?.accounts || []).filter(account => !saved?.accounts.some(item => key(item) === key(account)))]
 const hasMine = accounts.some(account => account.mine)
 const hasSelectedMine = accounts.some(account => account.mine && scopedByKey.get(key(account))?.selected)
 return <section aria-label="Slack" className="space-y-5">
  {!embedded && <h3 className="text-base font-semibold">Let this {noun} send messages as you</h3>}
  <p className="text-sm text-muted-foreground">Messages appear from your Slack account. This {noun} uses one personal Slack workspace at a time.</p>
  {!!savedBotNames.length && <p className="rounded-md bg-muted/30 p-3 text-xs text-muted-foreground"><b className="text-foreground">Saved bots available: {savedBotNames.join(', ')}.</b> Connect your personal account here to send messages as you. You can reuse the same Slack app for sign-in.</p>}
  {error && <p role="alert" className="text-sm text-destructive">{error} <button className="underline" onClick={() => void refresh()}>Retry</button></p>}
  {notice && <p role="status" className="text-sm">{notice}</p>}
  {authURL && <SignInLinkRow url={authURL} label="Continue sign-in in Slack" onCopyError={setError} />}
  {!saved && !error && <p role="status" className="text-sm text-muted-foreground">Loading accounts…</p>}
  {saved && scoped && <>
   {!accounts.length && !addOpen && <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-border p-4"><div><p className="text-sm font-medium">No Slack workspace connected</p><p className="mt-1 text-xs text-muted-foreground">Connect a Slack workspace, then choose to use it in this {noun}.</p></div>{saved.can_connect && <Button size="sm" variant="outline" disabled={busy} onClick={() => setAddOpen(true)}><Plus className="mr-1.5 h-4 w-4"/>Connect my Slack</Button>}</div>}
   {accounts.map(account => {
    const here = scopedByKey.get(key(account))
    const heading = account.team_name || account.label || 'Slack account'
    const handle = account.user_name ? `@${account.user_name.replace(/^@/, '')}` : ''
    const subtitle = [account.team_domain, account.connected ? 'Connected' : 'Needs sign-in', here?.selected ? `Used by this ${noun}` : `Not used by this ${noun}`].filter(Boolean).join(' · ')
    return <div key={key(account)} className="space-y-3 rounded-lg border border-border p-4">
     <div className="flex flex-wrap items-center gap-3"><div className="min-w-[12rem] flex-1"><p className="flex flex-wrap items-center gap-x-2 gap-y-0.5 break-words text-sm font-medium"><span>{heading}</span>{handle && <span className="font-normal text-muted-foreground">{handle}</span>}{here?.selected && account.connected && <span className="rounded-full border border-emerald-500/30 bg-emerald-500/10 px-2 py-0.5 text-[11px] font-medium text-emerald-700 dark:text-emerald-300">Used here</span>}</p><p className="mt-1 text-xs text-muted-foreground">{subtitle}</p></div>
      {here?.can_add && !here.selected && account.connected && <Button size="sm" variant="outline" disabled={busy} onClick={() => void act('attach', account)}>{hasSelectedMine ? 'Switch here' : 'Use here'}</Button>}
      {here?.can_detach && <Button size="sm" variant="outline" disabled={busy} onClick={() => void act('detach', account)}>Remove from this {noun}</Button>}
      {account.can_reconnect && !account.connected && <Button size="sm" variant="outline" disabled={busy} onClick={() => void act('reconnect', account)}>Sign in again</Button>}
     </div>
     {account.problem && <p role="alert" className="text-xs text-destructive">{account.problem}</p>}
     {(account.can_manage || account.can_reconnect) && <details className="text-xs"><summary className="cursor-pointer text-muted-foreground">Account settings</summary><div className="mt-3 flex flex-wrap gap-2">{account.can_reconnect && <Button size="xs" variant="outline" disabled={busy} onClick={() => void act('reconnect', account)}>Reconnect</Button>}{account.can_manage && <Button size="xs" variant="ghost" disabled={busy} onClick={() => void act('disconnect', account)}>Disconnect everywhere</Button>}</div></details>}
    </div>
   })}
   {!!accounts.length && saved.can_connect && !addOpen && <div><Button size="sm" variant="outline" disabled={busy} onClick={() => setAddOpen(true)}><Plus className="mr-1.5 h-4 w-4"/>{hasMine ? 'Connect another Slack' : 'Connect my Slack'}</Button></div>}
   {addOpen && saved.can_connect && <SlackConnectForm hasAccount={hasMine} signInReady={saved.sign_in_ready !== false} redirectURI={saved.redirect_uri} busy={busy} onCancel={() => setAddOpen(false)} onSubmit={payload => act('connect', undefined, payload)}/>}
   {saved.sign_in_ready === false && !addOpen && <p className="text-xs text-muted-foreground">{admin ? 'Set up the default Slack sign-in app in Company › Apps, or click Connect above to use a specific workspace’s Slack app.' : 'The default Slack sign-in app is not set up on this server yet. You can still connect a workspace with its own Slack app above, or ask an administrator.'}</p>}
  </>}
  <p className="flex items-start gap-2 text-xs leading-5 text-muted-foreground"><LockKeyhole className="mt-0.5 h-3.5 w-3.5 shrink-0"/>{noun === 'Project' ? 'Your personal Slack workspaces are only used on your own turns (your chats, schedules, Watchers, and own-agent messages). Teammates and project Users cannot read or send messages as you through them.' : `Only you can read or search your Slack. People using this ${noun} can send messages as you through it.`}</p>
  <SlackSignInSetup onSaved={refresh} ready={saved?.sign_in_ready} hasAccount={hasMine}/>
 </section>
}
