import { openTerminalConversation, useShownTerminalConversation } from './terminalConversationSelection'
import { NativeMessages } from './TerminalConversation'
import { agentApi } from '../../services/api'
import { useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Cloud, Paperclip, Send, Users, X } from 'lucide-react'
import { linkedAgentProjects, teamRequest, type TeamTarget } from './teamApi'
import { isLocalDeployment } from '../productSurfaceConfig'

type Review = { title: string; people: string[]; project_apps: string[]; schedules: string[]; review_key: string }
type Line = { line: number; role: string; text: string }
type Selection = { tab: string; title: string; review?: boolean }
type Props = { project: string; connection?: string; source?: string; label?: string; parentProject?: string }

function errorText(error: unknown) {
  return error instanceof Error ? error.message : 'Could not open this agent. Try again.'
}

/** Use the linked server project, never the local Team ID, for list, read and send. */
export function LinkedProjectAgents({ project }: {project: string}) {
  const [targets, setTargets] = useState<Awaited<ReturnType<typeof linkedAgentProjects>>>([])
  useEffect(() => {
    let generation = 0
    const refresh = async () => {
      const current = ++generation
      const next = await linkedAgentProjects(project, 'local').catch(() => [])
      if (current !== generation) return
      setTargets(next)
    }
    void refresh()
    window.addEventListener('focus', refresh)
    window.addEventListener('project-agents-changed', refresh)
    return () => {
      generation++
      window.removeEventListener('focus', refresh)
      window.removeEventListener('project-agents-changed', refresh)
    }
  }, [project])
  return <>{targets.map(({online, connection}) =>
    <ProjectAgents key={connection + ':' + online.project_id} project={online.project_id} connection={connection} label={online.name} parentProject={project} />
  )}</>
}

export function ProjectAgents({ project, connection, source, label, parentProject = project }: Props) {
  const [agents, setAgents] = useState<Record<string, string>>({})
  const [manage, setManage] = useState(false)
  const [open, setOpen] = useState<Selection>()
  const shown = useShownTerminalConversation(parentProject)
  const show = (tab:string, title:string) => {
    setOpen(undefined)
    openTerminalConversation(parentProject, {project,connection}, {id:tab,name:title}, false, 'project')
  }
  const local = !connection && isLocalDeployment()
  useEffect(() => {
    if (local) return
    let live = true
    let priorCount = -1
    const refresh = () => {
      teamRequest<{ agents: Record<string, string>; manage: boolean }>({ project, connection }, '/project-agents')
        .then(data => {
          if (!live) return
          setAgents(data.agents)
          setManage(data.manage)
          const count = Object.keys(data.agents).length
          if (label && count !== priorCount) console.info('[PROJECT_AGENT] event=linked_list', {project, count})
          priorCount = count
        })
        .catch(() => {
          if (!live) return
          if (label && priorCount !== -2) console.info('[PROJECT_AGENT] event=linked_list', {project, reason: 'unavailable'})
          priorCount = -2
          setAgents({})
          setManage(false)
        })
    }
    refresh()
    window.addEventListener('project-agents-changed', refresh)
    window.addEventListener('focus', refresh)
    return () => {
      live = false
      window.removeEventListener('project-agents-changed', refresh)
      window.removeEventListener('focus', refresh)
    }
  }, [project, connection, local, label])
  if (local || (source ? !manage && !agents[source] : !Object.keys(agents).length)) return null
  return <>
    {source ? <button className="flex items-center gap-1 rounded-md px-2 py-1 text-xs hover:bg-muted" onClick={() => agents[source] ? show(source, agents[source]) : setOpen({ tab: source, title: '', review: true })}>
      <Users size={14} />{agents[source] ? 'Project agent' : 'Share'}
    </button> : <section className="px-3 py-1 text-sm">
      <div className="flex items-center gap-2 py-1 text-xs text-muted-foreground"><Users size={14} />Project agents{label && <span className="truncate" title={label}>· {label}</span>}</div>
      {Object.entries(agents).map(([tab,title]) => <button key={tab} aria-current={shown?.kind === 'project' && shown.target.project === project && shown.target.connection === connection && shown.agent.id === tab ? 'true' : undefined} onClick={() => show(tab,title)} className="aria-current:bg-muted flex w-full items-center gap-2 rounded-md px-2 py-1.5 hover:bg-muted">
        <span className="truncate">{title}</span><Cloud size={14} className="text-primary" />
      </button>)}
    </section>}
    {open && createPortal(<ProjectAgentChat onShared={show} target={{project,connection}} selection={open} close={() => setOpen(undefined)} />, document.body)}
  </>
}

export function ProjectAgentChat({target,selection,close,onShared}: {target: TeamTarget; selection: Selection; close: () => void; onShared?: (tab:string,title:string)=>void}) {
  const {project,connection} = target
  const reviewing = !!selection.review
  const [review,setReview] = useState<Review>()
  const [lines,setLines] = useState<Line[]>([])
  const [error,setError] = useState('')
  const [pending,setPending] = useState(false)
  const [draft,setDraft] = useState('')
  const [retry,setRetry] = useState(0)
  const tail = useRef<HTMLDivElement>(null)
  const tab = encodeURIComponent(selection.tab)
  const path = (reviewing ? '/project-agent/review' : '/project-agents') + '?tab=' + tab
  useEffect(() => {
    const controller = new AbortController()
    const signal = controller.signal
    let timer: number | undefined
    const load = async () => {
      try {
        if (reviewing) setReview(await teamRequest<Review>({project,connection},path,'GET',undefined,false,signal))
        else {
          const data = await teamRequest<{lines:Line[]}>({project,connection},path,'GET',undefined,false,signal)
          if (!signal.aborted) setLines(data.lines)
        }
      } catch (e) {
        if (!signal.aborted) { setLines([]); setReview(undefined); setError(errorText(e)) }
        return
      }
      if (!reviewing && !signal.aborted) timer = window.setTimeout(load, 4000)
    }
    void load()
    return () => { controller.abort(); window.clearTimeout(timer) }
  }, [project,connection,path,reviewing,retry])
  useEffect(() => { tail.current?.scrollIntoView({block:'nearest'}) }, [lines.length])
  const [attachment, setAttachment] = useState<File>()
  const [uploaded, setUploaded] = useState<string>()
  async function submit() {
    if (pending || (reviewing ? !review : !draft.trim() && !attachment)) return
    setPending(true); setError('')
    try {
      // Upload as the signed-in sender, not as the agent's creator. Reuse the file if only delivery failed.
      let message = draft
      if (!reviewing && attachment) {
        const path = uploaded || (await agentApi.uploadCrewChatFile(attachment, project, connection)).filepath
        if (!path) throw new Error('The file did not arrive. Attach it again.')
        setUploaded(path)
        message = [draft, '📁 Files in context: ' + path].filter(Boolean).join('\n\n')
      }
      await teamRequest(target,path,'POST',reviewing ? {review_key:review?.review_key} : {message})
      if (reviewing) {
        window.dispatchEvent(new Event('project-agents-changed'))
        onShared?.(selection.tab, review!.title)
      } else { setAttachment(undefined); setUploaded(undefined); setDraft(''); setRetry(n => n+1) }
    } catch(e) { setError(errorText(e)); if (reviewing) setReview(undefined) }
    finally { setPending(false) }
  }
  const title = review?.title || selection.title
  const body = <>
      {reviewing ? review ? <>
        <p>Everyone with project access can read <strong>all previous messages</strong> in {title}, type in the same chat and use its shared memory. This includes people who join later.</p>
        <details><summary className="cursor-pointer font-medium">People with access · {review.people.length}</summary><p className="mt-2">{review.people.join(', ')}</p></details>
        <div><strong>Project accounts only</strong><p>{review.project_apps.join(', ') || 'No project apps'} · Company AI account. Personal logins aren’t shared.</p></div>
        <div><strong>Schedules</strong><p>{review.schedules.length ? review.schedules.join(', ') + ' · No second copy.' : 'No schedules'}</p></div>
        <p className="text-muted-foreground">Instructions and skills stay with this chat. Project owners and co-owners manage setup.</p>
      </> : !error && <p>Checking project access and setup…</p> : <>
        <div className="min-h-0 flex-1 overflow-y-auto p-4">
          <NativeMessages messages={lines.map(line => ({Role:line.role, Parts:[{Text:line.text}]}))} name={title}/>
          <div ref={tail}/>
        </div>
      </>}
      {error && <div role="alert" className="text-destructive">{error} <button className="underline" onClick={() => {setError('');setRetry(n=>n+1)}}>Refresh</button></div>}
      {attachment && <div className="flex items-center gap-2 text-sm">
        <span className="truncate">{uploaded ? 'Uploaded' : 'Share with everyone in this project'} · {attachment.name}</span>
        <button disabled={pending} aria-label="Remove attachment" onClick={() => { setAttachment(undefined); setUploaded(undefined) }}><X size={16}/></button>
      </div>}
      <form onSubmit={e=>{e.preventDefault();void submit()}} className="flex items-center justify-end gap-2">
        {reviewing ? <button type="button" onClick={close}>Cancel</button> : <>
          <label className="cursor-pointer p-2" title="Attach a file for everyone in this project">
            <Paperclip size={16}/>
            <input type="file" className="sr-only" aria-label="Attach file" disabled={pending}
              onChange={event => { const file = event.target.files?.[0]; event.target.value = ''; if (file) { setAttachment(file); setUploaded(undefined) } }}/>
          </label>
          <textarea rows={draft.includes('\n') ? 5 : 1} className="min-w-0 flex-1 rounded-lg border bg-transparent p-2"
            aria-label="Message project agent" placeholder="Message everyone and the agent" value={draft} disabled={pending}
            onChange={e=>setDraft(e.target.value)} onKeyDown={e=>{
              if (e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing) { e.preventDefault(); void submit() }
            }}/>
        </>}
        <button className="rounded-lg bg-primary px-3 py-2 font-medium text-primary-foreground disabled:opacity-50" disabled={pending || (reviewing ? !review : !draft.trim() && !attachment)} aria-label={reviewing?'Make project agent':'Send'}>{reviewing ? 'Make project agent' : <Send size={16}/>}</button>
      </form>
  </>
  if (!reviewing) return <div className="mx-auto flex h-full min-h-0 w-full max-w-3xl flex-col gap-2 px-4 pb-4 text-sm">
    {body}
  </div>
  return <div className="fixed inset-0 z-[200] flex items-center justify-center bg-overlay/60 p-4" onKeyDown={e => { if (e.key==='Escape') close() }}>
    <section role="dialog" aria-modal="true" aria-label="Project agent" className="flex max-h-[85dvh] w-full max-w-xl flex-col gap-4 overflow-auto rounded-xl border bg-background p-5 text-sm text-foreground shadow-xl">
      <header className="flex items-center justify-between"><h2 className="text-lg font-semibold">{reviewing ? 'Make a project agent?' : title}</h2><button aria-label="Close" onClick={close}><X size={18}/></button></header>
      {body}
    </section>
  </div>
}
