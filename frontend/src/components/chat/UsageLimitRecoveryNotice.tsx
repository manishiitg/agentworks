import { useEffect, useMemo, useRef, useState } from 'react'
import { ChevronDown } from 'lucide-react'
import { useQueuedMessageControlsStore, type SwitchAndContinueOptions } from '../../stores/useQueuedMessageControlsStore'
import { useChatStore } from '../../stores/useChatStore'
import { openWorkspaceSettings } from '../../utils/workspaceSettingsNavigation'
import { useChatMachinePlace, useSessionSSHMachine } from '../../products/work/chatMachinePlace'
import { MachineAIAccountsModal } from '../../products/work/MachineAITools'
import { useWorkModelChoices, useWorkModelSources } from '../../products/work/useWorkModelChoices'
import type { UsageLimitFallbackAccount, UsageLimitRecoveryStatus } from '../../../shared/session/types'
import { TID } from '../../testids'

/** Time left until the limit resets, as "1 h 25 min" or "4 min"; "" once it has passed. */
export function limitCountdown(ms: number): string {
  if (!Number.isFinite(ms) || ms <= 0) return ''
  const minutes = Math.ceil(ms / 60000)
  const hours = Math.floor(minutes / 60)
  return hours > 0 ? `${hours} h ${minutes % 60} min` : `${minutes} min`
}

function groupModelOptions(models: { model_id: string; model_name?: string }[]) {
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

/** Inline model (and effort) picker shown before switching to a different CLI (#8272). */
function CrossCliModelPicker({
  sessionId,
  account,
  switching,
  onCancel,
  onConfirm,
}: {
  sessionId: string
  account: UsageLimitFallbackAccount
  switching: boolean
  onCancel: () => void
  onConfirm: (options: SwitchAndContinueOptions) => void
}) {
  const meta = useChatStore(state => {
    for (const tab of Object.values(state.chatTabs)) {
      if (tab.sessionId === sessionId) return tab.metadata
    }
    return undefined
  })
  const { projectId, sourceConnection } = useChatMachinePlace(meta)
  const profileId = meta?.agentProfileId || ''
  const macProject = meta?.agentProfileChatLocation === 'mac' && !sourceConnection && projectId ? projectId : undefined
  const effectiveWorkspacePath = sourceConnection || macProject ? '' : (meta?.agentProfileWorkspace || '')
  const sources = useWorkModelSources({
    profileId,
    profileVersion: meta?.agentProfileVersion,
    accountProduct: profileId,
    workspacePath: effectiveWorkspacePath,
    connection: sourceConnection,
    macProject,
    enabled: Boolean(profileId),
  })
  const targetOption = useMemo(
    () => sources.options.find(option => option.id === account.engine || option.provider === account.provider),
    [sources.options, account.engine, account.provider],
  )
  const destination = useWorkModelChoices(sources, {
    selectedOption: targetOption,
    selectedConnectionId: account.connection_id,
    inUseConnectionId: account.connection_id,
    workspacePath: effectiveWorkspacePath,
    accountProduct: profileId,
    connection: sourceConnection,
    macProject,
    fetchModels: Boolean(targetOption),
  })

  const [pickedModelId, setPickedModelId] = useState<string | null>(null)
  const [pickedEffort, setPickedEffort] = useState<string | undefined>(undefined)

  useEffect(() => {
    setPickedModelId(null)
    setPickedEffort(undefined)
  }, [account.engine, account.connection_id])

  const selectableModels = destination.selectableModels
  const defaultModelId = useMemo(() => {
    if (selectableModels.length > 0) {
      if (account.model_id && selectableModels.some(model => model.model_id === account.model_id)) {
        return account.model_id
      }
      const fromOption = destination.defaultForOption(targetOption, account.connection_id).modelId
      if (fromOption && selectableModels.some(model => model.model_id === fromOption)) {
        return fromOption
      }
      return selectableModels[0].model_id
    }
    return account.model_id || ''
  }, [selectableModels, account.model_id, account.connection_id, destination, targetOption])

  const effectiveModelId = pickedModelId && (selectableModels.length === 0 || selectableModels.some(model => model.model_id === pickedModelId))
    ? pickedModelId
    : defaultModelId

  const isAgy = (targetOption?.provider || account.provider) === 'agy-cli'
  const levels = targetOption && !isAgy ? destination.levelsForModel(effectiveModelId, targetOption) : []
  const effectiveEffort = targetOption
    ? destination.effortForPick(effectiveModelId, pickedEffort ?? meta?.agentProfileReasoningEffort, targetOption)
    : undefined

  const modelGroups = useMemo(() => {
    if (selectableModels.length > 0) return groupModelOptions(selectableModels)
    if (account.model_id) return [{ label: '', models: [{ id: account.model_id, label: account.model_id }] }]
    return []
  }, [selectableModels, account.model_id])

  const selectedModelLabel = selectableModels.find(model => model.model_id === effectiveModelId)?.model_name || effectiveModelId
  const loadingSources = Boolean(profileId) && sources.options.length === 0
  const loadingModels = loadingSources || (Boolean(targetOption) && destination.accountModelsLoading)
  const confirmDisabled = switching || loadingModels || destination.accountSelectionDisabled || (modelGroups.length > 0 && !effectiveModelId)

  const selectClass = 'min-w-0 max-w-[240px] rounded border border-border bg-background px-2 py-1 text-xs text-foreground outline-none focus-visible:ring-2 focus-visible:ring-ring'

  return (
    <div data-testid="limit-recovery-model-picker" className="space-y-2 rounded-md border border-border bg-card/80 p-2.5 text-xs">
      <div className="flex flex-wrap items-center gap-1.5 text-foreground">
        {account.accent_color && <span className="h-2 w-2 shrink-0 rounded-full" style={{ backgroundColor: account.accent_color }} aria-hidden="true" />}
        <span className="font-medium">Choose model for {account.display_name}</span>
        {account.quota_summary && <span className="text-[11px] text-muted-foreground tabular-nums">· {account.quota_summary}</span>}
      </div>
      <div className="flex flex-wrap items-center gap-2">
        <label className="inline-flex items-center gap-1.5">
          <span className="text-muted-foreground">Model</span>
          <select
            data-testid="limit-recovery-model"
            aria-label="Model"
            className={selectClass}
            disabled={loadingModels || destination.accountSelectionDisabled || modelGroups.length === 0}
            value={loadingModels ? '' : effectiveModelId}
            onChange={event => {
              setPickedModelId(event.target.value)
              setPickedEffort(undefined)
            }}
          >
            {loadingModels ? (
              <option value="">Loading models…</option>
            ) : modelGroups.length === 0 ? (
              <option value="">No models available</option>
            ) : (
              modelGroups.map(group => group.label
                ? <optgroup key={group.label} label={group.label}>{group.models.map(model => <option key={model.id} value={model.id}>{model.label}</option>)}</optgroup>
                : group.models.map(model => <option key={model.id} value={model.id}>{model.label}</option>))
            )}
          </select>
        </label>
        {levels.length > 0 && (
          <label className="inline-flex items-center gap-1.5">
            <span className="text-muted-foreground">Effort</span>
            <select
              data-testid="limit-recovery-effort"
              aria-label="Reasoning effort"
              className={selectClass}
              disabled={switching}
              value={effectiveEffort || ''}
              onChange={event => setPickedEffort(event.target.value)}
            >
              {levels.map(level => <option key={level.id} value={level.id}>{level.label}</option>)}
            </select>
          </label>
        )}
      </div>
      {destination.accountModelsError && (
        <p className="text-[11px] text-amber-500">{destination.accountModelsError}</p>
      )}
      <div className="flex flex-wrap items-center gap-2">
        <button
          type="button"
          data-testid="limit-recovery-confirm"
          disabled={confirmDisabled}
          onClick={() => onConfirm({ modelId: effectiveModelId, reasoningEffort: effectiveEffort, modelLabel: selectedModelLabel })}
          className="inline-flex items-center gap-1.5 rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground transition-opacity hover:opacity-90 disabled:opacity-50"
        >
          {switching ? 'Switching & continuing…' : 'Switch & continue'}
        </button>
        <button
          type="button"
          data-testid="limit-recovery-cancel"
          disabled={switching}
          onClick={onCancel}
          className="rounded-md border border-border px-2 py-1 text-xs font-medium text-foreground hover:bg-muted disabled:opacity-50"
        >
          Cancel
        </button>
      </div>
    </div>
  )
}

/** Same current-chat queue projection/actions as the composer; its only timer redraws the countdown. */
export function UsageLimitRecoveryNotice({ sessionId, eventId }: { sessionId: string; eventId: string }) {
  const controls = useQueuedMessageControlsStore(state => state.bySession[sessionId])
  const sshMachine = useSessionSSHMachine(sessionId)
  const [machineAccountsOpen, setMachineAccountsOpen] = useState(false)
  const [busy, setBusy] = useState(false)
  const [switching, setSwitching] = useState(false)
  const [switchedTo, setSwitchedTo] = useState<string | null>(null)
  const [pendingAccount, setPendingAccount] = useState<UsageLimitFallbackAccount | null>(null)
  const [menuOpen, setMenuOpen] = useState(false)
  const [error, setError] = useState('')
  const [loadedFallbacks, setLoadedFallbacks] = useState<UsageLimitRecoveryStatus | null>(null)
  const fetchedFallbacksRef = useRef<string | null>(null)
  const sawLiveRecoveryRef = useRef(false)
  const mountedKeyRef = useRef('')
  const currentKey = `${sessionId}:${eventId}`

  useEffect(() => {
    mountedKeyRef.current = currentKey
    setLoadedFallbacks(null)
    setPendingAccount(null)
    fetchedFallbacksRef.current = null
    sawLiveRecoveryRef.current = false
    return () => { mountedKeyRef.current = '' }
  }, [currentKey])

  const liveRecovery = controls?.recovery
  if (liveRecovery?.state === 'scheduled' || liveRecovery?.state === 'started') {
    sawLiveRecoveryRef.current = true
  }
  // If controls.recovery is still the stale pre-failure poll ('not_scheduled' or undefined)
  // while loadFallbacks() already fetched a fresh 'scheduled'/'started' projection from the
  // server, surface that fresh projection immediately instead of showing "No automatic
  // continuation is scheduled." (#8272).
  const recovery = (liveRecovery?.state === 'scheduled' || liveRecovery?.state === 'started')
    ? liveRecovery
    : (!sawLiveRecoveryRef.current && loadedFallbacks && (loadedFallbacks.state === 'scheduled' || loadedFallbacks.state === 'started'))
      ? loadedFallbacks
      : liveRecovery

  // Display-only clock for the countdown to the reset; the server's queue timer does the continuing.
  const [now, setNow] = useState(() => Date.now())
  const counting = recovery?.state === 'scheduled' && !!recovery.retry_at
  useEffect(() => {
    if (!counting) return
    const timer = window.setInterval(() => setNow(Date.now()), 30000)
    return () => window.clearInterval(timer)
  }, [counting])
  const hasSwitchInfo = liveRecovery?.can_switch !== undefined || loadedFallbacks?.can_switch !== undefined
  // Fetch fallback accounts (and refresh recovery state) once on mount when the cached queue
  // poll has no switch info (e.g. stale pre-failure 'not_scheduled' or a limit without reset time),
  // keeping switch info locally so routine queue polls (which omit fallbacks=1) never hide it.
  useEffect(() => {
    if (!controls?.loadFallbacks || (liveRecovery !== undefined && liveRecovery.state !== 'not_scheduled') || hasSwitchInfo) return
    if (fetchedFallbacksRef.current === currentKey) return
    fetchedFallbacksRef.current = currentKey
    void controls.loadFallbacks()
      .then(result => {
        if (mountedKeyRef.current === currentKey && result && (result.can_switch !== undefined || result.state === 'scheduled' || result.state === 'started')) {
          setLoadedFallbacks(result)
        }
      })
      .catch(() => {
        if (fetchedFallbacksRef.current === currentKey) fetchedFallbacksRef.current = null
      })
  }, [controls, liveRecovery, hasSwitchInfo, currentKey])

  if (!controls) return null // Inspectors do not host the current-chat queue.
  if (recovery?.event_id && recovery.event_id !== eventId) return null

  const reset = recovery?.retry_at ? new Date(recovery.retry_at) : null
  const resetValid = !!reset && Number.isFinite(reset.getTime())
  const resetText = resetValid ? reset.toLocaleString() : ''
  const left = resetValid ? limitCountdown(reset.getTime() - now) : ''
  const message = switchedTo
    ? `Switched to ${switchedTo} — continuing…`
    : recovery?.state === 'scheduled'
      ? left ? `Continues automatically in ${left} (${resetText}).` : `Continues automatically${resetText ? ` at ${resetText}` : ' when the limit resets'}.`
      : recovery?.state === 'started' ? 'Automatic continuation started.'
      : recovery?.state === 'not_scheduled' ? 'No automatic continuation is scheduled.'
      : 'Automatic continuation status is unavailable.'

  const effectiveCanSwitch = recovery?.can_switch !== undefined ? recovery.can_switch : loadedFallbacks?.can_switch
  const fallbacks = (recovery?.can_switch !== undefined ? recovery.fallback_accounts : loadedFallbacks?.fallback_accounts) ?? []
  const primary = fallbacks[0]
  const others = fallbacks.slice(1)
  const showSwitchSection = !switchedTo && recovery?.state !== 'started' && effectiveCanSwitch !== undefined

  const handleSwitch = async (account: UsageLimitFallbackAccount, options?: SwitchAndContinueOptions) => {
    if (!controls.switchAndContinue || switching) return
    setSwitching(true)
    setMenuOpen(false)
    setError('')
    try {
      await controls.switchAndContinue(account, options)
      const chosen = options?.modelLabel && !account.display_name.includes(options.modelLabel)
        ? `${account.display_name} · ${options.modelLabel}`
        : account.display_name
      setPendingAccount(null)
      setSwitchedTo(chosen)
    } catch (cause) {
      setError(cause instanceof Error && cause.message ? cause.message : 'Could not switch to that account. Try another account or open AI accounts.')
    } finally {
      setSwitching(false)
    }
  }

  // Same-provider accounts keep the current model and switch in one click; cross-CLI switches
  // ask which model (and effort) to run on the target CLI first (#8272).
  const handleSelectAccount = (account: UsageLimitFallbackAccount) => {
    setMenuOpen(false)
    setError('')
    if (account.same_provider) {
      void handleSwitch(account)
      return
    }
    setPendingAccount(account)
  }

  return <div data-testid={TID.LIMIT_RECOVERY_NOTICE} className="mt-2 space-y-2 text-xs text-muted-foreground">
    <div className="flex flex-wrap items-center gap-2">
      <span role="status">{message}</span>
      {!switchedTo && recovery?.state === 'scheduled' && recovery.can_cancel && controls.cancelRecovery && <button type="button" disabled={busy || switching} className="underline disabled:opacity-50" onClick={async () => {
        setBusy(true); setError('')
        try { await controls.cancelRecovery?.() } catch { setError('Could not cancel automatic continuation. Refresh its status and try again.') }
        finally { setBusy(false) }
      }}>{busy ? 'Cancelling…' : 'Cancel auto-resume'}</button>}
    </div>

    {showSwitchSection && effectiveCanSwitch && controls.switchAndContinue && (
      <div className="space-y-2 border-t border-destructive/20 pt-2">
        <div className="flex flex-wrap items-center gap-2">
          {primary ? <>
            <button
              type="button"
              data-testid={TID.LIMIT_RECOVERY_CONTINUE}
              data-account-id={primary.connection_id}
              disabled={switching || busy}
              onClick={() => handleSelectAccount(primary)}
              className="inline-flex max-w-full items-center gap-1.5 rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground transition-opacity hover:opacity-90 disabled:opacity-50"
            >
              {primary.accent_color && <span className="h-2 w-2 shrink-0 rounded-full" style={{ backgroundColor: primary.accent_color }} aria-hidden="true" />}
              <span className="truncate">{switching ? 'Switching & continuing…' : `Continue on ${primary.display_name}`}</span>
              {!switching && primary.quota_summary && <span className="shrink-0 opacity-80 tabular-nums">· {primary.quota_summary}</span>}
            </button>

            {others.length > 0 && <div className="relative">
              <button
                type="button"
                data-testid={TID.LIMIT_RECOVERY_OTHER}
                disabled={switching || busy}
                aria-expanded={menuOpen}
                onClick={() => setMenuOpen(open => !open)}
                className="inline-flex items-center gap-1 rounded-md border border-border bg-card px-2 py-1 text-xs font-medium text-foreground hover:bg-muted disabled:opacity-50"
              >
                Other account
                <ChevronDown className="h-3 w-3" aria-hidden="true" />
              </button>
              {menuOpen && <div role="menu" className="absolute left-0 top-full z-30 mt-1 min-w-[230px] max-w-[300px] rounded-lg border border-border bg-popover p-1 text-popover-foreground shadow-md">
                {others.map(account => <button
                  key={`${account.engine}:${account.connection_id}`}
                  type="button"
                  role="menuitem"
                  onClick={() => handleSelectAccount(account)}
                  className="flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-xs hover:bg-muted"
                >
                  {account.accent_color && <span className="h-2 w-2 shrink-0 rounded-full" style={{ backgroundColor: account.accent_color }} aria-hidden="true" />}
                  <span className="min-w-0 flex-1 truncate font-medium">{account.display_name}</span>
                  {account.quota_summary && <span className="shrink-0 text-[11px] tabular-nums text-muted-foreground">{account.quota_summary}</span>}
                </button>)}
              </div>}
            </div>}

            {!primary.same_provider && !pendingAccount && <span className="text-[11px] text-muted-foreground">Choose model before switching CLI; recent context carries over.</span>}
          </> : <>
            <span>No other ready account right now.</span>
            <button
              type="button"
              onClick={() => { if (sshMachine) setMachineAccountsOpen(true); else openWorkspaceSettings('providers') }}
              className="rounded border border-border px-2 py-0.5 text-[11px] font-medium text-foreground hover:bg-muted"
            >
              {sshMachine ? `AI accounts on ${sshMachine.name}` : 'Open AI accounts'}
            </button>
          </>}
        </div>

        {pendingAccount && (
          <CrossCliModelPicker
            sessionId={sessionId}
            account={pendingAccount}
            switching={switching}
            onCancel={() => setPendingAccount(null)}
            onConfirm={options => void handleSwitch(pendingAccount, options)}
          />
        )}
      </div>
    )}

    {showSwitchSection && effectiveCanSwitch === false && recovery?.state === 'scheduled' && (
      <div className="border-t border-destructive/20 pt-1.5 text-[11px] text-muted-foreground">
        Only this chat&apos;s owner can switch its account. Wait for the reset or ask the owner to switch accounts.
      </div>
    )}

    {error && <div role="alert" className="flex flex-wrap items-center gap-2 text-destructive">
      <span>{error}</span>
      <button type="button" onClick={() => { if (sshMachine) setMachineAccountsOpen(true); else openWorkspaceSettings('providers') }} className="underline">
        {sshMachine ? `AI accounts on ${sshMachine.name}` : 'Open AI accounts'}
      </button>
    </div>}
    {machineAccountsOpen && sshMachine && (
      <MachineAIAccountsModal
        server={sshMachine}
        onClose={() => setMachineAccountsOpen(false)}
        onChanged={() => window.dispatchEvent(new Event('provider-connections-changed'))}
      />
    )}
  </div>
}
