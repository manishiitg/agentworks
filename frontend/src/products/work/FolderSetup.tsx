import { useEffect, useMemo, useState, type ReactNode } from 'react'
import { Check, Loader2, X } from 'lucide-react'
import api from '../../services/api'
import { localChatProgram, type ImportedLocalChat, type LocalChat } from './LocalChatPicker'
import { useConnectedWorkStore } from '../../stores/useConnectedWorkStore'
import { remoteProjectConnection } from '../../utils/remoteSessions'
import { RemoteFolderPickerModal } from './RemoteFolderPickerModal'

/** One thing a folder's Claude Code, Codex or Cursor setup can bring in (server: folder_setup_import.go, #6160). */
export type FolderSetupItem = { id: string; kind: string; name: string; detail?: string; source: string; checked: boolean; note?: string }
export type FolderSetupScan = { items: FolderSetupItem[]; native?: string[]; summary?: string; /** Why no schedules were found, when none were (#7241). */ schedules_note?: string; /** The folder's path on the machine that scanned it. */ folder?: string; /** Server-decided sign-in line when no Claude subscription login can show claude.ai sessions (#8241). */ claude_ai_note?: string; /** Why it could not be read, in the server's words. */ error?: string }
/** One of this Mac's Claude desktop tasks for a project on an SSH machine (#7280): mapped to the project's folder there, or why not. */
export type MacSchedule = { id: string; name: string; detail: string; cron: string; enabled: boolean; mac_folder: string; mapped: boolean; prompt?: string; reason?: string }
export type FolderSetupResult = { id: string; kind: string; name: string; status: 'added' | 'needs_key' | 'failed'; message?: string }

// One row per kind (owner, 12 Dec, #7280): a tick and a one-line summary; the items are under Details.
const ROWS: { id: string; kinds: string[]; title: string }[] = [
  { id: 'setup', kinds: ['rules', 'agent', 'skill', 'command', 'prompt', 'mcp', 'memory', 'scripts'], title: 'Setup' },
  { id: 'schedules', kinds: ['schedule'], title: 'Schedules' },
  { id: 'env', kinds: ['env'], title: 'Secrets from .env' },
]
const plural = (n: number, one: string, many = `${one}s`) => `${n} ${n === 1 ? one : many}`

/** Scans a folder (before the project exists) or a project's own folder. The server decides what is found. */
export function useFolderSetupScan(params: { folder?: string; project_id?: string; from?: string } | null, connection?: string): FolderSetupScan | null {
  const [scan, setScan] = useState<FolderSetupScan | null>(null)
  const key = params ? JSON.stringify(params) : ''
  useEffect(() => {
    setScan(null)
    if (!key) return
    const abort = new AbortController()
    void api.get<FolderSetupScan>('/api/agent-profiles/work/folder-setup', { params: JSON.parse(key), connection, signal: abort.signal })
      .then(({ data }) => { if (!abort.signal.aborted) setScan(data) })
      // A failed read shows the server's reason in the checklist instead of leaving the click with no answer.
      .catch((cause: { response?: { data?: { error?: { message?: string } | string; message?: string } } }) => {
        if (abort.signal.aborted) return
        const data = cause?.response?.data
        const message = (typeof data?.error === 'object' ? data.error.message : undefined) || data?.message || (typeof data?.error === 'string' ? data.error : undefined)
        setScan({ items: [], error: message || 'Could not read this folder. Try again.' })
      })
    return () => abort.abort()
  }, [key, connection])
  return scan
}

/** Brings the chosen items into the project; from: another folder on the project's machine instead of its own (#6205);
 * schedules: the Mac's Claude desktop tasks mapped to a project on an SSH machine (#7280). */
export function importFolderSetup(projectId: string, ids: string[], from?: string, connection?: string, schedules: MacSchedule[] = []): Promise<FolderSetupResult[]> {
  if (!ids.length && !schedules.length) return Promise.resolve([])
  return api.post<{ results: FolderSetupResult[] }>('/api/agent-profiles/work/folder-setup', { project_id: projectId, ids, from, schedules: schedules.map(({ id, name, cron, enabled, prompt }) => ({ id, name, cron, enabled, prompt })) }, { connection }).then(({ data }) => data.results || [])
}

/** This Mac's Claude desktop tasks, mapped onto a project folder on an SSH machine (#7280). Claude desktop runs only on
 * the Mac, so the Mac's own server reads them; the machine then makes the mapped ones its schedules. */
export function useMacSchedules(machineFolder: string | undefined, machineName: string | undefined): MacSchedule[] | null {
  const [list, setList] = useState<MacSchedule[] | null>(null)
  useEffect(() => {
    // A machine whose AgentWorks doesn't say its folder yet gets none rather than a wait that never ends.
    setList(machineFolder ? null : [])
    if (!machineFolder || !machineName) return
    const abort = new AbortController()
    void api.get<{ schedules?: MacSchedule[] }>('/api/agent-profiles/work/folder-setup', { params: { machine_folder: machineFolder, machine: machineName }, connection: 'local', signal: abort.signal })
      .then(({ data }) => { if (!abort.signal.aborted) setList(data.schedules || []) })
      .catch(() => { if (!abort.signal.aborted) setList([]) })
    return () => abort.abort()
  }, [machineFolder, machineName])
  return list
}

const baseName = (path: string) => path.replace(/\/+$/, '').split('/').pop() || path

const serverMessage = (cause: unknown, fallback: string) => {
  const data = (cause as { response?: { data?: { error?: { message?: string } | string; message?: string } } })?.response?.data
  return (typeof data?.error === 'object' ? data.error.message : undefined) || data?.message || (typeof data?.error === 'string' ? data.error : undefined) || fallback
}

/** The folder's Claude Code, Codex and Cursor chats, for the Bring in a folder sheet (#7241). The server lists them. */
export function useFolderChats(params: Record<string, string> | null, connection?: string): { list: LocalChat[] | null; error?: string } {
  const [state, setState] = useState<{ list: LocalChat[] | null; error?: string }>({ list: null })
  const key = params ? JSON.stringify(params) : ''
  useEffect(() => {
    setState({ list: null })
    if (!key) return
    const abort = new AbortController()
    void api.get<{ sessions?: LocalChat[] }>('/api/agent-profiles/work/local-project', { params: { ...JSON.parse(key), sessions: true }, connection, signal: abort.signal })
      .then(({ data }) => { if (!abort.signal.aborted) setState({ list: data.sessions || [] }) })
      .catch(cause => { if (!abort.signal.aborted) setState({ list: [], error: serverMessage(cause, 'Could not read the chats here. Try again.') }) })
    return () => abort.abort()
  }, [key, connection])
  return state
}

/** Copies one chat into the project as an agent; a chat its app can't continue comes in with its recent messages. */
export async function importFolderChat(body: Record<string, unknown>, connection?: string): Promise<ImportedLocalChat> {
  try {
    return (await api.post<ImportedLocalChat>('/api/agent-profiles/work/local-project', body, { connection })).data
  } catch (cause) {
    const code = (cause as { response?: { data?: { error?: { code?: string } | string } } })?.response?.data?.error
    if ((typeof code === 'object' ? code?.code : code) !== 'native_copy_unavailable') throw cause
    return (await api.post<ImportedLocalChat>('/api/agent-profiles/work/local-project', { ...body, recent_only: true }, { connection })).data
  }
}

/** Brings the ticked chats in one by one; each becomes an agent. Returns a row per chat for the summary. */
export async function importFolderChats(chats: LocalChat[], body: Record<string, unknown>, connection?: string): Promise<{ results: FolderSetupResult[]; imported: ImportedLocalChat[] }> {
  const results: FolderSetupResult[] = []
  const imported: ImportedLocalChat[] = []
  for (const chat of chats) {
    try {
      const done = await importFolderChat({ ...body, id: chat.id, recent_only: !!chat.recent_only }, connection)
      imported.push(done)
      results.push({ id: chat.id, kind: 'chat', name: done.name || chat.title, status: 'added' })
    } catch (cause) {
      results.push({ id: chat.id, kind: 'chat', name: chat.title, status: 'failed', message: serverMessage(cause, 'Could not copy it') })
    }
  }
  return { results, imported }
}

/** The sheet's chats: the list, the Claude folder they come from, and how to pick another one (#7241). */
export type FolderSheetChats = { list: LocalChat[] | null; error?: string; claudeFolder?: string; onClaudeFolder: (dir?: string) => void; onBrowseClaude?: () => void }

/** Picks another Claude folder on this Mac, or on the SSH machine the chats come from. */
export function useClaudeFolderChoice(machine?: { id: string; name: string }) {
  const [claudeDir, setClaudeDir] = useState<string>()
  const [browsing, setBrowsing] = useState(false)
  const pick = window.electronAPI?.pickWorkflowFolder
  const onBrowseClaude = machine ? () => setBrowsing(true) : pick ? () => { void pick().then(folder => { if (folder) setClaudeDir(folder) }).catch(() => {}) } : undefined
  const picker: ReactNode = browsing && machine ? <RemoteFolderPickerModal connectionId={machine.id} machineName={machine.name} initialPath="~"
    onSelect={folder => { setBrowsing(false); setClaudeDir(folder) }} onClose={() => setBrowsing(false)} /> : null
  return { claudeDir, setClaudeDir: (dir?: string) => setClaudeDir(dir?.trim() || undefined), onBrowseClaude, picker }
}

/**
 * An existing project's "Bring in this folder's setup": its own folder by default, or another folder the person picks
 * (owner, 7 Dec, #6205), e.g. agents and rules kept in a separate repo. A project on an SSH machine picks that folder
 * on the machine, where its server scans and imports it (#6293); others pick on this Mac. Returns whether the
 * project's own folder has anything, an opener, and the sheet to render.
 */
export function useProjectSetupImport(projectId?: string, folderLabel = 'this folder', withChats?: { connection?: string; onImported: (chat: ImportedLocalChat) => void | Promise<void> }) {
  const own = useFolderSetupScan(projectId ? { project_id: projectId } : null)
  const [open, setOpen] = useState(false)
  const [from, setFrom] = useState<string>()
  const other = useFolderSetupScan(projectId && from ? { project_id: projectId, from } : null)
  const connection = remoteProjectConnection(projectId)
  const machine = useConnectedWorkStore(state => connection ? state.connections.find(entry => entry.id === connection && entry.kind === 'ssh') : undefined)
  const [browsing, setBrowsing] = useState(false)
  const claude = useClaudeFolderChoice(machine ? { id: machine.id, name: machine.name } : undefined)
  // Chats come in through the same sheet (#7241): the folder's, or those in another Claude folder.
  const chatParams = open && projectId && withChats ? { project_id: projectId, ...(from ? { from } : {}), ...(claude.claudeDir ? { claude_dir: claude.claudeDir } : {}) } : null
  const chats = useFolderChats(chatParams, withChats?.connection)
  const pick = window.electronAPI?.pickWorkflowFolder
  const pickOther = machine ? async () => { setBrowsing(true) }
    : pick && !connection ? async () => { const folder = await pick().catch(() => null); if (folder) { setFrom(folder); setOpen(true) } } : undefined
  const scan = from ? other : own
  const macSchedules = useMacSchedules(open && machine ? scan?.folder : undefined, machine?.name)
  const picker = browsing && machine ? <RemoteFolderPickerModal connectionId={machine.id} machineName={machine.name} initialPath={from || '~'}
    onSelect={folder => { setBrowsing(false); setFrom(folder); setOpen(true) }} onClose={() => setBrowsing(false)} /> : null
  const bringIn = async (ids: string[], chosenChats: LocalChat[], chosenSchedules: MacSchedule[]) => {
    const results = await importFolderSetup(projectId!, ids, from, undefined, chosenSchedules)
    if (!chosenChats.length || !withChats) return results
    const done = await importFolderChats(chosenChats, { project_id: projectId, ...(from ? { from } : {}), ...(claude.claudeDir ? { claude_dir: claude.claudeDir } : {}) }, withChats.connection)
    // Open the newest last, so it is the one in front.
    for (const chat of [...done.imported].reverse()) await withChats.onImported(chat)
    return [...results, ...done.results]
  }
  const setupSheet = open && projectId && scan ? <FolderSetupSheet key={from || ''} folder={from ? baseName(from) : folderLabel} scan={scan} macSchedules={machine ? macSchedules : undefined} machineName={machine?.name}
    chats={withChats ? { ...chats, claudeFolder: claude.claudeDir, onClaudeFolder: claude.setClaudeDir, onBrowseClaude: claude.onBrowseClaude } : undefined}
    onOtherFolder={pickOther ? () => void pickOther() : undefined}
    onImport={bringIn} onClose={() => { setOpen(false); setFrom(undefined); claude.setClaudeDir(undefined) }} /> : null
  const sheet = picker || setupSheet || claude.picker ? <>{setupSheet}{picker}{claude.picker}</> : null
  return { own, hasOwn: Boolean(own && own.items.length > 0), canPickOther: Boolean(pickOther), open: () => { setFrom(undefined); setOpen(true) }, pickOther, sheet }
}

/** The summary after an import: what came in and what still needs something from the person. */
export function FolderSetupSummary({ folder, results, onClose }: { folder: string; results: FolderSetupResult[]; onClose?: () => void }) {
  const failed = results.filter(row => row.status === 'failed')
  const needs = results.filter(row => row.status === 'needs_key')
  const count = (kinds: string[]) => results.filter(row => kinds.includes(row.kind) && row.status !== 'failed')
  const lines = [
    count(['chat']).length ? `${count(['chat']).length} chat${count(['chat']).length === 1 ? ' is now an agent' : 's are now agents'} in the left menu` : '',
    count(['rules']).length ? `Instructions from ${count(['rules']).length} Cursor rule${count(['rules']).length === 1 ? '' : 's'}` : '',
    count(['agent']).length ? `${count(['agent']).length} agent${count(['agent']).length === 1 ? '' : 's'}: ${count(['agent']).map(row => row.name).join(', ')} (in the left menu)` : '',
    count(['skill', 'command', 'prompt']).length ? `${count(['skill', 'command', 'prompt']).length} skill${count(['skill', 'command', 'prompt']).length === 1 ? '' : 's'} from your skills, commands and prompts` : '',
    count(['mcp']).length ? `${count(['mcp']).length} MCP server${count(['mcp']).length === 1 ? '' : 's'}` : '',
    count(['env']).map(row => row.message || 'Secrets saved by name').join(''),
    count(['schedule']).length ? `${count(['schedule']).length} schedule${count(['schedule']).length === 1 ? '' : 's'} (turn the old job off so it doesn’t run twice)` : '',
    count(['memory']).length ? 'Memory added to MEMORY.md' : '',
    count(['scripts']).length ? 'Saved commands for your scripts' : '',
  ].filter(Boolean)
  return <div role="status" className="w-full max-w-md rounded-xl border border-border bg-background p-4 text-sm shadow-sm">
    <div className="flex items-start gap-2"><Check className="mt-0.5 h-4 w-4 shrink-0 text-primary" /><b className="flex-1">Brought in {folder}</b>{onClose && <button type="button" aria-label="Close" onClick={onClose} className="rounded p-0.5 text-muted-foreground hover:bg-muted"><X className="h-3.5 w-3.5" /></button>}</div>
    <ul className="mt-2 list-disc space-y-1 pl-9 text-foreground/90">{lines.map(line => <li key={line}>{line}</li>)}</ul>
    {needs.length > 0 && <p className="mt-2 pl-6 text-xs text-muted-foreground">Needs a key or sign-in: {needs.map(row => row.name).join(', ')}. Open it in the project’s apps.</p>}
    {failed.length > 0 && <p className="mt-2 pl-6 text-xs text-destructive">Not brought in: {failed.map(row => `${row.name}${row.message ? ` (${row.message})` : ''}`).join('; ')}</p>}
    <p className="mt-2 pl-6 text-xs text-muted-foreground">Change any of it later in the project’s settings, or ask its agent.</p>
  </div>
}

/** The sheet: one row per kind (Chats, Setup, Schedules, Secrets), each one tick with a one-line summary; Details lists
 * the items to untick one by one (owner, 12 Dec, #7280). Chats start with the newest ticked; setup as the server
 * suggests (secrets off). A project on an SSH machine also gets the Mac's Claude schedules that map to its folder. */
export function FolderSetupSheet({ folder, scan, chats, macSchedules, machineName, onImport, onClose, onOtherFolder }: { folder: string; scan: FolderSetupScan; chats?: FolderSheetChats; macSchedules?: MacSchedule[] | null; machineName?: string; onImport: (ids: string[], chats: LocalChat[], schedules: MacSchedule[]) => Promise<FolderSetupResult[] | void>; onClose: () => void; onOtherFolder?: () => void }) {
  const [chosen, setChosen] = useState(() => new Set(scan.items.filter(item => item.checked).map(item => item.id)))
  const [chosenChats, setChosenChats] = useState<Set<string>>(new Set())
  const [chosenMac, setChosenMac] = useState<Set<string>>(new Set())
  const [details, setDetails] = useState<Record<string, boolean>>({})
  const [typing, setTyping] = useState(false)
  const [typed, setTyped] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [results, setResults] = useState<FolderSetupResult[] | null>(null)
  const list = chats?.list
  // The newest chat, and every Mac schedule that maps here, start ticked.
  useEffect(() => { setChosenChats(new Set(list?.[0] ? [list[0].id] : [])) }, [list])
  const movable = useMemo(() => (macSchedules || []).filter(row => row.mapped), [macSchedules])
  useEffect(() => { setChosenMac(new Set(movable.map(row => row.id))) }, [movable])
  const flip = <T,>(set: (fn: (previous: Set<T>) => Set<T>) => void, id: T) => set(previous => { const next = new Set(previous); if (next.has(id)) next.delete(id); else next.add(id); return next })
  const pickedChats = (list || []).filter(chat => chosenChats.has(chat.id))
  const pickedMac = movable.filter(row => chosenMac.has(row.id))
  const bringIn = async () => {
    setBusy(true); setError('')
    try { const done = await onImport([...chosen], pickedChats, pickedMac); if (done) setResults(done); else onClose() } catch (cause) { setError(cause instanceof Error ? cause.message : 'Could not bring it in. Try again.') } finally { setBusy(false) }
  }
  const applyTyped = () => { chats?.onClaudeFolder(typed); setTyping(false) }
  const nothing = chosen.size === 0 && pickedChats.length === 0 && pickedMac.length === 0
  const box = 'h-3.5 w-3.5 shrink-0 accent-primary'
  const itemRow = (key: string, on: boolean, toggle: () => void, name: string, detail?: string, note?: string, testId?: string) => <div key={key} data-testid={testId}>
    <label className="flex cursor-pointer items-center gap-2.5 py-0.5"><input type="checkbox" checked={on} onChange={toggle} className={box} /><span className="min-w-0 flex-1 truncate">{name}{detail && <span className="text-muted-foreground"> · {detail}</span>}</span></label>
    {note && <p className="pl-6 text-[11.5px] text-muted-foreground">{note}</p>}
  </div>
  // Every row: a tick for all of it, its summary, and Details with its items.
  const row = (id: string, title: string, line: string, state: 'all' | 'some' | 'none', setAll: (on: boolean) => void, body: ReactNode) => <div key={id} data-testid="folder-sheet-row" className="border-t border-border px-4 py-2.5">
    <div className="flex items-center gap-2.5">
      <label className="flex min-w-0 flex-1 cursor-pointer items-center gap-2.5"><input type="checkbox" aria-label={title} checked={state !== 'none'} ref={el => { if (el) el.indeterminate = state === 'some' }} onChange={() => setAll(state === 'none')} className={box} />
        <span className="min-w-0"><span className="block text-sm">{title}</span><span className="block truncate text-xs text-muted-foreground">{line}</span></span></label>
      <button type="button" onClick={() => setDetails(previous => ({ ...previous, [id]: !previous[id] }))} className="shrink-0 text-xs text-primary hover:underline">{details[id] ? 'Hide' : 'Details'}</button>
    </div>
    {details[id] && <div className="ml-6 mt-1.5 space-y-0.5 text-[12.5px]">{body}</div>}
  </div>
  const stateOf = (ids: string[], picked: (id: string) => boolean): 'all' | 'some' | 'none' => { const n = ids.filter(picked).length; return n === 0 ? 'none' : n === ids.length ? 'all' : 'some' }
  const rows: ReactNode[] = []
  if (chats) {
    const ids = (list || []).map(chat => chat.id)
    const newest = list?.[0]
    rows.push(row('chats', 'Chats', !list ? 'Looking for chats…' : chats.error || (newest ? `Newest: “${newest.title}” · ${pickedChats.length} of ${list.length}` : `No chats in ${folder}`),
      ids.length ? stateOf(ids, id => chosenChats.has(id)) : 'none', on => setChosenChats(new Set(on ? (newest ? [newest.id] : []) : [])),
      <>{(list || []).map(chat => itemRow(chat.id, chosenChats.has(chat.id), () => flip(setChosenChats, chat.id), chat.title, `${localChatProgram(chat.provider).name} · ${new Date(chat.updated_at).toLocaleDateString(undefined, { day: 'numeric', month: 'short' })}`, undefined, 'folder-chat-row'))}
        <p className="pt-1 text-[11.5px] text-muted-foreground">Claude chats from {chats.claudeFolder ? chats.claudeFolder.replace(/^\/(Users|home)\/[^/]+/, '~') : '~/.claude'} · {chats.claudeFolder ? <button type="button" onClick={() => chats.onClaudeFolder(undefined)} className="text-primary hover:underline">Back to ~/.claude</button> : !typing && <button type="button" onClick={() => { setTyped(''); setTyping(true) }} className="text-primary hover:underline">Another Claude folder…</button>}</p>
        {typing && <form className="flex items-center gap-1.5 pt-1" onSubmit={event => { event.preventDefault(); applyTyped() }}>
          <input autoFocus value={typed} onChange={event => setTyped(event.target.value)} placeholder="~/.claude-work" aria-label="Claude folder" className="min-w-0 flex-1 rounded-md border border-border bg-background px-2 py-1 text-xs" />
          <button type="submit" disabled={!typed.trim()} className="rounded-md border border-border px-2 py-1 text-xs disabled:opacity-50">Use</button>
          {chats.onBrowseClaude && <button type="button" onClick={() => { setTyping(false); chats.onBrowseClaude?.() }} className="rounded-md border border-border px-2 py-1 text-xs">Choose…</button>}
          <button type="button" onClick={() => setTyping(false)} className="px-1 text-xs text-muted-foreground hover:text-foreground">Cancel</button>
        </form>}</>))
  }
  for (const kind of ROWS) {
    const items = scan.items.filter(item => kind.kinds.includes(item.kind))
    const mac = kind.id === 'schedules' ? macSchedules || [] : []
    if (!items.length && !mac.length && !(kind.id === 'schedules' && (scan.schedules_note || macSchedules === null))) continue
    const ids = items.map(item => item.id)
    const macIds = mac.filter(entry => entry.mapped).map(entry => entry.id)
    const all = [...ids, ...macIds.map(id => `mac:${id}`)]
    const picked = (id: string) => id.startsWith('mac:') ? chosenMac.has(id.slice(4)) : chosen.has(id)
    const setAll = (on: boolean) => {
      setChosen(previous => { const next = new Set(previous); for (const item of items) { if (on && (item.checked || kind.id === 'env')) next.add(item.id); else next.delete(item.id) } return next })
      if (kind.id === 'schedules') setChosenMac(new Set(on ? macIds : []))
    }
    const notMoved = mac.filter(entry => !entry.mapped).length
    const line = kind.id === 'setup' ? scan.summary || plural(items.length, 'item')
      : kind.id === 'env' ? items[0]?.name || '.env'
      : macSchedules === null && !items.length ? 'Looking for Claude schedules on your Mac…'
      : items.length || mac.length ? [items.length ? plural(items.length, 'schedule') + ' here' : '', macIds.length ? `${macIds.length} from Claude on your Mac` : '', notMoved ? `${notMoved} can’t move` : ''].filter(Boolean).join(' · ')
      : scan.schedules_note || 'None found'
    rows.push(row(kind.id, kind.title, line, all.length ? stateOf(all, picked) : 'none', setAll, <>
      {items.map(item => itemRow(item.id, chosen.has(item.id), () => flip(setChosen, item.id), item.name, item.detail || item.source, item.note))}
      {mac.map(entry => entry.mapped ? itemRow(`mac:${entry.id}`, chosenMac.has(entry.id), () => flip(setChosenMac, entry.id), entry.name, `${entry.detail} · will run in this project’s folder on ${machineName || 'the machine'} (was ${entry.mac_folder} on your Mac)`)
        : <p key={`mac:${entry.id}`} className="text-muted-foreground">— {entry.name}: Not brought in. {entry.reason}</p>)}
      {!items.length && !mac.length && <p className="text-muted-foreground">{scan.schedules_note}</p>}
    </>))
  }
  return <div role="dialog" aria-modal="true" aria-label={`Bring in ${folder}`} data-testid="folder-sheet" className="fixed inset-0 z-50 grid place-items-center bg-background/70 p-4 backdrop-blur-sm" onMouseDown={event => { if (event.target === event.currentTarget && !busy) onClose() }}>
    {results ? <FolderSetupSummary folder={folder} results={results} onClose={onClose} /> : <div className="flex max-h-[85vh] w-full max-w-md flex-col overflow-hidden rounded-xl border border-border bg-popover text-popover-foreground shadow-xl">
      <div className="px-4 pb-2.5 pt-4">
        <b>Bring in {folder}{machineName ? ` on ${machineName}` : ''}</b>
        <p className="mt-0.5 text-xs text-muted-foreground">Chats become agents; setup and schedules become this project’s. Nothing in the folder changes.</p>
      </div>
      <div className="min-h-0 flex-1 overflow-y-auto">
        {rows.length ? rows : <p role={scan.error ? 'alert' : undefined} className="border-t border-border px-4 py-6 text-center text-sm text-muted-foreground">{scan.error || `Nothing to bring in from ${folder}.`}</p>}
      </div>
      {scan.claude_ai_note && <p data-testid="folder-sheet-claude-ai-note" className="border-t border-border px-4 py-2 text-xs text-muted-foreground">{scan.claude_ai_note}</p>}
      {error && <p role="alert" className="px-4 pt-2 text-xs text-destructive">{error}</p>}
      <div className="flex items-center justify-between gap-2 border-t border-border px-4 py-3">
        {onOtherFolder ? <button type="button" disabled={busy} onClick={onOtherFolder} className="text-xs text-muted-foreground hover:text-foreground">Another folder…</button> : <span />}
        <span className="flex items-center gap-3">
          <button type="button" disabled={busy} onClick={onClose} className="text-sm text-muted-foreground hover:text-foreground">Skip</button>
          <button type="button" disabled={busy || nothing} onClick={() => void bringIn()} className="inline-flex items-center gap-2 rounded-md bg-primary px-3.5 py-1.5 text-sm font-medium text-primary-foreground disabled:opacity-50">{busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />}Bring in</button>
        </span>
      </div>
    </div>}
  </div>
}
