import { useState } from 'react'
import { ChromeExtensionConnection, useChromeExtensionConnection } from './ChromeExtensionConnection'
import { Button } from '../ui/Button'
import { Input } from '../ui/Input'
import IconPopover from '../ui/IconPopover'
import { Check, Copy, Loader2, MoreHorizontal } from 'lucide-react'
import BrowserAutomationSettings, { type BrowserAutomationMode } from '../BrowserAutomationSettings'
import WorkflowLiveBrowser, { type BrowserEmptyStateActions } from './WorkflowLiveBrowser'
import { BrowserScriptSetup } from './BrowserScriptSetup'
import { chromeCdpInstallCommand } from '../../utils/cdpSetup'
import { TID } from '../../testids'

interface BrowserWorkspacePanelProps {
  chatContextTabId?: string
  workspacePath: string | null
  browserMode: BrowserAutomationMode
  onBrowserModeChange: (mode: BrowserAutomationMode) => void
  cdpPort?: number
  onCdpPortChange?: (port: number) => void
  cdpConnected: boolean | null
  cdpError: string | null
  cdpChecking: boolean
  onCheckCdpConnection: (port: number) => void
  readOnly?: boolean
  dirty?: boolean
  saving?: boolean
  onSave?: () => void
  scopeNoun?: 'workflow' | 'project'
  profileId?: string
  onSendToAgent?: (message: string) => Promise<unknown>
}

const maxCdpBrowsers = 4

function nextAvailableCdpPort(usedPorts: number[]): number {
  const used = new Set(usedPorts)
  let candidate = 9222
  while (used.has(candidate) && candidate < 65535) candidate += 1
  return candidate
}

/** Browser configuration and observing a running session are separate actions. */
export function BrowserWorkspacePanel({ chatContextTabId, workspacePath, browserMode, onBrowserModeChange, cdpPort = 9222, onCdpPortChange, cdpConnected, cdpError, cdpChecking, onCheckCdpConnection, readOnly = false, dirty = false, saving = false, onSave, scopeNoun = 'workflow', profileId, onSendToAgent }: BrowserWorkspacePanelProps) {
  const [setupPort, setSetupPort] = useState<number | null>(null)
  const [editingCdp, setEditingCdp] = useState<{ port: number; value: string } | null>(null)
  const [addingCdp, setAddingCdp] = useState(false)
  const [newCdpPort, setNewCdpPort] = useState(9223)
  const [newCdpName, setNewCdpName] = useState('')
  const [copiedNewCmd, setCopiedNewCmd] = useState(false)
  const extensionProfile = profileId || (workspacePath?.startsWith('Workflow/') ? 'workflow' : undefined)
  const configurable = ['work', 'workflow'].includes(extensionProfile || '') && !!workspacePath && !readOnly
  const connection = useChromeExtensionConnection(workspacePath, extensionProfile, !configurable)
  const displayMode = connection.status.mode || browserMode
  const modes = connection.status.allowed_modes || []
  const alsoModes = connection.status.also_modes || []
  const isMainMode = (mode: 'cdp' | 'headless') => displayMode === mode
  const isAlsoMode = (mode: 'cdp' | 'headless') => alsoModes.includes(mode)
  const hasAnyMain = Boolean((displayMode === 'extension' && connection.status.selected) || displayMode === 'cdp' || displayMode === 'headless')
  async function useBrowser(mode: 'cdp' | 'headless', keepAlso = false, port?: number) {
    if (!await connection.selectWorkspace(mode, port ?? cdpPort, keepAlso)) return
    onBrowserModeChange(mode)
  }
  async function alsoUseBrowser(mode: 'cdp' | 'headless', port?: number) {
    await connection.alsoUseMode(mode, mode === 'cdp' ? (port ?? cdpPort) : undefined)
  }
  const mac = modes.includes('cdp')
  const cdpBrowsers = mac
    ? (connection.status.cdp_browsers?.length ? connection.status.cdp_browsers : [{ port: cdpPort }])
    : []
  const saveCdpName = async () => {
    if (!editingCdp) return
    const { port, value } = editingCdp
    setEditingCdp(null)
    await connection.updateCdp(port, value.trim())
  }
  const openAddCdp = () => {
    setNewCdpPort(nextAvailableCdpPort(cdpBrowsers.map(entry => entry.port)))
    setNewCdpName('')
    setCopiedNewCmd(false)
    setAddingCdp(true)
  }
  const submitAddCdp = async () => {
    const port = Math.trunc(newCdpPort)
    if (!Number.isFinite(port) || port < 1 || port > 65535) return
    if (await connection.addCdp(port, newCdpName.trim())) {
      setAddingCdp(false)
      setSetupPort(port)
    }
  }
  const copyNewInstallCommand = async () => {
    try {
      await navigator.clipboard.writeText(chromeCdpInstallCommand(newCdpPort))
      setCopiedNewCmd(true)
    } catch {
      setCopiedNewCmd(false)
    }
  }

  // The server's allowed modes decide which non-extension browsers appear: "cdp" is AgentWorks' own Chrome (Mac, up to
  // 4 ports/profiles), "headless" is the server browser. Every available browser renders as a uniform row in one flat list.
  const modeCards = (actions: BrowserEmptyStateActions) => {
    const hasHeadless = modes.includes('headless')
    if (!cdpBrowsers.length && !hasHeadless) return undefined
    const cdpMain = isMainMode('cdp')
    const cdpAlso = isAlsoMode('cdp') && !cdpMain
    const cdpActive = cdpMain || cdpAlso
    return <>
      {cdpBrowsers.map((entry, index) => {
        const isPrimaryRow = index === 0
        const isRowMain = cdpMain && isPrimaryRow
        const isRowAlso = cdpActive && !isRowMain
        const title = entry.name || (entry.port === 9222 ? 'AgentWorks’ own Chrome' : `CDP Chrome (${entry.port})`)
        const askLabel = entry.name ? `"${entry.name}" or "cdp"` : `"cdp"`
        const subtitle = isRowMain
          ? `Port ${entry.port} · agents use this one by default`
          : isRowAlso
            ? `Port ${entry.port} · agents use it when asked for ${askLabel}`
            : `Separate Chrome without your sign-ins (port ${entry.port})`
        const isSetupOpen = setupPort === entry.port
        return <div key={`cdp-${entry.port}`} className={`rounded-lg border p-3 ${isRowMain ? 'border-primary/40 bg-primary/5' : 'border-border'}`} aria-label={title}>
          <div className="flex min-w-0 items-center gap-2">
            <span aria-hidden="true" className={`h-3.5 w-3.5 shrink-0 rounded-full border-2 ${isRowMain ? 'border-primary bg-primary/70' : 'border-muted-foreground/60'}`} />
            <span aria-hidden="true" className={`h-2 w-2 shrink-0 rounded-full ${isPrimaryRow && cdpConnected ? 'bg-emerald-500' : 'bg-muted-foreground/60'}`} />
            {editingCdp?.port === entry.port
              ? <form className="flex min-w-0 flex-1 items-center gap-1" onSubmit={event => { event.preventDefault(); void saveCdpName() }}><input autoFocus aria-label="CDP browser name" maxLength={60} value={editingCdp.value} onChange={event => setEditingCdp({ port: entry.port, value: event.target.value })} placeholder="Optional name" className="min-w-0 flex-1 rounded border border-border bg-background px-2 py-0.5 text-sm" /><Button type="submit" size="xs">Save</Button><Button type="button" size="xs" variant="ghost" onClick={() => setEditingCdp(null)}>Cancel</Button></form>
              : <span className="min-w-0 truncate text-sm font-medium">{title}</span>}
            {isRowMain && <span className="shrink-0 rounded-full border border-primary/40 px-2 text-[11px] text-primary">main</span>}
            {isRowAlso && <span className="shrink-0 rounded-full border border-primary/40 px-2 text-[11px] text-primary">also used</span>}
            <span className="shrink-0 rounded-full border border-border px-2 text-[11px] text-muted-foreground">cdp · :{entry.port}</span>
            <span className="flex-1" />
            {cdpActive
              ? <Button size="xs" variant="outline" disabled={connection.busy || actions.startingBrowser || !actions.canStart} onClick={() => void actions.startBrowser('cdp', entry.port)}>{actions.startingBrowser ? 'Opening…' : 'Open'}</Button>
              : <Button size="xs" variant="outline" aria-label={hasAnyMain ? `Also use ${title}` : `Use ${title}`} disabled={connection.busy} onClick={() => { if (hasAnyMain) void alsoUseBrowser('cdp', entry.port); else void useBrowser('cdp', false, entry.port) }}>{hasAnyMain ? 'Also use' : 'Use this'}</Button>}
            <IconPopover icon={<MoreHorizontal className="h-3.5 w-3.5" />} label={`Options for ${title}`} panelClassName="w-48 !p-1">
              {close => <div className="space-y-1">
                {!cdpMain && hasAnyMain && <Button size="sm" variant="ghost" className="w-full justify-start" disabled={connection.busy} onClick={() => { close(); void useBrowser('cdp', true, entry.port) }}>Make main</Button>}
                <Button size="sm" variant="ghost" className="w-full justify-start" onClick={() => { close(); setSetupPort(current => current === entry.port ? null : entry.port) }}>{isSetupOpen ? 'Hide setup' : 'Set up / install command'}</Button>
                <Button size="sm" variant="ghost" className="w-full justify-start" onClick={() => { close(); setEditingCdp({ port: entry.port, value: entry.name || '' }) }}>Rename</Button>
                {cdpBrowsers.length > 1
                  ? <Button size="sm" variant="ghost" className="w-full justify-start" disabled={connection.busy} onClick={() => { close(); void connection.removeCdp(entry.port) }}>Remove port {entry.port}</Button>
                  : cdpAlso && <Button size="sm" variant="ghost" className="w-full justify-start" disabled={connection.busy} onClick={() => { close(); void connection.stopAlsoMode('cdp') }}>Stop using in this project</Button>}
              </div>}
            </IconPopover>
          </div>
          <p className="ml-6 mt-0.5 text-xs text-muted-foreground">{subtitle}</p>
          {isSetupOpen && <div className="ml-6 mt-2 space-y-2"><BrowserAutomationSettings cdpPort={entry.port} onCdpPortChange={isPrimaryRow ? onCdpPortChange : undefined} cdpConnected={isPrimaryRow ? cdpConnected : null} cdpError={isPrimaryRow ? cdpError : null} cdpChecking={isPrimaryRow ? cdpChecking : false} onCheckCdpConnection={onCheckCdpConnection} readOnly={connection.busy} />{isPrimaryRow && onSave && (dirty || saving) && <Button size="sm" disabled={saving} onClick={onSave}>{saving ? 'Saving…' : 'Apply connection settings'}</Button>}</div>}
        </div>
      })}
      {mac && cdpBrowsers.length < maxCdpBrowsers && (addingCdp
        ? <div className="space-y-2 rounded-lg border border-border p-3" aria-label="Add CDP Chrome">
            <p className="text-sm font-medium">Add another CDP Chrome</p>
            <p className="text-xs text-muted-foreground">Each port runs its own separate Chrome profile and sign-ins.</p>
            <div className="flex flex-wrap items-center gap-2">
              <label className="flex items-center gap-1.5 text-xs">Port<Input className="w-24" type="number" min={1} max={65535} aria-label="New CDP port" value={newCdpPort} onChange={event => { setNewCdpPort(Number(event.target.value) || 9223); setCopiedNewCmd(false) }} /></label>
              <Input className="min-w-0 flex-1" maxLength={60} aria-label="Optional CDP name" placeholder="Optional name (e.g. Sales portal)" value={newCdpName} onChange={event => setNewCdpName(event.target.value)} />
            </div>
            <div className="space-y-1">
              <p className="text-[11px] text-muted-foreground">Install / launch command for port {newCdpPort}:</p>
              <pre className="overflow-x-auto rounded bg-muted/40 p-2 text-[11px]"><code>{chromeCdpInstallCommand(newCdpPort)}</code></pre>
            </div>
            <div className="flex flex-wrap gap-2">
              <Button size="xs" disabled={connection.busy} onClick={() => void submitAddCdp()}>Add</Button>
              <Button size="xs" variant="outline" onClick={() => void copyNewInstallCommand()}>{copiedNewCmd ? <Check /> : <Copy />}{copiedNewCmd ? 'Copied' : 'Copy install command'}</Button>
              <Button size="xs" variant="ghost" onClick={() => setAddingCdp(false)}>Cancel</Button>
            </div>
          </div>
        : <button type="button" className="block text-left text-xs text-primary hover:underline" onClick={openAddCdp}>＋ Add CDP Chrome <span className="text-muted-foreground">(another port &amp; separate Chrome profile)</span></button>)}
      {hasHeadless && (() => {
        const isMain = isMainMode('headless')
        const isAlso = isAlsoMode('headless') && !isMain
        const active = isMain || isAlso
        const subtitle = isMain
          ? modes.includes('extension') ? 'Runs on the server · agents use this one by default' : 'Runs on the server. Your own browser and sign-ins are not used.'
          : isAlso
            ? 'Runs on the server · agents use it when asked for "headless"'
            : 'Runs on the server, without your sign-ins'
        return <div key="headless" className={`rounded-lg border p-3 ${isMain ? 'border-primary/40 bg-primary/5' : 'border-border'}`} aria-label="Server browser">
          <div className="flex min-w-0 items-center gap-2">
            <span aria-hidden="true" className={`h-3.5 w-3.5 shrink-0 rounded-full border-2 ${isMain ? 'border-primary bg-primary/70' : 'border-muted-foreground/60'}`} />
            <span aria-hidden="true" className="h-2 w-2 shrink-0 rounded-full bg-emerald-500" />
            <span className="min-w-0 truncate text-sm font-medium">Server browser</span>
            {isMain && <span className="shrink-0 rounded-full border border-primary/40 px-2 text-[11px] text-primary">main</span>}
            {isAlso && <span className="shrink-0 rounded-full border border-primary/40 px-2 text-[11px] text-primary">also used</span>}
            <span className="shrink-0 rounded-full border border-border px-2 text-[11px] text-muted-foreground">headless</span>
            <span className="flex-1" />
            {active
              ? <Button size="xs" variant="outline" disabled={connection.busy || actions.startingBrowser || !actions.canStart} onClick={() => void actions.startBrowser('headless')}>{actions.startingBrowser ? 'Opening…' : 'Open'}</Button>
              : <Button size="xs" variant="outline" aria-label={hasAnyMain ? 'Also use Server browser' : 'Use Server browser'} disabled={connection.busy} onClick={() => { if (hasAnyMain) void alsoUseBrowser('headless'); else void useBrowser('headless') }}>{hasAnyMain ? 'Also use' : 'Use this'}</Button>}
            {!isMain && <IconPopover icon={<MoreHorizontal className="h-3.5 w-3.5" />} label="Options for Server browser" panelClassName="w-44 !p-1">
              {close => <div className="space-y-1">
                {hasAnyMain && <Button size="sm" variant="ghost" className="w-full justify-start" disabled={connection.busy} onClick={() => { close(); void useBrowser('headless', true) }}>Make main</Button>}
                {isAlso && <Button size="sm" variant="ghost" className="w-full justify-start" disabled={connection.busy} onClick={() => { close(); void connection.stopAlsoMode('headless') }}>Stop using in this project</Button>}
              </div>}
            </IconPopover>}
          </div>
          <p className="ml-6 mt-0.5 text-xs text-muted-foreground">{subtitle}</p>
        </div>
      })()}
    </>
  }
  const overview = configurable ? (actions: BrowserEmptyStateActions) => <>
    {connection.loading ? <p role="status" className="flex items-center gap-2 text-xs text-muted-foreground"><Loader2 className="h-3.5 w-3.5 animate-spin" />Checking browser connections…</p> : modes.length > 0 && !modes.includes('extension')
      // An online project's agents use the server's browser only (#7022).
      ? <div className="space-y-3" aria-label="Choose browser">{modeCards(actions)}{connection.error && <p role="alert" className="text-xs text-destructive">{connection.error}</p>}</div>
      : <ChromeExtensionConnection key={`${extensionProfile}:${workspacePath}`} connection={connection} mac={mac} extraBrowsers={modeCards(actions)} />}
  </> : undefined

  return <div data-testid={TID.BROWSER_PANEL} className="flex h-full min-h-0 flex-1 flex-col"><WorkflowLiveBrowser key={workspacePath} chatContextTabId={chatContextTabId} workspacePath={workspacePath} scopeNoun={scopeNoun} profileId={profileId} overview={overview} overviewFooter={configurable ? <BrowserScriptSetup onSendToAgent={onSendToAgent} /> : undefined} /></div>
}
