import { useEffect, useRef, useState } from 'react'
import { ArrowUp, ChevronDown, Cloud, Download, Folder, FolderPlus, Laptop, Loader2, MessageSquarePlus, Plus, Server, Sparkles, Trash2, X } from 'lucide-react'
import { hasProjectRoute, isMacRelay, linkedProjectAt } from './existingProjectRoutes'
import { FolderChoice, folderName, type FolderProject, type FolderChoiceValue } from './FolderChoice'
import { NewProjectModelChip } from './NewProjectModelChip'
import { ContinueClaudeSessionSheet, useClaudeSessions } from './ContinueClaudeSession'
import { MachineChatsImportPanel, type MachineChatsImportResult } from './MachineChatsImportPanel'
import type { RunsOnSelection } from './RunsOnPicker'
import api, { agentApi } from '../../services/api'
import { ChatComposerSendButton } from '../../components/chat/ChatComposer'
import ModalPortal from '../../components/ui/ModalPortal'
import { TID } from '../../testids'
import { desktopLabels } from '../../utils/desktopPlatform'
import { FolderSetupSheet, FolderSetupSummary, useClaudeFolderChoice, useFolderChats, useFolderSetupScan, useMacSchedules, useProjectSetupImport, type FolderSetupResult, type MacSchedule } from './FolderSetup'
import type { ImportedLocalChat, LocalChat } from './LocalChatPicker'
import { ConnectSSHModal } from './ConnectSSHModal'
import { PLACE_BROWSER, PlaceCards, type PlaceCard } from './PlaceCards'
import { WhoWorksHereChip, whoWorksHereEmpty, type WhoWorksHere } from './WhoWorksHereChip'
import { desktopRequest, setSSHConnectionKey } from '../../services/desktopConnections'
import { useConnectedWorkStore } from '../../stores/useConnectedWorkStore'
import { openAppProduct } from '../../utils/appNavigation'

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
}

export function StartPage({ projects, defaultProjectId, onThread, onImportDone, mode, place, projectId, projectFolder, canChooseFolder, servers = [], submitting = false, error, onSend, onBringInSetup, onChatImported, setupResults }: {
  projects?: FolderProject[]
  /** Mode new: project to pre-select when switching to Existing project. */
  defaultProjectId?: string
  onThread?: (text: string, project: FolderProject, runsOn?: RunsOnSelection) => void
  /** Mode new: called when the person opens a project imported from Claude. */
  onImportDone?: (projectId?: string, connectionId?: string) => void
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
  onSend: (text: string, folder: StartFolder, server?: StartServer, runsOn?: RunsOnSelection, newFolder?: boolean, whoWorksHere?: WhoWorksHere) => void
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
      if (server?.id === connectionId) pickPlace(undefined)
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
  const [startMode, setStartMode] = useState<'new' | 'existing'>('new')
  const [claudeImportOpen, setClaudeImportOpen] = useState(false)
  const [importedProjectId, setImportedProjectId] = useState<string | null>(null)
  // Default to a new folder on this Mac and SSH machines so Send works immediately (#7310);
  // the request carries no folder and the server creates and names it from the first message.
  const [target, setTarget] = useState<FolderProject>()
  const [choice, setChoice] = useState<FolderChoiceValue>('new')
  const folder: StartFolder = choice && choice !== 'new' ? choice : undefined
  const [menu, setMenu] = useState<'place' | false>(false)
  const [server, setServer] = useState<StartServer>()
  const hasProjects = mode === 'new' && Boolean(projects && projects.length > 0)
  const isExisting = hasProjects && startMode === 'existing'
  useEffect(() => {
    if (startMode === 'existing' && !hasProjects) {
      setStartMode('new')
      setTarget(undefined)
    }
  }, [startMode, hasProjects])
  // New project on this Mac (or an SSH machine): the model and login the person picked (#6225).
  const [runsOn, setRunsOn] = useState<RunsOnSelection>()
  const [model, setModel] = useState<{ display_label?: string; reasoning_effort?: string }>()
  // Who works here (#8127): Just me until the person picks Teams or people; the server adds them after making it.
  const [who, setWho] = useState<WhoWorksHere>({ teams: [], people: [] })
  const projectCount = projects?.length
  useEffect(() => {
    if (mode === 'new' && projectCount !== undefined) console.info('[CREW_PLACE]', { event: 'new_picker', projects: projectCount, machines: servers.length })
  }, [mode, projectCount, servers.length])
  const under = useRef<HTMLDivElement>(null)
  const input = useRef<HTMLTextAreaElement>(null)
  useEffect(() => { input.current?.focus() }, [])
  // Keep selected server synced with live online/offline status from store.
  const liveServer = server ? (servers.find(entry => entry.id === server.id) || server) : undefined
  const isSSH = liveServer?.kind === 'ssh'
  const sshServers = servers.filter(entry => entry.kind === 'ssh')
  // The server says which CLI and model the first chat starts on.
  useEffect(() => {
    let active = true
    setModel(undefined)
    if (target) void agentApi.getAgentProfileChatModelState('work', target.id, target.connection).then(data => { if (active) setModel(data.new_chat_model) }).catch(() => {})
    else if (mode === 'project' && projectId) void agentApi.getAgentProfileChatModelState('work', projectId).then(data => { if (active) setModel(data.new_chat_model) }).catch(() => {})
    // New project: the model a new project starts on.
    else if (mode === 'new') { void api.get('/api/agent-profiles/work/chat-models', { connection: liveServer?.id }).then(({ data }) => { if (active) setModel(data?.new_chat_model) }).catch(() => {}) }
    return () => { active = false }
  }, [mode, projectId, liveServer?.id, target])
  useEffect(() => {
    if (!claudeImportOpen) return
    const escape = (event: KeyboardEvent) => { if (event.key === 'Escape') setClaudeImportOpen(false) }
    document.addEventListener('keydown', escape)
    return () => document.removeEventListener('keydown', escape)
  }, [claudeImportOpen])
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
  // An existing project on this Mac picked in New: bring in its folder's chats and setup too (owner, 15 Dec).
  const localTarget = mode === 'new' && target && !target.connection ? target : undefined
  const project = useProjectSetupImport(mode === 'project' && onBringInSetup ? projectId : localTarget?.id, mode === 'project' ? projectFolder || 'this folder' : localTarget?.name || 'this folder',
    mode === 'project' ? (onChatImported ? { onImported: onChatImported } : undefined)
      : localTarget ? { onImported: chat => openAppProduct({ surface: 'work', id: localTarget.id, agent: chat.conversation_key.split(':chat:')[1] }) } : undefined)
  // Mode new: the chosen folder's chats, or those in another Claude folder, in the same sheet (#7241).
  const claude = useClaudeFolderChoice(isSSH && liveServer ? { id: liveServer.id, name: liveServer.name } : undefined)
  // A new project on an SSH machine also gets the Mac's Claude schedules that map to its folder (#7280).
  const newMacSchedules = useMacSchedules(sheet && isSSH && folder ? folder : undefined, isSSH ? liveServer?.name : undefined)
  const newChats = useFolderChats(sheet && folder ? { root_path: folder, ...(claude.claudeDir ? { claude_dir: claude.claudeDir } : {}) } : null, isSSH ? liveServer?.id : undefined)
  const setupFolder = mode === 'new' ? (folder ? folderName(folder) : '') : projectFolder || ''
  const targetAvailable = !target || hasProjectRoute(target, projects ?? [])
  const relayTarget = target && !isSSH && isMacRelay(target)
  // A chosen project runs only where it lives: this Mac and its linked copies (owner, 15 Dec).
  const targetHome = target?.home || target
  const currentHome = targetHome && !targetHome.connection ? projects?.find(p => !p.connection && p.id === targetHome.id) : undefined
  const targetPlaces = targetHome ? new Set(targetHome.connection ? [targetHome.connection] : ['mac', ...(currentHome?.copies || []).map(copy => copy.connection)]) : undefined
  const placeOffline = Boolean(liveServer && !liveServer.online)
  // A new project made online (on this server, or on a server this Mac is connected to) can start with people. One made
  // on this Mac can too (#8127 Phase 4): it is shared through the first server this Mac is connected to, which lists the
  // Teams and people; the Mac adds the picks there after making it. An SSH machine's project stays Just me.
  const makesOnline = mode === 'new' && !target && (liveServer ? !isSSH : !canChooseFolder && place !== 'This Mac')
  const macShareServer = mode === 'new' && !target && !liveServer && place === 'This Mac' ? servers.find(entry => entry.kind !== 'ssh' && entry.online) : undefined
  const send = () => {
    if (text.trim() && !submitting && !placeOffline) {
      if (target) {
        if (!targetAvailable) return
        const route = isSSH ? 'ssh' : relayTarget ? 'mac_relay' : target.connection ? 'cloud' : 'current_workspace'
        console.info('[CREW_PLACE]', { event: 'existing_project_target', trigger: 'new_target', route, project: target.id, connection: target.connection || 'current' })
        onThread?.(text.trim(), target, localTarget ? runsOn : undefined)
        return
      }
      const makeNewFolder = supportsFolderAndImport && choice === 'new'
      const args = [text.trim(), supportsFolderAndImport ? folder : undefined, liveServer, supportsFolderAndImport ? runsOn : undefined, makeNewFolder || undefined] as const
      if (makesOnline && !whoWorksHereEmpty(who)) onSend(...args, who)
      else if (macShareServer && !whoWorksHereEmpty(who)) onSend(...args, { ...who, server: macShareServer.id })
      else onSend(...args)
    }
  }
  const selectProject = (project: FolderProject) => {
    const next = project.connection ? servers.find(entry => entry.id === project.connection) : undefined
    setServer(next)
    setTarget(project)
    setSheet(false)
    setChoice('new')
    setRunsOn(undefined)
    setMenu(false)
    input.current?.focus()
  }
  const switchStartMode = (next: 'new' | 'existing') => {
    if (next === startMode) return
    console.info('[CREW_PLACE]', { event: 'start_mode', mode: next, projects: projects?.length ?? 0 })
    setMenu(false)
    setSheet(false)
    setRunsOn(undefined)
    if (next === 'existing') {
      const picked = (target && projects?.find(p => p.id === target.id && p.connection === target.connection))
        || (defaultProjectId && projects?.find(p => p.id === defaultProjectId))
        || projects?.[0]
      if (!picked) return
      setStartMode('existing')
      selectProject(picked)
      return
    }
    setStartMode('new')
    setTarget(undefined)
    setServer(undefined)
    setChoice('new')
    setWho({ teams: [], people: [] })
    input.current?.focus()
  }
  const pickPlace = (next?: StartServer) => {
    // With a project chosen, switching place switches to that project's copy there, not to a new project.
    if (targetHome && !targetHome.connection && next?.id !== server?.id) {
      if (!currentHome) return
      const destination = next ? linkedProjectAt(currentHome, next) : currentHome
      if (destination) {
        setTarget(destination)
        setRunsOn(undefined)
        setServer(next)
        setMenu(false)
        input.current?.focus()
      }
      return
    }
    if (next?.id !== server?.id) {
      setTarget(undefined)
      setStartMode('new')
      setSheet(false)
      setChoice('new')
      setRunsOn(undefined)
      setWho({ teams: [], people: [] })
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
  const activePlaceName = isExisting && target ? (relayTarget ? target.place : liveServer?.name || target.place || displayPlace) : (liveServer?.name || displayPlace)
  // The project sets the place. Changing it switches back to creating a project.
  const choosesPlace = mode === 'new' && (servers.length > 0 || canChooseFolder)
  // A machine connected a moment ago may not be in the list yet.
  const placeServers = liveServer && !servers.some(entry => entry.id === liveServer.id) ? [liveServer, ...servers] : servers
  const awayLine = `Keeps going with ${machine.yourComputer} closed`
  const allPlaceCards: PlaceCard[] = [
    { id: 'mac', kind: 'mac', name: displayPlace, line: place === 'This Mac' ? `While ${machine.yourComputer} is on` : 'Runs on the server', browser: place === 'This Mac' ? undefined : PLACE_BROWSER.online },
    ...placeServers.map(entry => ({
      id: entry.id,
      kind: entry.kind === 'ssh' ? 'ssh' as const : 'online' as const,
      name: entry.kind === 'ssh' ? entry.name : `Online · ${entry.name}`,
      line: entry.online
        ? (entry.kind === 'ssh' && entry.sshUser && entry.sshTarget ? `${entry.sshUser} · always on over SSH` : awayLine)
        : (entry.sshError ? `Can’t connect: ${entry.sshError}` : entry.sshState === 'reconnecting' ? 'Reconnecting SSH tunnel…' : 'Can’t be reached right now'),
      unavailable: !entry.online,
    })),
  ]
  // Continue a Claude Code session (owner, 15 Dec; SSH machine projects added #8767): on this Mac or connected SSH machines.
  const claudeHere = !liveServer || isSSH
  const claudeSessions = useClaudeSessions(claudeHere)
  const [claudeOpen, setClaudeOpen] = useState(false)
  const sshServerById = new Map(placeServers.filter(entry => entry.kind === 'ssh').map(entry => [entry.id, entry.name]))
  const claudeProject = mode === 'project' && projectId
    ? { id: projectId, name: projectFolder || 'this project', connectionId: isSSH ? liveServer?.id : undefined, machineName: isSSH ? liveServer?.name : 'This Mac' }
    : localTarget
      ? { id: localTarget.id, name: localTarget.name, connectionId: localTarget.connection && sshServerById.has(localTarget.connection) ? localTarget.connection : undefined, machineName: localTarget.connection ? (sshServerById.get(localTarget.connection) || localTarget.place) : 'This Mac' }
      : undefined
  const claudeProjects = (projects || [])
    .filter(p => !p.connection || sshServerById.has(p.connection))
    .map(p => ({
      id: p.id,
      name: p.name,
      connectionId: p.connection || undefined,
      machineName: p.connection ? (sshServerById.get(p.connection) || p.place) : 'This Mac',
    }))
  const placeCards = targetPlaces ? allPlaceCards.filter(card => targetPlaces.has(card.id)) : allPlaceCards
  const canImportFromClaude = mode === 'new' && !isExisting && supportsFolderAndImport
  const importConnId = isSSH && liveServer ? liveServer.id : 'local'
  const importMachineName = isSSH && liveServer ? liveServer.name : displayPlace
  const imports = (liveServer && !isSSH) ? [] : [
    // One step for a folder's chats and setup (#7241, #7267, #7293).
    mode === 'new' && !isExisting && folder && onBringInSetup && supportsFolderAndImport && { key: 'bring', icon: Sparkles, label: 'Bring in this folder', line: `${folderName(folder)}${isSSH && liveServer ? ` on ${liveServer.name}` : ''}: its chats${scan?.summary ? `, ${scan.summary}` : ' and setup'}`, run: () => setSheet(true) },
    canImportFromClaude && {
      key: 'import-claude',
      testId: TID.NEW_PROJECT_IMPORT_CLAUDE,
      icon: Download,
      label: 'Import from Claude',
      line: claudeSessions.length > 0 && !isSSH
        ? `Bring in Claude Code, Codex or Cursor chats on ${importMachineName}, or continue ${claudeSessions.length} live ${claudeSessions.length === 1 ? 'session' : 'sessions'}`
        : `Bring in recent Claude Code, Codex or Cursor chats on ${importMachineName} as projects`,
      run: () => {
        console.info('[CREW_PLACE]', { event: 'import_claude_open', place: importConnId })
        setImportedProjectId(null)
        setClaudeImportOpen(true)
      },
    },
    localTarget && { key: 'bring', icon: Sparkles, label: 'Bring in this folder', line: `${localTarget.name}: its chats${project.own?.summary ? `, ${project.own.summary}` : ' and setup'}`, run: project.open },
    (isExisting || mode === 'project') && claudeHere && claudeSessions.length > 0 && { key: 'claude', icon: Sparkles, label: 'Continue a Claude Code session', line: `${claudeSessions.length} recent from Claude Code and the Claude app`, run: () => setClaudeOpen(true) },
    mode === 'project' && onBringInSetup && { key: 'bring', icon: Sparkles, label: 'Bring in this folder', line: `${setupFolder || 'This folder'}: its chats${project.own?.summary ? `, ${project.own.summary}` : ' and setup'}`, run: project.open },
  ].filter(Boolean) as { key: string; testId?: string; icon: typeof Sparkles; label: string; line: string; run: () => void }[]
  const heading = mode === 'project'
    ? 'What should we work on?'
    : isExisting && target
      ? `New chat in ${target.name}`
      : 'Start a new project'
  const subheading = mode === 'project'
    ? undefined
    : isExisting
      ? 'Starts a fresh chat using this project’s folder, instructions and team.'
      : 'Your first message creates a new project and starts its first chat.'
  const placeholder = mode === 'project'
    ? 'Describe a task or ask a question'
    : isExisting && target
      ? `Ask or assign a task in ${target.name}…`
      : 'What is this project about? Describe your first task…'
  const existingCanSwitchPlace = isExisting && placeCards.length > 1
  return <div className="flex h-full min-h-0 w-full flex-col items-center justify-center gap-4 overflow-y-auto p-6 text-left" data-testid="work-start-page">
    {project.sheet}
    {claudeOpen && <ContinueClaudeSessionSheet sessions={claudeSessions} project={claudeProject} projects={claudeProjects} onClose={() => setClaudeOpen(false)} />}
    {claudeImportOpen && <ModalPortal>
      <div
        role="dialog"
        aria-modal="true"
        aria-label="Import from Claude"
        data-testid="new-project-import-claude-modal"
        className="fixed inset-0 z-50 flex items-center justify-center bg-overlay/50 p-4"
        onMouseDown={event => { if (event.target === event.currentTarget) setClaudeImportOpen(false) }}
      >
        <div className="flex max-h-[82vh] w-full max-w-xl flex-col overflow-hidden rounded-xl border border-border bg-card shadow-xl">
          <div className="flex items-start justify-between gap-2 border-b border-border px-4 py-3">
            <div className="min-w-0">
              <h2 className="text-sm font-semibold text-foreground">Import from Claude</h2>
              <p className="mt-0.5 text-xs text-muted-foreground">
                Bring in recent Claude Code, Codex, or Cursor chats from {importMachineName} into existing projects or new ones.
              </p>
            </div>
            <button
              type="button"
              onClick={() => setClaudeImportOpen(false)}
              aria-label="Close"
              className="rounded p-1 text-muted-foreground hover:bg-muted hover:text-foreground"
            >
              <X className="h-4 w-4" />
            </button>
          </div>
          <div className="min-h-0 flex-1 space-y-3 overflow-y-auto p-4">
            {claudeHere && claudeSessions.length > 0 && (
              <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-primary/35 bg-primary/5 px-3 py-2.5 text-xs">
                <div className="min-w-0 flex-1">
                  <p className="font-medium text-foreground">
                    {claudeSessions.length} live Claude Code {claudeSessions.length === 1 ? 'session' : 'sessions'} available
                  </p>
                  <p className="mt-0.5 text-muted-foreground">
                    Continue an active session in sync with Claude Code and the Claude app.
                  </p>
                </div>
                <button
                  type="button"
                  onClick={() => { setClaudeImportOpen(false); setClaudeOpen(true) }}
                  className="shrink-0 rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground hover:opacity-90"
                >
                  Continue live session…
                </button>
              </div>
            )}
            <MachineChatsImportPanel
              key={importConnId}
              connectionId={importConnId}
              machineName={importMachineName}
              online={!placeOffline}
              onReconnect={() => { void useConnectedWorkStore.getState().refresh(true) }}
              onImported={(result: MachineChatsImportResult) => {
                if (result.project_ids.length > 0) setImportedProjectId(result.project_ids[0])
              }}
            />
          </div>
          {importedProjectId && (
            <div className="flex items-center justify-end gap-2 border-t border-border px-4 py-2.5">
              <button type="button" onClick={() => setClaudeImportOpen(false)} className="rounded-md border border-border px-2.5 py-1 text-xs hover:bg-muted">
                Done
              </button>
              {onImportDone && (
                <button type="button" onClick={() => { setClaudeImportOpen(false); onImportDone(importedProjectId, importConnId === 'local' ? undefined : importConnId) }} className="rounded-md bg-primary px-3 py-1 text-xs font-medium text-primary-foreground hover:opacity-90">
                  Open project
                </button>
              )}
            </div>
          )}
        </div>
      </div>
    </ModalPortal>}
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
    {hasProjects && <div role="tablist" aria-label="Start mode" className="inline-flex items-center rounded-xl border border-border bg-muted/60 p-1">
      <button type="button" role="tab" aria-selected={!isExisting} data-testid={TID.NEW_MODE_NEW_PROJECT}
        onClick={() => switchStartMode('new')}
        className={`inline-flex items-center gap-1.5 rounded-lg px-3.5 py-1.5 text-sm font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring ${!isExisting ? 'bg-card text-foreground shadow-sm' : 'text-muted-foreground hover:text-foreground'}`}>
        <FolderPlus className="h-3.5 w-3.5" aria-hidden="true" />
        New project
      </button>
      <button type="button" role="tab" aria-selected={isExisting} data-testid={TID.NEW_MODE_EXISTING_PROJECT}
        onClick={() => switchStartMode('existing')}
        className={`inline-flex items-center gap-1.5 rounded-lg px-3.5 py-1.5 text-sm font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring ${isExisting ? 'bg-card text-foreground shadow-sm' : 'text-muted-foreground hover:text-foreground'}`}>
        <MessageSquarePlus className="h-3.5 w-3.5" aria-hidden="true" />
        Existing project
      </button>
    </div>}
    <div className="max-w-2xl text-center">
      <h1 className="text-xl font-medium text-foreground">{heading}</h1>
      {subheading && <p className="mt-1 text-xs text-muted-foreground">{subheading}</p>}
    </div>
    <div className="w-full max-w-2xl">
      {mode === 'new' && !isExisting && choosesPlace && <div className="mb-2.5 flex flex-wrap items-center gap-1.5 px-1" role="radiogroup" aria-label="Runs on" data-testid={TID.NEW_PROJECT_LOCATION}>
        <span className="mr-0.5 text-xs text-muted-foreground">Runs on</span>
        {allPlaceCards.map(card => {
          const selected = (liveServer?.id ?? 'mac') === card.id
          const Icon = card.kind === 'online' ? Cloud : card.kind === 'ssh' ? Server : Laptop
          return <button key={card.id} type="button" role="radio" aria-checked={selected}
            data-testid={TID.AGENT_PLACE} data-id={card.id}
            disabled={submitting}
            title={card.line}
            onClick={() => pickPlace(placeServers.find(entry => entry.id === card.id))}
            className={`inline-flex max-w-[15rem] items-center gap-1.5 rounded-lg border px-2.5 py-1 text-xs font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-50 ${
              selected
                ? 'border-primary/60 bg-primary/10 text-foreground'
                : 'border-border bg-card text-muted-foreground hover:bg-muted hover:text-foreground'
            } ${card.unavailable ? 'opacity-75' : ''}`}>
            <Icon className={`h-3.5 w-3.5 shrink-0 ${card.kind === 'online' ? 'text-sky-500' : ''}`} aria-hidden="true" />
            <span className="truncate">{card.name}</span>
            {card.unavailable && <span className="shrink-0 text-[10px] text-destructive">offline</span>}
          </button>
        })}
        {canChooseFolder && <button type="button" disabled={submitting}
          onClick={() => setConnectSSHOpen(true)}
          className="inline-flex items-center gap-1 rounded-lg border border-dashed border-border px-2.5 py-1 text-xs text-muted-foreground hover:border-primary/50 hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-50">
          <Plus className="h-3 w-3 shrink-0" aria-hidden="true" />Add SSH machine…
        </button>}
        {sshServers.length > 0 && <div ref={under} className="relative">
          <button type="button" aria-expanded={menu === 'place'} onClick={() => setMenu(menu === 'place' ? false : 'place')}
            className="inline-flex items-center gap-1 rounded-lg px-2 py-1 text-xs text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
            Manage SSH<ChevronDown className="h-3 w-3" aria-hidden="true" />
          </button>
          {menu === 'place' && <div role="region" aria-label="Manage SSH machines" className="absolute left-0 top-full z-30 mt-1.5 max-h-[min(40vh,22rem)] w-[min(22rem,80vw)] overflow-y-auto rounded-xl border border-border bg-popover p-2 text-popover-foreground shadow-xl [overflow-wrap:anywhere]">
            <p className="mb-1.5 px-1 text-xs font-medium text-muted-foreground">SSH machines</p>
            <div className="space-y-1">
              {sshServers.map(entry => <div key={entry.id} className="rounded-lg px-1 py-0.5">
                <div className="flex items-center justify-between gap-2 text-xs">
                  <span className="min-w-0 truncate text-foreground">{entry.name}{!entry.online ? ' · offline' : ''}</span>
                  <div className="flex shrink-0 items-center gap-1">
                    {!entry.online && entry.sshTarget && window.electronAPI?.pickSSHKeyFile && <button type="button" className="rounded-md border border-border px-2 py-0.5 text-xs hover:bg-muted" onClick={() => void chooseSSHKey(entry.id)}>Choose key file…</button>}
                    <button type="button" aria-label={`Remove ${entry.name}`} title={`Remove ${entry.name} from this Mac`} onClick={() => setRemoving(removing === entry.id ? null : entry.id)}
                      className="grid h-6 w-6 shrink-0 place-items-center rounded-md text-muted-foreground hover:bg-muted hover:text-destructive focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"><Trash2 className="h-3.5 w-3.5" /></button>
                  </div>
                </div>
                {removing === entry.id && <div className="mt-1 rounded-lg border border-border p-2 text-xs">
                  <p className="text-muted-foreground">Remove {entry.name} from {machine.thisComputer}? Its projects and AgentWorks stay on {entry.name}; connect it again to see them.</p>
                  <div className="mt-2 flex gap-1.5">
                    <button type="button" onClick={() => void removeMachine(entry.id)} className="rounded-md bg-destructive px-2.5 py-1 text-destructive-foreground hover:opacity-90">Remove</button>
                    <button type="button" onClick={() => setRemoving(null)} className="rounded-md border border-border px-2.5 py-1 hover:bg-muted">Cancel</button>
                  </div>
                </div>}
              </div>)}
            </div>
            {keyError && <p role="alert" className="mt-1.5 px-1 text-xs text-destructive">{keyError}</p>}
          </div>}
        </div>}
      </div>}
      <form data-chat-composer-card="" onSubmit={event => { event.preventDefault(); send() }} className="rounded-[var(--aw-composer-radius,1rem)] border border-border bg-card px-3.5 pb-2.5 pt-3 [box-shadow:var(--aw-composer-shadow)] focus-within:border-primary/55">
        <textarea ref={input} name="new-project-input" value={text} onChange={event => setText(event.target.value)} rows={2} disabled={submitting || placeOffline}
          onKeyDown={event => { if (event.key === 'Enter' && !event.shiftKey && !event.nativeEvent.isComposing) { event.preventDefault(); send() } }}
          placeholder={placeholder} aria-label="Your first message" data-testid={TID.NEW_PROJECT_INPUT}
          className="max-h-60 min-h-11 w-full resize-none bg-transparent text-[15px] text-foreground outline-none [field-sizing:content] placeholder:text-muted-foreground disabled:opacity-60" />
        <div className="mt-1.5 flex items-center justify-between gap-2">
          <div className="min-w-0 truncate text-xs text-muted-foreground">
            {mode === 'new' && (isExisting && target
              ? <span>Chat in <strong className="font-medium text-foreground">{target.name}</strong></span>
              : <span>Creates a <strong className="font-medium text-foreground">new project</strong> on {activePlaceName}</span>)}
          </div>
          <div className="flex shrink-0 items-center gap-2">
            <div className="min-w-0">
              {(supportsFolderAndImport && !target) || localTarget ? <NewProjectModelChip key={liveServer?.id ?? 'local'} fallbackLabel={model?.display_label} connection={isSSH ? liveServer?.id : undefined} machineLabel={isSSH ? liveServer?.name : undefined} onChange={setRunsOn} />
                : model?.display_label && <span className={pill} title="The model a new chat starts on; change it in the chat's message box">{model.display_label}{model.reasoning_effort && <span className="capitalize">{model.reasoning_effort}</span>}</span>}
            </div>
            <ChatComposerSendButton type="submit" data-testid={TID.NEW_PROJECT_SEND} aria-label="Send" disabled={!text.trim() || submitting || placeOffline || !targetAvailable}
              className="h-8 w-8 shrink-0 rounded-full">{submitting ? <Loader2 className="h-4 w-4 animate-spin" /> : <ArrowUp className="h-4 w-4" />}</ChatComposerSendButton>
          </div>
        </div>
      </form>
      <div className="relative mt-2.5 flex flex-wrap items-center gap-1.5 px-1 text-sm">
        {mode === 'project' ? projectFolder && <div className="flex items-center gap-1.5 text-muted-foreground" data-testid={TID.NEW_PROJECT_FOLDER} title="This project's folder">
          <Folder className="h-3.5 w-3.5 shrink-0" aria-hidden="true" /><span className="truncate">{projectFolder}</span>
        </div> : isExisting ? <div className="min-w-0 max-w-full text-muted-foreground" onClickCapture={() => setMenu(false)}>
          <FolderChoice value="new" projects={projects} projectsOnly selectedProject={target} disabled={submitting}
            onProject={selectProject}
            onChange={() => {}} />
          {target && !targetAvailable && <span role="alert" className="ml-2 text-xs text-destructive">Project unavailable. Choose another.</span>}
        </div> : supportsFolderAndImport && <div className="min-w-0 max-w-full text-muted-foreground" onClickCapture={() => setMenu(false)}>
          <FolderChoice value={choice} disabled={submitting}
            connection={isSSH ? liveServer?.id : undefined} machineName={isSSH ? liveServer?.name : undefined}
            onChange={next => {
              setTarget(undefined)
              setChoice(next)
              setSheet(Boolean(onBringInSetup && next && next !== 'new'))
              input.current?.focus()
            }} />
        </div>}
        {(mode === 'project' || isExisting || !choosesPlace) && <div ref={under} className="min-w-0 max-w-full">
          <button type="button" aria-label={`Runs on ${activePlaceName}`} disabled={!existingCanSwitchPlace || submitting} aria-expanded={menu === 'place'}
            onClick={() => setMenu(menu === 'place' ? false : 'place')} data-testid={TID.NEW_PROJECT_LOCATION}
            className="inline-flex max-w-full items-center gap-1.5 rounded-md px-2 py-1 text-sm text-muted-foreground enabled:hover:bg-muted focus-visible:ring-2 focus-visible:ring-ring">
            {liveServer && !relayTarget ? (isSSH ? <Server className="h-3.5 w-3.5 shrink-0" aria-hidden="true" /> : <Cloud className="h-3.5 w-3.5 shrink-0 text-sky-500" aria-hidden="true" />)
              : (relayTarget || place === 'This Mac' ? <Laptop className="h-3.5 w-3.5 shrink-0" aria-hidden="true" /> : <Server className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />)}
            <span className="min-w-0 max-w-xs truncate font-medium text-foreground" title={activePlaceName}>{activePlaceName}</span>
            {existingCanSwitchPlace && <ChevronDown aria-hidden="true" className="h-3 w-3 shrink-0" />}
          </button>
          {menu === 'place' && existingCanSwitchPlace && <div role="region" aria-label="Choose where this chat runs" className="absolute bottom-full left-0 z-30 mb-1.5 max-h-[min(40vh,22rem)] w-[min(24rem,80vw)] overflow-y-auto rounded-xl border border-border bg-popover p-1.5 text-popover-foreground shadow-xl [overflow-wrap:anywhere]">
            <p className="mb-2 text-xs text-muted-foreground">Runs on</p>
            <PlaceCards compact places={placeCards} value={liveServer?.id ?? 'mac'} onPick={id => pickPlace(placeServers.find(entry => entry.id === id))} />
          </div>}
        </div>}
        {(makesOnline || macShareServer) && <WhoWorksHereChip connection={liveServer?.id ?? macShareServer?.id} value={who} onChange={setWho} disabled={submitting} />}
        {placeOffline && liveServer && <div role="alert" className="w-full mt-2 rounded-xl border border-destructive/40 bg-destructive/5 p-3 text-xs">
          <p className="font-medium text-foreground">Can&apos;t reach {liveServer.name}{liveServer.sshError ? ` — ${liveServer.sshError}` : ''}.</p>
          <div className="mt-2 flex flex-wrap gap-2">
            {liveServer.sshTarget && window.electronAPI?.pickSSHKeyFile && <button type="button" className="rounded-md border border-border bg-card px-2.5 py-1 font-medium hover:bg-muted" onClick={() => void chooseSSHKey(liveServer.id)}>Choose key file…</button>}
            <button type="button" className="rounded-md bg-primary px-2.5 py-1 font-medium text-primary-foreground hover:opacity-90" onClick={() => pickPlace(undefined)}>Switch to {displayPlace}</button>
          </div>
        </div>}
      </div>
      {error && <p role="alert" className="mt-2 text-sm text-destructive">{error}</p>}
      {imports.length > 0 && !placeOffline && <div className="mt-3 rounded-xl border border-border bg-card p-1 shadow-sm" aria-label="Bring existing work">
        {imports.map(entry => <button key={entry.key} type="button" data-testid={entry.testId} onClick={entry.run} className={item}><entry.icon className="h-4 w-4 shrink-0 text-muted-foreground" /><span className="min-w-0 flex-1">{entry.label}…<span className={`${sub} truncate`}>{entry.line}</span></span></button>)}
      </div>}
    </div>
  </div>
}
