import { LaptopAccountsPanel } from '../../components/integrations/LaptopAccountsPanel'
import { useEffect, useState, type ReactNode } from 'react'
import { Check, Copy, Laptop, RefreshCw, Terminal, Folder, ArrowUp, X } from 'lucide-react'
import { Button } from '../../components/ui/Button'
import { SettingsCard } from '../../components/ui/SettingsCard'
import api, { getApiBaseUrl } from '../../services/api'
import { laptopSettingsEndpoint, laptopFoldersEndpoint } from '../../components/workspace/laptopAccess'
import { useChatStore } from '../../stores/useChatStore'
import { cliUpdateNeeded, localFileError, useLatestCliVersion, useLocalFileDevices, type LocalFileDevice } from './codeLocalFiles'
import { desktopRequest } from '../../services/desktopConnections'
import { workspaceGitApi } from '../../services/workspaceGit'
import { computerOS, unixCliInstallCommand, windowsDefenderNote, windowsInstallCommand } from '../../utils/computerInstall'
import { desktopLabels } from '../../utils/desktopPlatform'

function shellQuote(value: string) { return `'${value.replace(/'/g, "'\\''")}'` }

function CopyCommand({ command, label, disabled = false }: { command: string; label: string; disabled?: boolean }) {
  const [copied, setCopied] = useState(false)
  const [error, setError] = useState(false)
  useEffect(() => { setCopied(false); setError(false) }, [command])
  useEffect(() => {
    if (!copied) return
    const timer = window.setTimeout(() => setCopied(false), 2000)
    return () => window.clearTimeout(timer)
  }, [copied])
  const copy = async () => {
    try { await navigator.clipboard.writeText(command); setCopied(true); setError(false) }
    catch { setError(true) }
  }
  return <div>
    <div className={`flex items-start gap-2 rounded-md bg-muted/40 p-3 ${disabled ? 'opacity-50' : ''}`}>
      <code className="min-w-0 flex-1 whitespace-pre-wrap break-all font-mono text-[11px] leading-5">{command}</code>
      <Button size="icon" variant="ghost" disabled={disabled} aria-label={`Copy ${label}`} title={copied ? 'Copied' : 'Copy'} onClick={() => void copy()}>{copied ? <Check className="h-4 w-4 text-emerald-500" /> : <Copy className="h-4 w-4" />}</Button>
    </div>
    <span role="status" className="text-xs text-muted-foreground">{copied ? 'Copied. Paste into your computer’s terminal.' : error ? 'Could not copy. Select the command and copy it manually.' : ''}</span>
  </div>
}

function SetupStep({ number, title, children }: { number: number; title: string; children: ReactNode }) {
  return <div className="flex gap-3">
    <span aria-hidden="true" className="mt-0.5 flex h-6 w-6 shrink-0 items-center justify-center rounded-full border border-border bg-background text-xs font-medium text-muted-foreground">{number}</span>
    <div className="min-w-0 flex-1 space-y-2"><h4 className="text-sm font-medium">{title}</h4>{children}</div>
  </div>
}

// PowerShell single-quoted string: a quote inside is doubled.
function psQuote(value: string) { return `'${value.replace(/'/g, "''")}'` }
export function LaptopConnectionSetup({ connected }: { connected: boolean }) {
  const base = getApiBaseUrl() || window.location.origin
  const [platform, setPlatform] = useState(computerOS)
  const windows = platform === 'windows'
  const choices = platform === 'unknown' ? ['unix', 'windows'] : [windows ? 'windows' : 'unix']
  return <details className="group" open={!connected}>
    <summary className="flex cursor-pointer items-center gap-2 px-4 py-3 text-sm font-medium"><Terminal className="h-4 w-4 text-muted-foreground" />{connected ? 'Connect another computer' : 'Connect your computer'}<span className="ml-auto text-xs font-normal text-muted-foreground">macOS · Linux · Windows</span></summary>
    <div className="space-y-5 border-t border-border px-4 py-4">
      <div role="group" aria-label="Your computer" className="flex gap-1.5">
        <Button size="sm" variant={!windows && platform !== 'unknown' ? 'secondary' : 'ghost'} aria-pressed={!windows && platform !== 'unknown'} onClick={() => setPlatform('mac')}>macOS / Linux</Button>
        <Button size="sm" variant={windows ? 'secondary' : 'ghost'} aria-pressed={windows} onClick={() => setPlatform('windows')}>Windows</Button>
      </div>
      <p className="text-xs leading-5 text-muted-foreground">Run these commands on your own computer. Your model stays on this server; the CLI connects this computer. Already installed? Start at step 2.</p>
      <SetupStep number={1} title="Install the CLI">
        {choices.map(choice => <div key={choice} className="space-y-2">
          <p className="text-xs leading-5 text-muted-foreground">{choice === 'windows' ? 'Open PowerShell (not as administrator), paste this command, and press Enter.' : 'Open Terminal, paste this command, and press Enter.'}</p>
          <CopyCommand label={`${choice === 'windows' ? 'Windows' : 'macOS / Linux'} install command`} command={choice === 'windows' ? windowsInstallCommand(base) : unixCliInstallCommand(base, true)} />
          {choice === 'windows' && <p className="text-xs leading-5 text-muted-foreground">{windowsDefenderNote}</p>}
          <p className="text-xs text-muted-foreground">{choice === 'windows' ? 'Installs AgentWorks in %LOCALAPPDATA%\\agentworks and adds it to your PATH. Running commands on your computer needs Git for Windows (git-scm.com).' : 'Installs AgentWorks in ~/.local/bin.'}</p>
        </div>)}
      </SetupStep>
      <SetupStep number={2} title="Connect your computer once">
        {choices.map(choice => <CopyCommand key={choice} label={`${choice === 'windows' ? 'Windows' : 'macOS / Linux'} start command`} command={`agentworks start --server ${choice === 'windows' ? psQuote(base) : shellQuote(base)}`} />)}
        <p className="text-xs leading-5 text-muted-foreground">Run from any folder. Sign in with the same account you use here. AgentBridge and laptop access use the same CLI and saved login. No folder is shared automatically. It can stay connected in the background.</p>
      </SetupStep>
      <SetupStep number={3} title="Choose where to use it">
        <p className="text-xs leading-5 text-muted-foreground">Open Your computer, choose this computer for a project, then set its folders to Read or Read &amp; write. Terminal commands have a separate switch. You can use the same computer in several projects. <code>agentworks status</code> checks the connection; <code>agentworks stop</code> stops laptop access and pauses AgentBridge messaging. Detaching one chat leaves the laptop connection available.</p>
      </SetupStep>
    </div>
  </details>
}

// What the person sees after pressing Check connection.
function connectionNote(listed: LocalFileDevice[], chosen: string) {
  if (chosen) return listed.some(item => item.device_id === chosen) ? `${chosen} is connected.` : `${chosen} is not connected. Run agentworks start on that computer.`
  return listed.length ? `Connected: ${listed.map(item => item.device_id).join(', ')}. Choose it above.` : 'No computer is connected yet. Open Connect a computer below.'
}

interface LaptopFolder { id: string; path: string; access: 'read' | 'write' }
interface LaptopSettings { device_id: string; folders: LaptopFolder[]; commands: boolean }
interface LaptopDirectory { path: string; parent: string; folders: string[] }

/** The backend owns grants. No project manifest or browser preference grants laptop access. */
/** thisMac: the saved server connection of a server project opened in the Mac app. The panel then uses this Mac as
 * the computer (the app connects itself, no setup), picks folders in Finder and offers a copy of the project's repo
 * found on this Mac (owner, 27 Nov). */
export function CodeLocalFilesSettings({ sessionId, thisMac }: { sessionId?: string; workspaceName?: string; thisMac?: string }) {
  const tab = useChatStore(state => Object.values(state.chatTabs).find(item => item.sessionId === sessionId))
  const project = tab?.metadata?.agentProfileProjectId
  const profile = tab?.metadata?.agentProfileId
  const endpoint = laptopSettingsEndpoint(profile, project)
  const [computerSetupOpen, setComputerSetupOpen] = useState(false)
  const [settings, setSettings] = useState<LaptopSettings>({ device_id: '', folders: [], commands: false })
  const [directory, setDirectory] = useState<LaptopDirectory>()
  const [path, setPath] = useState('')
  const [folderFilter, setFolderFilter] = useState('')
  const [showHidden, setShowHidden] = useState(false)
  const [error, setError] = useState<string>()
  const [busy, setBusy] = useState(false)
  const [loaded, setLoaded] = useState(false)
  const [checkNote, setCheckNote] = useState<string>()
  const { devices, error: deviceError, refreshing, refresh } = useLocalFileDevices(Boolean(endpoint), tab?.metadata?.agentProfileWorkspace)
  const latest = useLatestCliVersion(Boolean(endpoint))
  const workspace = tab?.metadata?.agentProfileWorkspace
  const [mac, setMac] = useState<{ device_id: string; status: string }>()
  const [repoCopies, setRepoCopies] = useState<string[]>([])
  // "This Mac" / "This PC" / "This computer": the app's own computer, named for its platform.
  const here = desktopLabels()
  useEffect(() => {
    setMac(undefined)
    if (!thisMac) return
    let active = true
    const load = (method: 'GET' | 'POST') => void desktopRequest<{ device_id: string; status: string }>(`/${encodeURIComponent(thisMac)}/this-mac`, method)
      .then(result => { if (active) setMac(result) }).catch(cause => { if (active) setError(localFileError(cause)) })
    load('POST')
    const timer = window.setInterval(() => { if (!document.hidden) load('GET') }, 5000)
    return () => { active = false; window.clearInterval(timer) }
  }, [thisMac])
  useEffect(() => {
    setRepoCopies([])
    if (!thisMac || !workspace) return
    let active = true
    void workspaceGitApi.status(workspace).then(async repos => {
      const names = [...new Set(repos.map(repo => repo.github_repo).filter((name): name is string => Boolean(name)))]
      const found: string[] = []
      for (const name of names) found.push(...(await desktopRequest<{ paths: string[] }>(`/${encodeURIComponent(thisMac)}/checkout?repo=${encodeURIComponent(name)}`)).paths)
      if (active) setRepoCopies(found)
    }).catch(() => undefined)
    return () => { active = false }
  }, [thisMac, workspace])
  useEffect(() => {
    let active = true
    setLoaded(false); setDirectory(undefined); setSettings({ device_id: '', folders: [], commands: false }); setError(undefined)
    if (endpoint) void api.get<LaptopSettings>(endpoint, { skipSessionContext: true }).then(result => { if (active) { setSettings(result.data); setLoaded(true) } }).catch(cause => { if (active) setError(localFileError(cause)) })
    return () => { active = false }
  }, [endpoint])
  const device = devices.find(item => item.device_id === settings.device_id)
  const save = async (next: LaptopSettings) => {
    if (!endpoint) return
    setBusy(true); setError(undefined)
    try { const result = await api.put<LaptopSettings>(endpoint, next, { skipSessionContext: true }); setSettings(result.data); window.dispatchEvent(new Event('crew-laptop-settings-changed')); return true }
    catch (cause) { setError(localFileError(cause)); return false }
    finally { setBusy(false) }
  }
  const macOnline = Boolean(mac && devices.some(item => item.device_id === mac.device_id))
  // A server project you open on this Mac starts on this Mac: nothing to choose when you have no computer yet.
  useEffect(() => {
    if (thisMac && loaded && mac && macOnline && !settings.device_id && !busy) void save({ device_id: mac.device_id, folders: [], commands: false })
  }, [thisMac, loaded, mac?.device_id, macOnline, settings.device_id])
  const addFolder = async (path?: string, access: LaptopFolder['access'] = 'read') => {
    const chosen = path ?? await window.electronAPI?.pickWorkflowFolder?.()
    if (!chosen || settings.folders.some(folder => folder.path === chosen)) return
    await save({ ...settings, folders: [...settings.folders, { id: '', path: chosen, access }] })
  }
  const browse = async (next: string) => {
    setBusy(true); setError(undefined)
    try {
      const result = await api.get<LaptopDirectory>(laptopFoldersEndpoint(endpoint, settings.device_id, next), { skipSessionContext: true })
      setDirectory(result.data); setPath(result.data.path); setFolderFilter('')
    } catch (cause) { setError(localFileError(cause)) }
    finally { setBusy(false) }
  }
  // Folders starting with a dot are hidden unless asked for or searched for with a dot; the search matches anywhere in the name.
  const needle = folderFilter.trim().toLowerCase()
  const visibleFolders = (directory?.folders ?? []).filter(name => (showHidden || needle.startsWith('.') || !name.startsWith('.')) && (!needle || name.toLowerCase().includes(needle)))
  const join = (root: string, child: string) => `${root.replace(/[\\/]$/, '')}${root.includes('\\') ? '\\' : '/'}${child}`
  return <SettingsCard unboxed icon={<Laptop className="h-4 w-4 text-primary" />} title="Laptop access" description="Choose your computer and the folders this project can use.">
    <div className="space-y-4">
      <p className="text-xs leading-5 text-muted-foreground">{thisMac
        ? `This project runs on the server. These are your own folders on ${here.thisComputer} for it: only your chats here use them. Co-owners link their own. Schedules and Watchers use the main owner's own folders, while ${here.thisComputer.replace(/^this /, 'that ')} is online.`
        : "This project runs on the server. These are your own computer and folders for it: only your chats here use them, while AgentWorks is connected on that computer. Co-owners choose their own. Schedules use the main owner's own; people using the shared dashboard stay on the server. AgentBridge uses the same connection."}</p>
      {thisMac ? <div className="flex flex-wrap items-center gap-2 text-xs">
        <span role="status" className={`inline-flex items-center gap-1.5 rounded-full px-2 py-0.5 ${macOnline ? 'bg-emerald-500/10 text-emerald-700 dark:text-emerald-300' : 'bg-muted text-muted-foreground'}`}>
          <span aria-hidden="true" className={`h-1.5 w-1.5 rounded-full ${macOnline ? 'bg-emerald-500' : 'bg-muted-foreground'}`} />{macOnline ? `${here.ThisComputer} is online` : mac?.status === 'not_connected' ? `${here.ThisComputer} is not connected` : `Connecting ${here.thisComputer}…`}
        </span>
        {settings.device_id && mac && settings.device_id !== mac.device_id && <><span className="text-muted-foreground">Uses your computer {settings.device_id}.</span>
          <Button size="sm" variant="outline" disabled={busy || !macOnline} onClick={() => { setDirectory(undefined); void save({ device_id: mac.device_id, folders: [], commands: false }) }}>Use {here.thisComputer} instead</Button></>}
      </div> : <>
        <details className="rounded-lg border border-border p-3" onToggle={event => setComputerSetupOpen(event.currentTarget.open)}><summary className="cursor-pointer text-sm font-medium">Connect a computer</summary>{computerSetupOpen && <div className="mt-3"><LaptopAccountsPanel /></div>}</details>
        <label htmlFor="crew-laptop-device" className="block text-xs font-medium">Your computer</label>
        <select id="crew-laptop-device" value={settings.device_id} disabled={busy || !loaded} className="w-full rounded-md border border-border bg-background p-2 text-sm" onChange={event => { setDirectory(undefined); void save({ device_id: event.target.value, folders: [], commands: false }) }}>
          <option value="">No laptop access</option>
          {settings.device_id && !device && <option value={settings.device_id}>{settings.device_id} — Offline</option>}
          {devices.map(item => <option key={item.device_id} value={item.device_id}>{item.device_id}</option>)}
        </select>
        {settings.device_id && !device && <p role="status" className="text-xs text-muted-foreground">This computer is offline. Run <code>agentworks start</code> there. Server work continues.</p>}
      </>}
      {thisMac && mac && macOnline && settings.device_id === mac.device_id && repoCopies.filter(path => !settings.folders.some(folder => folder.path === path)).map(path => <div key={path} className="flex items-center gap-2 rounded-md border border-amber-500/30 bg-amber-500/10 p-3">
        <Folder className="h-4 w-4 shrink-0 text-muted-foreground" />
        <span className="min-w-0 flex-1 text-xs"><span className="block break-all font-medium">{path}</span><span className="text-muted-foreground">Same repo as this project, found on {here.thisComputer}</span></span>
        <Button size="sm" disabled={busy} onClick={() => void addFolder(path, 'write')}>Link, Read &amp; write</Button>
      </div>)}
      {/* This Mac is the Mac app itself, which updates itself: the CLI update line is for other computers (#4535). */}
      {settings.device_id !== mac?.device_id && cliUpdateNeeded(device, latest) && <p role="status" className="text-xs">Update once: <code>agentworks update</code>, then <code>agentworks stop</code> and <code>agentworks start</code>. Choose folders here.</p>}
      {settings.folders.map(folder => <div key={folder.id} className="flex items-center gap-2 rounded-md border border-border p-3">
        <Folder className="h-4 w-4 shrink-0 text-muted-foreground" /><span className="min-w-0 flex-1 break-all text-xs">{folder.path}</span>
        <select aria-label={`Access for ${folder.path}`} value={folder.access} disabled={busy || !device} className="rounded border border-border bg-background p-1 text-xs" onChange={event => void save({ ...settings, folders: settings.folders.map(item => item.id === folder.id ? { ...item, access: event.target.value as LaptopFolder['access'] } : item) })}>
          <option value="read">Read</option><option value="write">Read &amp; write</option>
        </select>
        <Button size="icon" variant="ghost" aria-label={`Remove ${folder.path}`} disabled={busy} onClick={() => void save({ ...settings, folders: settings.folders.filter(item => item.id !== folder.id) })}><X className="h-4 w-4" /></Button>
      </div>)}
      {device && <Button size="sm" variant="outline" disabled={busy || !device.settings_managed} onClick={() => void (thisMac && window.electronAPI?.pickWorkflowFolder ? addFolder() : browse(''))}>{thisMac ? 'Add folder…' : 'Add folder'}</Button>}
      {directory && <div className="space-y-2 rounded-md border border-border p-3">
        <form className="flex gap-2" onSubmit={event => { event.preventDefault(); void browse(path) }}><input aria-label="Folder path" value={path} onChange={event => setPath(event.target.value)} className="min-w-0 flex-1 rounded border border-border bg-background p-2 text-xs" /><Button size="sm" variant="outline" disabled={busy}>Open</Button></form>
        <Button size="sm" variant="ghost" disabled={busy || directory.parent === directory.path} onClick={() => void browse(directory.parent)}><ArrowUp className="h-3 w-3" />Parent folder</Button>
        <div className="flex items-center gap-3">
          <input aria-label="Search folders" placeholder="Search folders here…" value={folderFilter} onChange={event => setFolderFilter(event.target.value)}
            onKeyDown={event => { if (event.key === 'Enter') { event.preventDefault(); if (visibleFolders.length === 1) void browse(join(directory.path, visibleFolders[0])) } }}
            className="min-w-0 flex-1 rounded border border-border bg-background p-2 text-xs" />
          <label className="flex shrink-0 items-center gap-1.5 text-xs text-muted-foreground"><input type="checkbox" checked={showHidden} onChange={event => setShowHidden(event.target.checked)} />Show hidden</label>
        </div>
        <div className="max-h-52 overflow-auto">{visibleFolders.map(name => <button key={name} disabled={busy} className="flex w-full items-center gap-2 rounded px-2 py-1.5 text-left text-sm hover:bg-muted" onClick={() => void browse(join(directory.path, name))}><Folder className="h-4 w-4" />{name}</button>)}
          {visibleFolders.length === 0 && <p role="status" className="px-2 py-1.5 text-xs text-muted-foreground">{folderFilter.trim() ? 'No folder here matches. Type a full path above and press Open to go elsewhere.' : 'No folders here.'}</p>}</div>
        <div className="flex gap-2"><Button size="sm" disabled={busy || settings.folders.some(folder => folder.path === directory.path)} onClick={() => void save({ ...settings, folders: [...settings.folders, { id: '', path: directory.path, access: 'read' }] }).then(saved => { if (saved) setDirectory(undefined) })}>Allow this folder</Button><Button size="sm" variant="ghost" onClick={() => setDirectory(undefined)}>Close</Button></div>
      </div>}
      {settings.device_id && <label className="flex items-start gap-2 rounded-md border border-border p-3 text-xs leading-5">
        <input type="checkbox" className="mt-1" checked={settings.commands} disabled={busy || !device} onChange={event => void save({ ...settings, commands: event.target.checked })} />
        <span><span className="font-medium">Run terminal commands on this computer</span><br />Off: the agent can only list and read files, and write files in Read &amp; write folders. On: it gets a full terminal, exactly as if you typed in your own terminal.</span>
      </label>}
      {settings.device_id && settings.commands && <p role="alert" className="rounded-md border border-amber-500/40 bg-amber-500/10 p-3 text-xs leading-5">Full terminal access is on. Commands run as you, with your files, keys, cloud logins and programs, and are not limited to the folders above. Security is up to you: turn this on only if you trust what this project does, and switch it off when you don&apos;t need it.</p>}
      <p className="text-xs leading-5 text-muted-foreground">Read lets the agent list files and copy them into this project. Read &amp; write also lets it write files in that folder. Terminal commands are separate: they need the switch above and start in a Read &amp; write folder. Local output and copied files reach the server and may be saved in chat. Server secrets are not forwarded.</p>
      <Button size="sm" variant="ghost" disabled={refreshing} onClick={() => { setCheckNote(undefined); void refresh().then(listed => { if (listed) setCheckNote(connectionNote(listed, settings.device_id)) }) }}><RefreshCw className={`h-3.5 w-3.5 ${refreshing ? 'animate-spin' : ''}`} />Check connection</Button>
      {checkNote && <p role="status" className="text-xs text-muted-foreground">{checkNote}</p>}
      {(error || deviceError) && <p role="alert" className="text-sm text-destructive">{error || deviceError}</p>}
    </div>
  </SettingsCard>
}

export function CodeFilesPanel({ serverFiles }: { sessionId: string; serverFiles: ReactNode; onAsk: (message: string) => Promise<void> }) {
  return <div className="h-full min-h-0">{serverFiles}</div>
}
