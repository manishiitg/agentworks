import type { DesktopProject } from '../../services/desktopConnections'
import { useEffect, useMemo, useRef, useState } from 'react'
import { ChevronDown, Folder, FolderPlus, Loader2 } from 'lucide-react'
import api, { agentApi } from '../../services/api'
import { TID } from '../../testids'
import { RemoteFolderPickerModal } from './RemoteFolderPickerModal'

/** Where a project lives on this Mac: not chosen yet (null), a new folder AgentWorks makes ('new'), or an existing folder's absolute path. */
export type FolderChoiceValue = 'new' | string | null

export const folderName = (path: string) => path.replace(/\/+$/, '').split('/').pop() || path

/** A folder with the home folder written ~, for a short label. */
export const homeFolder = (path: string) => path.replace(/^\/(?:(?:home|Users)\/[^/]+|root)(?=\/|$)/, '~')

/**
 * Choosing where a project lives is required (owner, 7 Dec): nothing is picked for the person. Two choices, worded the same
 * wherever a project is made (New project, accepting a Team invite): "Choose a folder…" for work already on this Mac, or
 * "New folder" with where AgentWorks will make it. This Mac's recent chat folders are one-click picks.
 */
type ProjectLocation = Pick<DesktopProject, 'location' | 'mac'>
export type FolderProject = ProjectLocation & { id: string; name: string; place: string; connection?: string; folder?: string; detail?: string
  /** A project on this Mac: its linked copies on online servers or machines, the only other places it runs. */
  copies?: (ProjectLocation & { connection: string; id: string })[]
  /** A linked copy picked in Runs on: the project on this Mac it belongs to. */
  home?: FolderProject }

// Different folders can have identical names on one machine. Keep each target
// selectable, including inventory rows that have no folder metadata.
function distinguishProjects(projects: FolderProject[]) {
  const groups = new Map<string, FolderProject[]>()
  for (const project of projects) {
    const key = JSON.stringify([project.name, project.place])
    const group = groups.get(key)
    if (group) group.push(project)
    else groups.set(key, [project])
  }
  return [...groups.values()].flatMap(group => group.length === 1 ? group : group.map((row, index) => ({
    ...row, detail: row.folder && group.filter(other => other.folder === row.folder).length === 1 ? homeFolder(row.folder) : `Project ${index + 1} of ${group.length}`,
  })))
}

export function FolderChoice({ projects, projectsOnly = false, selectedProject, onProject, managed = false, value, onChange, newFolderLine = 'named from your first message', disabled = false, connection, machineName, newFolderName, inline = false }: {
  projects?: FolderProject[]
  /** When true, only lists searchable existing projects (no New folder / Choose a folder items). */
  projectsOnly?: boolean
  selectedProject?: FolderProject
  onProject?: (project: FolderProject) => void
  managed?: boolean
  value: FolderChoiceValue
  /** Called with 'new' or an absolute folder path. */
  onChange: (value: 'new' | string) => void
  /** How the new folder is named, after its place: "In AgentWorks › Crew, <line>". */
  newFolderLine?: string
  disabled?: boolean
  /** When set (an SSH machine), browse folders and load recent chats on that machine. */
  connection?: string
  machineName?: string
  /** The name a new folder gets, when it is known: the menu shows where it goes. */
  newFolderName?: string
  /** In a dialog: the full-width button opens its menu below it, in the flow, so the dialog can't cut it off. */
  inline?: boolean
}) {
  const [search, setSearch] = useState('')
  const [open, setOpen] = useState(false)
  const [remoteBrowseOpen, setRemoteBrowseOpen] = useState(false)
  const [parent, setParent] = useState('')
  const [newFolder, setNewFolder] = useState('')
  const [recent, setRecent] = useState<string[] | null>(null)
  const [typing, setTyping] = useState(false)
  const [typed, setTyped] = useState('')
  const list = useRef<HTMLDivElement>(null)
  const box = useRef<HTMLDivElement>(null)
  // Reset cached recent folders when switching between This Mac and an SSH machine.
  useEffect(() => {
    setRecent(null)
    setParent('')
    setNewFolder('')
    setTyping(false)
  }, [connection])
  // The folder AgentWorks makes new projects in, as the server says.
  useEffect(() => {
    if (managed || projectsOnly) return
    let active = true
    void agentApi.getProjectCreationLocation('work', newFolderName ?? '', connection).then(data => {
      if (!active) return
      if (data.folder) setParent(data.folder.replace(/\/[^/]*$/, ''))
      setNewFolder(newFolderName ? data.new_folder || '' : '')
    }).catch(() => {})
    return () => { active = false }
  }, [connection, newFolderName, managed])
  // Name the place by the folder that holds AgentWorks' projects, not its internal Crew/ subfolder (owner, 28 Nov).
  const place = parent.split('/').filter(Boolean).slice(-3, -1).join(' › ')
  useEffect(() => {
    if (!open) return
    const close = (event: MouseEvent) => { if (!box.current?.contains(event.target as Node)) setOpen(false) }
    const escape = (event: KeyboardEvent) => { if (event.key === 'Escape') setOpen(false) }
    document.addEventListener('mousedown', close)
    document.addEventListener('keydown', escape)
    return () => { document.removeEventListener('mousedown', close); document.removeEventListener('keydown', escape) }
  }, [open])
  // Recent folders are the folders of this computer's (or SSH machine's) recent Claude and Codex chats.
  useEffect(() => {
    if (managed || projectsOnly || !open || recent !== null) return
    const abort = new AbortController()
    void api.get('/api/agent-profiles/work/local-project', { params: { all_folders: true, sessions: true }, connection, signal: abort.signal })
      .then(({ data }) => { if (!abort.signal.aborted) setRecent([...new Set<string>((data.sessions || []).map((chat: { folder?: string }) => chat.folder).filter(Boolean))].slice(0, 6)) })
      .catch(() => { if (!abort.signal.aborted) setRecent([]) })
    return () => abort.abort()
  }, [open, recent, connection, managed])
  const choose = (next: 'new' | string) => { onChange(next); setOpen(false); setTyping(false); setRemoteBrowseOpen(false) }
  const browse = async () => {
    if (connection) {
      setOpen(false)
      setRemoteBrowseOpen(true)
      return
    }
    const pick = window.electronAPI?.pickWorkflowFolder
    if (!pick) { setTyping(true); return }
    try { const picked = await pick(); if (picked) choose(picked) } catch { setTyping(true) }
  }
  const newLine = newFolder ? homeFolder(newFolder) : place ? `In ${place}, ${newFolderLine}` : `AgentWorks makes it, ${newFolderLine}`
  const item = 'flex w-full items-center gap-2.5 rounded-lg px-3 py-2 text-left text-sm text-foreground hover:bg-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'
  const sub = 'block text-xs text-muted-foreground'
  const choices = useMemo(() => open && projects ? distinguishProjects(projects) : undefined, [open, projects])
  const query = search.trim().toLowerCase()
  const matches = (value: string) => value.toLowerCase().includes(query)
  const results = choices?.filter(row => matches([row.name, row.place, row.detail].join(' ')))
  const folders = open && projects ? recent?.filter(path => matches(homeFolder(path)) && !projects.some(row => row.connection === connection && row.folder === path)) : recent
  const recentRows = open && <>
      {!projects && !managed && recent?.length === 0 && <p className="px-3 py-2 text-xs text-muted-foreground">No recent folders</p>}
      {!managed && Boolean(folders?.length) && <>
        <p className="px-3 py-1 text-xs text-muted-foreground">Recent folders</p>
        {folders?.map(path => <button key={path} type="button" role="menuitem" className={item} onClick={() => choose(path)} title={path}><span className="min-w-0 flex-1"><span className="block truncate">{folderName(path)}</span><span className={`${sub} truncate`}>{homeFolder(path)}</span></span></button>)}
      </>}
      {!managed && recent === null && <p className="px-3 py-2 text-xs text-muted-foreground"><Loader2 className="mr-1.5 inline h-3 w-3 animate-spin" />Looking…</p>}
  </>
  const selectedLabel = selectedProject && [selectedProject.name, selectedProject.detail].filter(Boolean).join(' · ')
  const needed = value === null
  return <div ref={box} className={inline ? 'relative w-full' : 'relative inline-flex max-w-full'}>
    <button type="button" disabled={disabled} aria-expanded={open} onClick={() => { setSearch(''); setOpen(!open) }} data-testid={TID.NEW_PROJECT_FOLDER}
      title={selectedLabel || (projectsOnly ? 'Choose a project' : value === 'new' ? (parent ? `A new folder in ${parent}` : 'A new folder for this project') : value || 'Choose where this project lives')}
      className={`${inline ? 'flex w-full text-left' : 'inline-flex max-w-full'} items-center gap-1.5 rounded-md px-2 py-1 text-sm focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-50 ${needed ? 'text-foreground ring-1 ring-primary/60 hover:bg-primary/10' : projectsOnly ? 'bg-card font-medium text-foreground ring-1 ring-border hover:bg-muted' : `text-muted-foreground hover:bg-muted hover:text-foreground ${inline ? 'ring-1 ring-border' : ''}`}`}>
      {!selectedProject && !projectsOnly && value === 'new' ? <FolderPlus className="h-3.5 w-3.5" /> : <Folder className="h-3.5 w-3.5" />}
      <span className='min-w-0 flex-1 truncate'>{selectedLabel || (projectsOnly ? 'Choose a project' : value === 'new' ? (inline && newFolder ? `New folder · ${homeFolder(newFolder)}` : 'New folder') : value ? (inline ? homeFolder(value) : folderName(value)) : 'Choose a folder')}</span><ChevronDown className="h-3 w-3" />
    </button>
    {open && <div ref={list} role="menu" className={inline ? 'mt-1.5 max-h-60 w-full overflow-y-auto rounded-lg border border-border bg-popover p-1 text-popover-foreground' : 'absolute bottom-full left-0 z-30 mb-1.5 max-h-[min(48vh,26rem)] scroll-pt-14 scroll-pb-24 overflow-y-auto w-[min(24rem,80vw)] rounded-xl border border-border bg-popover p-1.5 text-popover-foreground shadow-xl'}>
      {projects && <div className="sticky -top-1.5 z-10 bg-popover pb-1.5 pt-1.5">
        <input type="search" autoFocus aria-label={projectsOnly ? 'Search projects' : 'Search projects and folders'} placeholder={projectsOnly ? 'Search projects' : 'Search projects and folders'} value={search}
          onChange={event => { setSearch(event.target.value); if (list.current) list.current.scrollTop = 0 }}
          className="w-full rounded-lg border border-border bg-background px-3 py-2 text-sm outline-none focus:border-primary" />
      </div>}
      {results && results.length > 0 && <>
        <p className="px-3 py-1 text-xs text-muted-foreground">Projects · {results.length}</p>
        {results.map(project => <button type="button" role="menuitem" key={JSON.stringify([project.connection, project.id])}
          className={item} onClick={() => { setOpen(false); setTyping(false); onProject?.(project) }}>
          <Folder className="h-4 w-4 shrink-0" />
          <span className="min-w-0 flex-1"><span className="block truncate" title={project.name}>{project.name}</span>
            {project.detail && <span className={`${sub} break-all`}>{project.detail}</span>}</span>
          <span className="max-w-[35%] truncate text-xs text-muted-foreground" title={project.place}>{project.place}</span>
        </button>)}
      </>}
      {projects && !results?.length && <p className="px-3 py-2 text-xs text-muted-foreground">{query ? 'No matching projects' : 'No available projects'}</p>}
      {!projectsOnly && projects && recentRows}
      {!projectsOnly && <div className={projects ? 'sticky -bottom-1.5 border-t border-border bg-popover py-1' : ''}>
      <button type="button" role="menuitem" className={item} onClick={() => choose('new')} title={parent || undefined}><FolderPlus className="h-4 w-4 shrink-0 text-muted-foreground" /><span className="min-w-0 flex-1">New folder{!projects && <span className={`${sub} truncate`}>{managed ? 'Named from your first message' : newLine}</span>}</span></button>
      {!managed && <>
      {typing ? <form className="flex gap-1.5 p-1" onSubmit={event => { event.preventDefault(); if (typed.trim()) choose(typed.trim()) }}>
        <input autoFocus value={typed} onChange={event => setTyped(event.target.value)} aria-label="Folder path" placeholder="Paste a folder path" className="min-w-0 flex-1 rounded-md border border-border bg-background px-2 py-1.5 text-sm outline-none focus:ring-2 focus:ring-ring" />
        <button type="submit" className="rounded-md bg-primary px-2.5 text-sm text-primary-foreground">Use</button>
      </form> : <button type="button" role="menuitem" className={item} onClick={() => void browse()}><Folder className="h-4 w-4 shrink-0 text-muted-foreground" /><span className="min-w-0 flex-1">Choose a folder…{!projects && <span className={sub}>Work or code you already have</span>}</span></button>}
      </>}
      </div>}
      {!projectsOnly && !projects && recentRows}
    </div>}
    {remoteBrowseOpen && connection && (
      <RemoteFolderPickerModal
        connectionId={connection}
        machineName={machineName || 'SSH machine'}
        initialPath={value && value !== 'new' ? value : '~'}
        onSelect={picked => choose(picked)}
        onClose={() => setRemoteBrowseOpen(false)}
      />
    )}
  </div>
}
