import { useState } from 'react'
import { ChromeExtensionConnection, useChromeExtensionConnection } from './ChromeExtensionConnection'
import { Button } from '../ui/Button'
import IconPopover from '../ui/IconPopover'
import { Loader2, MoreHorizontal } from 'lucide-react'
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
  // The server's allowed modes decide which non-extension browsers appear: "cdp" is AgentWorks' own Chrome (Mac),
  // "headless" is the server browser. Every available browser renders as a uniform row in one flat list.
  const mac = modes.includes('cdp')
  const nonExtensionModes = (['cdp', 'headless'] as const).filter(mode => modes.includes(mode))
  const modeCards = (actions: BrowserEmptyStateActions) => {
    if (!nonExtensionModes.length) return undefined
    return <>{nonExtensionModes.map(mode => {
      const own = mode === 'cdp'
      const isMain = isMainMode(mode)
      const isAlso = isAlsoMode(mode) && !isMain
      const active = isMain || isAlso
      const title = own ? 'AgentWorks’ own Chrome' : 'Server browser'
      const subtitle = own
        ? (isMain ? `Port ${cdpPort} · agents use this one by default` : isAlso ? `Port ${cdpPort} · agents use it when asked for "cdp"` : `Separate Chrome without your sign-ins (port ${cdpPort})`)
        : (isMain ? 'Runs on the server · agents use this one by default' : isAlso ? 'Runs on the server · agents use it when asked for "headless"' : 'Runs on the server, without your sign-ins')
      return <div key={mode} className={`rounded-lg border p-3 ${isMain ? 'border-primary/40 bg-primary/5' : 'border-border'}`} aria-label={title}>
        <div className="flex min-w-0 items-center gap-2">
          <span aria-hidden="true" className={`h-3.5 w-3.5 shrink-0 rounded-full border-2 ${isMain ? 'border-primary bg-primary/70' : 'border-muted-foreground/60'}`} />
          <span aria-hidden="true" className={`h-2 w-2 shrink-0 rounded-full ${own ? (cdpConnected ? 'bg-emerald-500' : 'bg-muted-foreground/60') : 'bg-emerald-500'}`} />
          <span className="min-w-0 truncate text-sm font-medium">{title}</span>
          {isMain && <span className="shrink-0 rounded-full border border-primary/40 px-2 text-[11px] text-primary">main</span>}
          {isAlso && <span className="shrink-0 rounded-full border border-primary/40 px-2 text-[11px] text-primary">also used</span>}
          <span className="shrink-0 rounded-full border border-border px-2 text-[11px] text-muted-foreground">{mode}</span>
          <span className="flex-1" />
          {active
            ? <Button size="xs" variant="outline" disabled={connection.busy || actions.startingBrowser || !actions.canStart} onClick={() => void actions.startBrowser(mode)}>{actions.startingBrowser ? 'Opening…' : 'Open'}</Button>
            : <Button size="xs" variant="outline" aria-label={hasAnyMain ? `Also use ${title}` : `Use ${title}`} disabled={connection.busy} onClick={() => { if (hasAnyMain) void alsoUseBrowser(mode); else void useBrowser(mode) }}>{hasAnyMain ? 'Also use' : 'Use this'}</Button>}
          {(own || !isMain) && <IconPopover icon={<MoreHorizontal className="h-3.5 w-3.5" />} label={`Options for ${title}`} panelClassName="w-44 !p-1">
            {close => <div className="space-y-1">
              {!isMain && hasAnyMain && <Button size="sm" variant="ghost" className="w-full justify-start" disabled={connection.busy} onClick={() => { close(); void useBrowser(mode, true) }}>Make main</Button>}
              {isAlso && <Button size="sm" variant="ghost" className="w-full justify-start" disabled={connection.busy} onClick={() => { close(); void connection.stopAlsoMode(mode) }}>Stop using in this project</Button>}
              {own && <Button size="sm" variant="ghost" className="w-full justify-start" onClick={() => { close(); setCdpSetupOpen(value => !value) }}>{cdpSetupOpen ? 'Hide setup' : 'Set up / port'}</Button>}
            </div>}
          </IconPopover>}
        </div>
        <p className="ml-6 mt-0.5 text-xs text-muted-foreground">{subtitle}</p>
        {own && cdpSetupOpen && <div className="ml-6 mt-2 space-y-2"><BrowserAutomationSettings cdpPort={cdpPort} onCdpPortChange={onCdpPortChange} cdpConnected={cdpConnected} cdpError={cdpError} cdpChecking={cdpChecking} onCheckCdpConnection={onCheckCdpConnection} readOnly={connection.busy} />{onSave && (dirty || saving) && <Button size="sm" disabled={saving} onClick={onSave}>{saving ? 'Saving…' : 'Apply connection settings'}</Button>}</div>}
      </div>
    })}</>
  }
  const overview = configurable ? (actions: BrowserEmptyStateActions) => <>
    {connection.loading ? <p role="status" className="flex items-center gap-2 text-xs text-muted-foreground"><Loader2 className="h-3.5 w-3.5 animate-spin" />Checking browser connections…</p> : <ChromeExtensionConnection key={`${extensionProfile}:${workspacePath}`} connection={connection} mac={mac} extraBrowsers={modeCards(actions)} />}
  </> : undefined

  return <div data-testid={TID.BROWSER_PANEL} className="flex h-full min-h-0 flex-1 flex-col"><WorkflowLiveBrowser key={workspacePath} chatContextTabId={chatContextTabId} workspacePath={workspacePath} scopeNoun={scopeNoun} profileId={profileId} overview={overview} overviewFooter={configurable ? <BrowserScriptSetup onSendToAgent={onSendToAgent} /> : undefined} /></div>
}
