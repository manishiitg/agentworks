import { useCallback, useEffect, useRef, useState } from 'react'
import { Link2, Loader2, Share as ShareIcon, Users, X } from 'lucide-react'
import { createPortal } from 'react-dom'
import api from '../../services/api'
import { WORKFLOW_REPORT_REFRESH_EVENT } from './reportRefreshEvent'
import { useAuthStore } from '../../stores/useAuthStore'
import { useWorkspaceConnectionStore } from '../../stores/useWorkspaceConnectionStore'
import { useChatStore } from '../../stores/useChatStore'
import { captureChatIdentity, isChatIdentityCurrent } from '../../utils/chatIdentity'
import { folderConnection } from '../../utils/remoteSessions'
import { OnlineOnlyNote } from '../../products/work/useMacCrew'
import { WorkspaceContextRow as Row } from '../workspace/WorkspaceContextCard'
import ModalPortal from '../ui/ModalPortal'
import { Button } from '../ui/Button'
import { ProjectTeamAgents, type ProjectTeamAgent } from './ProjectTeamAgents'

type Person = { id: string; email?: string; username?: string }
/** One account from GET /api/users/directory. */
type DirectoryUser = { id: string; username?: string; email?: string }
/** Share's four choices, one at a time (#6416). The server lists the ones the owner may pick, worded there. */
type Access = 'team' | 'people' | 'company' | 'public'
type ShareChoice = { access: Access; label: string; line: string }
/** This page's public copy, worded by the server (dashboard_public_link.go); this only shows it. */
type PublicLink = {
  dashboard_id: string; title?: string; on: boolean; url?: string; line?: string; copy_label?: string; update_label?: string
  dialog?: { title: string; body: string; warning: string; note: string; cancel: string; confirm: string }
}
type ShareState = {
  access?: Access; summary?: string; people?: Person[]; can_share: boolean; share_blocked?: string; needs_dashboard?: boolean; local_only?: boolean; on_device?: boolean; inherited?: string; owner?: boolean
  /** Goals and Flows keep an owner list; a Crew's builders are its Team. */
  has_owners?: boolean
  /** The page this share is about: the open one, else the project's main page. */
  dashboard_id?: string
  choices?: ShareChoice[]
  public_link?: PublicLink
  /** A project's dashboard opens its pages only; a Goal's or Flow's share still lets people run and ask it. */
  pages_only?: boolean
}
/** users: a project on the server only. Users work in it through chat with its setup and cannot change it; each has extra
 * locked paths besides always_locked. */
type ProjectUser = Person & { locked_paths?: string[] }
/** A Team in the project's Users (#4087): everyone in it works here as a User. */
type ProjectTeam = { team_id: string; name: string; owner: string; people: number; can_remove: boolean; agents?: ProjectTeamAgent[]; members?: { id: string; name: string }[]; new_agents?: 'only_me' | 'whole_team'; project_id?: string }
type OwnersState = { owner?: Person; co_owners: Person[]; can_manage: boolean; users?: ProjectUser[]; always_locked?: string[]; teams?: ProjectTeam[]; team_choices?: ProjectTeam[] }
const who = (person: Person) => person.email || person.username || person.id
const errorText = (cause: unknown, fallback: string) => {
  const data = (cause as { response?: { data?: { error?: { message?: string } | string; message?: string } } })?.response?.data
  return (typeof data?.error === 'string' ? data.error : data?.error?.message) || data?.message || fallback
}

/** One Access overview. Changes use the project's visible chat and its existing server tools. */
export function ShareDashboardButton({ workspacePath, documentPath, label = 'Share', variant = 'button', onOpen, tabId, coOwnersOnly = false }: {
  /** The open dashboard or artifact; Copy link copies its link rather than the project's first dashboard. */
  workspacePath: string; documentPath?: string; label?: string; variant?: 'button' | 'row' | 'panel'; onOpen?: () => void
  /** A server project's Co-owners page (owner, 24 Nov): who builds it, nothing about who uses it or its artifacts. */
  coOwnersOnly?: boolean
  onAsk?: (message: string) => void | Promise<unknown>; tabId?: string
}) {
  const user = useAuthStore(state => state.user?.id)
  const server = useWorkspaceConnectionStore(state => state.activeWorkspaceId)
  const streaming = useChatStore(state => tabId ? state.chatTabs[tabId]?.isStreaming === true : false)
  // A Crew that lives on the Mac: its dashboard link works once it is online (useMacCrew.tsx).
  const crewProjectId = useChatStore(state => tabId && state.chatTabs[tabId]?.metadata?.agentProfileId === 'work' ? state.chatTabs[tabId]?.metadata?.agentProfileProjectId : undefined)
  const scope = `${server}:${user}:${workspacePath}`
  const [snapshot, setSnapshot] = useState<{ scope: string; state: ShareState } | null>(null)
  const state = snapshot?.scope === scope ? snapshot.state : null
  const [ownerSnapshot, setOwnerSnapshot] = useState<{ scope: string; owners: OwnersState } | null>(null)
    const owners = ownerSnapshot?.scope === scope ? ownerSnapshot.owners : undefined
  // Everyone who can be picked: the server's account list (GET /api/users/directory), the same people as the Team's picker.
  const [directory, setDirectory] = useState<{ scope: string; users: DirectoryUser[] } | null>(null)
  const users = directory?.scope === scope ? directory.users : undefined
  const [open, setOpen] = useState(false)
  const [error, setError] = useState('')
  const [ownersError, setOwnersError] = useState('')
  const [attempt, setAttempt] = useState(0)
  const [busy, setBusy] = useState(false)
  const [notice, setNotice] = useState('')
  const [pendingShare, setPendingShare] = useState<{ scope: string; access: Access; emails?: string[] }>()
  // Specific people chosen before anyone is picked: the list shows; nothing is saved until a person is added.
  const [picking, setPicking] = useState<string>()
  const [askingPublic, setAskingPublic] = useState(false)
  const [copied, setCopied] = useState(false)
  const confirmation = pendingShare?.scope === scope ? pendingShare : undefined
  const trigger = useRef<HTMLButtonElement>(null)
  const isPanel = variant === 'panel'
  const expanded = isPanel || open
  const close = useCallback(() => { setOpen(false); trigger.current?.focus() }, [])
  useEffect(() => {
    const identity = captureChatIdentity()
    let disposed = false
    setSnapshot(null); setError('')
    void api.post<ShareState>('/api/dashboards', { workspace: workspacePath, action: 'share_status', ...(documentPath ? { document_path: documentPath } : {}) })
      .then(({ data }) => { if (!disposed && isChatIdentityCurrent(identity)) setSnapshot({ scope, state: data }) })
      .catch(() => { if (!disposed && isChatIdentityCurrent(identity)) setError('Could not load access. Try again.') })
    return () => { disposed = true }
  }, [workspacePath, documentPath, user, server, scope, streaming, attempt])
  useEffect(() => {
    if (!expanded || !coOwnersOnly || !state?.can_share || !state.has_owners) return
    const identity = captureChatIdentity()
    let disposed = false
    setOwnerSnapshot(null); setOwnersError('')
    const load = async () => {
      const { data } = await api.post<OwnersState>('/api/dashboards', { workspace: workspacePath, action: 'owners' })
      return data
    }
    void load().then(loaded => { if (!disposed && isChatIdentityCurrent(identity)) setOwnerSnapshot({ scope, owners: loaded }) })
      .catch(() => { if (!disposed && isChatIdentityCurrent(identity)) setOwnersError('Could not load the owners. Try again.') })
    return () => { disposed = true }
  }, [expanded, coOwnersOnly, state?.can_share, state?.has_owners, workspacePath, user, server, scope, streaming, attempt])
  useEffect(() => {
    if (!expanded || !state?.can_share) return
    const identity = captureChatIdentity()
    let disposed = false
    void api.get<{ users?: DirectoryUser[] }>('/api/users/directory', { connection: folderConnection(workspacePath) })
      .then(({ data }) => { if (!disposed && isChatIdentityCurrent(identity)) setDirectory({ scope, users: data.users || [] }) })
      .catch(() => { if (!disposed && isChatIdentityCurrent(identity)) setDirectory({ scope, users: [] }) })
    return () => { disposed = true }
  }, [expanded, state?.can_share, scope])
  useEffect(() => {
    if (!open) return
    const escape = (event: KeyboardEvent) => { if (event.key === 'Escape') { event.preventDefault(); close() } }
    document.addEventListener('keydown', escape)
    return () => document.removeEventListener('keydown', escape)
  }, [open, close])
  if (!state) return (isPanel || error) ? <div className="text-sm">{error ? <p role="alert">{error} <button type="button" className="underline" onClick={() => setAttempt(n => n + 1)}>Try again</button></p> : <p role="status" className="text-muted-foreground">Loading access…</p>}</div> : null
  if (!isPanel && state.on_device && state.owner) return <details className="relative text-sm">
    <summary className="cursor-pointer">Share</summary>
    <p className="absolute right-0 z-50 mt-1 w-64 rounded-md border bg-background p-3 shadow">{state.share_blocked}</p>
  </details>
  if (!state.can_share && !state.local_only) return isPanel ? <p className="text-sm text-muted-foreground">{state.share_blocked || 'Ask a project owner to change access.'}</p> : null
  if (variant === 'row') return <Row icon={Users} detail={state.summary || ''} onClick={() => onOpen?.()}>{label}</Row>
  const emails = (state.people || []).map(person => person.email).filter((value): value is string => !!value)
  /** The server decides: it takes the one choice (and the full list of people) and answers with the saved state. */
  const putShare = async (next: Access, list?: string[], createDashboard = false) => {
    if (useAuthStore.getState().user?.id !== user || useWorkspaceConnectionStore.getState().activeWorkspaceId !== server) return
    const identity = captureChatIdentity()
    const page = state.dashboard_id ? { dashboard_id: state.dashboard_id } : documentPath ? { document_path: documentPath } : {}
    try {
      const { data } = await api.post<ShareState & { unknown_emails?: string[] }>('/api/dashboards', { workspace: workspacePath, action: 'share', access: next, ...page, ...(list ? { emails: list } : {}), ...(createDashboard ? { create_dashboard: true } : {}) })
      if (!isChatIdentityCurrent(identity)) return
      setSnapshot({ scope, state: data }); setPendingShare(undefined); setPicking(undefined)
      if (createDashboard) window.dispatchEvent(new CustomEvent(WORKFLOW_REPORT_REFRESH_EVENT, { detail: { workspacePath } }))
      if (data.unknown_emails?.length) setNotice(`No account for ${data.unknown_emails.join(', ')}.`)
    } catch (cause) {
      if (!isChatIdentityCurrent(identity)) return
      if ((cause as { response?: { data?: { dashboard_required?: boolean } } })?.response?.data?.dashboard_required === true) {
        setPendingShare({ scope, access: next, emails: list }); return
      }
      throw cause
    }
  }
  const run = async (work: () => Promise<void>, fallback = 'Could not change access.') => {
    setBusy(true); setError(''); setNotice('')
    try { await work() } catch (cause) { setError(errorText(cause, fallback)) }
    finally { setBusy(false) }
  }
  const copyLink = async () => {
    setError(''); setNotice('')
    try {
      const { data } = await api.post<{ dashboards?: { dashboard_id?: string; document_path?: string; short_url?: string; url?: string }[] }>('/api/dashboards', { workspace: workspacePath, action: 'list' })
      const rows = (data.dashboards || []).filter(row => row.short_url || row.url)
      const row = documentPath ? rows.find(item => item.document_path === documentPath) : rows.find(item => item.dashboard_id === 'overview') || rows[0]
      const link = row?.short_url || row?.url
      if (!link) { setError('There is no page to link to yet.'); return }
      await navigator.clipboard.writeText(link)
      setNotice(state?.local_only ? 'Link copied. It opens on this computer.' : 'Link copied. People still need access to open it.')
    } catch (cause) { setError(errorText(cause, 'Could not copy the link.')) }
  }
  // A project only on this Mac (no online copy, no Team) shares nothing: its link stays local (owner, 8 Dec).
  if (state.local_only) return <div className={isPanel ? 'space-y-2 text-sm' : 'inline-flex items-center gap-2'}>
    {isPanel && <p className="text-muted-foreground">{state.share_blocked}</p>}
    <button type="button" title={state.share_blocked} onClick={() => void copyLink()} className="inline-flex h-8 items-center gap-1.5 rounded-md border border-border px-2.5 text-xs hover:bg-muted"><Link2 aria-hidden="true" className="h-3.5 w-3.5" />Copy link</button>
    {(notice || error) && <span role={error ? 'alert' : 'status'} className={`text-xs ${error ? 'text-destructive' : 'text-muted-foreground'}`}>{error || notice}</span>}
  </div>
  // One choice of four (owner, 8 Dec, #6416): Team, Specific people, Whole company or Anyone with the link. The server
  // stores an empty people list as Team. Owner changes use the same server operation as chat.
  const selected = picking === scope ? 'people' : state.access || 'team'
  const shareList = (list: string[]) => putShare('people', list)
  const choose = (next: Access) => {
    setError(''); setNotice('')
    if (next === selected) return
    setPicking(undefined)
    if (next === (state.access || 'team')) return
    if (next === 'public') { setAskingPublic(true); return }
    if (next === 'people') {
      if (emails.length) void run(() => shareList(emails))
      else setPicking(scope)
      return
    }
    void run(() => putShare(next))
  }
  const copyPublic = async () => {
    if (!state.public_link?.url) return
    try { await navigator.clipboard.writeText(state.public_link.url); setCopied(true); window.setTimeout(() => setCopied(false), 1500) } catch { setError('Could not copy the link.') }
  }
  const publicDialog = state.public_link?.dialog
  const addOwner = (value: string) => {
    void run(async () => {
      await changeOwners('owner_add', value)
      const { data } = await api.post<ShareState>('/api/dashboards', { workspace: workspacePath, action: 'share_status', ...(documentPath ? { document_path: documentPath } : {}) })
      setSnapshot({ scope, state: data })
    })
  }
  const addPerson = (value: string) => {
    if (emails.includes(value)) return
    void run(() => shareList([...emails, value]))
  }
  const changeUsers = async (action: 'user_add' | 'user_remove' | 'user_files' | 'team_add' | 'team_remove', value: string, lockedPaths?: string[]) => {
    const { data } = await api.post<OwnersState & { note?: string }>('/api/dashboards', { workspace: workspacePath, action, emails: [value], locked_paths: lockedPaths })
    setOwnerSnapshot({ scope, owners: data })
    if (data.note) setNotice(data.note)
  }
  const changeOwners = async (action: 'owner_add' | 'owner_remove', value: string) => {
    const { data } = await api.post<OwnersState & { note?: string }>('/api/dashboards', { workspace: workspacePath, action, emails: [value] })
    setOwnerSnapshot({ scope, owners: data })
    if (data.note) setNotice(data.note)
  }
  const avatar = (person: Person) => <span aria-hidden="true" className="flex h-7 w-7 shrink-0 items-center justify-center rounded-full bg-primary/10 text-[11px] font-medium text-primary">{who(person).slice(0, 2).toUpperCase()}</span>
  const removeButton = (person: Person, remove: (value: string) => Promise<void>) => person.email
    ? <button type="button" aria-label={`Remove ${who(person)}`} disabled={busy} onClick={() => void run(() => remove(person.email as string))} className="rounded p-1 text-muted-foreground hover:bg-muted hover:text-foreground"><X aria-hidden="true" className="h-3.5 w-3.5" /></button>
    : null
  // Pick a person from the server's accounts, like the Team's "+ Add person" (owner, 25 Nov): no typed email, so no
  // browser autofill. People already added and the owner are left out.
  const taken = new Set([user, owners?.owner?.id, ...(owners?.co_owners || []).map(person => person.id), ...(owners?.users || []).map(person => person.id), ...(state.people || []).map(person => person.id)].filter(Boolean))
  const personPicker = (exclude: Set<string | undefined>, pick: (email: string) => void, label: string) => {
    if (!users) return <p role="status" className="text-xs text-muted-foreground">Loading people…</p>
    const options = users.filter(person => person.email && !exclude.has(person.id))
    if (!users.some(person => person.id !== user)) return <p className="text-xs text-muted-foreground">Nobody else has signed in to this server yet.</p>
    if (!options.length) return <p className="text-xs text-muted-foreground">Everyone on this server is already added.</p>
    return <select aria-label={label} value="" disabled={busy} onChange={event => { if (event.target.value) pick(event.target.value) }}
      className="h-9 w-full rounded-md border border-dashed border-border bg-background px-2 text-sm text-primary">
      <option value="">+ Add person</option>
      {options.map(person => <option key={person.id} value={person.email}>{person.username && person.username !== person.email ? `${person.username} (${person.email})` : person.email}</option>)}
    </select>
  }
  const peopleContent = <div className="space-y-6 text-sm">
    {!coOwnersOnly && <><OnlineOnlyNote projectId={crewProjectId} />
    <section aria-label="Who can open it" className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h3 className="font-semibold">Who can open it</h3>
        <button type="button" onClick={() => void copyLink()} className="inline-flex h-8 items-center gap-1.5 rounded-md border border-border px-2.5 text-xs hover:bg-muted"><Link2 aria-hidden="true" className="h-3.5 w-3.5" />Copy link</button>
      </div>
      {state.inherited && <p className="text-xs text-muted-foreground">{state.inherited}</p>}
      {state.pages_only && <p className="text-xs text-muted-foreground">Signed-in access applies to all pages in this project.{state.public_link && ' A public copy is a snapshot of this page only.'}</p>}
      <div role="radiogroup" aria-label="Who can open it" className="space-y-1.5">
        {(state.choices || []).map(choice => <label key={choice.access} className={`flex cursor-pointer items-start gap-2.5 rounded-md border p-2.5 ${selected === choice.access ? 'border-primary bg-primary/5' : 'border-border hover:bg-muted'}`}>
          <input type="radio" name={`share-${scope}`} value={choice.access} checked={selected === choice.access} disabled={busy} onChange={() => choose(choice.access)} className="mt-0.5 accent-primary" />
          <span className="min-w-0"><span className="block font-medium">{choice.label}</span><span className="block text-xs text-muted-foreground">{choice.line}</span></span>
        </label>)}
      </div>
      {selected === 'people' && <div className="space-y-2">
        {!!state.people?.length && <ul aria-label="People added" className="space-y-2">
          {state.people.map(person => <li key={person.id} className="flex min-w-0 items-center gap-2">{avatar(person)}<span className="min-w-0 flex-1 truncate" title={who(person)}>{who(person)}</span>{removeButton(person, value => shareList(emails.filter(item => item !== value)))}</li>)}
        </ul>}
        {personPicker(taken, addPerson, 'Add people')}
      </div>}
      {selected === 'public' && state.public_link?.on && state.public_link.url && <div className="space-y-1 text-xs">
        <div className="flex items-center gap-2">
          <span title={state.public_link.url} className="min-w-0 flex-1 truncate rounded bg-muted px-2 py-1 font-mono text-[11px]">{state.public_link.url}</span>
          <button type="button" onClick={() => void copyPublic()} className="shrink-0 rounded-full border border-border px-2.5 py-0.5 hover:bg-muted">{copied ? '✓' : state.public_link.copy_label}</button>
        </div>
        {state.public_link.line && <p className="text-muted-foreground">{state.public_link.line} <button type="button" disabled={busy} onClick={() => void run(() => putShare('public'))} className="text-primary underline disabled:opacity-50">{state.public_link.update_label}</button>{busy && <Loader2 aria-label="Saving" className="ml-1 inline h-3 w-3 animate-spin" />}</p>}
      </div>}
      <p className="text-xs text-muted-foreground">{state.pages_only ? 'They see the page only, not the project or its chats and files. To let people ask it, share an agent as a bot.' : 'They can also run it and ask it.'}</p>
    </section>
    {askingPublic && publicDialog && <ModalPortal>
      <div className="fixed inset-0 z-[10000] flex items-center justify-center bg-overlay/50 p-4" onClick={() => { if (!busy) setAskingPublic(false) }}>
        <div role="dialog" aria-modal="true" aria-label={publicDialog.title} onClick={event => event.stopPropagation()} className="w-full max-w-md space-y-3 rounded-xl border border-border bg-card p-5 text-sm shadow-md">
          <h3 className="text-[15px] font-semibold">{publicDialog.title}</h3>
          <p>{publicDialog.body}</p>
          <p className="rounded-lg bg-amber-500/10 px-3 py-2 text-[13px]">{publicDialog.warning}</p>
          <p className="text-xs text-muted-foreground">{publicDialog.note}</p>
          {error && <p role="alert" className="text-xs text-destructive">{error}</p>}
          <div className="flex justify-end gap-2">
            <Button variant="outline" size="sm" disabled={busy} onClick={() => setAskingPublic(false)}>{publicDialog.cancel}</Button>
            <Button size="sm" disabled={busy} onClick={() => void run(async () => { await putShare('public'); setAskingPublic(false) })}>{busy && <Loader2 aria-label="Saving" className="animate-spin" />}{publicDialog.confirm}</Button>
          </div>
        </div>
      </div>
    </ModalPortal>}
    {confirmation && <section role="region" aria-label="Create an app to share" className="space-y-3 rounded-lg border border-border p-3">
      <h3 className="font-semibold">Create an app for this project?</h3>
      <p className="text-xs text-muted-foreground">People you share with will open its pages, not the project.</p>
      <p className="text-xs">Share with: {confirmation.access === 'people' ? confirmation.emails?.join(', ') : state.choices?.find(choice => choice.access === confirmation.access)?.label}</p>
      <div className="flex flex-wrap gap-2">
        <button type="button" disabled={busy} onClick={() => void run(() => putShare(confirmation.access, confirmation.emails, true))} className="rounded-md bg-primary px-3 py-2 text-xs text-primary-foreground disabled:opacity-50">Create app and share</button>
        <button type="button" disabled={busy} onClick={() => setPendingShare(undefined)} className="rounded-md border border-border px-3 py-2 text-xs hover:bg-muted">Cancel</button>
      </div>
    </section>}
    </>}
    {/* The Share window is only the four choices (owner, 8 Dec); Users and co-owners are on the People page. */}
    {coOwnersOnly && state.has_owners && owners?.users && <section aria-label="Users" className="space-y-3">
      <div><h3 className="font-semibold">Users</h3><p className="text-xs text-muted-foreground">Work in it through chat with your setup. They can't change it.</p></div>
      {owners.users.length > 0 && <ul aria-label="Users" className="space-y-3">
        {owners.users.map(person => <li key={person.id} className="space-y-2">
          <div className="flex min-w-0 items-center gap-2">{avatar(person)}<span className="min-w-0 flex-1 truncate" title={who(person)}>{who(person)}</span>{owners.can_manage && removeButton(person, value => changeUsers('user_remove', value))}</div>
          {owners.can_manage && person.email && <ProjectUserFiles person={person} alwaysLocked={owners.always_locked || []} busy={busy} change={paths => { void run(() => changeUsers('user_files', person.email as string, paths)) }} />}
        </li>)}
      </ul>}
      {!!owners.teams?.length && <ul aria-label="Teams" className="space-y-2">
        {owners.teams.map(team => <li key={team.team_id} className="space-y-1.5"><div className="flex min-w-0 items-center gap-2">
          <span aria-hidden="true" className="flex h-7 w-7 shrink-0 items-center justify-center rounded-full bg-primary/10 text-primary"><Users className="h-3.5 w-3.5" /></span>
          <span className="min-w-0 flex-1"><span className="block truncate">{team.name} <span className="text-xs text-muted-foreground">Team</span></span><span className="block truncate text-xs text-muted-foreground">{team.owner}'s Team · everyone in it · {team.people} {team.people === 1 ? 'person' : 'people'}</span></span>
          {team.can_remove && <button type="button" aria-label={`Remove ${team.name}`} disabled={busy} onClick={() => void run(() => changeUsers('team_remove', team.team_id))} className="rounded p-1 text-muted-foreground hover:bg-muted hover:text-foreground"><X aria-hidden="true" className="h-3.5 w-3.5" /></button>}
        </div>
        <ProjectTeamAgents teamId={team.team_id} projectId={team.project_id} connection={folderConnection(workspacePath)} newAgents={team.new_agents} agents={team.agents || []} busy={busy} run={run} changed={() => setAttempt(n => n + 1)} />
        </li>)}
      </ul>}
      {owners.can_manage && personPicker(taken, value => { void run(() => changeUsers('user_add', value)) }, 'Add a user')}
      {!!owners.team_choices?.length && <select aria-label="Add a Team" value="" disabled={busy} onChange={event => { const id = event.target.value; if (id) void run(() => changeUsers('team_add', id)) }}
        className="h-9 w-full rounded-md border border-dashed border-border bg-background px-2 text-sm text-primary">
        <option value="">+ Add a Team you're in</option>
        {owners.team_choices.map(team => <option key={team.team_id} value={team.team_id}>{team.name} · {team.owner}'s Team · {team.people} {team.people === 1 ? 'person' : 'people'}</option>)}
      </select>}
    </section>}
    {coOwnersOnly && state.has_owners && <section aria-label="Co-owners" className={`space-y-3${owners?.users ? ' border-t border-border pt-4' : ''}`}>
      <div><h3 className="font-semibold">Co-owners</h3><p className="text-xs text-muted-foreground">Can build and change it, like you.</p></div>
      <ul aria-label="Owners" className="space-y-2">
        {owners?.owner && <li className="flex min-w-0 items-center gap-2">{avatar(owners.owner)}<span className="min-w-0 flex-1 truncate" title={who(owners.owner)}>{who(owners.owner)}</span><span className="shrink-0 text-xs text-muted-foreground">Created it</span></li>}
        {(owners?.co_owners || []).map(person => <li key={person.id} className="flex min-w-0 items-center gap-2">{avatar(person)}<span className="min-w-0 flex-1 truncate" title={who(person)}>{who(person)}</span>{owners?.can_manage && removeButton(person, value => changeOwners('owner_remove', value))}</li>)}
      </ul>
      {ownersError && <p role="alert" className="text-xs text-destructive">{ownersError} <button type="button" className="underline" onClick={() => setAttempt(n => n + 1)}>Try again</button></p>}
      {owners?.can_manage && personPicker(taken, addOwner, 'Add a co-owner')}
    </section>}
    {notice && <p role="status" className="text-xs text-muted-foreground">{notice}</p>}
    {error && <p role="alert" className="text-xs text-destructive">{error}</p>}
  </div>
  const content = peopleContent
  if (isPanel) return <div className="w-full max-w-2xl">{content}</div>
  return <>
    <button ref={trigger} type="button" aria-label={label} aria-expanded={open} onClick={() => setOpen(value => !value)} className="inline-flex h-10 shrink-0 items-center gap-1.5 rounded-md border border-border px-2 py-1 text-xs font-medium hover:bg-muted md:h-auto"><ShareIcon aria-hidden="true" className="h-3.5 w-3.5" />{label}</button>
    {open && createPortal(<div ref={node => node?.focus()} tabIndex={-1} role="dialog" aria-label={label} className="fixed right-4 top-4 z-[100] flex max-h-[calc(100dvh-2rem)] w-[min(24rem,calc(100vw-2rem))] flex-col overflow-hidden rounded-xl border border-border bg-background shadow-xl outline-none sm:top-16 sm:max-h-[calc(100dvh-5rem)]"><div className="flex shrink-0 items-center justify-between border-b border-border p-3"><h2 className="text-sm font-semibold">{label}</h2><button type="button" onClick={close} className="rounded px-2 py-1 text-xs hover:bg-muted">Close</button></div><div data-share-dialog-body className="min-h-0 overflow-y-auto overscroll-contain p-4">{content}</div></div>, document.body)}
  </>
}

/** One User's locked files (a project on the server; the main owner only): always the instructions, skills and
 * settings, plus the files or folders added here. */
function ProjectUserFiles({ person, alwaysLocked, busy, change }: {
  person: ProjectUser; alwaysLocked: string[]; busy: boolean; change: (lockedPaths: string[]) => void
}) {
  const [path, setPath] = useState('')
  const extra = person.locked_paths || []
  const name = person.username || person.email || 'This user'
  return <details className="ml-9 text-xs">
    <summary className="cursor-pointer text-muted-foreground">Locked files{extra.length ? ` · ${extra.length} more` : ''}</summary>
    <div className="mt-1.5 space-y-1.5 rounded-md border border-border p-2">
      <p className="text-muted-foreground">Always: {alwaysLocked.join(', ')}</p>
      {extra.length > 0 && <ul aria-label={`More locked files for ${name}`} className="flex flex-wrap gap-1.5">
        {extra.map(item => <li key={item} className="inline-flex items-center gap-1 rounded bg-muted px-1.5 py-0.5">{item}
          <button type="button" aria-label={`Unlock ${item}`} disabled={busy} onClick={() => change(extra.filter(other => other !== item))} className="text-muted-foreground hover:text-foreground"><X aria-hidden="true" className="h-3 w-3" /></button></li>)}
      </ul>}
      <form className="flex gap-2" onSubmit={event => { event.preventDefault(); const value = path.trim(); if (!value) return; change([...extra, value]); setPath('') }}>
        <input aria-label={`Lock another file or folder for ${name}`} placeholder="briefs/ or docs/plan.md" value={path} disabled={busy} onChange={event => setPath(event.target.value)} className="h-8 min-w-0 flex-1 rounded-md border border-border bg-background px-2" />
        <button type="submit" disabled={busy || !path.trim()} className="h-8 rounded-md border border-border px-2.5 hover:bg-muted disabled:opacity-50">Lock</button>
      </form>
    </div>
  </details>
}
