import { accountConfigured, accountOptionLabel, accountRelation, accountUsable, NO_LONGER_AVAILABLE } from '../../components/providers/ProviderAccounts'
import { AccountColorSwatches, canEditAccountColor, saveAccountAccentColor } from '../../components/providers/AccountColorPicker'
import { ComposerActionItems, ComposerAttachButton, type ComposerActions } from '../../components/chat/ComposerActionsMenu'
import { ComposerDisplayMenu } from './ComposerDisplayMenu'
import { ClaudeAILinkDot, ClaudeAILinkMenuItems } from './ClaudeAILinkMenuItem'
import { openWorkspaceSettings } from '../../utils/workspaceSettingsNavigation'
import { formatTokens } from '../../utils/formatTokens'
import { Fragment, memo, useEffect, useRef, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import * as Menu from '@radix-ui/react-dropdown-menu'
import { ArrowRight, BarChart3, Check, ChevronDown, ChevronLeft, ChevronRight, Laptop, LogIn, Plus, RefreshCw, Server, Settings2, Terminal, X } from 'lucide-react'
import { useMobileViewport } from '../../hooks/useMobileViewport'
import { useQueryClient } from '@tanstack/react-query'
import { agentApi } from '../../services/api'
import { llmConfigService, providerApiErrorText, type ProviderConnection } from '../../services/llm-config-api'
import { serverAccounts } from '../../services/serverAccounts'
import { useChatStore } from '../../stores/useChatStore'
import { workChatModelsQueryKey } from './useWorkChatModels'
import { useCommandDialogStore } from '../../stores/useCommandDialogStore'
import type { AgentProfileProviderOption } from '../../utils/agentProfileCapabilities'
import { AccountModelPicker } from '../../components/ui/AccountModelPicker'
import { SharedTokenUsageItems } from '../../components/providers/SharedTokenUsageNotice'
import { sharedAccountProvider } from '../../utils/tokenLimits'
import { fetchAccountModelsCached, isAccountListedProvider, ownDefaultConnectionId, useWorkModelChoices, useWorkModelSources } from './useWorkModelChoices'
import { saveRememberedModelPick } from './rememberedModelPick'
import { fetchChatContextShared, useChatContextView } from './useChatContextView'
import { agyEffortChoices, agyModelId, agyModelName, agyModelParts } from '../../utils/agyModels'
import { byokServiceOf, openChatModelPickerEvent } from '../../utils/byok'

import { changeChatContext, chatContextChangedEvent, menuLabelClass, menuRowClass, openChatContextMenuEvent } from './ChatContextItems'
import { openChatContextPanelEvent } from '../../components/workspace/ChatContextSection'
import { desktopLabels } from '../../utils/desktopPlatform'
import { useChatMachinePlace } from './chatMachinePlace'
import { MachineAIAccountsModal } from './MachineAITools'
import { ComposerByokInlinePicker, ComposerByokModal } from './ComposerByokPicker'
import { TID } from '../../testids'

const chipClass = 'inline-flex max-w-40 items-center gap-0.5 rounded px-1 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-50 data-[state=open]:bg-muted'
const rowClass = menuRowClass
const labelClass = menuLabelClass
export const contentClass = 'z-[100] max-h-[min(360px,var(--radix-dropdown-menu-content-available-height))] w-[min(260px,calc(100vw-24px))] overflow-y-auto overscroll-contain rounded-xl border border-border bg-popover p-1.5 text-popover-foreground shadow-lg'
const tallContentClass = 'z-[100] max-h-[min(640px,var(--radix-dropdown-menu-content-available-height))] w-[min(260px,calc(100vw-24px))] overflow-y-auto overscroll-contain rounded-xl border border-border bg-popover p-1.5 text-popover-foreground shadow-lg'

function formatWorkedAgo(iso?: string): string {
  if (!iso) return ''
  const ms = Date.now() - Date.parse(iso)
  if (!Number.isFinite(ms) || ms < 0) return ''
  const mins = Math.floor(ms / 60000)
  if (mins < 1) return 'just now'
  if (mins < 60) return `${mins}m ago`
  const hours = Math.floor(mins / 60)
  if (hours < 24) return `${hours}h ago`
  const days = Math.floor(hours / 24)
  if (days < 30) return `${days}d ago`
  return ''
}

function accountStatusMeta(account: ProviderConnection, available: boolean): { dotClass: string; label: string; title: string } | null {
  if (account.health === 'paused' || account.paused) {
    return { dotClass: 'bg-muted-foreground/50', label: 'Paused', title: 'This account is paused' }
  }
  if (account.health === 'sign_in_needed') {
    return { dotClass: 'bg-amber-500', label: 'Sign in', title: 'This account needs a new sign-in' }
  }
  if (account.health === 'limit_reached') {
    return { dotClass: 'bg-amber-500', label: 'At limit', title: 'Usage limit reached' }
  }
  if (!available || account.health === 'not_configured') {
    return null
  }
  const ago = formatWorkedAgo(account.last_worked_at)
  if (ago) {
    return { dotClass: 'bg-emerald-500', label: ago, title: `Last worked ${ago}` }
  }
  if (account.health === 'ready' || available) {
    return { dotClass: 'bg-emerald-500/70', label: '', title: 'Ready' }
  }
  return null
}

function cliStatusMeta(accounts: ProviderConnection[]): { dotClass: string; label: string; title: string } | null {
  if (accounts.length === 0) return null
  let hasWorking = false
  let newestMs = 0
  let newestIso = ''
  let problemLabel = ''
  for (const account of accounts) {
    const available = accountUsable(account) && accountConfigured(account)
    if (account.health === 'sign_in_needed') {
      if (!problemLabel) problemLabel = 'Sign in'
      continue
    }
    if (account.health === 'limit_reached') {
      if (!problemLabel) problemLabel = 'At limit'
      continue
    }
    if (account.health === 'paused' || account.paused || !available) {
      continue
    }
    hasWorking = true
    if (account.last_worked_at) {
      const ts = Date.parse(account.last_worked_at)
      if (Number.isFinite(ts) && ts > newestMs) {
        newestMs = ts
        newestIso = account.last_worked_at
      }
    }
  }
  if (hasWorking) {
    const ago = formatWorkedAgo(newestIso)
    return { dotClass: 'bg-emerald-500', label: ago, title: ago ? `Last worked ${ago}` : 'Ready' }
  }
  if (problemLabel) {
    return { dotClass: 'bg-amber-500', label: problemLabel, title: problemLabel }
  }
  return { dotClass: 'bg-muted-foreground/40', label: '', title: 'Not set up' }
}

function renderStatusHint(status: { dotClass: string; label: string; title: string } | null) {
  if (!status) return null
  return (
    <span className="inline-flex shrink-0 items-center gap-1 text-[10px] text-muted-foreground" title={status.title}>
      <span className={`h-1.5 w-1.5 rounded-full ${status.dotClass}`} aria-hidden="true" />
      {status.label && <span>{status.label}</span>}
    </span>
  )
}

export const modelSetupRow = (title: string, value: string, testId?: string) => <Menu.SubTrigger data-testid={testId} className={rowClass}>
    <span className="flex-1">{title}</span>
    <span className="min-w-0 max-w-32 truncate text-muted-foreground">{value}</span>
    <ChevronRight className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
  </Menu.SubTrigger>

export function RefreshAccountsButton({ refreshingAccounts, refreshAccountsNow }: { refreshingAccounts: boolean; refreshAccountsNow: () => void }) {
  return (
    <button
      type="button"
      data-testid="composer-refresh-accounts"
      aria-label="Refresh accounts"
      title="Sync & refresh accounts"
      disabled={refreshingAccounts}
      onPointerDown={event => event.stopPropagation()}
      onClick={event => { event.preventDefault(); event.stopPropagation(); void refreshAccountsNow() }}
      className="inline-flex h-5 w-5 shrink-0 items-center justify-center rounded text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"
    >
      <RefreshCw className={`h-3 w-3 ${refreshingAccounts ? 'animate-spin' : ''}`} aria-hidden="true" />
    </button>
  )
}

type CliOption = AgentProfileProviderOption
type CliGroup = { option: CliOption; accounts: ProviderConnection[] }

export function modelCliGroups(options: CliOption[], accounts: ProviderConnection[] | null, workProviderIds: string[], selectedOption: CliOption, currentAccountId?: string) {
  return options.filter(option => option.id === selectedOption.id || workProviderIds.includes(option.provider || option.id)).map(option => ({
    option,
    accounts: (accounts || []).filter(account => account.provider === option.provider &&
      ((accountUsable(account) && accountConfigured(account)) || (option.id === selectedOption.id && account.id === currentAccountId))),
  })).filter(group => group.accounts.length > 0 || group.option.id === selectedOption.id)
}

/** Shared desktop picker. Only the caller decides whether to stage a new
 * project choice or confirm a switch in a running conversation. */
export function CliAccountMenu({ groups, selected, accountId, accountLabel, accountReach, isMissing, onPick, loading, saving,
  refresh, machineName, openAccounts, onSignIn, colorDot, colorStrip }: {
  groups: CliGroup[]
  selected: CliOption
  accountId?: string
  accountLabel: (account: ProviderConnection) => string
  accountReach?: (account: ProviderConnection) => string
  isMissing: (provider?: string) => boolean
  onPick: (option: CliOption, id: string) => boolean
  loading: boolean
  saving?: boolean
  refresh: ReactNode
  machineName?: string
  openAccounts: (provider?: string) => void
  onSignIn?: () => void
  colorDot?: (account: ProviderConnection) => ReactNode
  colorStrip?: (account: ProviderConnection) => ReactNode
}) {
  const active = groups.find(group => group.option.id === selected.id)
  const chosen = active?.accounts.find(account => account.id === accountId)
  const manage = <Menu.Item className={rowClass} onSelect={() => openAccounts()}>
    {machineName ? <Terminal className="h-3.5 w-3.5" /> : <Settings2 className="h-3.5 w-3.5" />}
    <span className="min-w-0 flex-1 truncate">{machineName ? `AI accounts on ${machineName}` : 'All models & accounts…'}</span>
  </Menu.Item>
  const accountList = ({ option, accounts }: CliGroup, direct = false) => <>
    <div className="flex items-center justify-between gap-2 pr-1">
      <Menu.Label className={labelClass}>Account</Menu.Label>{refresh}
    </div>
    {accounts.map(account => {
      const available = accountUsable(account) && accountConfigured(account)
      const current = option.id === selected.id && account.id === accountId
      const reach = direct && accountReach?.(account)
      return <div key={account.id}>
        <div className="flex items-center">
          {colorDot?.(account)}
          <Menu.Item data-testid={TID.ACCOUNT_OPTION} data-id={account.id} data-selected={current ? 'true' : undefined}
            data-disabled={saving || !available ? 'true' : undefined} className={`${rowClass} min-w-0 flex-1`} disabled={saving || !available}
            onSelect={event => { if (onPick(option, account.id)) event.preventDefault() }}>
            <span className="min-w-0 flex-1 truncate">{accountLabel(account)}{!available ? ` · ${NO_LONGER_AVAILABLE}` : ''}</span>
            {reach && <span className="shrink-0 rounded-full border border-border px-1.5 text-[10px] text-muted-foreground">{reach}</span>}
            {renderStatusHint(accountStatusMeta(account, available))}
            {current && <Check className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />}
          </Menu.Item>
        </div>
        {colorStrip?.(account)}
      </div>
    })}
    {!accounts.length && <Menu.Item disabled className={rowClass}>{loading ? 'Loading accounts…' : NO_LONGER_AVAILABLE}</Menu.Item>}
    <Menu.Separator className="my-1 h-px bg-border" />
    {machineName && <Menu.Item className={rowClass} onSelect={() => openAccounts(option.provider)}>
      <Plus className="h-3.5 w-3.5" /><span className="min-w-0 flex-1 truncate">Add account on {machineName}</span>
    </Menu.Item>}
    {(!machineName || direct) && manage}
    {direct && !machineName && onSignIn && <Menu.Item className={rowClass} onSelect={onSignIn}>
      <LogIn className="h-3.5 w-3.5" />AI accounts / Sign in
    </Menu.Item>}
  </>
  return <>
    <Menu.Sub>
      {modelSetupRow('CLI', selected.label || selected.provider || selected.id, TID.MODEL_SETUP_CLI)}
      <Menu.Portal><Menu.SubContent sideOffset={6} collisionPadding={12} className={contentClass}>
        {groups.map(group => {
          const { option, accounts } = group
          const current = option.id === selected.id
          return <Menu.Sub key={option.id}>
            <Menu.SubTrigger data-testid={TID.CLI_OPTION} data-id={option.provider || option.id} data-selected={current ? 'true' : undefined} className={rowClass}>
              <span className="min-w-0 flex-1 truncate">{option.label || option.provider || option.id}</span>
              {isMissing(option.provider) ? <span className="shrink-0 rounded-full border border-border px-1.5 text-[10px] text-muted-foreground">Not installed</span> : renderStatusHint(cliStatusMeta(accounts))}
              {current && <Check className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />}
              <ChevronRight className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
            </Menu.SubTrigger>
            <Menu.Portal><Menu.SubContent sideOffset={6} collisionPadding={12} className={contentClass}>{accountList(group)}</Menu.SubContent></Menu.Portal>
          </Menu.Sub>
        })}
        <Menu.Separator className="my-1 h-px bg-border" />{manage}
      </Menu.SubContent></Menu.Portal>
    </Menu.Sub>
    {active && active.accounts.length > 0 && <Menu.Sub>
      {modelSetupRow('Account', chosen ? accountLabel(chosen) : NO_LONGER_AVAILABLE, TID.MODEL_SETUP_ACCOUNT)}
      <Menu.Portal><Menu.SubContent sideOffset={6} collisionPadding={12} className={contentClass}>{accountList(active, true)}</Menu.SubContent></Menu.Portal>
    </Menu.Sub>}
  </>
}

export type Choice = { id: string; label: string; isFree?: boolean }

export function ChoiceItems({ title, choices, value, onPick, keepOpenOnPick = false, itemTestId }: { title?: string; choices: Choice[]; value?: string; onPick: (id: string) => void; keepOpenOnPick?: boolean; itemTestId?: string }) {
  return <>
    {title && <Menu.Label className={labelClass}>{title}</Menu.Label>}
    <Menu.RadioGroup value={value} onValueChange={onPick}>
      {choices.map(choice => <Menu.RadioItem key={choice.id} value={choice.id} data-testid={itemTestId} data-id={itemTestId ? choice.id : undefined} data-selected={choice.id === value ? 'true' : undefined} className={rowClass} onSelect={keepOpenOnPick ? event => event.preventDefault() : undefined}>
        <span className="min-w-0 flex-1 truncate">{choice.label}</span>
        {choice.isFree && <span className="shrink-0 rounded bg-emerald-500/10 px-1 py-0.5 text-[10px] font-medium text-emerald-700 dark:text-emerald-300">Free</span>}
        <Menu.ItemIndicator><Check className="h-3.5 w-3.5" aria-hidden="true" /></Menu.ItemIndicator>
      </Menu.RadioItem>)}
    </Menu.RadioGroup>
  </>
}

export function Chip({ label, ariaLabel, disabled, children, open, onOpenChange, wide, tall, tag, accentColor, triggerExtra, onCloseAutoFocus, testId, menuTestId, triggerData }: { label: string; ariaLabel: string; disabled: boolean; children: ReactNode; open?: boolean; onOpenChange?: (open: boolean) => void; wide?: boolean; tall?: boolean; tag?: 'mac' | 'server'; accentColor?: string; triggerExtra?: ReactNode; onCloseAutoFocus?: (event: Event) => void; testId?: string; menuTestId?: string; triggerData?: Record<string, string | undefined> }) {
  const width = wide ? ' w-[min(340px,calc(100vw-24px))]' : ''
  const heightClass = tall ? tallContentClass : contentClass
  const [uncontrolledOpen, setUncontrolledOpen] = useState(false)
  const isOpen = open ?? uncontrolledOpen
  const handleOpenChange = (next: boolean) => {
    if (open === undefined) setUncontrolledOpen(next)
    onOpenChange?.(next)
  }
  // Radix DropdownMenu.Trigger opens on pointerdown, so a synthetic element.click() never toggles it.
  // Track whether a real pointerdown preceded click (and check event.detail > 0) so slow clicks or
  // render delays between pointerdown and click never double-toggle the menu closed.
  const pointerDownRef = useRef(false)
  return <Menu.Root modal={false} open={isOpen} onOpenChange={handleOpenChange}>
    <Menu.Trigger
      type="button"
      disabled={disabled}
      aria-label={ariaLabel}
      title={ariaLabel}
      data-testid={testId}
      data-disabled={disabled ? 'true' : undefined}
      {...triggerData}
      onPointerDown={() => { pointerDownRef.current = true }}
      onPointerCancel={() => { pointerDownRef.current = false }}
      onBlur={() => { pointerDownRef.current = false }}
      onClick={event => {
        if (disabled) return
        const fromPointer = pointerDownRef.current || event.detail > 0
        pointerDownRef.current = false
        if (!fromPointer) {
          event.preventDefault()
          handleOpenChange(!isOpen)
        }
      }}
      className={triggerExtra ? chipClass.replace('max-w-40', 'max-w-full') : chipClass}
    >
      {accentColor && <span className="mr-1 h-2 w-2 shrink-0 rounded-full" style={{ backgroundColor: accentColor }} aria-hidden="true" />}
      {tag === 'mac' && <Laptop className="mr-1 h-3 w-3 shrink-0" aria-hidden="true" />}
      {tag === 'server' && <Server className="mr-1 h-3 w-3 shrink-0" aria-hidden="true" />}
      <span className="min-w-0 max-w-40 truncate">{label}</span>
      {triggerExtra}
      <ChevronDown className="h-3 w-3 shrink-0" aria-hidden="true" />
    </Menu.Trigger>
    <Menu.Portal><Menu.Content data-testid={menuTestId} onCloseAutoFocus={onCloseAutoFocus} side="top" align="start" sideOffset={8} collisionPadding={12} className={`${heightClass}${width}`}>{children}</Menu.Content></Menu.Portal>
  </Menu.Root>
}

/** Runs open() when a usage notice asks to open this chat's usage (openChatContextMenuEvent). */
export function useOpenFromStatusBar(sessionId: string | undefined, open: () => void) {
  const openRef = useRef(open)
  openRef.current = open
  useEffect(() => {
    if (!sessionId) return
    const listener = (event: Event) => {
      if ((event as CustomEvent<{ sessionId?: string }>).detail?.sessionId === sessionId) openRef.current()
    }
    window.addEventListener(openChatContextMenuEvent, listener)
    return () => window.removeEventListener(openChatContextMenuEvent, listener)
  }, [sessionId])
}

/**
 * The model switcher in a Crew/Code chat's composer: one chip ("Sonnet 5.5 · High") opening Model, with every
 * coding agent this person can run here and its models, and Effort. The choices are the ones the Models page
 * offers; the server saves them for this chat and checks them. Only shown when the server lets this person open
 * Models (the project's owner); otherwise `fallback` (the plain label).
 */
const ComposerModelChips = memo(function ComposerModelChips({ tabId, workspacePath, label, fallback, actions, busy = false }: {
  tabId: string
  workspacePath: string
  label: string
  fallback: ReactNode
  actions?: ComposerActions
  busy?: boolean
}) {
  const phone = useMobileViewport()
  const afterClose = useRef<(() => void) | null>(null)
  const queryClient = useQueryClient()
  const meta = useChatStore(state => state.chatTabs[tabId]?.metadata)
  const sessionId = useChatStore(state => state.chatTabs[tabId]?.sessionId) || ''
  const [saving, setSaving] = useState(false)
  const [menuOpen, setMenuOpen] = useState(false)
  const [mobileSheetView, setMobileSheetView] = useState<'main' | 'model' | 'cli' | 'account'>('main')
  const [mobileEffortOpen, setMobileEffortOpen] = useState(false)
  // This chat's switch note, read when the menu opens, and a model picked in a long chat waiting for the choice.
  const [switchNote, setSwitchNote] = useState('')
  const [contextTokens, setContextTokens] = useState(0)
  const [pendingSwitch, setPendingSwitch] = useState<{ option: AgentProfileProviderOption; modelId?: string; connectionId?: string; effort?: string } | null>(null)
  useEffect(() => {
    setSwitchNote('')
    setContextTokens(0)
    setPendingSwitch(null)
  }, [sessionId])
  useEffect(() => {
    if (!menuOpen || !sessionId) return
    let active = true
    fetchChatContextShared(sessionId).then(view => { if (active) { setSwitchNote(view?.switch_note || ''); setContextTokens(view?.used_tokens || 0) } }).catch(() => undefined)
    return () => { active = false }
  }, [menuOpen, sessionId])
  // A switch waiting for this chat's reply (the server's): shown beside the chip with Cancel until it is done.
  const contextView = useChatContextView(sessionId, busy, Boolean(sessionId))
  const queuedSwitch = contextView?.model_switch
  useEffect(() => {
    if (!queuedSwitch || !sessionId) return
    if (queuedSwitch.stage === 'failed') {
      useChatStore.getState().addToast(queuedSwitch.error || 'The model was not changed.', 'error')
      void changeChatContext(sessionId, { action: 'cancel_switch' })
      return
    }
    const timer = window.setInterval(() => {
      if (document.hidden) return
      void fetchChatContextShared(sessionId, true).then(view => {
        window.dispatchEvent(new CustomEvent(chatContextChangedEvent, { detail: view }))
        if (!view.model_switch) void queryClient.invalidateQueries({ queryKey: workChatModelsQueryKey(profileId, projectId) })
      }).catch(() => undefined)
    }, 3000)
    return () => window.clearInterval(timer)
  }, [queuedSwitch?.stage, queuedSwitch?.label, sessionId])
  const confirmSwitchRef = useRef<HTMLButtonElement>(null)
  useEffect(() => {
    if (pendingSwitch) confirmSwitchRef.current?.focus()
  }, [Boolean(pendingSwitch)])
  // A usage notice asks for this chat's usage: it is in the right pane now, not the model menu.
  useOpenFromStatusBar(sessionId, () => window.dispatchEvent(new CustomEvent(openChatContextPanelEvent, { detail: { sessionId } })))
  const profileId = meta?.agentProfileId || ''
  const { projectId, serverConnection, sshMachine, sourceConnection } = useChatMachinePlace(meta)
  const [machineAccountsModal, setMachineAccountsModal] = useState<{ addProvider?: string } | null>(null)
  const [byokBrowseModal, setByokBrowseModal] = useState<{ initialSearch: string } | null>(null)
  const [refreshingAccounts, setRefreshingAccounts] = useState(false)
  const [colorStripAccountId, setColorStripAccountId] = useState<string | null>(null)
  const [savingColorAccountId, setSavingColorAccountId] = useState<string | null>(null)
  const [colorSaveError, setColorSaveError] = useState('')
  const macProject = meta?.agentProfileChatLocation === 'mac' && !sourceConnection && projectId ? projectId : undefined
  const effectiveWorkspacePath = sourceConnection || macProject ? '' : workspacePath
  const key = meta?.agentProfileConversationKey
  const conversationKey = key && (key === projectId || key.startsWith(`${projectId}:chat:`)) ? key : meta?.agentProfileIsDefaultAgent ? projectId : ''
  // The server says this chat's model can't be used (a retired one, for example): the menu still opens, to pick another.
  const unavailable = Boolean(meta?.agentProfileModelUnavailable && !meta.agentProfileEngine)
  const enabled = Boolean(meta?.agentProfileCanOpenModels && !meta.isViewOnly && projectId && conversationKey && (meta.agentProfileEngine || unavailable))
  // "Pick another model" (e.g. FreeModelHint after a 429) opens this active chat's model menu directly.
  useEffect(() => {
    if (!enabled) return
    const listener = (event: Event) => {
      const activeTabId = useChatStore.getState().activeTabId
      if (activeTabId && activeTabId !== tabId) return
      event.preventDefault()
      setMenuOpen(true)
    }
    window.addEventListener(openChatModelPickerEvent, listener)
    return () => window.removeEventListener(openChatModelPickerEvent, listener)
  }, [enabled, tabId])
  const sources = useWorkModelSources({ profileId, profileVersion: meta?.agentProfileVersion, accountProduct: profileId, workspacePath: effectiveWorkspacePath, connection: sourceConnection, macProject, enabled })
  const selectedOption = !enabled ? undefined : unavailable
    ? sources.accounts ? sources.options.find(option => sources.accounts?.some(account => account.provider === option.provider && accountUsable(account) && accountConfigured(account))) ?? sources.options[0] : undefined
    : sources.options.find(option => option.id === meta?.agentProfileEngine)
  const connectionId = meta?.agentProfileConnectionID || undefined
  // A company account from a connected server counts on that server: its limits come from there.
  const companyServer = sources.accounts?.find(account => account.id === (connectionId || meta?.agentProfileChatConnectionID))?.via_connection
  const { workProviderIds, selectableModels, switchAccountFor, accountModels, accountModelsError, accountModelsLoading, accountSelectionDisabled, runtimeUnavailable, defaultForOption, levelsForModel, effortForModel, effortForPick } = useWorkModelChoices(sources, {
    selectedOption, selectedConnectionId: connectionId,
    inUseConnectionId: connectionId || ownDefaultConnectionId(sources.accounts, selectedOption?.provider),
    workspacePath: effectiveWorkspacePath, accountProduct: profileId, connection: sourceConnection, macProject,
    fetchModels: menuOpen || mobileEffortOpen,
  })

  const destinationConnection = pendingSwitch
    ? pendingSwitch.connectionId || (pendingSwitch.option.id === selectedOption?.id ? connectionId || meta?.agentProfileChatConnectionID : undefined) || switchAccountFor(pendingSwitch.option) || `global:${pendingSwitch.option.provider}`
    : undefined
  const destination = useWorkModelChoices(sources, {
    selectedOption: pendingSwitch?.option, selectedConnectionId: destinationConnection,
    inUseConnectionId: destinationConnection, workspacePath: effectiveWorkspacePath, accountProduct: profileId, connection: sourceConnection, macProject,
    fetchModels: Boolean(pendingSwitch),
  })

  // Cursor and Antigravity list models by running their program (agy takes seconds); ask as the menu opens
  // (throttled per connection) so the list is ready from the server's cache without spamming on every reopen.
  const lastWarmedRef = useRef(new Map<string, number>())
  const warmAccountModelLists = () => {
    const now = Date.now()
    for (const option of sources.options) {
      const provider = option.provider || ''
      if (!isAccountListedProvider(provider, sources.providerManifest) || option.id === selectedOption?.id || !workProviderIds.includes(provider)) continue
      const connId = switchAccountFor(option) || `global:${provider}`
      const warmKey = `${sourceConnection || macProject || 'local'}:${effectiveWorkspacePath}:${provider}:${connId}`
      if (now - (lastWarmedRef.current.get(warmKey) ?? 0) < 60_000) continue
      lastWarmedRef.current.set(warmKey, now)
      void fetchAccountModelsCached(provider, {
        connection_id: connId, workspace_path: effectiveWorkspacePath, product: profileId, connection: sourceConnection, mac_project: macProject,
      }).catch(() => undefined)
    }
  }
  const refreshMachineSources = () => {
    void sources.refresh()
    void queryClient.invalidateQueries({ queryKey: workChatModelsQueryKey(profileId, projectId) })
  }
  const openMachineAccounts = (addProvider?: string) => setMachineAccountsModal({ addProvider })
  const refreshAccountsNow = async () => {
    if (refreshingAccounts || macProject) return
    setRefreshingAccounts(true)
    try {
      await sources.refresh({ force: true })
    } catch {
      // ignore transient refresh failure; user can retry
    } finally {
      setRefreshingAccounts(false)
    }
  }
  const saveComposerAccountColor = async (account: ProviderConnection, hex: string) => {
    if (savingColorAccountId || macProject) return
    setSavingColorAccountId(account.id)
    setColorSaveError('')
    try {
      await saveAccountAccentColor(account, hex, sourceConnection)
      setColorStripAccountId(null)
      await sources.refresh()
    } catch (cause) {
      setColorSaveError(providerApiErrorText(cause, 'Could not save colour.'))
    } finally {
      setSavingColorAccountId(null)
    }
  }
  const renderAccountColorDotTrigger = (account: ProviderConnection, dotColor: string | undefined, size: 'sm' | 'md' = 'sm') => {
    if (!dotColor) return null
    const editable = !macProject && canEditAccountColor(account)
    const dotSize = size === 'md' ? 'h-2.5 w-2.5' : 'h-2 w-2'
    if (macProject) {
      return <span className={`${dotSize} shrink-0 rounded-full`} style={{ backgroundColor: dotColor }} aria-hidden="true" />
    }
    return (
      <button
        type="button"
        data-testid={`composer-account-color-btn-${account.id}`}
        aria-label={editable ? `Change colour for ${accountChoiceLabel(account)}` : 'Account colour'}
        title={editable ? 'Change colour' : `Managed by ${account.owner_name || 'the account owner'}`}
        onPointerDown={event => event.stopPropagation()}
        onClick={event => {
          event.preventDefault()
          event.stopPropagation()
          setColorSaveError('')
          setColorStripAccountId(current => (current === account.id ? null : account.id))
        }}
        className="inline-flex h-5 w-5 shrink-0 items-center justify-center rounded-full border border-transparent transition-colors hover:border-border hover:bg-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
      >
        <span className={`${dotSize} rounded-full`} style={{ backgroundColor: dotColor }} aria-hidden="true" />
      </button>
    )
  }
  const renderComposerColorStrip = (account: ProviderConnection) => {
    if (colorStripAccountId !== account.id) return null
    const editable = !macProject && canEditAccountColor(account)
    const pickedHex = account.accent_color_default ? '' : (account.accent_color || '')
    const autoHex = account.accent_color_default ? (account.accent_color || '') : ''
    return (
      <div
        data-testid={`composer-account-color-strip-${account.id}`}
        className="mx-1.5 mb-1.5 mt-0.5 rounded-lg border border-border bg-background/80 px-2 py-1.5"
        onPointerDown={event => event.stopPropagation()}
        onClick={event => event.stopPropagation()}
        onKeyDown={event => event.stopPropagation()}
      >
        {editable ? (
          <div className="space-y-1">
            <AccountColorSwatches
              pickedHex={pickedHex}
              autoHex={autoHex}
              size="sm"
              disabled={savingColorAccountId === account.id}
              onSelect={hex => void saveComposerAccountColor(account, hex)}
            />
            {colorSaveError && <p className="text-[10px] text-destructive">{colorSaveError}</p>}
          </div>
        ) : (
          <p className="text-[11px] text-muted-foreground">
            Only {account.owner_name || 'the account owner'} can change this colour.
          </p>
        )}
      </div>
    )
  }
  const refreshAccountsButton = !macProject && <RefreshAccountsButton refreshingAccounts={refreshingAccounts} refreshAccountsNow={refreshAccountsNow} />
  const closeMachineAccounts = () => {
    setMachineAccountsModal(null)
    refreshMachineSources()
  }
  const onMenuOpen = (open: boolean) => {
    setMenuOpen(open)
    if (open) {
      setMobileSheetView('main')
      if (sshMachine) void sources.refresh()
      warmAccountModelLists()
    } else {
      setPendingSwitch(null)
      setMobileSheetView('main')
    }
    actions?.onOpenChange?.(open)
  }
  useEffect(() => {
    if (!phone || (!menuOpen && !mobileEffortOpen)) return
    const onKey = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        setMenuOpen(false)
        setMobileEffortOpen(false)
        setPendingSwitch(null)
        setMobileSheetView('main')
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [phone, menuOpen, mobileEffortOpen])
  const onMenuClose = (event: Event) => { const action = afterClose.current; afterClose.current = null; if (action) { event.preventDefault(); action() } }
  const triggerExtra = <>
  </>
  // Attach stays available while model choices are loading.
  const attach = actions ? <ComposerAttachButton uploading={actions.uploading} onAttach={actions.onAttach} /> : null
  const fallbackMenu = actions ? <>{attach}<Chip label={label} ariaLabel="Chat menu" disabled={false} open={menuOpen} onOpenChange={onMenuOpen} onCloseAutoFocus={onMenuClose} triggerExtra={triggerExtra}>
    <ComposerActionItems {...actions} commands={undefined} sendOptions={actions.sendOptions ? { ...actions.sendOptions, onOpenCommands: undefined } : undefined} attachOnBar deferAction={action => { afterClose.current = action }} />
    <ComposerDisplayMenu busy={busy} />
  </Chip></> : fallback
  if (!selectedOption) return <>{fallbackMenu}</>
  // Where this chat's model runs, shown only when there is a choice: this program has both an account on
  // this Mac and a company account from a connected server.
  const machine = desktopLabels()
  const programAccounts = (sources.accounts || []).filter(account => account.provider === selectedOption.provider)
  const inUseAccount = programAccounts.find(account => account.id === (connectionId || ownDefaultConnectionId(sources.accounts, selectedOption.provider) || `global:${selectedOption.provider}`))
  const sourceTag = inUseAccount && programAccounts.some(account => account.via_connection) && programAccounts.some(account => !account.via_connection)
    ? inUseAccount.via_connection ? (inUseAccount.display_name.split(' · ')[0]?.trim() || 'Server') : machine.shortName
    : undefined
  const keyService = selectedOption?.provider === 'pi-cli' ? byokServiceOf(inUseAccount) : undefined
  const canManageByok = Boolean(keyService && inUseAccount && !inUseAccount.via_connection && (inUseAccount.can_manage === true || accountRelation(inUseAccount) === 'own'))
  const saveByokPicks = async (nextModels: string[]) => {
    if (!inUseAccount || nextModels.length === 0) return
    if (sourceConnection) {
      await serverAccounts(sourceConnection).updateAccount(inUseAccount.id, { allowed_models: nextModels })
    } else {
      await llmConfigService.setAccountAllowedModels(inUseAccount.id, nextModels)
    }
    window.dispatchEvent(new Event('provider-connections-changed'))
    void sources.refresh()
  }
  const toggleByokPin = async (modelId: string) => {
    if (!inUseAccount) return
    const current = inUseAccount.allowed_models ?? []
    const exists = current.includes(modelId)
    if (exists && current.length <= 1) return
    const next = exists ? current.filter(id => id !== modelId) : [...current, modelId]
    try {
      await saveByokPicks(next)
    } catch (cause) {
      useChatStore.getState().addToast(providerApiErrorText(cause, 'Could not update pinned models.'), 'error')
    }
  }
  const useByokModel = async (modelId: string) => {
    if (!inUseAccount) return
    const current = inUseAccount.allowed_models ?? []
    const newlyPinned = !current.includes(modelId)
    if (newlyPinned) {
      await saveByokPicks([...current, modelId])
    }
    if (!pickModel(selectedOption, modelId)) setMenuOpen(false)
    if (newlyPinned) {
      const shortName = modelId.includes('/') ? modelId.slice(modelId.indexOf('/') + 1) : modelId
      useChatStore.getState().addToast(`Switched to ${shortName} · pinned to your quick list`, 'success')
    }
  }
  const models: Choice[] = accountSelectionDisabled ? [] : selectableModels.map(model => ({ id: model.model_id, label: model.model_name || model.model_id, isFree: Boolean(model.is_free) }))
  const currentModel = unavailable ? '' : meta?.agentProfileModelID || defaultForOption(selectedOption, connectionId).modelId
  const levels = unavailable ? [] : levelsForModel(currentModel)
  const currentEffort = effortForModel(currentModel, meta?.agentProfileReasoningEffort)
  const effortLabel = levels.find(level => level.id === currentEffort)?.label
  // Antigravity puts the effort in the model id: the chip names the model and Effort picks the id's ending, as for Claude.
  const agyModel = selectedOption.provider === 'agy-cli' ? agyModelParts(currentModel || '') : null
  const modelLabel = agyModel && currentModel
    ? agyModelName(currentModel, models.find(model => model.id === currentModel)?.label)
    : models.find(model => model.id === currentModel)?.label || label
  const currentAccountId = connectionId || meta?.agentProfileChatConnectionID || ownDefaultConnectionId(sources.accounts, selectedOption.provider) || `global:${selectedOption.provider}`
  const groups = [{ option: selectedOption, current: true, models }]
  const cliGroups = modelCliGroups(sources.options, sources.accounts, workProviderIds, selectedOption, currentAccountId)
  const onThisMac = !sourceConnection && window.electronAPI?.getDesktopConnection?.() === 'local'
  const isProviderMissing = (providerId?: string) => Boolean(
    providerId && sources.providerManifest.find(provider => provider.id === providerId)?.runtime_available === false,
  )

  const memoryScope = sourceConnection || macProject || 'local'
  const rememberSwitch = (option: AgentProfileProviderOption, modelId: string, reasoningEffort: string | undefined, targetConnectionId?: string) => {
    const resolvedAccount = targetConnectionId || (option.id === selectedOption.id && !unavailable ? currentAccountId : switchAccountFor(option))
    // When leaving another CLI/account, also remember what this chat was running so switching back restores it (#8637).
    if (!unavailable && currentModel && (option.id !== selectedOption.id || (resolvedAccount && resolvedAccount !== currentAccountId))) {
      saveRememberedModelPick(
        { scope: memoryScope, provider: selectedOption.provider || selectedOption.id, connectionId: currentAccountId },
        { modelId: currentModel, reasoningEffort: currentEffort },
      )
    }
    saveRememberedModelPick(
      { scope: memoryScope, provider: option.provider || option.id, connectionId: resolvedAccount },
      { modelId, reasoningEffort },
    )
  }
  const save = async (option: AgentProfileProviderOption, modelId: string, reasoningEffort: string | undefined, targetConnectionId?: string) => {
    const current = option.id === selectedOption.id
    if (saving || (current && modelId === currentModel && reasoningEffort === currentEffort && (!targetConnectionId || targetConnectionId === currentAccountId))) return
    setSaving(true)
    try {
      const nextConnectionId = targetConnectionId || (current && !unavailable ? connectionId : switchAccountFor(option))
      await agentApi.setAgentProfileChatModel(profileId, projectId, {
        conversation_key: conversationKey, engine: option.id, model_id: modelId, reasoning_effort: reasoningEffort, connection_id: nextConnectionId,
      }, sourceConnection)
      rememberSwitch(option, modelId, reasoningEffort, nextConnectionId)
      await queryClient.invalidateQueries({ queryKey: workChatModelsQueryKey(profileId, projectId) })
    } catch (cause) {
      const reason = (cause as { response?: { data?: { error?: string } } })?.response?.data?.error
      useChatStore.getState().addToast(`Could not change the model${reason ? `: ${reason}` : ''}. This chat keeps its current model.`, 'error')
    } finally { setSaving(false) }
  }
  const switchTo = (option: AgentProfileProviderOption, modelId?: string, targetConnectionId?: string) => {
    if (!unavailable && option.id === selectedOption.id && (!targetConnectionId || targetConnectionId === currentAccountId)) return void save(option, modelId || currentModel, effortForPick(modelId || currentModel, currentEffort))
    const defaults = defaultForOption(option, targetConnectionId || switchAccountFor(option))
    const model = modelId || defaults.modelId
    void save(option, model, effortForPick(model, defaults.reasoningEffort, option), targetConnectionId)
  }
  // The server offers compaction for a long chat within one CLI. Across CLIs,
  // confirm the handoff without compacting the old CLI: recent context and archive access carry over.
  const pickModel = (option: AgentProfileProviderOption, modelId?: string, targetConnectionId?: string) => {
    const changes = option.id !== selectedOption.id || (modelId !== undefined && modelId !== currentModel) || Boolean(targetConnectionId && targetConnectionId !== currentAccountId)
    if (!changes || (option.id === selectedOption.id && !switchNote)) { switchTo(option, modelId, targetConnectionId); return false }
    setPendingSwitch({ option, modelId, connectionId: targetConnectionId })
    return true
  }
  const finishSwitch = async (compactFirst: boolean) => {
    const pending = pendingSwitch
    if (!pending) return
    const label = pendingModelLabel
    setPendingSwitch(null)
    setMenuOpen(false)
    if (compactFirst || busy) {
      // The server carries it out (switch after this reply): it waits for a running reply, summarizes first
      // when asked and waits for that, then switches, so the summary always runs on the old model.
      let model: string
      let effort: string | undefined
      let account: string | undefined
      if (pending.option.id !== selectedOption.id) {
        model = pending.modelId || destination.defaultForOption(pending.option, destinationConnection).modelId
        if (!destination.selectableModels.some(item => item.model_id === model) || destination.accountSelectionDisabled) return
        effort = destination.effortForPick(model, pending.effort, pending.option)
        account = destinationConnection
      } else {
        const defaults = defaultForOption(pending.option, pending.connectionId || switchAccountFor(pending.option))
        model = pending.modelId || defaults.modelId
        effort = effortForPick(model, defaults.reasoningEffort, pending.option)
        account = pending.connectionId || connectionId
      }
      await changeChatContext(sessionId, { action: 'switch_after_reply', switch: { project_id: projectId, engine: pending.option.id, model_id: model, reasoning_effort: effort, connection_id: account, label, compact: compactFirst } })
      rememberSwitch(pending.option, model, effort, account)
      return
    }
    if (pending.option.id !== selectedOption.id) {
      const model = pending.modelId || destination.defaultForOption(pending.option, destinationConnection).modelId
      if (!destination.selectableModels.some(item => item.model_id === model) || destination.accountSelectionDisabled) return
      void save(pending.option, model, destination.effortForPick(model, pending.effort, pending.option), destinationConnection)
    } else switchTo(pending.option, pending.modelId, pending.connectionId)
  }
  const pickEffort = (effort: string) => void save(selectedOption, currentModel, effort)
  // Accounts and providers live in the Providers dialog (or the SSH machine's own accounts dialog); this chat's model is chosen right here.
  const openModels = () => {
    if (sshMachine) { afterClose.current = () => openMachineAccounts(); return }
    useCommandDialogStore.getState().openDialog('models')
  }
  const openUsage = () => window.dispatchEvent(new CustomEvent('agentworks:open-chat-usage', { detail: { projectId } }))
  // Cursor and Antigravity list every variant of a model as its own entry; show them the way the Models page does:
  // by company, one row per model, variants as chips, older versions folded away.
  const accountChoices = isAccountListedProvider(selectedOption.provider, sources.providerManifest) && !accountSelectionDisabled
    ? accountModels.filter(model => models.some(choice => choice.id === model.model_id)) : []
  const separator = <Menu.Separator className="my-1 h-px bg-border" />
  // AccountModelPicker has its own scrollable list; give the submenu extra height so multi-maker lists
  // (e.g. Antigravity's Google + Anthropic sections) stay visible together without clipping below 360px.
  const subContentClass = accountChoices.length > 1
    ? 'z-[100] max-h-[min(540px,var(--radix-dropdown-menu-content-available-height))] w-[min(340px,calc(100vw-24px))] overflow-y-auto overscroll-contain rounded-xl border border-border bg-popover p-1.5 text-popover-foreground shadow-lg'
    : canManageByok
      ? `${contentClass} w-[min(340px,calc(100vw-24px))]`
      : contentClass
  const byokModal = byokBrowseModal && canManageByok && inUseAccount && keyService ? (
    <ComposerByokModal
      account={inUseAccount}
      service={keyService}
      currentModel={currentModel}
      workspacePath={effectiveWorkspacePath || undefined}
      connection={sourceConnection}
      initialSearch={byokBrowseModal.initialSearch}
      onSavePicks={saveByokPicks}
      onUseModel={useByokModel}
      onClose={() => setByokBrowseModal(null)}
    />
  ) : null
  // This chat's account, one row in the menu: which account it uses and where that login works (PLAT-856-441).
  const currentAccounts = cliGroups.find(group => group.option.id === selectedOption.id)?.accounts || []
  const inUseAccountChoice = currentAccounts.find(account => account.id === currentAccountId)
  const accountChoiceLabel = (account: (typeof currentAccounts)[number]) => account.via_connection
    ? account.display_name.replace(/ \(yours, Mac \+ online\)$/, '')
    : sshMachine
      ? (accountRelation(account) === 'server' ? sshMachine.name : account.display_name)
      : onThisMac && accountRelation(account) === 'server' ? machine.ThisComputer : accountOptionLabel(account)
  const accountReach = (account: (typeof currentAccounts)[number]) => account.own_on_server || account.auth_method === 'server_login' ? `${machine.shortName} + online` : ''
  if (workProviderIds.length < 2 && groups.length < 2 && models.length < 2 && levels.length < 2 && !sessionId && !canManageByok) return <>{fallbackMenu}</>
  // The chip names the model; effort is its own dropdown beside it, so changing it is one click (owner, 25 Nov).
  // On an SSH machine without this chat's tool the chat can't run (the machine refuses the turn): say so on the chip.
  const missingOnMachine = Boolean(sshMachine && isProviderMissing(selectedOption.provider))
  const readyMachineOptions = sshMachine
    ? cliGroups.filter(group => group.option.id !== selectedOption.id
      && !isProviderMissing(group.option.provider)
      && group.accounts.some(account => accountUsable(account) && accountConfigured(account)))
    : []
  const accountAccentColor = (account?: ProviderConnection) => account?.accent_color || (sshMachine && (!account || !account.via_connection) ? sshMachine.accent_color : undefined)
  const chipAccentColor = inUseAccountChoice?.accent_color || inUseAccount?.accent_color || sshMachine?.accent_color
  const chipLabel = missingOnMachine ? (readyMachineOptions.length > 0 ? 'Pick AI tool' : 'No AI tool') : modelLabel
  const shownEffortLabel = agyModel ? agyEffortChoices(models, currentModel).find(choice => choice.id === agyModel.effort)?.label : effortLabel
  const agyEfforts = agyModel?.effort ? agyEffortChoices(models, currentModel) : []
  const agyEffortLabel = agyEfforts.find(choice => choice.id === agyModel?.effort)?.label
  const effortChip = agyModel
    ? agyEfforts.length > 1 && agyEffortLabel
      ? <Chip label={agyEffortLabel} ariaLabel={`Effort: ${agyEffortLabel}`} disabled={saving} testId={TID.COMPOSER_EFFORT_CHIP} triggerData={{ 'data-effort': agyModel.effort }}>
        <ChoiceItems title="Effort" choices={agyEfforts} value={agyModel.effort} onPick={effort => void save(selectedOption, agyModelId(models, agyModel.base, effort), effort)} />
      </Chip> : null
    : levels.length > 1 && effortLabel
      ? <Chip label={effortLabel} ariaLabel={`Effort: ${effortLabel}`} disabled={saving} testId={TID.COMPOSER_EFFORT_CHIP} triggerData={{ 'data-effort': currentEffort }}>
        <ChoiceItems title="Effort" choices={levels} value={currentEffort} onPick={pickEffort} />
      </Chip> : null
  // One composer trigger; the main list keeps the current model and account visible.
  const sourceText = sshMachine ? `Runs on ${sshMachine.name} (SSH machine)`
    : sourceTag ? (sourceTag === machine.shortName ? `Runs on ${machine.thisComputer}` : `Runs on ${sourceTag} (organization account)`) : ''
  const changesCLI = Boolean(pendingSwitch && pendingSwitch.option.id !== selectedOption.id)
  const pendingCLI = pendingSwitch?.option.label || pendingSwitch?.option.provider || ''
  const currentCLI = selectedOption.label || selectedOption.provider || ''
  const pendingKeepsAccount = !pendingSwitch?.connectionId || pendingSwitch.connectionId === currentAccountId
  const pendingModelID = pendingSwitch ? pendingSwitch.modelId || (!changesCLI && pendingKeepsAccount
    ? currentModel
    : (changesCLI
      ? destination.defaultForOption(pendingSwitch.option, destinationConnection).modelId
      : defaultForOption(pendingSwitch.option, pendingSwitch.connectionId || switchAccountFor(pendingSwitch.option)).modelId)) : ''
  const pendingModelLabel = destination.selectableModels.find(model => model.model_id === pendingModelID)?.model_name || models.find(model => model.id === pendingModelID)?.label
    || sources.providerManifest.find(provider => provider.id === pendingSwitch?.option.provider)?.models?.find(model => model.model_id === pendingModelID)?.model_name
    || pendingModelID || 'Default model'
  const pendingAccount = sources.accounts?.find(account => account.id === (destinationConnection || currentAccountId))
  const pendingAccountLabel = pendingAccount ? pendingAccount.via_connection ? pendingAccount.display_name
    : sshMachine ? (accountRelation(pendingAccount) === 'server' ? sshMachine.name : pendingAccount.display_name)
    : onThisMac && accountRelation(pendingAccount) === 'server' ? machine.ThisComputer : accountOptionLabel(pendingAccount) : ''
  const destinationModels = destination.selectableModels
  const destinationLevels = destination.levelsForModel(pendingModelID, pendingSwitch?.option)
  const destinationEffort = destination.effortForPick(pendingModelID, pendingSwitch?.effort, pendingSwitch?.option)
  const destinationReady = !destination.accountSelectionDisabled && destinationModels.some(model => model.model_id === pendingModelID)
  const stageDestination = (option: AgentProfileProviderOption, account?: string) => {
    const nextAccount = account || switchAccountFor(option) || `global:${option.provider}`
    setPendingSwitch({ option, connectionId: nextAccount, modelId: undefined, effort: undefined })
  }
  const fieldClass = 'flex items-center justify-between gap-3 border-b border-border px-2.5 py-2 text-xs last:border-0'
  const selectClass = 'min-w-0 max-w-[190px] rounded bg-popover p-1 text-right text-popover-foreground outline-none focus-visible:ring-2 focus-visible:ring-ring'
  const switchActionClass = 'flex w-full cursor-pointer items-center rounded-md border px-3 py-2.5 text-left text-[13px] font-medium outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:pointer-events-none disabled:opacity-50'
  const accountKind = inUseAccount ? (inUseAccount.via_connection ? 'server' : 'mac') : undefined
  const confirmDisabled = Boolean(changesCLI && (!destinationReady || destination.accountModelsLoading))

  // On phones, nested Radix Menu.SubContent overflows the right edge of the viewport; use full-width bottom sheets
  // with in-place drill-down for Model, Effort, CLI, Account, and Slash commands (#6517).
  if (phone) {
    const mobileEffortChoices = agyModel ? agyEfforts : levels
    const mobileEffortValue = agyModel ? agyModel.effort : currentEffort
    const mobileEffortDisplay = agyModel ? agyEffortLabel : effortLabel
    const mobilePickEffort = (nextEffort: string) => {
      setMobileEffortOpen(false)
      if (agyModel) void save(selectedOption, agyModelId(models, agyModel.base, nextEffort), nextEffort)
      else pickEffort(nextEffort)
    }
    const mobileRowClass = 'flex w-full items-center gap-2.5 rounded-xl px-3 py-3 text-left text-sm text-foreground hover:bg-muted active:bg-muted disabled:pointer-events-none disabled:opacity-50'
    const currentCliLabel = selectedOption.label || selectedOption.provider || selectedOption.id
    const mobileSheetTitle = pendingSwitch
      ? `Switch to ${changesCLI ? pendingCLI : pendingModelLabel}?`
      : mobileSheetView === 'model'
        ? 'Model'
        : mobileSheetView === 'cli'
          ? 'CLI'
          : mobileSheetView === 'account'
            ? 'Account'
            : 'Model and effort'
    return <>
      {attach}
      <button type="button" disabled={saving} data-testid={TID.COMPOSER_MODEL_CHIP}
        data-cli={selectedOption.provider || selectedOption.id} data-model={currentModel} data-account-kind={accountKind}
        aria-label={`Model: ${chipLabel}${shownEffortLabel ? `, effort ${shownEffortLabel}` : ''}`}
        aria-expanded={menuOpen}
        onClick={() => onMenuOpen(!menuOpen)}
        className="inline-flex min-w-0 shrink max-w-[180px] items-center gap-0.5 rounded px-1 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-50">
        {chipAccentColor && (
          <span className="h-2 w-2 shrink-0 rounded-full" style={{ backgroundColor: chipAccentColor }} aria-hidden="true" />
        )}
        <span className="min-w-0 truncate">{mobileEffortChoices.length > 1 && mobileEffortDisplay ? `${chipLabel} · ${mobileEffortDisplay}` : chipLabel}</span>
        <ChevronDown className="h-3 w-3 shrink-0" aria-hidden="true" />
      </button>
      {queuedSwitch && queuedSwitch.stage !== 'failed' && <span data-testid={TID.MODEL_SWITCH_QUEUED} className="inline-flex min-w-0 items-center gap-1 text-[11px] text-muted-foreground">
        <span className="truncate">{queuedSwitch.stage === 'compacting' ? `Summarizing → ${queuedSwitch.label}` : `→ ${queuedSwitch.label}`}</span>
      </span>}

      {/* Mobile Effort bottom sheet */}
      {mobileEffortOpen && typeof document !== 'undefined' && createPortal(
        <div data-mobile-sheet="" className="fixed inset-0 z-[100] flex flex-col justify-end bg-overlay/60 backdrop-blur-[2px]" role="dialog" aria-modal="true" aria-label="Reasoning effort" onClick={() => setMobileEffortOpen(false)}>
          <div data-testid="mobile-effort-sheet" className="max-h-[75dvh] w-full max-w-none overflow-y-auto overscroll-contain rounded-t-2xl border-t border-border bg-popover text-popover-foreground shadow-2xl pb-[max(1.25rem,env(safe-area-inset-bottom))]" onClick={event => event.stopPropagation()}>
            <div className="flex items-center justify-between border-b border-border px-3.5 py-2.5">
              <span className="text-sm font-semibold text-foreground">Reasoning effort</span>
              <button type="button" aria-label="Close" onClick={() => setMobileEffortOpen(false)} className="inline-flex h-7 w-7 items-center justify-center rounded-full text-muted-foreground hover:bg-muted hover:text-foreground">
                <X className="h-4 w-4" aria-hidden="true" />
              </button>
            </div>
            <div className="space-y-0.5 p-2">
              {mobileEffortChoices.map(choice => (
                <button key={choice.id} type="button" disabled={saving} data-selected={choice.id === mobileEffortValue ? 'true' : undefined}
                  onClick={() => mobilePickEffort(choice.id)} className={mobileRowClass}>
                  <span className="min-w-0 flex-1 font-medium">{choice.label}</span>
                  {choice.id === mobileEffortValue && <Check className="h-4 w-4 shrink-0 text-primary" aria-hidden="true" />}
                </button>
              ))}
            </div>
          </div>
        </div>,
        document.body,
      )}

      {/* Mobile Model / CLI / Account bottom sheet */}
      {menuOpen && typeof document !== 'undefined' && createPortal(
        <div data-mobile-sheet="" className="fixed inset-0 z-[100] flex flex-col justify-end bg-overlay/60 backdrop-blur-[2px]" role="dialog" aria-modal="true" aria-label={mobileSheetTitle} onClick={() => onMenuOpen(false)}>
          <div data-testid={TID.MODEL_SETUP_MENU} className="max-h-[82dvh] w-full max-w-none overflow-y-auto overscroll-contain rounded-t-2xl border-t border-border bg-popover text-popover-foreground shadow-2xl pb-[max(1.25rem,env(safe-area-inset-bottom))]" onClick={event => event.stopPropagation()}>
            <div className="flex items-center justify-between gap-2 border-b border-border px-3.5 py-2.5">
              {pendingSwitch ? (
                <button type="button" onClick={() => setPendingSwitch(null)} className="inline-flex items-center gap-1 rounded-md py-0.5 pr-2 text-sm font-semibold text-foreground hover:bg-muted">
                  <ChevronLeft className="h-4 w-4 text-muted-foreground" aria-hidden="true" />
                  <span>{mobileSheetTitle}</span>
                </button>
              ) : mobileSheetView !== 'main' ? (
                <button type="button" data-testid="mobile-model-sheet-back" onClick={() => setMobileSheetView('main')} className="inline-flex items-center gap-1 rounded-md py-0.5 pr-2 text-sm font-semibold text-foreground hover:bg-muted">
                  <ChevronLeft className="h-4 w-4 text-muted-foreground" aria-hidden="true" />
                  <span>{mobileSheetTitle}</span>
                </button>
              ) : (
                <span className="text-sm font-semibold text-foreground">{mobileSheetTitle}</span>
              )}
              <div className="flex items-center gap-1">
                {!macProject && !pendingSwitch && (
                  <button
                    type="button"
                    data-testid="composer-refresh-accounts"
                    aria-label="Refresh accounts"
                    title="Sync & refresh accounts"
                    disabled={refreshingAccounts}
                    onClick={() => void refreshAccountsNow()}
                    className="inline-flex h-7 w-7 items-center justify-center rounded-full text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"
                  >
                    <RefreshCw className={`h-3.5 w-3.5 ${refreshingAccounts ? 'animate-spin' : ''}`} aria-hidden="true" />
                  </button>
                )}
                <button type="button" aria-label="Close" onClick={() => onMenuOpen(false)} className="inline-flex h-7 w-7 items-center justify-center rounded-full text-muted-foreground hover:bg-muted hover:text-foreground">
                  <X className="h-4 w-4" aria-hidden="true" />
                </button>
              </div>
            </div>

            {pendingSwitch ? (
              <div className="min-w-0 p-3.5" aria-label="Finish changing the model" data-testid={TID.MODEL_SWITCH_PANEL} data-target-cli={pendingSwitch.option.provider || pendingSwitch.option.id} data-target-model={pendingModelID}>
                <p className="mb-3 text-xs text-muted-foreground">{changesCLI ? 'Continue in this tab' : currentCLI}{pendingAccountLabel ? ` · ${pendingAccountLabel}` : ''}</p>
                <div className="mb-3 flex items-center gap-2.5 rounded-lg border border-border bg-muted/40 px-3 py-2.5 text-xs">
                  <div className="min-w-0 flex-1"><span className="block text-[10px] text-muted-foreground">Current</span><span>{changesCLI ? `${currentCLI} · ` : ''}{modelLabel}</span></div>
                  <ArrowRight className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
                  <div className="min-w-0 flex-1"><span className="block text-[10px] text-muted-foreground">Next reply</span><span>{changesCLI ? `${pendingCLI} · ` : ''}{pendingModelLabel}</span></div>
                </div>
                {changesCLI && <div className="mb-3 rounded-lg border border-border">
                  <label className={fieldClass}><span className="text-muted-foreground">CLI</span><select data-testid={TID.MODEL_SWITCH_CLI} name="model-switch-cli" aria-label="CLI" className={selectClass} value={pendingSwitch.option.id} onChange={event => {
                    const option = cliGroups.find(group => group.option.id === event.target.value)?.option
                    if (option) stageDestination(option)
                  }}>{cliGroups.filter(group => group.option.id !== selectedOption.id).map(group => {
                    const name = group.option.label || group.option.provider || group.option.id
                    return <option key={group.option.id} value={group.option.id}>{isProviderMissing(group.option.provider) ? `${name} (not installed)` : name}</option>
                  })}</select></label>
                  <label className={fieldClass}><span className="text-muted-foreground">Account</span><select data-testid={TID.MODEL_SWITCH_ACCOUNT} name="model-switch-account" aria-label="Account" className={selectClass} value={destinationConnection} onChange={event => stageDestination(pendingSwitch.option, event.target.value)}>
                    {cliGroups.find(group => group.option.id === pendingSwitch.option.id)?.accounts.map(account => <option key={account.id} value={account.id}>{accountChoiceLabel(account)}</option>)}
                  </select></label>
                  <label className={fieldClass}><span className="text-muted-foreground">Model</span><select data-testid={TID.MODEL_SWITCH_MODEL} name="model-switch-model" aria-label="Model" className={selectClass} value={destination.accountModelsLoading ? '' : destinationReady ? pendingModelID : ''} disabled={destination.accountModelsLoading || destination.accountSelectionDisabled || !destinationModels.length} onChange={event => setPendingSwitch({ ...pendingSwitch, modelId: event.target.value, effort: undefined })}>
                    {destination.accountModelsLoading ? <option value="">Loading models…</option> : !destinationReady && <option value="">Choose a model</option>}
                    {modelOptionGroups(destinationModels).map(group => group.label
                      ? <optgroup key={group.label} label={group.label}>{group.models.map(model => <option key={model.id} value={model.id}>{model.label}</option>)}</optgroup>
                      : group.models.map(model => <option key={model.id} value={model.id}>{model.label}</option>))}
                  </select></label>
                  {destinationLevels.length > 0 && <label className={fieldClass}><span className="text-muted-foreground">Reasoning effort</span><select data-testid={TID.MODEL_SWITCH_EFFORT} name="model-switch-effort" aria-label="Reasoning effort" className={selectClass} value={destinationEffort || ''} onChange={event => setPendingSwitch({ ...pendingSwitch, effort: event.target.value })}>
                    {destinationLevels.map(level => <option key={level.id} value={level.id}>{level.label}</option>)}
                  </select></label>}
                </div>}
                <button type="button" data-testid={TID.MODEL_SWITCH_CONFIRM} disabled={confirmDisabled} className={`${switchActionClass} mb-2 border-foreground/80 bg-foreground text-background hover:opacity-90`}
                  onClick={() => void finishSwitch(!changesCLI)}>{changesCLI ? `Switch to ${pendingCLI}` : 'Summarize & switch'}</button>
                {!changesCLI && <button type="button" className={`${switchActionClass} border-border hover:bg-muted`} onClick={() => void finishSwitch(false)}>Keep full history & switch</button>}
              </div>
            ) : mobileSheetView === 'model' ? (
              <div className="space-y-1 p-2">
                {canManageByok && inUseAccount && keyService ? (
                  <ComposerByokInlinePicker
                    account={inUseAccount}
                    service={keyService}
                    pinnedModels={models}
                    currentModel={currentModel}
                    workspacePath={effectiveWorkspacePath || undefined}
                    connection={sourceConnection}
                    disabled={saving}
                    onSelectPinned={modelId => { if (!pickModel(selectedOption, modelId)) onMenuOpen(false) }}
                    onUseCatalogModel={modelId => useByokModel(modelId)}
                    onTogglePin={toggleByokPin}
                    onOpenBrowse={initialSearch => { onMenuOpen(false); setByokBrowseModal({ initialSearch }) }}
                  />
                ) : accountChoices.length > 1 ? (
                  <AccountModelPicker models={accountChoices} selectedModelId={currentModel} loading={accountModelsLoading} onSelect={modelId => { if (!pickModel(selectedOption, modelId)) onMenuOpen(false) }} />
                ) : models.length > 0 ? (
                  models.map(model => (
                    <button key={model.id} type="button" disabled={saving} data-testid={TID.MODEL_OPTION} data-id={model.id} data-selected={model.id === currentModel ? 'true' : undefined}
                      onClick={() => { if (!pickModel(selectedOption, model.id)) onMenuOpen(false) }} className={mobileRowClass}>
                      <span className="min-w-0 flex-1 truncate font-medium">{model.label}</span>
                      {model.isFree && <span className="shrink-0 rounded bg-emerald-500/10 px-1.5 py-0.5 text-[10px] font-medium text-emerald-700 dark:text-emerald-300">Free</span>}
                      {model.id === currentModel && <Check className="h-4 w-4 shrink-0 text-primary" aria-hidden="true" />}
                    </button>
                  ))
                ) : (
                  <p className="px-3 py-2 text-xs text-muted-foreground">{accountModelsLoading ? 'Loading models…' : accountModelsError || 'No alternate models available for this CLI.'}</p>
                )}
              </div>
            ) : mobileSheetView === 'cli' ? (
              <div className="space-y-1 p-2">
                {cliGroups.map(({ option, accounts }) => {
                  const missing = isProviderMissing(option.provider)
                  const cliStatus = missing ? null : cliStatusMeta(accounts)
                  const activeCli = option.id === selectedOption.id
                  const targetAccount = accounts.find(account => accountUsable(account) && accountConfigured(account))
                  return (
                    <button key={option.id} type="button" disabled={saving || missing || (!activeCli && !targetAccount)}
                      data-testid={TID.CLI_OPTION} data-id={option.provider || option.id} data-selected={activeCli ? 'true' : undefined}
                      onClick={() => {
                        if (activeCli) { setMobileSheetView('main'); return }
                        if (!pickModel(option, undefined, targetAccount?.id)) onMenuOpen(false)
                      }} className={mobileRowClass}>
                      <span className="min-w-0 flex-1 truncate font-medium">{option.label || option.provider || option.id}</span>
                      {missing ? <span className="shrink-0 rounded-full border border-border px-1.5 text-[10px] text-muted-foreground">Not installed</span> : renderStatusHint(cliStatus)}
                      {activeCli && <Check className="h-4 w-4 shrink-0 text-primary" aria-hidden="true" />}
                    </button>
                  )
                })}
              </div>
            ) : mobileSheetView === 'account' ? (
              <div className="space-y-1 p-2">
                {currentAccounts.map(account => {
                  const available = accountUsable(account) && accountConfigured(account)
                  const status = accountStatusMeta(account, available)
                  const dotColor = accountAccentColor(account)
                  return (
                    <div key={account.id}>
                      <div className="flex items-center gap-1">
                        {renderAccountColorDotTrigger(account, dotColor, 'md')}
                        <button type="button" disabled={saving || !available}
                          data-testid={TID.ACCOUNT_OPTION} data-id={account.id} data-selected={account.id === currentAccountId ? 'true' : undefined}
                          onClick={() => { if (!pickModel(selectedOption, undefined, account.id)) onMenuOpen(false) }} className={`${mobileRowClass} flex-1`}>
                          <span className="min-w-0 flex-1 truncate font-medium">{accountChoiceLabel(account)}{!available ? ` · ${NO_LONGER_AVAILABLE}` : ''}</span>
                          {renderStatusHint(status)}
                          {account.id === currentAccountId && <Check className="h-4 w-4 shrink-0 text-primary" aria-hidden="true" />}
                        </button>
                      </div>
                      {renderComposerColorStrip(account)}
                    </div>
                  )
                })}
              </div>
            ) : (
              <div className="space-y-0.5 p-2">
                {sourceText && <div className="flex items-center gap-1.5 px-3 pb-1.5 pt-1 text-xs text-muted-foreground">
                  {sshMachine?.accent_color && <span className="h-2 w-2 shrink-0 rounded-full" style={{ backgroundColor: sshMachine.accent_color }} aria-hidden="true" />}
                  {sshMachine ? <Terminal className="h-3.5 w-3.5 shrink-0" aria-hidden="true" /> : sourceTag === machine.shortName ? <Laptop className="h-3.5 w-3.5 shrink-0" aria-hidden="true" /> : <Server className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />}
                  <span className="min-w-0 truncate">{sourceText}</span>
                </div>}
                <button type="button" data-testid={TID.MODEL_SETUP_MODEL} onClick={() => setMobileSheetView('model')} className={mobileRowClass}>
                  <span className="flex-1 font-medium">Model</span>
                  <span className="max-w-[55%] truncate text-xs text-muted-foreground">{modelLabel}</span>
                  <ChevronRight className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
                </button>
                {mobileEffortChoices.length > 1 && mobileEffortDisplay && (
                  <button type="button" onClick={() => { onMenuOpen(false); setMobileEffortOpen(true) }} className={mobileRowClass}>
                    <span className="flex-1 font-medium">Effort</span>
                    <span className="text-xs text-muted-foreground">{mobileEffortDisplay}</span>
                    <ChevronRight className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
                  </button>
                )}
                <button type="button" data-testid={TID.MODEL_SETUP_CLI} onClick={() => setMobileSheetView('cli')} className={mobileRowClass}>
                  <span className="flex-1 font-medium">CLI</span>
                  <span className="max-w-[55%] truncate text-xs text-muted-foreground">{currentCliLabel}</span>
                  <ChevronRight className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
                </button>
                {currentAccounts.length > 0 && (
                  <button type="button" data-testid={TID.MODEL_SETUP_ACCOUNT} onClick={() => setMobileSheetView('account')} className={mobileRowClass}>
                    <span className="flex-1 font-medium">Account</span>
                    <span className="max-w-[55%] truncate text-xs text-muted-foreground">{inUseAccountChoice ? accountChoiceLabel(inUseAccountChoice) : NO_LONGER_AVAILABLE}</span>
                    <ChevronRight className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
                  </button>
                )}
                {!macProject && <>
                  <div className="my-1.5 h-px bg-border" />
                  <button type="button" data-testid={TID.MODEL_SETUP_ACCOUNTS_PAGE} onClick={() => { onMenuOpen(false); openModels() }} className={mobileRowClass}>
                    <Settings2 className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
                    <span className="flex-1 font-medium">Models &amp; accounts</span>
                  </button>
                </>}
              </div>
            )}
          </div>
        </div>,
        document.body,
      )}
      {byokModal}
      {machineAccountsModal && sshMachine && (
        <MachineAIAccountsModal server={sshMachine} initialAddProvider={machineAccountsModal.addProvider} onClose={closeMachineAccounts} onChanged={refreshMachineSources} />
      )}
    </>
  }
  return <>{attach}<Chip label={chipLabel} ariaLabel={`Model: ${chipLabel}${shownEffortLabel ? `, effort ${shownEffortLabel}` : ''}${sourceText ? `. ${sourceText}` : ''}`} disabled={saving} open={menuOpen} onOpenChange={onMenuOpen} onCloseAutoFocus={onMenuClose}
    testId={TID.COMPOSER_MODEL_CHIP} menuTestId={TID.MODEL_SETUP_MENU}
    triggerData={{ 'data-cli': selectedOption.provider || selectedOption.id, 'data-model': currentModel, 'data-account-kind': accountKind }}
    triggerExtra={triggerExtra} wide tall={Boolean(pendingSwitch)} tag={sourceTag ? (sourceTag === machine.shortName ? 'mac' : 'server') : undefined} accentColor={chipAccentColor}>
    {pendingSwitch ? <div className="min-w-0 p-2.5" aria-label="Finish changing the model" data-testid={TID.MODEL_SWITCH_PANEL} data-target-cli={pendingSwitch.option.provider || pendingSwitch.option.id} data-target-model={pendingModelID} onKeyDown={event => event.stopPropagation()}>
      <Menu.Label className="mb-0.5 text-base font-semibold leading-snug">Switch to {changesCLI ? pendingCLI : pendingModelLabel}?</Menu.Label>
      <p className="mb-2.5 text-xs text-muted-foreground">{changesCLI ? 'Continue in this tab' : currentCLI}{pendingAccountLabel ? ` · ${pendingAccountLabel}` : ''}</p>
      <div className="mb-2.5 flex items-center gap-2.5 rounded-md border border-border bg-muted/40 px-3 py-2 text-xs">
        <div className="min-w-0 flex-1"><span className="block text-[10px] text-muted-foreground">Current</span><span>{changesCLI ? `${currentCLI} · ` : ''}{modelLabel}</span></div>
        <ArrowRight className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
        <div className="min-w-0 flex-1"><span className="block text-[10px] text-muted-foreground">Next reply</span><span>{changesCLI ? `${pendingCLI} · ` : ''}{pendingModelLabel}</span></div>
      </div>
      {changesCLI && <div className="mb-2.5 rounded-md border border-border">
        <label className={fieldClass}><span className="text-muted-foreground">CLI</span><select data-testid={TID.MODEL_SWITCH_CLI} name="model-switch-cli" aria-label="CLI" className={selectClass} value={pendingSwitch.option.id} onChange={event => {
          const option = cliGroups.find(group => group.option.id === event.target.value)?.option
          if (option) stageDestination(option)
        }}>{cliGroups.filter(group => group.option.id !== selectedOption.id).map(group => {
          const name = group.option.label || group.option.provider || group.option.id
          return <option key={group.option.id} value={group.option.id}>{isProviderMissing(group.option.provider) ? `${name} (not installed)` : name}</option>
        })}</select></label>
        <label className={fieldClass}><span className="text-muted-foreground">Account</span><select data-testid={TID.MODEL_SWITCH_ACCOUNT} name="model-switch-account" aria-label="Account" className={selectClass} value={destinationConnection} onChange={event => stageDestination(pendingSwitch.option, event.target.value)}>
          {cliGroups.find(group => group.option.id === pendingSwitch.option.id)?.accounts.map(account => <option key={account.id} value={account.id}>{accountChoiceLabel(account)}</option>)}
        </select></label>
        <label className={fieldClass}><span className="text-muted-foreground">Model</span><select data-testid={TID.MODEL_SWITCH_MODEL} name="model-switch-model" aria-label="Model" className={selectClass} value={destination.accountModelsLoading ? '' : destinationReady ? pendingModelID : ''} disabled={destination.accountModelsLoading || destination.accountSelectionDisabled || !destinationModels.length} onChange={event => setPendingSwitch({ ...pendingSwitch, modelId: event.target.value, effort: undefined })}>
          {destination.accountModelsLoading ? <option value="">Loading models…</option> : !destinationReady && <option value="">Choose a model</option>}
          {modelOptionGroups(destinationModels).map(group => group.label
            ? <optgroup key={group.label} label={group.label}>{group.models.map(model => <option key={model.id} value={model.id}>{model.label}</option>)}</optgroup>
            : group.models.map(model => <option key={model.id} value={model.id}>{model.label}</option>))}
        </select></label>
        {destinationLevels.length > 0 && <label className={fieldClass}><span className="text-muted-foreground">Reasoning effort</span><select data-testid={TID.MODEL_SWITCH_EFFORT} name="model-switch-effort" aria-label="Reasoning effort" className={selectClass} value={destinationEffort || ''} onChange={event => setPendingSwitch({ ...pendingSwitch, effort: event.target.value })}>
          {destinationLevels.map(level => <option key={level.id} value={level.id}>{level.label}</option>)}
        </select></label>}
        {destination.accountModelsError && <div className="px-2.5 py-2 text-xs text-muted-foreground">
          <p>{destination.accountModelsError}</p>
          {destination.runtimeUnavailable && <button type="button" className="mt-1.5 inline-flex items-center gap-1 font-medium text-foreground underline underline-offset-2 hover:opacity-80" onClick={() => { setPendingSwitch(null); setMenuOpen(false); if (sshMachine) openMachineAccounts(); else openWorkspaceSettings('providers') }}>
            {sshMachine ? `AI accounts on ${sshMachine.name}` : 'Open Settings → AI accounts'}
          </button>}
        </div>}
      </div>}
      <p className="mb-3 text-xs leading-relaxed text-muted-foreground">{changesCLI
        ? `${pendingCLI} starts with recent messages and access to the full saved conversation. It can search older history when needed—not load it all upfront.`
        : `${contextTokens > 0 ? `This chat has ${formatTokens(contextTokens)} tokens. ` : ''}Continue with the current context, or summarize it first to make it smaller.`}</p>
      <div className="sticky bottom-0 -mx-2.5 -mb-2.5 border-t border-border bg-popover px-2.5 pb-2.5 pt-2.5">
        <button type="button" data-testid={TID.MODEL_SWITCH_CONFIRM} disabled={confirmDisabled} data-disabled={confirmDisabled ? 'true' : undefined} ref={confirmSwitchRef} className={`${switchActionClass} mb-1.5 border-foreground/80 bg-foreground text-background hover:opacity-90`}
          onClick={() => void finishSwitch(!changesCLI)}>{changesCLI ? `Switch to ${pendingCLI}` : 'Summarize & switch'}</button>
        {!changesCLI && <button type="button" className={`${switchActionClass} border-border hover:bg-muted`} onClick={() => void finishSwitch(false)}>Keep full history & switch</button>}
        <div className="mt-2 flex items-center justify-between gap-2">
          <p className="min-w-0 text-[11px] text-muted-foreground">{changesCLI ? 'Your chat stays here. No automatic summary.' : 'A summary keeps the key context, not every detail.'}{busy ? ' Happens after this reply.' : ''}</p>
          <button type="button" data-testid={TID.MODEL_SWITCH_CANCEL} className="shrink-0 cursor-pointer rounded px-1.5 py-0.5 text-xs text-muted-foreground outline-none hover:bg-muted hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring" onClick={() => setPendingSwitch(null)}>Cancel</button>
        </div>
      </div>
    </div> : <div className="min-w-0">
    {sourceText && <div className="flex items-center gap-1.5 px-2.5 pb-1 pt-0.5 text-[11px] text-muted-foreground">
      {sshMachine?.accent_color && <span className="h-2 w-2 shrink-0 rounded-full" style={{ backgroundColor: sshMachine.accent_color }} aria-hidden="true" />}
      {sshMachine ? <Terminal className="h-3 w-3 shrink-0" aria-hidden="true" /> : sourceTag === machine.shortName ? <Laptop className="h-3 w-3 shrink-0" aria-hidden="true" /> : <Server className="h-3 w-3 shrink-0" aria-hidden="true" />}
      <span className="min-w-0 truncate" title={sourceText}>{sourceText}</span>
    </div>}
    {sshMachine && missingOnMachine && <div className="mx-1.5 mb-1.5 rounded-md border border-amber-300 bg-amber-50 px-2.5 py-2 text-xs dark:border-amber-700 dark:bg-amber-950/40" data-testid="machine-tool-missing">
      <p className="font-medium text-foreground">{selectedOption.label || selectedOption.provider} isn't on {sshMachine.name}</p>
      {readyMachineOptions.length > 0 ? <>
        <p className="mt-0.5 text-muted-foreground">Switch this chat to an AI tool ready on {sshMachine.name}:</p>
        <div className="mt-1.5 flex flex-wrap gap-1.5">
          {readyMachineOptions.map(group => {
            const readyAccount = group.accounts.find(account => accountUsable(account) && accountConfigured(account))
            return <Menu.Item key={group.option.id} className="inline-flex cursor-pointer rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground outline-none hover:opacity-90"
              onSelect={() => { switchTo(group.option, undefined, readyAccount?.id) }}>
              Use {group.option.label || group.option.provider}
            </Menu.Item>
          })}
          <Menu.Item className="inline-flex cursor-pointer rounded-md border border-border bg-background px-2 py-1 text-xs text-foreground outline-none hover:bg-muted"
            onSelect={() => { afterClose.current = () => openMachineAccounts() }}>
            AI accounts
          </Menu.Item>
        </div>
      </> : <>
        <p className="mt-0.5 text-muted-foreground">Chats here run on the machine, so they need an AI tool installed there.</p>
        <Menu.Item className="mt-1.5 inline-flex cursor-pointer rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground outline-none" onSelect={() => { afterClose.current = () => openMachineAccounts() }}>
          Set up AI on {sshMachine.name}
        </Menu.Item>
      </>}
    </div>}
    <div className="flex items-center justify-between gap-2 pr-1">
      <Menu.Label className={labelClass}>Model setup</Menu.Label>
      {refreshAccountsButton}
    </div>
    <Menu.Sub>
      {modelSetupRow('Model', modelLabel, TID.MODEL_SETUP_MODEL)}
      <Menu.Portal><Menu.SubContent sideOffset={6} collisionPadding={12} className={subContentClass}>
        {groups.map((group, index) => <Fragment key={group.option.id}>
          {index > 0 && separator}
          <Menu.Label className={labelClass}>{group.option.label || group.option.provider || group.option.id}</Menu.Label>
          {group.current && canManageByok && inUseAccount && keyService
            ? <ComposerByokInlinePicker
                account={inUseAccount}
                service={keyService}
                pinnedModels={group.models}
                currentModel={currentModel}
                workspacePath={effectiveWorkspacePath || undefined}
                connection={sourceConnection}
                disabled={saving}
                onSelectPinned={modelId => { if (!pickModel(group.option, modelId)) setMenuOpen(false) }}
                onUseCatalogModel={modelId => useByokModel(modelId)}
                onTogglePin={toggleByokPin}
                onOpenBrowse={initialSearch => { afterClose.current = () => setByokBrowseModal({ initialSearch }); setMenuOpen(false) }}
              />
            : group.current && accountChoices.length > 1
            // The menu's type-to-jump would take the search box's keys.
            ? <div onKeyDown={event => event.stopPropagation()}>
              <AccountModelPicker models={accountChoices} selectedModelId={currentModel} loading={accountModelsLoading} onSelect={modelId => { if (!pickModel(selectedOption, modelId)) setMenuOpen(false) }} />
            </div>
            : group.current && accountModelsLoading && group.models.length === 0
              ? <Menu.Item disabled className={rowClass}>
                <span className="min-w-0 flex-1 truncate text-muted-foreground">Loading models…</span>
              </Menu.Item>
              : group.models.length > 0
                ? <>
                  {group.current && accountModelsLoading && isAccountListedProvider(selectedOption.provider, sources.providerManifest) && (
                    <p className="px-2.5 pb-1 text-[11px] text-muted-foreground">Loading all account models…</p>
                  )}
                  <ChoiceItems itemTestId={TID.MODEL_OPTION} choices={group.models} value={group.current ? currentModel : ''} onPick={modelId => { pickModel(group.option, modelId) }} keepOpenOnPick={Boolean(switchNote)} />
                </>
                : <Menu.Item data-testid={TID.MODEL_OPTION} data-id={currentModel} data-selected={group.current ? 'true' : undefined} className={rowClass} disabled={group.current} onSelect={event => { if (pickModel(group.option)) event.preventDefault() }}>
                  <span className="min-w-0 flex-1 truncate">{group.current ? modelLabel : `Use ${group.option.label || group.option.provider}`}</span>
                  {group.current && <Check className="h-3.5 w-3.5" aria-hidden="true" />}
                </Menu.Item>}
          {group.current && runtimeUnavailable && accountModelsError && <>
            {separator}
            <p className="px-2.5 py-1.5 text-[11px] leading-relaxed text-muted-foreground">{accountModelsError}</p>
            <Menu.Item className={rowClass} onSelect={() => { afterClose.current = () => { if (sshMachine) openMachineAccounts(); else openWorkspaceSettings('providers') } }}>
              {sshMachine ? <Terminal className="h-3.5 w-3.5 text-muted-foreground" aria-hidden="true" /> : <Settings2 className="h-3.5 w-3.5 text-muted-foreground" aria-hidden="true" />}
              <span className="min-w-0 flex-1 truncate">{sshMachine ? `AI accounts on ${sshMachine.name}` : 'Open Settings → AI accounts'}</span>
            </Menu.Item>
          </>}
          {group.current && keyService && !canManageByok && <>
            {separator}
            <Menu.Item className={rowClass} onSelect={openModels}>
              <Settings2 className="h-3.5 w-3.5 text-muted-foreground" aria-hidden="true" />
              <span className="min-w-0 flex-1 truncate">Browse more {keyService.label} models…</span>
            </Menu.Item>
          </>}
        </Fragment>)}
      </Menu.SubContent></Menu.Portal>
    </Menu.Sub>
    <CliAccountMenu groups={cliGroups} selected={selectedOption} accountId={currentAccountId} loading={sources.accounts === null}
      accountLabel={accountChoiceLabel} accountReach={accountReach} isMissing={isProviderMissing}
      onPick={(option, id) => pickModel(option, undefined, id)} saving={saving}
      machineName={sshMachine?.name} refresh={refreshAccountsButton}
      openAccounts={provider => { if (sshMachine) afterClose.current = () => openMachineAccounts(provider); else openModels() }}
      onSignIn={actions ? () => { afterClose.current = () => openWorkspaceSettings('providers') } : undefined}
      colorDot={account => {
        const dotColor = accountAccentColor(account)
        return dotColor && <div className="pl-1.5">{renderAccountColorDotTrigger(account, dotColor)}</div>
      }} colorStrip={renderComposerColorStrip} />
    {companyServer || serverConnection
      ? <SharedTokenUsageItems accountProvider={selectedOption.provider} serverConnection={companyServer || serverConnection} hostConnection={companyServer ? sshMachine?.id : undefined} />
      : <SharedTokenUsageItems accountProvider={sharedAccountProvider(connectionId
        || (meta?.agentProfileChatProvider === selectedOption.provider ? meta?.agentProfileChatConnectionID : undefined), selectedOption.provider)} />}
    <ComposerDisplayMenu busy={busy} />
    {sessionId && !sshMachine && !companyServer && selectedOption.provider === 'claude-code' && (
      <ClaudeAILinkMenuItems sessionId={sessionId} accountId={currentAccountId} connection={serverConnection} separator={separator} />
    )}
    {separator}
    {actions && <ComposerActionItems {...actions} commands={undefined} sendOptions={actions.sendOptions ? { ...actions.sendOptions, onOpenCommands: undefined } : undefined} attachOnBar showAccountLink={currentAccounts.length === 0} onOpenAccounts={sshMachine ? () => openMachineAccounts() : undefined} deferAction={action => { afterClose.current = action }} />}
    {!sessionId && <Menu.Item className={rowClass} onSelect={openUsage}><BarChart3 className="h-3.5 w-3.5 text-muted-foreground" aria-hidden="true" />Usage history</Menu.Item>}
    {sshMachine
      ? <Menu.Item data-testid={TID.MODEL_SETUP_ACCOUNTS_PAGE} className={rowClass} onSelect={() => { afterClose.current = () => openMachineAccounts() }}><Terminal className="h-3.5 w-3.5 text-muted-foreground" aria-hidden="true" /><span className="min-w-0 flex-1 truncate">AI accounts on {sshMachine.name}</span></Menu.Item>
      : <Menu.Item data-testid={TID.MODEL_SETUP_ACCOUNTS_PAGE} className={rowClass} onSelect={openModels}><Settings2 className="h-3.5 w-3.5 text-muted-foreground" aria-hidden="true" />Models & accounts</Menu.Item>}
    </div>}
  </Chip>{effortChip}{sessionId && !sshMachine && !companyServer && selectedOption.provider === 'claude-code' && (
    <ClaudeAILinkDot sessionId={sessionId} accountId={currentAccountId} connection={serverConnection} />
  )}{queuedSwitch && queuedSwitch.stage !== 'failed' && <span data-testid={TID.MODEL_SWITCH_QUEUED} className="inline-flex min-w-0 items-center gap-1 text-[11px] text-muted-foreground" title={queuedSwitch.compact ? 'The chat is summarized first, then the model changes.' : 'The model changes when the current reply finishes.'}>
    <span className="truncate">{queuedSwitch.stage === 'compacting' ? `Summarizing → ${queuedSwitch.label}` : `→ ${queuedSwitch.label} after this reply`}</span>
    {queuedSwitch.stage === 'waiting' && <button type="button" className="rounded px-1 hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring" onClick={() => void changeChatContext(sessionId, { action: 'cancel_switch' })}>Cancel</button>}
  </span>}
  {byokModal}
  {machineAccountsModal && sshMachine && (
    <MachineAIAccountsModal
      server={sshMachine}
      initialAddProvider={machineAccountsModal.addProvider}
      onClose={closeMachineAccounts}
      onChanged={refreshMachineSources}
    />
  )}</>
})

export default ComposerModelChips

/** "Gemini 4 Neon (High)" and "Gemini 4 Neon (Low)" go in one "Gemini 4 Neon" group, so a long account list
 * (Antigravity, Cursor) reads by model. Each option keeps its full name: a closed select shows only the chosen
 * option, and "Medium" alone did not say which model was picked. */
function modelOptionGroups(models: { model_id: string; model_name?: string }[]) {
  const groups: { label: string; models: { id: string; label: string }[] }[] = []
  const byFamily = new Map<string, { id: string; name: string }[]>()
  for (const model of models) {
    const name = model.model_name || model.model_id
    const match = name.match(/^(.*\S)\s*\(([^)]+)\)$/)
    const family = match ? match[1] : name
    if (!byFamily.has(family)) byFamily.set(family, [])
    byFamily.get(family)!.push({ id: model.model_id, name })
  }
  for (const [family, entries] of byFamily) {
    groups.push(entries.length > 1
      ? { label: family, models: entries.map(({ id, name }) => ({ id, label: name })) }
      : { label: '', models: entries.map(({ id, name }) => ({ id, label: name })) })
  }
  return groups
}
