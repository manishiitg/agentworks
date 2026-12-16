import { useEffect, useRef, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { ArrowUpRight, ChevronRight, Clock, FolderGit2, MessagesSquare, Plug, X } from 'lucide-react'
import type { AgentProfileSideChat } from '../../services/api-types'
import { workspaceGitApi, type GitRepo } from '../../services/workspaceGit'
import { openTeammateAgent } from './openTeammateAgent'
import { teamFailure, teamRequest, type TeamTarget, type TeamTabView } from './teamApi'
import { isDirectOnlineProjectChatKey, isOnlineProjectBuilderRead } from './teamRoster'
import type { WorkSession } from './workSessions'

type Welcome = {
  enabled: boolean
  owner: string
  author: string
  github: string | null
  schedules: { name: string; made_by?: string; runs_as: string; next?: string }[] | null
}
type Props = {
  project: WorkSession
  name: string
  view: TeamTabView
  target: TeamTarget
  storageKey: string
  listed: AgentProfileSideChat[]
  loaded: boolean
  onPersonalChat?: (chat?: AgentProfileSideChat) => void
}

function Section({ icon: Icon, label, summary, children }: {
  icon: typeof Clock; label: string; summary: string; children: ReactNode
}) {
  return <details className="group">
    <summary className="flex cursor-pointer list-none items-center gap-3 px-4 py-3 hover:bg-muted [&::-webkit-details-marker]:hidden">
      <Icon aria-hidden className="h-4 w-4 shrink-0 text-muted-foreground" />
      <span className="min-w-0 flex-1"><strong className="block font-medium">{label}</strong>
        <span className="block text-xs text-muted-foreground">{summary}</span></span>
      <ChevronRight aria-hidden className="h-4 w-4 shrink-0 group-open:rotate-90" />
    </summary>
    <div className="space-y-2 px-4 pb-3 text-xs leading-relaxed sm:pl-11">{children}</div>
  </details>
}

export function WelcomeDialog({ children, dismiss, titleId = 'co-owner-title' }: { children: ReactNode; dismiss: () => void; titleId?: string }) {
  const ref = useRef<HTMLDialogElement>(null)
  useEffect(() => {
    const dialog = ref.current!
    dialog.showModal()
    return () => dialog.close()
  }, [])
  return createPortal(<dialog ref={ref} aria-labelledby={titleId} onCancel={dismiss}
    className="fixed inset-0 m-auto max-h-[90dvh] w-[min(32rem,94vw)] overflow-y-auto rounded-2xl border border-border bg-background p-0 text-left text-sm text-foreground shadow-2xl backdrop:bg-black/40">
    <div className="space-y-4 p-5 [overflow-wrap:anywhere] sm:p-6">{children}</div>
  </dialog>, document.body)
}

// Remounted by account + connection + project. A dismissal is a local display
// preference, never evidence that this person still has project access.
export function CoOwnerWelcome({ project, name, view, target, storageKey, listed, loaded, onPersonalChat }: Props) {
  const [open, setOpen] = useState(() => {
    try { return localStorage.getItem(storageKey) !== 'seen' } catch { return true }
  })
  const [retry, setRetry] = useState(0)
  const [info, setInfo] = useState<Welcome>()
  const [failed, setFailed] = useState(false)
  const [repos, setRepos] = useState<GitRepo[] | null>()
  const { project: id, connection } = target
  const workspace = project.workspacePath
  const needsRead = open || !info?.enabled
  useEffect(() => {
    let current = true
    // Only the initial check on a returning visit needs the flag. Do not poll
    // the schedule list or read Git status while the welcome is closed.
    if (!needsRead) return
    setFailed(false)
    setRepos(undefined)
    void teamRequest<Welcome>({ project: id, connection }, '/co-owner-welcome' + (open ? '' : '?compact=1')).then(data => {
      if (!current) return
      setInfo(data)
      if (!open || !data.enabled) return
      if (!workspace) { setRepos(null); return }
      void workspaceGitApi.status(workspace).then(rows => { if (current) setRepos(rows) }, () => { if (current) setRepos(null) })
    }, error => {
      if (!current) return
      setInfo(undefined)
      const status = teamFailure(error).status
      setFailed(status !== 403 && status !== 404 && status !== 401)
    })
    return () => { current = false }
  }, [open, retry, id, connection, workspace, needsRead])

  const dismiss = () => {
    try { localStorage.setItem(storageKey, 'seen') } catch { /* in-memory dismissal still works */ }
    setOpen(false)
  }
  if (!info?.enabled && !failed) return null
  const owner = view.team.owner_id
  const canType = (key: string) => view.agents?.some(a => a.owner_id === owner && (a.watch_key === key || a.key === key) && a.can_pair_write)
  const chats = listed.filter(chat => chat.tab_owner_id === owner && !chat.machine_name &&
    isOnlineProjectBuilderRead({ view, projectId: id, key: chat.conversation_key, ownerId: owner,
      chatLocation: chat.chat_location, onlineProject: chat.online_project }))
  const own = listed.filter(chat => chat.can_write && !chat.worker && !chat.online_project && !chat.machine_name && isDirectOnlineProjectChatKey(id, chat.conversation_key))
  const personal = own.find(chat => chat.is_default_agent) || own[0]
  const tools = (project.selectedServers || []).filter(tool => tool && tool !== 'NO_SERVERS')
  return <>
    <button type="button" className="shrink-0 rounded-full border border-border px-2 py-1 text-xs hover:bg-muted"
      onClick={() => { setInfo(undefined); setOpen(true); setRetry(n => n + 1) }}>Co-owner</button>
    {open && <CoOwnerWelcomeDialog name={name} info={info} failed={failed} retry={() => setRetry(n => n + 1)}
      repos={repos} tools={tools} loaded={loaded} chats={chats} canType={canType}
      dismiss={dismiss} hasPersonal={!!personal}
      openPersonal={onPersonalChat ? () => { dismiss(); onPersonalChat(personal) } : undefined}
      openChat={key => { dismiss(); openTeammateAgent(id, key, owner) }} />}
  </>
}

// Receives only the rows already available to the viewer. No reads or effects on project state.
export function CoOwnerWelcomeDialog({ name, info, failed, retry, repos, tools, loaded, chats, canType,
  dismiss, hasPersonal, openPersonal, openChat, children }: {
  name: string; info?: Welcome; failed?: boolean; retry?: () => void
  repos?: Pick<GitRepo, 'root' | 'branch' | 'files' | 'github_repo' | 'truncated'>[] | null
  tools: string[]; loaded: boolean; chats: Pick<AgentProfileSideChat, 'conversation_key' | 'name'>[]
  canType: (key: string) => boolean; dismiss: () => void; hasPersonal?: boolean
  openPersonal?: () => void; openChat: (key: string) => void; children?: ReactNode
}) {
  const writable = chats.filter(chat => canType(chat.conversation_key)).length
  const accessLine = !loaded ? 'Loading chats…' : !chats.length ? 'No chats to show yet'
    : [chats.length > writable && (chats.length - writable) + ' you can read', writable > 0 && writable + ' you can type in'].filter(Boolean).join(' · ')
  const changed = repos?.reduce((n, repo) => n + (repo.files?.length || 0), 0) || 0
  const git = repos === undefined ? 'Checking for changes…' : repos === null ? 'Couldn’t check Git' : !repos.length ? 'Shared folder · No Git repository found'
    : (repos.length === 1 ? repos[0].branch || 'No branch selected' : repos.length + ' repositories') + (changed ? ' · Uncommitted changes' : ' · No pending changes reported')
  const schedules = info?.schedules
  const next = schedules?.filter(s => s.next).sort((a, b) => Date.parse(a.next!) - Date.parse(b.next!))[0]
  const scheduleLine = schedules == null ? 'Couldn’t check schedules' : schedules.length ? schedules.length + ' active' : 'No active schedules'
  return <WelcomeDialog dismiss={dismiss}>
      {children}
      <div className="flex items-start gap-3">
        {info?.owner && <span aria-hidden className="grid h-10 w-10 shrink-0 place-items-center rounded-full bg-primary/10 font-semibold text-primary">{info.owner[0].toUpperCase()}</span>}
        <div className="min-w-0 flex-1">
          {info?.owner && <p className="mb-1 text-xs text-muted-foreground">{info.owner} · Project owner</p>}
          <h2 id="co-owner-title" className="text-xl font-semibold leading-tight">You’re a co-owner of {name}</h2>
        </div>
        <button type="button" onClick={dismiss} aria-label="Close welcome" className="rounded p-1 hover:bg-muted"><X className="h-4 w-4" /></button>
      </div>
      {failed ? <p role="alert">Couldn’t load the project details. <button type="button" className="text-primary underline" onClick={retry}>Try again</button></p> : info && <>
        <p>You can pick up {info.owner}’s work and manage this project. <strong>You both edit the same files.</strong> Only {info.owner} can delete the project.</p>
        <div>
          <h3 className="mb-2 font-semibold">What’s already set up</h3>
          <div className="divide-y divide-border overflow-hidden rounded-xl border border-border">
            <Section icon={MessagesSquare} label={info.owner + '’s agents'} summary={accessLine}>
              <p>An agent is an AI helper. You can read its work here. You can type in someone else’s chat only when they let you.</p>
              {loaded && chats.map(chat => {
                return <button type="button" key={chat.conversation_key} className="flex w-full items-center gap-2 rounded-lg border border-border p-2 text-left hover:bg-muted"
                  onClick={() => openChat(chat.conversation_key)}>
                  <span className="min-w-0 flex-1 font-medium">{chat.name}<span className="block font-normal text-muted-foreground">{canType(chat.conversation_key) ? 'You can type here · Others can see your messages' : 'You can read this chat'}</span></span>
                  <ArrowUpRight aria-hidden className="h-4 w-4 shrink-0" />
                </button>
              })}
            </Section>
            <Section icon={FolderGit2} label="Files & Git" summary={git}>
              <p>Check with {info.owner} before changing files they’re working on.</p>
              {repos?.map(repo => <p key={repo.root}>{repo.github_repo || repo.root || 'Project'} · {repo.branch || 'No branch'} · {repo.files?.length || 0}{repo.truncated ? '+' : ''} changed files</p>)}
              <p>When you save a Git commit in the app, the author is {info.author}. {info.github === null ? 'Couldn’t check the project’s GitHub account.' : info.github ? 'The project pushes to GitHub as @' + info.github + '.' : 'No project GitHub account selected.'}</p>
            </Section>
            <Section icon={Plug} label="Connected tools" summary={tools.length ? tools.length + ' selected for this project' : 'No extra tools selected'}>
              {tools.map(tool => <p key={tool}>{/^[\w .-]+$/.test(tool) ? tool : 'Custom tool'}</p>)}
              <p>Tools let an agent work with other apps. A tool listed here may still need your own sign-in.</p>
            </Section>
            <Section icon={Clock} label="Schedules" summary={scheduleLine + (next?.next ? ' · Next: ' + new Date(next.next).toLocaleString() + ' · Runs as ' + (next.runs_as || 'unknown') : '')}>
              <p>These tasks run automatically. Opening the project doesn’t copy them or change whose account runs them.</p>
              {schedules?.map((s, i) => <p key={i}><strong>{s.name}</strong>{s.made_by && ' · Created by ' + s.made_by}<br />Runs as {s.runs_as || 'unknown'} · {s.next ? 'Next: ' + new Date(s.next).toLocaleString() : 'Next run not set'}</p>)}
            </Section>
          </div>
        </div>
        {loaded && openPersonal && <p className="text-xs leading-relaxed">
          <button type="button" className="font-medium text-primary hover:underline" onClick={openPersonal}>{hasPersonal ? 'Resume my chat' : 'Start my own chat'}</button>
          {' '}to work with your own AI helper without typing in someone else’s chat. Nothing is sent until you send it.
        </p>}
        {!!changed && <p className="text-xs font-medium">Some file changes haven’t been committed yet. Review them before editing the same files.</p>}
      </>}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <p className="min-w-36 flex-1 text-xs text-muted-foreground">Reopen this from <strong>Co-owner</strong> in the project header.</p>
        <button type="button" className="rounded-lg bg-primary px-4 py-2 font-medium text-primary-foreground" onClick={dismiss}>Open project</button>
      </div>
  </WelcomeDialog>
}
