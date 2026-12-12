import { useEffect, useRef, useState } from 'react'
import { ArrowRight, Loader2, RefreshCw, X } from 'lucide-react'
import ModalPortal from '../../components/ui/ModalPortal'
import api from '../../services/api'
import { RemoteFolderPickerModal } from './RemoteFolderPickerModal'
import { LocalMcpImport, useLocalMcpServers } from './LocalMcpImport'
import { desktopLabels } from '../../utils/desktopPlatform'
import { TID } from '../../testids'

export type LocalChat = { id: string; title: string; provider: string; account: string; updated_at: string; in_use?: boolean; recent_only?: boolean; /** The chat's folder, when chats from every folder are listed. */ folder?: string }
const localChatPrograms: Record<string, { name: string; icon: string }> = {
  'claude-code': { name: 'Claude', icon: 'claude.ico' },
  'codex-cli': { name: 'Codex', icon: 'codex.png' },
  'cursor-cli': { name: 'Cursor', icon: 'cursor.svg' },
}
export const localChatProgram = (provider: string) => localChatPrograms[provider] || { name: 'Agent', icon: 'codex.png' }
type Preview = { messages: { role: string; text: string }[]; total_messages: number; history_note?: string; native_copy_unavailable?: string }
export type ImportedLocalChat = { conversation_key: string; conversation_id: string; session_id: string; name: string; provider: string; connection_id: string; engine: string; model_id: string; next?: string; recent_only?: boolean }

type LocalChatPickerProps = { onClose: () => void; connection?: string; machineLabel?: string } & (
  { projectId: string; onImported: (chat: ImportedLocalChat) => Promise<void>; /** The project has no folder of its own (AgentWorks made it): chats come only from a folder the person picks (#6267). */ otherOnly?: boolean; folder?: never; allFolders?: never; onSelected?: never; onStartFresh?: never } |
  { folder: string; onSelected: (chat: LocalChat) => void; onStartFresh?: () => void; projectId?: never; otherOnly?: never; allFolders?: never; onImported?: never } |
  // The start page (#4439): recent chats from every folder; the chosen chat's folder becomes the project.
  { allFolders: true; onSelected: (chat: LocalChat) => void; folder?: never; onStartFresh?: never; projectId?: never; otherOnly?: never; onImported?: never }
)
export function LocalChatPicker({ projectId, otherOnly, folder, allFolders, connection, machineLabel, onClose, onImported, onSelected, onStartFresh }: LocalChatPickerProps) {
  const [chats, setChats] = useState<LocalChat[]>([])
  const [selected, setSelected] = useState('')
  const [preview, setPreview] = useState<Preview | null>(null)
  const [loading, setLoading] = useState(true)
  const [previewLoading, setPreviewLoading] = useState(false)
  const [importing, setImporting] = useState(false)
  const [error, setError] = useState('')
  const [refresh, setRefresh] = useState(0)
  const [partial, setPartial] = useState(false)
  const [program, setProgram] = useState('')
  const [mcpStep, setMcpStep] = useState(false)
  // Another folder on this Mac (or the project's machine) whose chats to bring into the project (#6258); the person picks it in the app.
  const [from, setFrom] = useState<string>()
  const pickFolder = projectId && !connection ? window.electronAPI?.pickWorkflowFolder : undefined
  const [browsing, setBrowsing] = useState<false | 'from' | 'claude'>(false)
  // Another Claude folder to read Claude chats from, such as a second login's (#7241): typed or chosen, on this Mac or the machine.
  const [claudeDir, setClaudeDir] = useState<string>()
  const [claudeTyping, setClaudeTyping] = useState(false)
  const [claudeTyped, setClaudeTyped] = useState('')
  const chooseClaudeDir = (dir?: string) => { setClaudeDir(dir?.trim() || undefined); setClaudeTyping(false); setSelected(''); setProgram('') }
  const browseClaude = projectId ? connection ? () => setBrowsing('claude') : pickFolder ? async () => { const picked = await pickFolder().catch(() => null); if (picked) chooseClaudeDir(picked) } : undefined : undefined
  const pickOther = projectId && connection ? async () => { setBrowsing('from') } : pickFolder ? async () => { const picked = await pickFolder().catch(() => null); if (picked) { setFrom(picked); setSelected(''); setProgram('') } } : undefined
  const waitingForFolder = Boolean(otherOnly && !from)
  // No folder of its own: open the folder picker straight away.
  useEffect(() => { if (otherOnly && pickOther) void pickOther() }, [])  // eslint-disable-line react-hooks/exhaustive-deps
  const mcp = useLocalMcpServers({ projectId }, !!projectId)
  const mcpOffer = (mcp.servers || []).filter(server => server.importable && !server.in_vault)
  const dialog = useRef<HTMLDivElement>(null)
  const current = chats.find(chat => chat.id === selected)
  const params = projectId ? { project_id: projectId, ...(from ? { from } : {}), ...(claudeDir ? { claude_dir: claudeDir } : {}) } : allFolders ? { all_folders: true } : { root_path: folder }
  const message = (cause: unknown) => {
    const response = (cause as { response?: { data?: { error?: string | { message?: string } } } })?.response?.data?.error
    return typeof response === 'string' ? response : response?.message || 'Could not read your local chats. Try refreshing.'
  }

  useEffect(() => {
    const previous = document.activeElement as HTMLElement | null
    dialog.current?.focus()
    return () => previous?.focus()
  }, [])
  useEffect(() => {
    const abort = new AbortController()
    if (waitingForFolder) { setChats([]); setLoading(false); return () => abort.abort() }
    setLoading(true); setError(''); setPreview(null)
    void api.get('/api/agent-profiles/work/local-project', { params: { ...params, sessions: true }, connection, signal: abort.signal }).then(({ data }) => {
      if (abort.signal.aborted) return
      const found: LocalChat[] = data.sessions || []
      setChats(found); setSelected(id => found.some(chat => chat.id === id) ? id : found[0]?.id || ''); setPartial(!!data.partial)
    }).catch(cause => { if (!abort.signal.aborted) setError(message(cause)) }).finally(() => { if (!abort.signal.aborted) setLoading(false) })
    return () => abort.abort()
  }, [projectId, folder, from, claudeDir, connection, refresh])
  useEffect(() => {
    if (!selected || loading) return
    const abort = new AbortController()
    setPreviewLoading(true); setPreview(null); setError('')
    void api.get('/api/agent-profiles/work/local-project', { params: { ...params, native_id: selected }, connection, signal: abort.signal }).then(({ data }) => {
      if (!abort.signal.aborted) setPreview(data)
    }).catch(cause => { if (!abort.signal.aborted) setError(message(cause)) }).finally(() => { if (!abort.signal.aborted) setPreviewLoading(false) })
    return () => abort.abort()
  }, [projectId, folder, from, claudeDir, connection, selected, loading, refresh])
  const continueChat = async () => {
    if (!selected || importing) return
    if (onSelected && current) { onSelected({ ...current, recent_only: !!preview?.native_copy_unavailable }); onClose(); return }
    setImporting(true); setError('')
    try {
      const { data } = await api.post<ImportedLocalChat>('/api/agent-profiles/work/local-project', { ...params, id: selected, recent_only: !!preview?.native_copy_unavailable }, { connection })
      await onImported!(data)
      // The chat is in. Offer the MCP servers its app had, which AgentWorks chats do not load on their own.
      if (mcpOffer.length) setMcpStep(true)
      else onClose()
    } catch (cause) { setError(message(cause)) } finally { setImporting(false) }
  }
  return <ModalPortal><div className="fixed inset-0 z-[100] flex items-center justify-center bg-black/60 p-3 sm:p-8">
    <div ref={dialog} data-testid={TID.LOCAL_CHAT_PICKER} role="dialog" aria-modal="true" aria-labelledby="local-chat-title" tabIndex={-1}
      onKeyDown={event => {
        if (event.key === 'Escape' && !importing) { event.stopPropagation(); onClose() }
        if (event.key === 'Tab') {
          const controls = [...(dialog.current?.querySelectorAll<HTMLElement>('button:not(:disabled), [tabindex="0"]') || [])]
          const first = controls[0], last = controls[controls.length - 1]
          if (event.shiftKey && (document.activeElement === first || document.activeElement === dialog.current)) { event.preventDefault(); last?.focus() }
          else if (!event.shiftKey && (document.activeElement === last || document.activeElement === dialog.current)) { event.preventDefault(); first?.focus() }
        }
      }} className="flex max-h-[90dvh] w-full max-w-5xl flex-col rounded-xl border border-border bg-background p-4 shadow-xl sm:p-6">
      <header className="mb-5 flex items-start justify-between gap-3">
        <div><h2 id="local-chat-title" className="text-xl font-semibold">Continue a local chat</h2><p className="mt-1 text-sm text-muted-foreground">{allFolders ? `Recent Claude and Codex conversations on ${machineLabel || desktopLabels().thisComputer}. The project uses the chat's folder.` : from ? `Claude and Codex conversations from ${from.replace(/\/+$/, '').split('/').pop()}. The chat comes into this project and carries on here.` : otherOnly ? `This project has no chats of its own yet. Pick a folder on ${machineLabel || desktopLabels().thisComputer} to bring a Claude or Codex chat in from.` : machineLabel ? `Conversations from this folder on ${machineLabel}` : 'Conversations from this project folder'}
          {pickOther && <> <button type="button" disabled={importing} onClick={() => void pickOther()} className="text-primary hover:underline disabled:opacity-50">{from ? 'Use another folder…' : otherOnly ? 'Choose a folder…' : 'Chats from another folder…'}</button>{from && !otherOnly && <> · <button type="button" disabled={importing} onClick={() => { setFrom(undefined); setSelected('') }} className="text-primary hover:underline disabled:opacity-50">This project's folder</button></>}</>}</p>
          {projectId && <p className="mt-1 text-xs text-muted-foreground">{claudeDir ? <>Claude chats from {claudeDir.replace(/\/+$/, '').split('/').pop()} · <button type="button" disabled={importing} onClick={() => chooseClaudeDir(undefined)} className="text-primary hover:underline disabled:opacity-50">Default Claude folder</button></> : 'Claude chats from ~/.claude'}
            {!claudeTyping && <> · <button type="button" disabled={importing} onClick={() => { setClaudeTyped(claudeDir || '~/.claude-'); setClaudeTyping(true) }} className="text-primary hover:underline disabled:opacity-50">Another Claude folder…</button></>}</p>}
          {claudeTyping && <form className="mt-2 flex flex-wrap items-center gap-2" onSubmit={event => { event.preventDefault(); if (claudeTyped.trim()) chooseClaudeDir(claudeTyped) }}>
            <input autoFocus value={claudeTyped} onChange={event => setClaudeTyped(event.target.value)} aria-label="Claude folder" placeholder="~/.claude-work" className="min-w-56 flex-1 rounded-md border border-border bg-background px-2.5 py-1.5 text-sm" />
            <button type="submit" disabled={!claudeTyped.trim()} className="rounded-md bg-primary px-3 py-1.5 text-sm text-primary-foreground disabled:opacity-50">Use</button>
            {browseClaude && <button type="button" onClick={() => void browseClaude()} className="rounded-md border border-border px-3 py-1.5 text-sm hover:bg-muted">Choose…</button>}
            <button type="button" onClick={() => setClaudeTyping(false)} className="text-sm text-muted-foreground hover:underline">Cancel</button>
            <span className="w-full text-xs text-muted-foreground">The folder a second Claude login keeps its settings in{machineLabel ? ` on ${machineLabel}` : ''}, next to ~/.claude.</span>
          </form>}</div>
        <div className="flex gap-2"><button type="button" disabled={loading || importing} onClick={() => setRefresh(n => n + 1)} className="inline-flex items-center gap-2 rounded-md border border-border px-3 py-2 text-sm disabled:opacity-50"><RefreshCw className="h-4 w-4" />Refresh</button><button type="button" aria-label="Close local chats" disabled={importing} onClick={onClose} className="rounded-md p-2 hover:bg-muted"><X className="h-4 w-4" /></button></div>
      </header>
      {error && <p role="alert" className="mb-3 text-sm text-destructive">{error}</p>}
      {mcpStep && mcp.servers ? <div data-testid="local-chat-mcp-step" className="min-h-0 flex-1 overflow-y-auto">
        <h3 className="text-base font-semibold">Also bring your MCP servers?</h3>
        <p className="mb-3 mt-1 text-sm text-muted-foreground">The chat is open in AgentWorks. Chats here don't load your Claude, Codex, Cursor or agy MCP settings, so pick the servers this project should have.</p>
        <LocalMcpImport servers={mcp.servers} scope={{ projectId }} />
        <div className="mt-4 flex justify-end"><button type="button" onClick={onClose} className="rounded-lg border border-border px-4 py-2 text-sm hover:bg-muted">Done</button></div>
      </div> : <><div className="grid min-h-0 flex-1 overflow-auto rounded-lg border border-border sm:grid-cols-[minmax(220px,1fr)_2fr]">
        <div aria-label="Local conversations" className="max-h-48 overflow-y-auto border-b border-border p-2 sm:max-h-[55dvh] sm:border-b-0 sm:border-r">
          {(() => { const programs = [...new Set(chats.map(chat => chat.provider))]; return programs.length > 1 && <div role="group" aria-label="Filter by program" className="mb-2 flex flex-wrap gap-1">{['', ...programs].map(p => <button key={p || 'all'} type="button" aria-pressed={program === p} onClick={() => setProgram(p)} className={`rounded-md border px-2 py-0.5 text-xs ${program === p ? 'border-primary bg-primary/10 text-foreground' : 'border-border text-muted-foreground hover:text-foreground'}`}>{p ? localChatProgram(p).name : 'All'}</button>)}</div> })()}
          {loading ? <p role="status" className="p-3 text-sm text-muted-foreground">Finding local chats…</p> : chats.length === 0 ? <p className="p-3 text-sm text-muted-foreground">{waitingForFolder ? 'Choose a folder to see its chats.' : allFolders ? `No Claude or Codex CLI chats found on ${machineLabel || desktopLabels().thisComputer}.` : from ? 'No Claude or Codex CLI chats found for that folder.' : 'No Claude, Codex or Cursor CLI chats found for this folder.'}</p> : chats.filter(chat => !program || chat.provider === program).map(chat => <button key={chat.id} type="button" data-testid={TID.LOCAL_CHAT_ROW} aria-pressed={selected === chat.id} disabled={importing} onClick={() => setSelected(chat.id)} className={`mb-1 flex w-full gap-3 rounded-lg p-3 text-left ${selected === chat.id ? 'bg-muted' : 'hover:bg-muted/50'}`}>
            <img alt="" src={`/provider-icons/${localChatProgram(chat.provider).icon}`} className="mt-0.5 h-5 w-5 shrink-0 object-contain" /><span className="min-w-0"><span className="block truncate text-sm font-medium">{chat.title}</span><span className="mt-1 block text-xs text-muted-foreground">{localChatProgram(chat.provider).name}{chat.folder ? ` · ${chat.folder.replace(/\/+$/, '').split('/').pop()}` : ''} · {new Date(chat.updated_at).toLocaleString(undefined, { day: 'numeric', month: 'short', hour: 'numeric', minute: '2-digit' })}</span></span>
          </button>)}
          {partial && <p className="p-3 text-xs text-muted-foreground">Some chats could not be checked. Refresh to try again.</p>}
        </div>
        <section aria-label="Conversation preview" className="min-h-48 overflow-y-auto p-4 sm:max-h-[55dvh] sm:p-6">
          {previewLoading ? <p role="status" className="text-sm text-muted-foreground">Loading history…</p> : preview && <><p className="mb-3 text-xs text-muted-foreground">{preview.history_note}</p>{preview.native_copy_unavailable && <p className="mb-3 text-sm text-muted-foreground">{preview.native_copy_unavailable}</p>}<p className="mb-3 text-xs text-muted-foreground">{localChatProgram(current?.provider || '').name} · {current?.account}{preview.total_messages > preview.messages.length ? ` · Latest ${preview.messages.length} messages` : ''}</p>{preview.messages.map((item, index) => <div key={index} className="border-b border-border py-4 last:border-b-0"><p className="mb-2 text-xs text-muted-foreground">{item.role === 'human' || item.role === 'user' ? 'You' : 'Assistant'}</p><p className="whitespace-pre-wrap break-words text-sm">{item.text}</p></div>)}</>}
        </section>
      </div>
      <footer className="mt-5 flex flex-wrap items-center justify-between gap-4"><p className="text-xs text-muted-foreground">{current?.provider === 'cursor-cli' ? `Its recent messages start a new chat${onSelected ? ' after creation' : ''}. The original stays in Cursor.` : `${onSelected ? 'A separate copy opens after creation.' : 'Opens a separate chat tab.'} Your original conversation stays unchanged.`}<br />The project files are shared.</p><div className="flex items-center gap-3">{onStartFresh && <button type="button" disabled={importing} onClick={onStartFresh} className="rounded-lg border border-border px-4 py-2.5 text-sm hover:bg-muted disabled:opacity-50">Start fresh</button>}<button type="button" disabled={!preview?.messages.length || loading || previewLoading || importing} onClick={() => void continueChat()} className="inline-flex items-center gap-2 rounded-lg bg-primary px-4 py-2.5 text-sm font-medium text-primary-foreground disabled:opacity-50">{importing ? <Loader2 className="h-4 w-4 animate-spin" /> : null}{preview?.native_copy_unavailable ? 'Import recent messages' : onSelected ? 'Use this chat' : 'Continue in AgentWorks'}<ArrowRight className="h-4 w-4" /></button></div></footer></>}
    </div>
    {browsing && connection && <RemoteFolderPickerModal connectionId={connection} machineName={machineLabel || 'this machine'} initialPath={browsing === 'claude' ? claudeDir || '~' : from || '~'}
    onSelect={folder => { if (browsing === 'claude') chooseClaudeDir(folder); else { setFrom(folder); setSelected(''); setProgram('') } setBrowsing(false) }} onClose={() => setBrowsing(false)} />}
  </div></ModalPortal>
}
