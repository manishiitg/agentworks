import { useEffect, useMemo, useState } from 'react'
import { Check, Loader2, X } from 'lucide-react'
import api from '../../services/api'
import { useConnectedWorkStore } from '../../stores/useConnectedWorkStore'
import { remoteProjectConnection } from '../../utils/remoteSessions'
import { RemoteFolderPickerModal } from './RemoteFolderPickerModal'

/** One thing a folder's Claude Code, Codex or Cursor setup can bring in (server: folder_setup_import.go, #6160). */
export type FolderSetupItem = { id: string; kind: string; name: string; detail?: string; source: string; checked: boolean; note?: string }
export type FolderSetupScan = { items: FolderSetupItem[]; native?: string[]; summary?: string; /** Why it could not be read, in the server's words. */ error?: string }
export type FolderSetupResult = { id: string; kind: string; name: string; status: 'added' | 'needs_key' | 'failed'; message?: string }

const GROUPS: { kinds: string[]; title: string; line: string }[] = [
  { kinds: ['rules'], title: 'Instructions', line: 'become this project’s instructions' },
  { kinds: ['agent'], title: 'Agents', line: 'become project agents in the left menu' },
  { kinds: ['skill', 'command', 'prompt'], title: 'Skills and commands', line: 'become project skills' },
  { kinds: ['mcp'], title: 'MCP servers', line: 'connected to this project' },
  { kinds: ['env'], title: 'Secrets', line: 'saved in this project’s Vault, by name' },
  { kinds: ['schedule'], title: 'Schedules', line: 'scheduled jobs from Claude desktop, crontab or systemd timers; same time, run here' },
  { kinds: ['memory', 'scripts'], title: 'Memory and commands to run', line: 'memory goes to MEMORY.md; scripts become saved commands' },
]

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

/** Brings the chosen items into the project; from: another folder on the project's machine instead of its own (#6205). */
export function importFolderSetup(projectId: string, ids: string[], from?: string, connection?: string): Promise<FolderSetupResult[]> {
  return api.post<{ results: FolderSetupResult[] }>('/api/agent-profiles/work/folder-setup', { project_id: projectId, ids, from }, { connection }).then(({ data }) => data.results || [])
}

const baseName = (path: string) => path.replace(/\/+$/, '').split('/').pop() || path

/**
 * An existing project's "Bring in this folder's setup": its own folder by default, or another folder the person picks
 * (owner, 7 Dec, #6205), e.g. agents and rules kept in a separate repo. A project on an SSH machine picks that folder
 * on the machine, where its server scans and imports it (#6293); others pick on this Mac. Returns whether the
 * project's own folder has anything, an opener, and the sheet to render.
 */
export function useProjectSetupImport(projectId?: string, folderLabel = 'this folder') {
  const own = useFolderSetupScan(projectId ? { project_id: projectId } : null)
  const [open, setOpen] = useState(false)
  const [from, setFrom] = useState<string>()
  const other = useFolderSetupScan(projectId && from ? { project_id: projectId, from } : null)
  const connection = remoteProjectConnection(projectId)
  const machine = useConnectedWorkStore(state => connection ? state.connections.find(entry => entry.id === connection && entry.kind === 'ssh') : undefined)
  const [browsing, setBrowsing] = useState(false)
  const pick = window.electronAPI?.pickWorkflowFolder
  const pickOther = machine ? async () => { setBrowsing(true) }
    : pick && !connection ? async () => { const folder = await pick().catch(() => null); if (folder) { setFrom(folder); setOpen(true) } } : undefined
  const scan = from ? other : own
  const picker = browsing && machine ? <RemoteFolderPickerModal connectionId={machine.id} machineName={machine.name} initialPath={from || '~'}
    onSelect={folder => { setBrowsing(false); setFrom(folder); setOpen(true) }} onClose={() => setBrowsing(false)} /> : null
  const setupSheet = open && projectId && scan ? <FolderSetupSheet key={from || ''} folder={from ? baseName(from) : folderLabel} scan={scan}
    onOtherFolder={pickOther ? () => void pickOther() : undefined}
    onImport={ids => importFolderSetup(projectId, ids, from)} onClose={() => { setOpen(false); setFrom(undefined) }} /> : null
  const sheet = picker || setupSheet ? <>{setupSheet}{picker}</> : null
  return { own, hasOwn: Boolean(own && own.items.length > 0), canPickOther: Boolean(pickOther), open: () => { setFrom(undefined); setOpen(true) }, pickOther, sheet }
}

/** The summary after an import: what came in and what still needs something from the person. */
export function FolderSetupSummary({ folder, results, onClose }: { folder: string; results: FolderSetupResult[]; onClose?: () => void }) {
  const failed = results.filter(row => row.status === 'failed')
  const needs = results.filter(row => row.status === 'needs_key')
  const count = (kinds: string[]) => results.filter(row => kinds.includes(row.kind) && row.status !== 'failed')
  const lines = [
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
    <div className="flex items-start gap-2"><Check className="mt-0.5 h-4 w-4 shrink-0 text-primary" /><b className="flex-1">Brought in {folder}’s setup</b>{onClose && <button type="button" aria-label="Close" onClick={onClose} className="rounded p-0.5 text-muted-foreground hover:bg-muted"><X className="h-3.5 w-3.5" /></button>}</div>
    <ul className="mt-2 list-disc space-y-1 pl-9 text-foreground/90">{lines.map(line => <li key={line}>{line}</li>)}</ul>
    {needs.length > 0 && <p className="mt-2 pl-6 text-xs text-muted-foreground">Needs a key or sign-in: {needs.map(row => row.name).join(', ')}. Open it in the project’s apps.</p>}
    {failed.length > 0 && <p className="mt-2 pl-6 text-xs text-destructive">Not brought in: {failed.map(row => `${row.name}${row.message ? ` (${row.message})` : ''}`).join('; ')}</p>}
    <p className="mt-2 pl-6 text-xs text-muted-foreground">Change any of it later in the project’s settings, or ask its agent.</p>
  </div>
}

/** The checklist: everything found, ticked as the server suggests (secrets off), one button to bring it in. */
export function FolderSetupSheet({ folder, scan, onImport, onClose, onOtherFolder }: { folder: string; scan: FolderSetupScan; onImport: (ids: string[]) => Promise<FolderSetupResult[] | void>; onClose: () => void; onOtherFolder?: () => void }) {
  const [chosen, setChosen] = useState(() => new Set(scan.items.filter(item => item.checked).map(item => item.id)))
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [results, setResults] = useState<FolderSetupResult[] | null>(null)
  const groups = useMemo(() => GROUPS.map(group => ({ ...group, items: scan.items.filter(item => group.kinds.includes(item.kind)) })).filter(group => group.items.length), [scan])
  const toggle = (id: string) => setChosen(previous => { const next = new Set(previous); if (next.has(id)) next.delete(id); else next.add(id); return next })
  const bringIn = async () => {
    setBusy(true); setError('')
    try { const done = await onImport([...chosen]); if (done) setResults(done); else onClose() } catch (cause) { setError(cause instanceof Error ? cause.message : 'Could not bring it in. Try again.') } finally { setBusy(false) }
  }
  return <div role="dialog" aria-modal="true" aria-label={`Bring in ${folder}’s setup`} className="fixed inset-0 z-50 grid place-items-center bg-background/70 p-4 backdrop-blur-sm" onMouseDown={event => { if (event.target === event.currentTarget && !busy) onClose() }}>
    {results ? <FolderSetupSummary folder={folder} results={results} onClose={onClose} /> : <div className="flex max-h-[85vh] w-full max-w-xl flex-col overflow-hidden rounded-xl border border-border bg-popover text-popover-foreground shadow-xl">
      <div className="border-b border-border px-4 pb-3 pt-4">
        <b>Bring in {folder}’s setup</b>
        <p className="mt-1 text-xs text-muted-foreground">We looked in this folder for Claude Code, Codex and Cursor setup. Untick anything you don’t want. Nothing in the folder changes.{onOtherFolder && <> <button type="button" onClick={onOtherFolder} className="text-primary hover:underline">Use another folder…</button></>}</p>
        {scan.native && scan.native.length > 0 && <p className="mt-1 text-xs text-muted-foreground">{scan.native.join(' and ')} {scan.native.length === 1 ? 'is' : 'are'} already read by this project’s coding apps.</p>}
      </div>
      <div className="min-h-0 flex-1 overflow-y-auto">
        {groups.length === 0 && <p role={scan.error ? 'alert' : undefined} className="px-4 py-6 text-center text-sm text-muted-foreground">{scan.error || `Nothing to bring in from ${folder}.`}{onOtherFolder ? ' Try another folder.' : ''}</p>}
        {groups.map(group => <section key={group.title} className="border-b border-border/60 px-4 py-2.5">
          <h3 className="mb-1 flex justify-between gap-2 text-xs font-semibold">{group.title}<span className="font-normal text-muted-foreground">{group.line}</span></h3>
          {group.items.map(item => <div key={item.id}>
            <label className="flex cursor-pointer items-center gap-2.5 py-1 text-[13px]">
              <input type="checkbox" checked={chosen.has(item.id)} onChange={() => toggle(item.id)} className="h-3.5 w-3.5 accent-primary" />
              <span className="min-w-0 flex-1 truncate" title={item.detail}>{item.name}{item.detail && <span className="text-muted-foreground"> — {item.detail}</span>}</span>
              <span className="shrink-0 rounded-full border border-border px-2 text-[10.5px] text-muted-foreground">{item.source}</span>
            </label>
            {item.note && <p className="-mt-0.5 mb-1 pl-6 text-[11.5px] text-muted-foreground">{item.note}</p>}
          </div>)}
        </section>)}
      </div>
      {error && <p role="alert" className="px-4 pt-2 text-xs text-destructive">{error}</p>}
      <div className="flex items-center justify-between gap-2 bg-muted/40 px-4 py-3">
        <button type="button" disabled={busy} onClick={onClose} className="text-sm text-muted-foreground hover:text-foreground">Skip</button>
        <button type="button" disabled={busy || chosen.size === 0} onClick={() => void bringIn()} className="inline-flex items-center gap-2 rounded-md bg-primary px-3.5 py-1.5 text-sm font-medium text-primary-foreground disabled:opacity-50">{busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />}Bring in {chosen.size} item{chosen.size === 1 ? '' : 's'}</button>
      </div>
    </div>}
  </div>
}
