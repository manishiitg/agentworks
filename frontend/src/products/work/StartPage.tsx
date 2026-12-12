import { useEffect, useRef, useState } from 'react'
import { ArrowUp, Check, ChevronDown, Cloud, Folder, Laptop, Loader2, Plus, Server, Sparkles, Trash2 } from 'lucide-react'
import { FolderChoice, folderName, type FolderChoiceValue } from './FolderChoice'
import { NewProjectModelChip } from './NewProjectModelChip'
import type { RunsOnSelection } from './RunsOnPicker'
import api, { agentApi } from '../../services/api'
import { ChatComposerSendButton } from '../../components/chat/ChatComposer'
import { TID } from '../../testids'
import { desktopLabels } from '../../utils/desktopPlatform'
import { FolderSetupSheet, FolderSetupSummary, useClaudeFolderChoice, useFolderChats, useFolderSetupScan, useMacSchedules, useProjectSetupImport, type FolderSetupResult, type MacSchedule } from './FolderSetup'
import type { ImportedLocalChat, LocalChat } from './LocalChatPicker'
import { ConnectSSHModal } from './ConnectSSHModal'
import { PLACE_BROWSER, PlaceCards, type PlaceCard } from './PlaceCards'
import { desktopRequest, setSSHConnectionKey } from '../../services/desktopConnections'
import { useConnectedWorkStore } from '../../stores/useConnectedWorkStore'

/** Where a new project goes: a new folder (undefined) or an existing folder on this Mac. */
export type StartFolder = string | undefined

/**
 * The start page (#4439), laid out like Claude desktop: one line and the message box in the middle, with where it runs,
 * the folder (required on this Mac, #6198) and the model under it, and a small card of ways to bring existing work in. New project opens it
 * with no dialog; the first message creates the project (named by the server) and its first chat. A project with no
 * chats shows the same page with its own folder and model.
 */
/** A server or SSH machine this Mac app is connected to: a new project can be made there instead (#4491, #6258). */
export type StartServer = {
  id: string
  name: string
  online: boolean
  kind?: 'server' | 'ssh' | string
  sshTarget?: string
  sshUser?: string
  sshState?: string
  /** Why the SSH machine can't connect right now, in the server's words. */
  sshError?: string
  /** The key file it connects with; when it can't, the person can choose it again (#6304). */
  sshKeyFile?: string
}

export function StartPage({ mode, place, projectId, projectFolder, canChooseFolder, servers = [], submitting = false, error, onSend, onBringInSetup, onChatImported, setupResults }: {
  mode: 'new' | 'project'
  /** Where it runs, as the server says: This Mac, or the server's name. */
  place: string
  /** Mode project: the project, for the model its first chat starts on. */
  projectId?: string
  /** Mode project: the project's own folder name, when it was made from a folder. */
  projectFolder?: string
  canChooseFolder: boolean
  /** Mode new: servers and SSH machines this Mac is connected to; choosing one makes the project there. */
  servers?: StartServer[]
  submitting?: boolean
  error?: string | null
  onSend: (text: string, folder: StartFolder, server?: StartServer, runsOn?: RunsOnSelection) => void
  /** Bring in a folder (#6160, #7241): its chats and its Claude Code, Codex and Cursor setup, offered once a folder is
   * chosen. Mode new creates the project from the folder first; it returns the results to show, or nothing when the
   * project opens. */
  onBringInSetup?: (ids: string[], folder?: string, server?: StartServer, chats?: { chats: LocalChat[]; claudeDir?: string; schedules?: MacSchedule[] }) => Promise<FolderSetupResult[] | void>
  /** Mode project: a chat brought in from the folder, to open as an agent. */
  onChatImported?: (chat: ImportedLocalChat) => void
  /** What a just-finished setup import brought in, shown once on the new project's page. */
  setupResults?: FolderSetupResult[]
}) {
  const [text, setText] = useState('')
  const [sheet, setSheet] = useState(false)
  const [connectSSHOpen, setConnectSSHOpen] = useState(false)
  const [keyError, setKeyError] = useState('')
  // Remove an SSH machine from this Mac (owner, 8 Dec: remove and add it again to test the whole flow). Its projects
  // and AgentWorks stay on the machine; connecting it again shows them.
  const [removing, setRemoving] = useState<string | null>(null)
  const removeMachine = async (connectionId: string) => {
    setKeyError('')
    try {
      await desktopRequest(`/${encodeURIComponent(connectionId)}`, 'DELETE')
      setRemoving(null)
      if (server?.id === connectionId) setServer(undefined)
      await useConnectedWorkStore.getState().refresh(true)
    } catch (cause) {
      setKeyError(cause instanceof Error ? cause.message : 'Could not remove that machine.')
    }
  }
  const chooseSSHKey = async (connectionId: string) => {
    const picked = await window.electronAPI?.pickSSHKeyFile?.().catch(() => null)
    if (!picked) return
    setKeyError('')
    try {
      await setSSHConnectionKey(connectionId, picked)
      await useConnectedWorkStore.getState().refresh(true)
    } catch (cause) {
      setKeyError(cause instanceof Error ? cause.message : 'Could not use that key file.')
    }
  }
  const [summaryClosed, setSummaryClosed] = useState(false)
  // Required on this Mac and SSH machines (owner, 7 Dec): nothing is picked for the person.
  const [choice, setChoice] = useState<FolderChoiceValue>(null)
  const folder: StartFolder = choice && choice !== 'new' ? choice : undefined
  const [menu, setMenu] = useState<'place' | false>(false)
  const [server, setServer] = useState<StartServer>()
  // New project on this Mac (or an SSH machine): the model and login the person picked (#6225).
  const [runsOn, setRunsOn] = useState<RunsOnSelection>()
  const [model, setModel] = useState<{ display_label?: string; reasoning_effort?: string }>()
  const under = useRef<HTMLDivElement>(null)
  const input = useRef<HTMLTextAreaElement>(null)
  useEffect(() => { input.current?.focus() }, [])
  // Keep selected server synced with live online/offline status from store.
  const liveServer = server ? (servers.find(entry => entry.id === server.id) || server) : undefined
  const isSSH = liveServer?.kind === 'ssh'
  const sshServers = servers.filter(entry => entry.kind === 'ssh')
  const onlineServers = servers.filter(entry => entry.kind !== 'ssh')
  // The server says which CLI and model the first chat starts on.
  useEffect(() => {
    let active = true
    if (mode === 'project' && projectId) void agentApi.getAgentProfileChatModelState('work', projectId).then(data => { if (active) setModel(data.new_chat_model) }).catch(() => {})
    // New project: the model a new project starts on.
    else if (mode === 'new') { setModel(undefined); void api.get('/api/agent-profiles/work/chat-models', { connection: liveServer?.id }).then(({ data }) => { if (active) setModel(data?.new_chat_model) }).catch(() => {}) }
    return () => { active = false }
  }, [mode, projectId, liveServer?.id])
  useEffect(() => {
    if (!menu) return
    const close = (event: MouseEvent) => { if (!under.current?.contains(event.target as Node)) setMenu(false) }
    const escape = (event: KeyboardEvent) => { if (event.key === 'Escape') setMenu(false) }
    document.addEventListener('mousedown', close)
    document.addEventListener('keydown', escape)
    return () => { document.removeEventListener('mousedown', close); document.removeEventListener('keydown', escape) }
  }, [menu])
  const supportsFolderAndImport = mode === 'new' && canChooseFolder && (!liveServer || isSSH)
  const scan = useFolderSetupScan(onBringInSetup && supportsFolderAndImport && folder ? { folder } : null, isSSH ? liveServer?.id : undefined)
  // A project with no chats: its own folder's setup, or another folder the person picks (#6205).
  const project = useProjectSetupImport(mode === 'project' && onBringInSetup ? projectId : undefined, projectFolder || 'this folder', onChatImported ? { onImported: onChatImported } : undefined)
  // Mode new: the chosen folder's chats, or those in another Claude folder, in the same sheet (#7241).
  const claude = useClaudeFolderChoice(isSSH && liveServer ? { id: liveServer.id, name: liveServer.name } : undefined)
  // A new project on an SSH machine also gets the Mac's Claude schedules that map to its folder (#7280).
  const newMacSchedules = useMacSchedules(sheet && isSSH && folder ? folder : undefined, isSSH ? liveServer?.name : undefined)
  const newChats = useFolderChats(sheet && folder ? { root_path: folder, ...(claude.claudeDir ? { claude_dir: claude.claudeDir } : {}) } : null, isSSH ? liveServer?.id : undefined)
  const setupFolder = mode === 'new' ? (folder ? folderName(folder) : '') : projectFolder || ''
  // Mode new on this Mac or an SSH machine: Send waits for a folder choice; an online server project needs none.
  const folderNeeded = supportsFolderAndImport && choice === null
  const send = () => {
    if (text.trim() && !submitting && !folderNeeded) {
      onSend(text.trim(), supportsFolderAndImport ? folder : undefined, liveServer, supportsFolderAndImport ? runsOn : undefined)
    }
  }
  const pickPlace = (next?: StartServer) => {
    if (next?.id !== server?.id) {
      setChoice(null)
      setRunsOn(undefined)
    }
    setServer(next)
    setMenu(false)
    input.current?.focus()
  }
  const pill = 'inline-flex items-center gap-1.5 rounded-md px-2 py-1 text-sm text-muted-foreground'
  const item = 'flex w-full items-center gap-2.5 rounded-lg px-3 py-2 text-left text-sm text-foreground hover:bg-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'
  const sub = 'block text-xs text-muted-foreground'
  const machine = desktopLabels()
  const displayPlace = place === 'This Mac' ? machine.ThisComputer : place
  // Where it runs (#6841): this computer, then the place chosen, then the rest, at most four; More places has them all.
  const choosesPlace = mode === 'new' && (servers.length > 0 || canChooseFolder)
  // A machine connected a moment ago may not be in the list yet.
  const placeServers = liveServer && !servers.some(entry => entry.id === liveServer.id) ? [liveServer, ...servers] : servers
  const awayLine = `Keeps going with ${machine.yourComputer} closed`
  const placeCards: PlaceCard[] = [
    { id: 'mac', kind: 'mac', name: displayPlace, line: place === 'This Mac' ? `While ${machine.yourComputer} is on` : 'Runs on the server', browser: place === 'This Mac' ? undefined : PLACE_BROWSER.online },
    ...[...placeServers].sort((a, b) => Number(b.id === server?.id) - Number(a.id === server?.id) || Number(b.online) - Number(a.online)).slice(0, 3)
      .sort((a, b) => placeServers.indexOf(a) - placeServers.indexOf(b))
      .map(entry => ({ id: entry.id, kind: entry.kind === 'ssh' ? 'ssh' as const : 'online' as const, name: entry.name, line: entry.online ? awayLine : 'Can’t be reached right now', unavailable: !entry.online })),
  ]
  const imports = (liveServer && !isSSH) ? [] : [
    // One step for a folder's chats and setup (#7241).
    mode === 'new' && folder && onBringInSetup && supportsFolderAndImport && { key: 'bring', icon: Sparkles, label: 'Bring in this folder', line: `${folderName(folder)}${isSSH && liveServer ? ` on ${liveServer.name}` : ''}: its chats${scan?.summary ? `, ${scan.summary}` : ' and setup'}`, run: () => setSheet(true) },
    mode === 'project' && onBringInSetup && { key: 'bring', icon: Sparkles, label: 'Bring in this folder', line: `${setupFolder || 'This folder'}: its chats${project.own?.summary ? `, ${project.own.summary}` : ' and setup'}`, run: project.open },
  ].filter(Boolean) as { key: string; icon: typeof Sparkles; label: string; line: string; run: () => void }[]
  return <div className="flex h-full min-h-0 w-full flex-col items-center justify-center gap-4 overflow-y-auto p-6 text-left" data-testid="work-start-page">
    {project.sheet}
    {sheet && scan && onBringInSetup && <FolderSetupSheet folder={setupFolder} scan={scan} macSchedules={isSSH ? newMacSchedules : undefined} machineName={isSSH ? liveServer?.name : undefined}
      chats={{ ...newChats, claudeFolder: claude.claudeDir, onClaudeFolder: claude.setClaudeDir, onBrowseClaude: claude.onBrowseClaude }}
      onImport={(ids, chats, schedules) => onBringInSetup(ids, mode === 'new' ? folder : undefined, isSSH ? liveServer : undefined, { chats, claudeDir: claude.claudeDir, schedules })} onClose={() => { setSheet(false); claude.setClaudeDir(undefined) }} />}
    {claude.picker}
    {connectSSHOpen && <ConnectSSHModal
      onConnected={conn => {
        setConnectSSHOpen(false)
        pickPlace({ id: conn.id, name: conn.name, online: true, kind: 'ssh', sshTarget: conn.ssh?.target, sshUser: conn.ssh?.remote_user, sshState: 'online' })
      }}
      onClose={() => setConnectSSHOpen(false)}
    />}
    {setupResults && setupResults.length > 0 && !summaryClosed && <FolderSetupSummary folder={setupFolder || 'the folder'} results={setupResults} onClose={() => setSummaryClosed(true)} />}
    {/* Like Claude desktop: the box sits in the middle under one line, with the folder choice right under it (owner, 7 Dec). */}
    <h1 className="text-center text-xl font-medium text-foreground">What should we work on?</h1>
    {choosesPlace && placeServers.length > 0 && <div className="w-full max-w-3xl">
      <p className="mb-1.5 text-xs text-muted-foreground">Runs on</p>
      <PlaceCards places={placeCards} value={liveServer?.id ?? 'mac'} onPick={id => pickPlace(placeServers.find(entry => entry.id === id))} />
    </div>}
    <div className="w-full max-w-3xl">
      <form data-chat-composer-card="" onSubmit={event => { event.preventDefault(); send() }} className="flex items-end gap-2 rounded-2xl border border-border bg-background py-2 pl-4 pr-2 shadow-sm">
        <textarea ref={input} name="new-project-input" value={text} onChange={event => setText(event.target.value)} rows={1} disabled={submitting}
          onKeyDown={event => { if (event.key === 'Enter' && !event.shiftKey && !event.nativeEvent.isComposing) { event.preventDefault(); send() } }}
          placeholder="Describe a task or ask a question" aria-label="Your first message" data-testid={TID.NEW_PROJECT_INPUT}
          className="max-h-60 min-h-8 flex-1 resize-none bg-transparent py-1.5 text-[15px] text-foreground outline-none [field-sizing:content] placeholder:text-muted-foreground" />
        <ChatComposerSendButton type="submit" data-testid={TID.NEW_PROJECT_SEND} aria-label="Send" disabled={!text.trim() || submitting || folderNeeded}
          className="h-8 w-8 shrink-0 rounded-full">{submitting ? <Loader2 className="h-4 w-4 animate-spin" /> : <ArrowUp className="h-4 w-4" />}</ChatComposerSendButton>
      </form>
      <div ref={under} className="relative mt-1.5 flex flex-wrap items-center gap-1">
        {choosesPlace
          ? <button type="button" aria-expanded={menu === 'place'} onClick={() => setMenu(menu === 'place' ? false : 'place')} className={`${pill} hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring`} data-testid={TID.NEW_PROJECT_LOCATION}>{servers.length > 0 ? 'More places' : 'Add a machine'}<ChevronDown className="h-3 w-3" /></button>
          : <span data-testid={TID.NEW_PROJECT_LOCATION} className={pill} title={place === 'This Mac' ? `Runs on ${machine.thisComputer} while it is on and awake` : `Runs on ${place}`}>{place === 'This Mac' ? <Laptop className="h-3.5 w-3.5" /> : <Server className="h-3.5 w-3.5" />}{displayPlace}</span>}
        {mode === 'project' ? projectFolder && <span data-testid={TID.NEW_PROJECT_FOLDER} className={pill} title="This project's folder"><Folder className="h-3.5 w-3.5" />{projectFolder}</span>
          : supportsFolderAndImport && <FolderChoice value={choice} connection={isSSH ? liveServer?.id : undefined} machineName={isSSH ? liveServer?.name : undefined} onChange={next => { setChoice(next); input.current?.focus() }} />}
        {folderNeeded && <span className="text-xs text-muted-foreground">Pick where this project lives to send</span>}
        {supportsFolderAndImport ? <span className="ml-auto"><NewProjectModelChip fallbackLabel={model?.display_label} connection={isSSH ? liveServer?.id : undefined} machineLabel={isSSH ? liveServer?.name : undefined} onChange={setRunsOn} /></span>
          : model?.display_label && <span className={`${pill} ml-auto`} title="The model a new chat starts on; change it in the chat's message box">{model.display_label}{model.reasoning_effort && <span className="capitalize">{model.reasoning_effort}</span>}</span>}
        {menu === 'place' && <div role="menu" className="absolute bottom-full left-0 z-30 mb-1.5 max-h-[min(70vh,34rem)] w-80 overflow-y-auto rounded-xl border border-border bg-popover p-1.5 text-popover-foreground shadow-xl">
          <button type="button" role="menuitem" className={item} onClick={() => pickPlace(undefined)}><Laptop className="h-4 w-4 shrink-0 text-muted-foreground" /><span className="min-w-0 flex-1">{displayPlace}<span className={sub}>Runs on {machine.thisComputer} while it is on and awake</span></span>{!liveServer && <Check className="h-4 w-4 shrink-0" />}</button>
          {(canChooseFolder || sshServers.length > 0) && <>
            <div className="mx-2 my-1 border-t border-border" />
            <p className="px-3 pb-1 pt-1 text-xs text-muted-foreground">SSH machines</p>
            {sshServers.map(entry => <div key={entry.id}>
              <div className="group/machine flex items-center">
              <button type="button" role="menuitem" disabled={!entry.online} className={`${item} min-w-0 flex-1 disabled:opacity-50`} onClick={() => pickPlace(entry)}><Server className="h-4 w-4 shrink-0 text-muted-foreground" /><span className="min-w-0 flex-1"><span className="block truncate">{entry.name}</span><span className={sub}>{entry.online ? (entry.sshUser && entry.sshTarget ? `${entry.sshUser} · always on over SSH` : 'Always on over SSH') : entry.sshError ? `Can't connect: ${entry.sshError}` : entry.sshState === 'reconnecting' ? 'Reconnecting SSH tunnel…' : 'SSH machine unreachable right now'}</span></span>{liveServer?.id === entry.id && <Check className="h-4 w-4 shrink-0" />}</button>
              <button type="button" aria-label={`Remove ${entry.name}`} title={`Remove ${entry.name} from this Mac`} onClick={() => setRemoving(removing === entry.id ? null : entry.id)}
                className="grid h-8 w-8 shrink-0 place-items-center rounded-md text-muted-foreground hover:bg-muted hover:text-destructive focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring [@media(hover:hover)]:opacity-0 group-hover/machine:opacity-100 focus-visible:opacity-100"><Trash2 className="h-3.5 w-3.5" /></button>
              </div>
              {removing === entry.id && <div className="mx-2 mb-1.5 rounded-lg border border-border p-2.5 text-xs">
                <p className="text-muted-foreground">Remove {entry.name} from {machine.thisComputer}? Its projects and AgentWorks stay on {entry.name}; connect it again to see them.</p>
                <div className="mt-2 flex gap-1.5">
                  <button type="button" onClick={() => void removeMachine(entry.id)} className="rounded-md bg-destructive px-2.5 py-1 text-destructive-foreground hover:opacity-90">Remove</button>
                  <button type="button" onClick={() => setRemoving(null)} className="rounded-md border border-border px-2.5 py-1 hover:bg-muted">Cancel</button>
                </div>
              </div>}
              {/* A machine saved with a key file that moved: choose it again here (#6304). */}
              {!entry.online && entry.sshKeyFile && window.electronAPI?.pickSSHKeyFile && <button type="button" className="mb-1 ml-9 rounded-md border border-border px-2.5 py-1 text-xs hover:bg-muted" onClick={() => void chooseSSHKey(entry.id)}>Choose key file…</button>}
            </div>)}
            {keyError && <p role="alert" className="px-3 pb-1 text-xs text-destructive">{keyError}</p>}
            {canChooseFolder && <button type="button" role="menuitem" className={`${item} text-primary`} onClick={() => { setMenu(false); setConnectSSHOpen(true) }}><Plus className="h-4 w-4 shrink-0" /><span className="min-w-0 flex-1">Connect SSH machine…<span className={sub}>Use a Linux machine or VPS over SSH</span></span></button>}
          </>}
          {onlineServers.length > 0 && <>
            <div className="mx-2 my-1 border-t border-border" />
            <p className="px-3 pb-1 pt-1 text-xs text-muted-foreground">Online</p>
            {onlineServers.map(entry => <button key={entry.id} type="button" role="menuitem" disabled={!entry.online} className={`${item} disabled:opacity-50`} onClick={() => pickPlace(entry)}><Cloud className="h-4 w-4 shrink-0 text-muted-foreground" /><span className="min-w-0 flex-1"><span className="block truncate">{entry.name}</span><span className={sub}>{entry.online ? 'Always on; your team can join' : 'Not reachable right now'}</span></span>{liveServer?.id === entry.id && <Check className="h-4 w-4 shrink-0" />}</button>)}
          </>}
        </div>}
      </div>
      {error && <p role="alert" className="mt-2 text-sm text-destructive">{error}</p>}
    </div>
    {imports.length > 0 && <div className="w-full max-w-sm rounded-xl border border-border bg-background p-1.5 shadow-sm" aria-label="Bring existing work">
      {imports.map(entry => <button key={entry.key} type="button" onClick={entry.run} className={item}><entry.icon className="h-4 w-4 shrink-0 text-muted-foreground" /><span>{entry.label}…<span className={sub}>{entry.line}</span></span></button>)}
    </div>}
  </div>
}
