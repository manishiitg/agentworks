import { openTerminalConversation, useShownTerminalConversation } from './terminalConversationSelection'
import { SharedChatComposer } from './TeamAgentAsk'
import { NativeMessages } from './TerminalConversation'
import { agentApi } from '../../services/api'
import { useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Cloud, Users, X } from 'lucide-react'
import { linkedAgentProjects, teamRequest, type TeamTarget } from './teamApi'
import { isLocalDeployment } from '../productSurfaceConfig'

type Review = { title: string; people: string[]; project_apps: string[]; schedules: string[]; review_key: string }
type Line = { line: number; role: string; text: string }
type Selection = { tab: string; title: string; review?: boolean }
type ReportRows = (connection: string | undefined, project: string, tabs: string[]) => void
type Props = { reportRows?: ReportRows; project: string; connection?: string; source?: string; label?: string; parentProject?: string }

function errorText(error: unknown) {
  return error instanceof Error ? error.message : 'Could not open this agent. Try again.'
}

/** Use the linked server project, never the local Team ID, for list, read and send. */
export function LinkedProjectAgents({ project, reportRows }: {project: string; reportRows?: ReportRows}) {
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
    <ProjectAgents reportRows={reportRows} key={connection + ':' + online.project_id} project={online.project_id} connection={connection} label={online.name} parentProject={project} />
  )}</>
}

export function ProjectAgents({ project, connection, source, label, reportRows, parentProject = project }: Props) {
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
  useEffect(() => {
    if (!reportRows || source || local) return
    reportRows(connection, project, Object.keys(agents))
    return () => reportRows(connection, project, [])
  }, [reportRows, source, local, connection, project, agents])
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
  // Keep uploads scoped to the signed-in sender. Reuse successful uploads on retry.
  const uploads = useRef(new WeakMap<File, string>())
  async function sendProject(text: string, files: File[]) {
    const paths: string[] = []
    for (const file of files) {
      const saved = uploads.current.get(file) || (await agentApi.uploadCrewChatFile(file, project, connection)).filepath
      if (!saved) throw new Error('The file did not arrive. Attach it again.')
      uploads.current.set(file, saved)
      paths.push(saved)
    }
    const message = paths.length ? [text, '📁 Files in context: ' + paths.join(', ')].filter(Boolean).join('\n\n') : text
    await teamRequest(target, path, 'POST', {message})
    setError('')
    setRetry(n => n + 1)
  }
  async function promote() {
    if (pending || !review) return
    setPending(true); setError('')
    try {
      await teamRequest(target,path,'POST',{review_key:review.review_key})
      window.dispatchEvent(new Event('project-agents-changed'))
      onShared?.(selection.tab, review.title)
    } catch(e) { setError(errorText(e)); setReview(undefined) }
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
      {reviewing ? <form onSubmit={e=>{e.preventDefault();void promote()}} className="flex items-center justify-end gap-2">
        <button type="button" onClick={close}>Cancel</button>
        <button className="rounded-lg bg-primary px-3 py-2 font-medium text-primary-foreground disabled:opacity-50" disabled={pending || !review}>Make project agent</button>
      </form> : <SharedChatComposer tabId={selection.tab} target={target} agentId={selection.tab} name={title}
        person="Project owners" place="online" working={false} joined sendProject={sendProject}
        actions={<span className="text-xs text-muted-foreground">Shared with project</span>} onPairEnded={setError} />}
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
