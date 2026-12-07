import { useEffect, useRef, useState } from 'react'
import { ArrowUp, Check, ChevronDown, Cloud, Folder, Laptop, Loader2, MessageSquare, Sparkles } from 'lucide-react'
import api, { agentApi } from '../../services/api'
import { ChatComposerSendButton } from '../../components/chat/ChatComposer'
import { TID } from '../../testids'
import { desktopLabels } from '../../utils/desktopPlatform'
import { FolderSetupSheet, FolderSetupSummary, useFolderSetupScan, type FolderSetupResult } from './FolderSetup'

/** Where a new project goes: a new folder (undefined) or an existing folder on this Mac. */
export type StartFolder = string | undefined

const folderName = (path: string) => path.replace(/\/+$/, '').split('/').pop() || path

/**
 * The start page (#4439), laid out like a Claude desktop chat: the message box sits where a chat's box sits, with where
 * it runs, the folder and the model under it, and a small card of ways to bring existing work in. New project opens it
 * with no dialog; the first message creates the project (named by the server) and its first chat. A project with no
 * chats shows the same page with its own folder and model.
 */
/** A server this Mac app is signed in to: a new project can be made there instead (#4491). */
export type StartServer = { id: string; name: string; online: boolean }

export function StartPage({ mode, place, projectId, projectFolder, canChooseFolder, servers = [], submitting = false, error, onSend, onImportChat, onBringInSetup, setupResults }: {
  mode: 'new' | 'project'
  /** Where it runs, as the server says: This Mac, or the server's name. */
  place: string
  /** Mode project: the project, for the model its first chat starts on. */
  projectId?: string
  /** Mode project: the project's own folder name, when it was made from a folder. */
  projectFolder?: string
  canChooseFolder: boolean
  /** Mode new: servers this Mac is signed in to; choosing one makes the project there. */
  servers?: StartServer[]
  submitting?: boolean
  error?: string | null
  onSend: (text: string, folder: StartFolder, server?: StartServer) => void
  /** Mode new: called with the chosen folder, and offered only once one is chosen (owner, 28 Nov). */
  onImportChat?: (folder?: string) => void
  /** Bring in the folder's Claude Code, Codex and Cursor setup (#6160): offered once a folder with setup is chosen. Mode new
   * creates the project from the folder first; it returns the results to show, or nothing when the project opens. */
  onBringInSetup?: (ids: string[], folder?: string) => Promise<FolderSetupResult[] | void>
  /** What a just-finished setup import brought in, shown once on the new project's page. */
  setupResults?: FolderSetupResult[]
}) {
  const [text, setText] = useState('')
  const [sheet, setSheet] = useState(false)
  const [summaryClosed, setSummaryClosed] = useState(false)
  const [folder, setFolder] = useState<StartFolder>()
  const [menu, setMenu] = useState<'folder' | 'place' | false>(false)
  const [server, setServer] = useState<StartServer>()
  // Where "Start in a new folder" puts the project, as the server says: its projects folder.
  const [newFolderParent, setNewFolderParent] = useState('')
  useEffect(() => {
    if (mode !== 'new' || !canChooseFolder) return
    let active = true
    void agentApi.getProjectCreationLocation('work', '').then(data => { if (active && data.folder) setNewFolderParent(data.folder.replace(/\/[^/]*$/, '')) }).catch(() => {})
    return () => { active = false }
  }, [mode, canChooseFolder])
  // Name the place by the folder that holds AgentWorks' projects, not its internal Crew/ subfolder (owner, 28 Nov).
  const newFolderPlace = newFolderParent.split('/').filter(Boolean).slice(-3, -1).join(' › ')
  const [recent, setRecent] = useState<string[] | null>(null)
  const [typing, setTyping] = useState(false)
  const [typed, setTyped] = useState('')
  const [model, setModel] = useState<{ display_label?: string; reasoning_effort?: string }>()
  const under = useRef<HTMLDivElement>(null)
  const input = useRef<HTMLTextAreaElement>(null)
  useEffect(() => { input.current?.focus() }, [])
  // The server says which CLI and model the first chat starts on.
  useEffect(() => {
    let active = true
    if (mode === 'project' && projectId) void agentApi.getAgentProfileChatModelState('work', projectId).then(data => { if (active) setModel(data.new_chat_model) }).catch(() => {})
    // New project: the model a new project starts on.
    else if (mode === 'new') { setModel(undefined); void api.get('/api/agent-profiles/work/chat-models', { connection: server?.id }).then(({ data }) => { if (active) setModel(data?.new_chat_model) }).catch(() => {}) }
    return () => { active = false }
  }, [mode, projectId, server?.id])
  useEffect(() => {
    if (!menu) return
    const close = (event: MouseEvent) => { if (!under.current?.contains(event.target as Node)) setMenu(false) }
    const escape = (event: KeyboardEvent) => { if (event.key === 'Escape') setMenu(false) }
    document.addEventListener('mousedown', close)
    document.addEventListener('keydown', escape)
    return () => { document.removeEventListener('mousedown', close); document.removeEventListener('keydown', escape) }
  }, [menu])
  // Recent folders are the folders of this Mac's recent Claude and Codex chats.
  useEffect(() => {
    if (menu !== 'folder' || recent !== null) return
    const abort = new AbortController()
    void api.get('/api/agent-profiles/work/local-project', { params: { all_folders: true, sessions: true }, signal: abort.signal })
      .then(({ data }) => { if (!abort.signal.aborted) setRecent([...new Set<string>((data.sessions || []).map((chat: { folder?: string }) => chat.folder).filter(Boolean))].slice(0, 6)) })
      .catch(() => { if (!abort.signal.aborted) setRecent([]) })
    return () => abort.abort()
  }, [menu, recent])
  const scan = useFolderSetupScan(onBringInSetup && !server ? (mode === 'new' ? (folder ? { folder } : null) : projectId && projectFolder ? { project_id: projectId } : null) : null)
  const setupFolder = mode === 'new' ? (folder ? folderName(folder) : '') : projectFolder || ''
  const send = () => { if (text.trim() && !submitting) onSend(text.trim(), server ? undefined : folder, server) }
  const pickPlace = (next?: StartServer) => { setServer(next); setMenu(false); input.current?.focus() }
  const choose = (next: StartFolder) => { setFolder(next); setMenu(false); setTyping(false); input.current?.focus() }
  const browse = async () => {
    const pick = window.electronAPI?.pickWorkflowFolder
    if (!pick) { setTyping(true); return }
    try { const picked = await pick(); if (picked) choose(picked) } catch { setTyping(true) }
  }
  const pill = 'inline-flex items-center gap-1.5 rounded-md px-2 py-1 text-sm text-muted-foreground'
  const item = 'flex w-full items-center gap-2.5 rounded-lg px-3 py-2 text-left text-sm text-foreground hover:bg-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'
  const sub = 'block text-xs text-muted-foreground'
  const machine = desktopLabels()
  const displayPlace = place === 'This Mac' ? machine.ThisComputer : place
  const imports = server ? [] : [
    scan && scan.items.length > 0 && { key: 'setup', icon: Sparkles, label: 'Bring in this folder’s setup', line: `Found in ${setupFolder}: ${scan.summary}`, run: () => setSheet(true) },
    onImportChat && (mode === 'project' || folder) && { key: 'chat', icon: MessageSquare, label: 'Import a chat', line: mode === 'new' && folder ? `From ${folderName(folder)}, in Claude Code, Codex or Cursor` : projectFolder ? `From ${projectFolder}, in Claude Code, Codex or Cursor` : `From Claude Code, Codex or Cursor on ${machine.thisComputer}`, run: () => onImportChat(mode === 'new' ? folder : undefined) },
  ].filter(Boolean) as { key: string; icon: typeof Sparkles; label: string; line: string; run: () => void }[]
  return <div className="flex h-full min-h-0 w-full flex-col text-left" data-testid="work-start-page">
    {sheet && scan && onBringInSetup && <FolderSetupSheet folder={setupFolder} scan={scan} onImport={ids => onBringInSetup(ids, mode === 'new' ? folder : undefined)} onClose={() => setSheet(false)} />}
    <div className="flex min-h-0 flex-1 flex-col items-center justify-center gap-3 overflow-y-auto p-6">
      {setupResults && setupResults.length > 0 && !summaryClosed && <FolderSetupSummary folder={setupFolder || 'the folder'} results={setupResults} onClose={() => setSummaryClosed(true)} />}
      {imports.length > 0 && <div className="w-full max-w-sm rounded-xl border border-border bg-background p-1.5 shadow-sm" aria-label="Bring existing work">
        {imports.map(entry => <button key={entry.key} type="button" onClick={entry.run} className={item}><entry.icon className="h-4 w-4 shrink-0 text-muted-foreground" /><span>{entry.label}…<span className={sub}>{entry.line}</span></span></button>)}
      </div>}
    </div>
    <div className="mx-auto w-full max-w-3xl shrink-0 px-4 pb-4">
      <form data-chat-composer-card="" onSubmit={event => { event.preventDefault(); send() }} className="flex items-end gap-2 rounded-2xl border border-border bg-background py-2 pl-4 pr-2 shadow-sm">
        <textarea ref={input} name="new-project-input" value={text} onChange={event => setText(event.target.value)} rows={1} disabled={submitting}
          onKeyDown={event => { if (event.key === 'Enter' && !event.shiftKey && !event.nativeEvent.isComposing) { event.preventDefault(); send() } }}
          placeholder="Describe a task or ask a question" aria-label="Your first message" data-testid={TID.NEW_PROJECT_INPUT}
          className="max-h-60 min-h-8 flex-1 resize-none bg-transparent py-1.5 text-[15px] text-foreground outline-none [field-sizing:content] placeholder:text-muted-foreground" />
        <ChatComposerSendButton type="submit" data-testid={TID.NEW_PROJECT_SEND} aria-label="Send" disabled={!text.trim() || submitting}
          className="h-8 w-8 shrink-0 rounded-full">{submitting ? <Loader2 className="h-4 w-4 animate-spin" /> : <ArrowUp className="h-4 w-4" />}</ChatComposerSendButton>
      </form>
      <div ref={under} className="relative mt-1.5 flex flex-wrap items-center gap-1">
        {mode === 'new' && servers.length > 0
          ? <button type="button" aria-expanded={menu === 'place'} onClick={() => setMenu(menu === 'place' ? false : 'place')} className={`${pill} hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring`} data-testid={TID.NEW_PROJECT_LOCATION}>{server ? <Cloud className="h-3.5 w-3.5" /> : <Laptop className="h-3.5 w-3.5" />}{server ? server.name : displayPlace}<ChevronDown className="h-3 w-3" /></button>
          : <span data-testid={TID.NEW_PROJECT_LOCATION} className={pill} title={place === 'This Mac' ? `Runs on ${machine.thisComputer} while it is on and awake` : `Runs on ${place}`}><Laptop className="h-3.5 w-3.5" />{displayPlace}</span>}
        {mode === 'project' ? projectFolder && <span data-testid={TID.NEW_PROJECT_FOLDER} className={pill} title="This project's folder"><Folder className="h-3.5 w-3.5" />{projectFolder}</span>
          : canChooseFolder && !server && <button type="button" aria-expanded={menu === 'folder'} onClick={() => setMenu(menu === 'folder' ? false : 'folder')} className={`${pill} hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring`} data-testid={TID.NEW_PROJECT_FOLDER} title={folder || (newFolderParent ? `A new, empty folder in ${newFolderParent}` : 'A new, empty folder for this project')}><Folder className="h-3.5 w-3.5" />{folder ? folderName(folder) : 'New folder'}<ChevronDown className="h-3 w-3" /></button>}
        {model?.display_label && <span className={`${pill} ml-auto`} title="The model a new chat starts on; change it in the chat's message box">{model.display_label}{model.reasoning_effort && <span className="capitalize">{model.reasoning_effort}</span>}</span>}
        {menu === 'place' && <div role="menu" className="absolute bottom-full left-0 z-30 mb-1.5 w-72 rounded-xl border border-border bg-popover p-1.5 text-popover-foreground shadow-xl">
          <button type="button" role="menuitem" className={item} onClick={() => pickPlace(undefined)}><Laptop className="h-4 w-4 shrink-0 text-muted-foreground" /><span className="min-w-0 flex-1">{displayPlace}<span className={sub}>Runs on {machine.thisComputer} while it is on and awake</span></span>{!server && <Check className="h-4 w-4 shrink-0" />}</button>
          <div className="mx-2 my-1 border-t border-border" />
          <p className="px-3 pb-1 pt-1 text-xs text-muted-foreground">Online</p>
          {servers.map(entry => <button key={entry.id} type="button" role="menuitem" disabled={!entry.online} className={`${item} disabled:opacity-50`} onClick={() => pickPlace(entry)}><Cloud className="h-4 w-4 shrink-0 text-muted-foreground" /><span className="min-w-0 flex-1"><span className="block truncate">{entry.name}</span><span className={sub}>{entry.online ? 'Always on; your team can join' : 'Not reachable right now'}</span></span>{server?.id === entry.id && <Check className="h-4 w-4 shrink-0" />}</button>)}
        </div>}
        {menu === 'folder' && <div role="menu" className="absolute bottom-full left-0 z-30 mb-1.5 w-72 rounded-xl border border-border bg-popover p-1.5 text-popover-foreground shadow-xl">
          <button type="button" role="menuitem" className={item} onClick={() => choose(undefined)}><span className="min-w-0 flex-1">Start in a new folder<span className={`${sub} truncate`} title={newFolderParent || undefined}>{newFolderPlace ? `AgentWorks makes it in its projects folder, in ${newFolderPlace}` : 'AgentWorks makes an empty folder for this project'}</span></span></button>
          <div className="mx-2 my-1 border-t border-border" />
          <p className="px-3 pb-1 pt-1 text-xs text-muted-foreground">Recent folders</p>
          {recent === null ? <p className="px-3 py-2 text-xs text-muted-foreground"><Loader2 className="mr-1.5 inline h-3 w-3 animate-spin" />Looking…</p>
            : recent.length === 0 ? <p className="px-3 py-2 text-xs text-muted-foreground">None yet</p>
            : recent.map(path => <button key={path} type="button" role="menuitem" className={item} onClick={() => choose(path)} title={path}><span className="min-w-0 flex-1"><span className="block truncate">{folderName(path)}</span><span className={`${sub} truncate`}>{path}</span></span></button>)}
          <div className="mx-2 my-1 border-t border-border" />
          {typing ? <form className="flex gap-1.5 p-1" onSubmit={event => { event.preventDefault(); if (typed.trim()) choose(typed.trim()) }}>
            <input autoFocus value={typed} onChange={event => setTyped(event.target.value)} aria-label="Folder path" placeholder="Paste a folder path" className="min-w-0 flex-1 rounded-md border border-border bg-background px-2 py-1.5 text-sm outline-none focus:ring-2 focus:ring-ring" />
            <button type="submit" className="rounded-md bg-primary px-2.5 text-sm text-primary-foreground">Use</button>
          </form> : <button type="button" role="menuitem" className={item} onClick={() => void browse()}>Choose a folder…</button>}
        </div>}
      </div>
      {error && <p role="alert" className="mt-2 text-sm text-destructive">{error}</p>}
    </div>
  </div>
}
