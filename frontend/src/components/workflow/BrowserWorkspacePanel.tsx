import { useState } from 'react'
import { ChromeExtensionConnection, useChromeExtensionConnection } from './ChromeExtensionConnection'
import { Button } from '../ui/Button'
import { Loader2 } from 'lucide-react'
import BrowserAutomationSettings, { type BrowserAutomationMode } from '../BrowserAutomationSettings'
import WorkflowLiveBrowser, { type BrowserEmptyStateActions } from './WorkflowLiveBrowser'
import { BrowserScriptSetup } from './BrowserScriptSetup'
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

/** Browser configuration and observing a running session are separate actions. */
export function BrowserWorkspacePanel({ chatContextTabId, workspacePath, browserMode, onBrowserModeChange, cdpPort = 9222, onCdpPortChange, cdpConnected, cdpError, cdpChecking, onCheckCdpConnection, readOnly = false, dirty = false, saving = false, onSave, scopeNoun = 'workflow', profileId, onSendToAgent }: BrowserWorkspacePanelProps) {
  const [cdpSetupOpen, setCdpSetupOpen] = useState(false)
  const extensionProfile = profileId || (workspacePath?.startsWith('Workflow/') ? 'workflow' : undefined)
  const configurable = ['work', 'workflow'].includes(extensionProfile || '') && !!workspacePath && !readOnly
  const connection = useChromeExtensionConnection(workspacePath, extensionProfile, !configurable)
  const displayMode = connection.status.mode || browserMode
  const modes = connection.status.allowed_modes || []
  const alsoModes = connection.status.also_modes || []
  const isMainMode = (mode: 'cdp' | 'headless') => displayMode === mode
  const isAlsoMode = (mode: 'cdp' | 'headless') => alsoModes.includes(mode)
  const hasAnyMain = Boolean((displayMode === 'extension' && connection.status.selected) || displayMode === 'cdp' || displayMode === 'headless')
  async function useBrowser(mode: 'cdp' | 'headless', keepAlso = false) {
    if (!await connection.selectWorkspace(mode, cdpPort, keepAlso)) return
    onBrowserModeChange(mode)
  }
  async function alsoUseBrowser(mode: 'cdp' | 'headless') {
    await connection.alsoUseMode(mode, mode === 'cdp' ? cdpPort : undefined)
  }
  // The server's allowed modes decide which other ways show: "cdp" is AgentWorks' own Chrome (a Mac), "headless" the
  // browser on the server. The screen only names them (owner, 11 Nov: no "Chrome Direct", no "Private browser").
  const mac = modes.includes('cdp')
  const ownChrome = (actions: BrowserEmptyStateActions) => <div className="rounded-lg border border-border p-3">
    <div className="flex items-start gap-3">
      <div className="min-w-0 flex-1"><p className="text-sm font-medium">Let AgentWorks open its own Chrome</p><p className="mt-0.5 text-xs text-muted-foreground">A separate Chrome window just for agents, with no sign-ins of yours. Use it alongside your Chrome/Edge extension, or on its own.</p></div>
      <div className="flex shrink-0 items-center gap-1.5">
        {hasAnyMain && <Button size="xs" variant="outline" aria-label="Also use AgentWorks’ own Chrome" disabled={connection.busy} onClick={() => { void alsoUseBrowser('cdp') }}>Also use</Button>}
        {!hasAnyMain && cdpConnected && <Button size="xs" variant="outline" aria-label="Use AgentWorks’ own Chrome" disabled={connection.busy || actions.startingBrowser || !actions.canStart} onClick={() => { void useBrowser('cdp') }}>Use</Button>}
        {!cdpConnected && <Button size="xs" variant="outline" onClick={() => setCdpSetupOpen(value => !value)} aria-expanded={cdpSetupOpen}>Set up</Button>}
      </div>
    </div>
    <button type="button" className="mt-2 text-xs text-muted-foreground hover:text-foreground" aria-expanded={cdpSetupOpen} onClick={() => setCdpSetupOpen(value => !value)}>Advanced</button>
    {cdpSetupOpen && <div className="mt-2 space-y-2"><BrowserAutomationSettings cdpPort={cdpPort} onCdpPortChange={onCdpPortChange} cdpConnected={cdpConnected} cdpError={cdpError} cdpChecking={cdpChecking} onCheckCdpConnection={onCheckCdpConnection} readOnly={connection.busy} />{onSave && (dirty || saving) && <Button size="sm" disabled={saving} onClick={onSave}>{saving ? 'Saving…' : 'Apply connection settings'}</Button>}</div>}
  </div>
  const serverBrowser = (actions: BrowserEmptyStateActions) => <div className="rounded-lg border border-border p-3"><div className="flex items-start gap-3">
    <div className="min-w-0 flex-1"><p className="text-sm font-medium">Browser on the server</p><p className="mt-0.5 text-xs text-muted-foreground">Agents use a browser that runs on the server. You can watch it here. Use it alongside your Chrome/Edge extension, or on its own.</p></div>
    <Button size="xs" variant="outline" aria-label={hasAnyMain ? 'Also use the browser on the server' : 'Use the browser on the server'} disabled={connection.busy || actions.startingBrowser || !actions.canStart} onClick={() => { if (hasAnyMain) void alsoUseBrowser('headless'); else void useBrowser('headless') }}>{hasAnyMain ? 'Also use' : 'Use'}</Button>
  </div></div>
  // The mode in use when it is not a Chrome extension: its own card first, with the way back to the user's own Chrome.
  const currentOwn = (actions: BrowserEmptyStateActions) => {
    if (displayMode !== 'cdp' && displayMode !== 'headless') return undefined
    const own = displayMode === 'cdp'
    return <div className="space-y-2">
      <div className="rounded-lg border border-primary/40 bg-primary/5 p-3">
        <div className="flex items-center gap-2">
          <span aria-hidden="true" className="h-2 w-2 rounded-full bg-emerald-500" />
          <span className="text-sm font-medium">{own ? 'AgentWorks’ own Chrome' : 'Browser on the server'}</span>
          <span className="rounded-full border border-primary/40 px-2 text-[11px] text-primary">main</span>
          <span className="rounded-full border border-border px-2 text-[11px] text-muted-foreground">{own ? 'cdp' : 'headless'}</span>
        </div>
        <p className="mt-0.5 text-xs text-muted-foreground">{own ? `A separate window for agents (port ${cdpPort}). Agents use this by default.` : 'A browser that runs on the server. Agents use this by default.'}</p>
        <div className="mt-2 flex flex-wrap gap-2"><Button size="xs" variant="outline" disabled={connection.busy || actions.startingBrowser || !actions.canStart} onClick={() => void actions.startBrowser(own ? 'cdp' : 'headless')}>{actions.startingBrowser ? 'Opening…' : 'Open'}</Button></div>
      </div>
      {!connection.status.selected && <p className="rounded-r-md border-l-2 border-primary bg-muted/30 px-3 py-1.5 text-xs text-muted-foreground">Want agents to use your sign-ins too? <b className="text-foreground">Also use your own Chrome or Edge</b> below.</p>}
    </div>
  }
  const alsoOwnCards = (actions: BrowserEmptyStateActions) => {
    const activeExtra = (['cdp', 'headless'] as const).filter(m => modes.includes(m) && isAlsoMode(m) && !isMainMode(m))
    if (!activeExtra.length) return undefined
    return <>{activeExtra.map(mode => {
      const own = mode === 'cdp'
      return <div key={mode} className="rounded-lg border border-border p-3" aria-label={own ? 'AgentWorks’ own Chrome' : 'Browser on the server'}>
        <div className="flex min-w-0 items-center gap-2">
          <span aria-hidden="true" className="h-3.5 w-3.5 shrink-0 rounded-full border-2 border-muted-foreground/60" />
          <span aria-hidden="true" className={`h-2 w-2 shrink-0 rounded-full ${own ? (cdpConnected ? 'bg-emerald-500' : 'bg-muted-foreground/60') : 'bg-emerald-500'}`} />
          <span className="min-w-0 truncate text-sm font-medium">{own ? 'AgentWorks’ own Chrome' : 'Browser on the server'}</span>
          <span className="shrink-0 rounded-full border border-primary/40 px-2 text-[11px] text-primary">also used</span>
          <span className="shrink-0 rounded-full border border-border px-2 text-[11px] text-muted-foreground">{mode}</span>
          <span className="flex-1" />
          <Button size="xs" variant="outline" disabled={connection.busy || actions.startingBrowser || !actions.canStart} onClick={() => void actions.startBrowser(mode)}>{actions.startingBrowser ? 'Opening…' : 'Open'}</Button>
        </div>
        <p className="ml-6 mt-0.5 text-xs text-muted-foreground">{own ? `Port ${cdpPort} · agents use it when asked for "cdp"` : 'Agents use it when asked for "headless"'}</p>
        <div className="ml-6 mt-2 flex flex-wrap gap-2">
          <Button size="xs" variant="ghost" disabled={connection.busy} onClick={() => void useBrowser(mode, true)}>Make main</Button>
          <Button size="xs" variant="ghost" disabled={connection.busy} onClick={() => void connection.stopAlsoMode(mode)}>Stop using in this project</Button>
          {own && <Button size="xs" variant="ghost" onClick={() => setCdpSetupOpen(value => !value)} aria-expanded={cdpSetupOpen}>Set up / port</Button>}
        </div>
        {own && cdpSetupOpen && <div className="ml-6 mt-2 space-y-2"><BrowserAutomationSettings cdpPort={cdpPort} onCdpPortChange={onCdpPortChange} cdpConnected={cdpConnected} cdpError={cdpError} cdpChecking={cdpChecking} onCheckCdpConnection={onCheckCdpConnection} readOnly={connection.busy} />{onSave && (dirty || saving) && <Button size="sm" disabled={saving} onClick={onSave}>{saving ? 'Saving…' : 'Apply connection settings'}</Button>}</div>}
      </div>
    })}</>
  }
  const showOtherCdp = modes.includes('cdp') && !isMainMode('cdp') && !isAlsoMode('cdp')
  const showOtherHeadless = modes.includes('headless') && !isMainMode('headless') && !isAlsoMode('headless')
  const overview = configurable ? (actions: BrowserEmptyStateActions) => <>
    {connection.loading ? <p role="status" className="flex items-center gap-2 text-xs text-muted-foreground"><Loader2 className="h-3.5 w-3.5 animate-spin" />Checking browser connections…</p> : <ChromeExtensionConnection key={`${extensionProfile}:${workspacePath}`} connection={connection} mac={mac} ownCard={currentOwn(actions)} alsoOwnCards={alsoOwnCards(actions)} otherWays={showOtherCdp || showOtherHeadless ? <>{showOtherCdp && ownChrome(actions)}{showOtherHeadless && serverBrowser(actions)}</> : undefined} />}
  </> : undefined

  return <div data-testid={TID.BROWSER_PANEL} className="flex h-full min-h-0 flex-1 flex-col"><WorkflowLiveBrowser key={workspacePath} chatContextTabId={chatContextTabId} workspacePath={workspacePath} scopeNoun={scopeNoun} profileId={profileId} overview={overview} overviewFooter={configurable ? <BrowserScriptSetup onSendToAgent={onSendToAgent} /> : undefined} /></div>
}
