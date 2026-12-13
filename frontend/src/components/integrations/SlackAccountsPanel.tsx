import { useCallback, useEffect, useRef, useState } from 'react'
import { LockKeyhole, MoreHorizontal } from 'lucide-react'
import api from '../../services/api'
import { folderConnection } from '../../utils/remoteSessions'
import { useAuthStore } from '../../stores/useAuthStore'
import { useChatStore } from '../../stores/useChatStore'
import { useCompanyPageStore } from '../../products/work/company/companyPageStore'
import { Button } from '../ui/Button'
import ConnectionIcon from '../connectors/ConnectionIcon'
import { SlackConnectForm, type SlackConnectPayload } from './SlackConnectForm'
import { SlackSignInWait } from './SlackSignInWait'
import { slackErrorText } from '../workflow/bots/SlackSlugsSection'

type SlackAccount = { id: string; owner: string; label: string; team_name?: string; team_domain?: string; user_name?: string; mine: boolean; selected: boolean; chat_selected?: boolean; default_for_all?: boolean; connected: boolean; can_add: boolean; can_detach: boolean; can_manage: boolean; can_reconnect: boolean; problem?: string }
type SlackAccounts = { accounts: SlackAccount[]; can_connect: boolean; sign_in_ready?: boolean; redirect_uri?: string; chat_connection_id?: string; default_connection_id?: string; project_off?: boolean; project_override?: boolean }
/** An open sign-in. `key` is the card it belongs to (owner:id), or empty until the server names the new connection. */
type Pending = { key: string; id: string; url: string; workspace: string; connectedBefore: string[] }
const key = (account: SlackAccount) => `${account.owner}:${account.id}`
const nameOf = (account: SlackAccount) => account.team_name || account.label || 'Slack'
const POLL_MS = 4000
const POLL_LIMIT_MS = 10 * 60 * 1000

/**
 * Use Slack as me (#7318): one card for the workspace this Project uses, with one main action. Rare actions sit in
 * the card's ⋯ menu; an open sign-in link sits inside the card of the workspace it signs in to, named.
 */
export default function SlackAccountsPanel({ workspacePath, noun = 'Project', tabId, embedded = false, onStatus }: { workspacePath: string; noun?: string; tabId?: string; embedded?: boolean; savedBotNames?: string[]; onStatus?: (status: string) => void }) {
 const [saved, setSaved] = useState<SlackAccounts | null>(null)
 const [scoped, setScoped] = useState<SlackAccounts | null>(null)
 const [ownAppOpen, setOwnAppOpen] = useState(false)
 const [menu, setMenu] = useState('')
 const [busy, setBusy] = useState(false)
 const [error, setError] = useState('')
 const [notice, setNotice] = useState('')
 const [pending, setPending] = useState<Pending | null>(null)
 const admin = useAuthStore(state => state.user?.is_admin === true)
 // The chat this panel was opened from: it may use another of the person's workspaces (#7326).
 const sessionId = useChatStore(state => tabId ? state.chatTabs[tabId]?.sessionId || '' : '')
 const lower = noun.toLowerCase()
 // A project on another machine (SSH or a server) keeps its Slack accounts there: every call goes to its server.
 const connection = folderConnection(workspacePath)
 const refresh = useCallback(async () => {
  try {
   const [all, here] = await Promise.all([api.get<SlackAccounts>('/api/integrations/slack/accounts', { params: { workspace_path: '' }, connection }), api.get<SlackAccounts>('/api/integrations/slack/accounts', { params: sessionId ? { workspace_path: workspacePath, session_id: sessionId } : { workspace_path: workspacePath }, connection })])
   setSaved(all.data); setScoped(here.data); setError('')
  } catch (cause) { setError(slackErrorText(cause, 'Could not load Slack accounts.')); onStatus?.('Could not load') }
 }, [workspacePath, sessionId, connection, onStatus])
 useEffect(() => { void refresh(); const focus = () => void refresh(); window.addEventListener('focus', focus); return () => window.removeEventListener('focus', focus) }, [refresh])

 const scopedByKey = new Map((scoped?.accounts || []).map(account => [key(account), account]))
 const accounts = [...(saved?.accounts || []), ...(scoped?.accounts || []).filter(account => !saved?.accounts.some(item => key(item) === key(account)))]
 const here = (account: SlackAccount) => scopedByKey.get(key(account))
 const used = accounts.find(account => here(account)?.selected)
 const primary = used || accounts.find(account => account.mine) || accounts[0]
 const others = accounts.filter(account => account !== primary)
 const pendingAccount = pending && !pending.key && pending.id ? accounts.find(account => account.id === pending.id) : undefined
 const pendingKey = pending ? pending.key || (pendingAccount ? key(pendingAccount) : '') : ''

 // The panel header: never "Using …" while a sign-in link is open, so it can't be read as the link's workspace.
 useEffect(() => {
  if (!saved || !scoped) return
  if (scoped.project_off) { onStatus?.('Off in this project'); return }
  const active = scoped.accounts.find(account => account.selected && account.connected)
  onStatus?.(pending ? 'Finish signing in' : active ? `Using ${nameOf(active)}` : saved.accounts.some(account => account.connected) ? 'Choose a workspace' : saved.sign_in_ready === false ? 'Sign-in setup needed' : 'Not connected')
 }, [saved, scoped, pending, onStatus])

 // While a sign-in is open, check now and then so the card updates by itself when Slack sends the person back.
 const started = useRef(0)
 useEffect(() => {
  if (!pending) return
  started.current = Date.now()
  const timer = window.setInterval(() => { if (Date.now() - started.current > POLL_LIMIT_MS) { window.clearInterval(timer); return } void refresh() }, POLL_MS)
  return () => window.clearInterval(timer)
 }, [pending, refresh])
 useEffect(() => {
  if (!pending || !saved) return
  const done = saved.accounts.find(account => account.connected && !pending.connectedBefore.includes(key(account)) && (!pending.id || account.id === pending.id))
  if (done) { setPending(null); setNotice(`Signed in to ${nameOf(done)}.`) }
 }, [pending, saved])

 const act = async (action: string, account?: SlackAccount, extra?: SlackConnectPayload) => {
  setBusy(true); setError(''); setNotice(''); setMenu('')
  try {
   const needsWorkspace = action === 'attach' || action === 'detach' || action === 'use_default' || action === 'project_off' || action === 'project_on'
   const result = (await api.post('/api/integrations/slack/accounts', { action, workspace_path: needsWorkspace ? workspacePath : '', connection_id: account?.id, connection_owner: account?.owner, ...extra }, { connection })).data
   if (result.auth_url) {
    const id = account?.id || result.connection_id || ''
    setPending({ key: account ? key(account) : '', id, url: result.auth_url, workspace: account ? nameOf(account) : extra?.label || '', connectedBefore: accounts.filter(item => item.connected).map(key) })
    window.open(result.auth_url, '_blank', 'noopener,noreferrer')
   } else if (action === 'connect' || action === 'reconnect') {
    setPending(null)
   }
   if (action === 'connect') setOwnAppOpen(false)
   const name = account ? nameOf(account) : ''
   if (action === 'attach' && name) setNotice(result.switched ? `Switched this ${lower} to ${name}.` : `This ${lower} now uses ${name}.`)
   else if (action === 'detach' && name) setNotice(`This ${lower} no longer uses ${name}.`)
   else if (action === 'disconnect' && name) setNotice(`Disconnected ${name}.`)
   else if (!result.auth_url) setNotice(result.message || '')
   await refresh()
  } catch (cause) { setError(slackErrorText(cause, 'Could not update your Slack account.')) }
  finally { setBusy(false) }
 }
 const signIn = () => void act('connect')
 // This chat's own workspace (#7326): only offered with two or more of the person's own connected workspaces.
 const chatChoices = accounts.filter(account => account.mine && account.connected && account !== used)
 const chatID = scoped?.chat_connection_id || ''
 const chooseForChat = async (id: string) => {
  setBusy(true); setError(''); setNotice('')
  try {
   await api.post('/api/integrations/slack/accounts', { action: id ? 'attach' : 'detach', scope: 'chat', session_id: sessionId, connection_id: id || chatID }, { connection })
   const picked = accounts.find(account => account.id === id)
   setNotice(picked ? `This chat now uses ${nameOf(picked)}. Other chats, schedules and Watchers keep ${used ? nameOf(used) : 'the project’s'}.` : 'This chat uses the project’s Slack again.')
   await refresh()
  } catch (cause) { setError(slackErrorText(cause, 'Could not change this chat’s Slack workspace.')) }
  finally { setBusy(false) }
 }
 const canSignIn = !!saved?.can_connect && saved.sign_in_ready !== false
 const wait = (workspace: string, compact = false) => pending && <SlackSignInWait url={pending.url} workspace={workspace} redirectURI={saved?.redirect_uri} compact={compact} onCancel={() => setPending(null)} onCopyError={setError}/>

 const menuFor = (account: SlackAccount) => {
  const row = here(account)
  const items: { label: string; run: () => void; danger?: boolean }[] = []
  if (canSignIn) items.push({ label: 'Sign in to another workspace', run: signIn })
  if (account.can_reconnect) items.push({ label: 'Sign in again', run: () => void act('reconnect', account) })
  if (saved?.can_connect) items.push({ label: 'Use your own Slack app…', run: () => { setMenu(''); setOwnAppOpen(true) } })
  if (account.mine && account.connected && !account.default_for_all && others.length > 0) items.push({ label: 'Make default for all projects', run: () => void act('set_default', account) })
  if (account.mine && row?.selected && scoped?.project_override) items.push({ label: 'Use all-projects default', run: () => void act('use_default') })
  if (row?.can_detach) items.push({ label: `Stop using it in this ${lower}`, run: () => void act('detach', account) })
  if (account.can_manage) items.push({ label: 'Disconnect Slack', run: () => void act('disconnect', account), danger: true })
  if (!items.length) return null
  const open = menu === key(account)
  return <>
   <Button type="button" size="xs" variant="ghost" aria-label={`More for ${nameOf(account)}`} aria-expanded={open} disabled={busy} onClick={() => setMenu(open ? '' : key(account))}><MoreHorizontal className="h-4 w-4"/></Button>
   {open && <div role="menu" aria-label={`${nameOf(account)} options`} className="basis-full overflow-hidden rounded-md border border-border bg-card text-sm shadow-sm">
    {items.map(item => <button key={item.label} type="button" role="menuitem" disabled={busy} onClick={item.run} className={`block w-full border-t border-border px-3 py-2 text-left first:border-t-0 hover:bg-muted ${item.danger ? 'text-destructive' : ''}`}>{item.label}</button>)}
   </div>}
  </>
 }

 const status = (account: SlackAccount) => {
  const handle = account.user_name ? `@${account.user_name.replace(/^@/, '')}` : ''
  if (pendingKey === key(account)) return <><span className="text-warning">● Signing in…</span></>
  if (!account.connected) return <><span className="text-warning">● Signed out</span><span className="text-muted-foreground"> · sign in again to keep using it</span></>
  const row = here(account)
  const scopeLabel = row?.selected
    ? (row.default_for_all && !scoped?.project_override ? 'all projects' : `used in this ${lower}`)
    : (account.default_for_all ? 'your all-projects default' : `not used in this ${lower}`)
  return <><span className="text-success">● Connected</span><span className="text-muted-foreground">{[handle, scopeLabel].filter(Boolean).map(part => ` · ${part}`).join('')}</span></>
 }

 return <section aria-label="Slack" className="space-y-3">
  {!embedded && <h3 className="text-base font-semibold">Use Slack as me</h3>}
  {error && <p role="alert" className="text-sm text-destructive">{error} <button className="underline" onClick={() => void refresh()}>Retry</button></p>}
  {notice && <p role="status" className="text-sm">{notice}</p>}
  {!saved && !error && <p role="status" className="text-sm text-muted-foreground">Loading…</p>}
  {saved && scoped && <div className={embedded ? '' : 'rounded-xl border border-border p-4'}>
   {scoped.project_off ? <div className="flex flex-wrap items-center gap-2.5">
    <ConnectionIcon icon="slack" name="Slack" size="sm"/>
    <div className="min-w-0 flex-1">
     <p className="text-sm font-semibold">Slack off in this {lower}</p>
     <p className="text-xs text-muted-foreground">{primary ? `Your default (${nameOf(primary)}) stays on in your other projects.` : 'Your other projects keep your default.'}</p>
    </div>
    <Button size="xs" disabled={busy} onClick={() => void act('project_on')}>Turn on</Button>
   </div> : !primary ? <>
    <div className="flex items-center gap-2.5"><ConnectionIcon icon="slack" name="Slack" size="sm"/><div className="min-w-0 flex-1"><p className="text-sm font-semibold">Slack</p><p className="text-xs text-muted-foreground">Let this {lower} read and send Slack messages as you.</p></div></div>
    {pending ? wait(pending.workspace) : canSignIn ? <Button className="mt-3 w-full" disabled={busy} onClick={signIn}>{busy ? 'Opening Slack…' : 'Sign in with Slack'}</Button>
     : saved.sign_in_ready === false && <div className="mt-3 rounded-md border border-border bg-muted/40 p-3 text-sm">
      Slack sign-in isn’t set up yet. {admin ? <>Set it up once for everyone in Organization › Connections. <Button size="xs" className="ml-1" onClick={() => useCompanyPageStore.getState().show('signin')}>Set it up</Button></> : <><b>Ask your admin</b> to set it up once in Organization › Connections.</>}
      {saved.can_connect && !ownAppOpen && <p className="mt-1.5 text-xs text-muted-foreground">Your workspace has its own Slack app? <button type="button" className="text-primary underline" onClick={() => setOwnAppOpen(true)}>Use your own Slack app…</button></p>}
     </div>}
   </> : <>
    <div className="flex flex-wrap items-center gap-x-2.5 gap-y-2">
     <ConnectionIcon icon="slack" name="Slack" size="sm"/>
     <div className="min-w-0 flex-1"><p className="truncate text-sm font-semibold" title={nameOf(primary)}>{nameOf(primary)}</p><p className="text-xs">{status(primary)}</p></div>
     {primary.connected && here(primary)?.can_add && !here(primary)?.selected && <Button size="xs" variant="outline" disabled={busy} onClick={() => void act('attach', primary)}>Use in this {lower}</Button>}
     {menuFor(primary)}
    </div>
    {primary.problem && <p role="alert" className="mt-2 break-words text-xs text-destructive">{primary.problem} {primary.can_reconnect && <Button size="xs" variant="outline" className="ml-1" disabled={busy} onClick={() => void act('refresh', primary)}>Refresh</Button>}</p>}
    {sessionId && used?.connected && used.mine && !!chatChoices.length && <label className="mt-3 flex flex-wrap items-center gap-2 border-t border-border pt-2.5 text-xs">
     <span className="text-muted-foreground">This chat</span>
     <select aria-label="Slack workspace for this chat" className="min-w-0 flex-1 rounded-md border border-input bg-background px-2 py-1 text-xs" value={chatID} disabled={busy} onChange={event => void chooseForChat(event.target.value)}>
      <option value="">Same as project ({nameOf(used)})</option>
      {chatChoices.map(account => <option key={key(account)} value={account.id}>{nameOf(account)}</option>)}
     </select>
    </label>}
    {pendingKey === key(primary) ? wait(primary.team_name || pending?.workspace || '') : !primary.connected && primary.can_reconnect && <Button className="mt-3 w-full" disabled={busy} onClick={() => void act('reconnect', primary)}>Sign in again</Button>}
    {(!!others.length || (pending && !pendingKey)) && <div className="mt-3 border-t border-border pt-2.5">
     <p className="text-xs text-muted-foreground">{others.length > 1 ? 'Your other workspaces' : 'Your other workspace'}</p>
     {others.map(account => {
      const signing = pendingKey === key(account)
      return <div key={key(account)} className={signing ? 'mt-1.5 rounded-md border border-primary/50 p-2.5' : 'mt-1'}>
       <div className="flex flex-wrap items-center gap-2 py-0.5">
        <ConnectionIcon icon="slack" name="Slack" size="xs"/>
        <p className="min-w-0 flex-1 text-sm"><b className="font-medium">{nameOf(account)}</b> <span className="text-xs">{status(account)}</span></p>
        {!signing && account.connected && here(account)?.can_add && <Button size="xs" variant="outline" disabled={busy} onClick={() => void act('attach', account)}>{used ? 'Switch here' : 'Use here'}</Button>}
        {!signing && account.connected && account.mine && !account.default_for_all && <Button size="xs" variant="ghost" disabled={busy} onClick={() => void act('set_default', account)}>Make default</Button>}
        {!signing && !account.connected && account.can_reconnect && <Button size="xs" variant="outline" disabled={busy} onClick={() => void act('reconnect', account)}>Sign in again</Button>}
        {menuFor(account)}
       </div>
       {account.problem && <p role="alert" className="break-words text-xs text-destructive">{account.problem} {account.can_reconnect && <Button size="xs" variant="outline" className="ml-1" disabled={busy} onClick={() => void act('refresh', account)}>Refresh</Button>}</p>}
       {signing && wait(account.team_name || pending?.workspace || '', true)}
      </div>
     })}
     {pending && !pendingKey && wait(pending.workspace, true)}
    </div>}
   </>}
   {ownAppOpen && saved.can_connect && <div className="mt-3 border-t border-border pt-3"><SlackConnectForm hasAccount={accounts.some(account => account.mine)} signInReady={false} redirectURI={saved.redirect_uri} busy={busy} onCancel={() => setOwnAppOpen(false)} onSubmit={payload => act('connect', undefined, payload)}/></div>}
   <p className="mt-3 flex items-start gap-1.5 text-xs text-muted-foreground"><LockKeyhole className="mt-0.5 h-3 w-3 shrink-0"/>{noun === 'Project' ? 'Only your own chats use it. Teammates can’t read or send as you.' : `Only you can read your Slack. People using this ${lower} can send messages as you through it.`}</p>
  </div>}
 </section>
}
