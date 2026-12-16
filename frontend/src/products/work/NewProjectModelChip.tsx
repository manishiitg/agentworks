import { useEffect, useState } from 'react'
import * as Menu from '@radix-ui/react-dropdown-menu'
import type { RunsOnSelection } from './RunsOnPicker'
import { accountConfigured, accountOptionLabel, accountRelation, accountUsable } from '../../components/providers/ProviderAccounts'
import { Laptop, Server, Terminal } from 'lucide-react'
import { TID } from '../../testids'
import { useCommandDialogStore } from '../../stores/useCommandDialogStore'
import { useConnectedWorkStore } from '../../stores/useConnectedWorkStore'
import { agyModelParts, agyModelName, agyModelId, agyEffortChoices } from '../../utils/agyModels'
import { AccountModelPicker } from '../../components/ui/AccountModelPicker'
import { MachineAIAccountsModal } from './MachineAITools'
import { Chip, ChoiceItems, contentClass, CliAccountMenu, RefreshAccountsButton, modelCliGroups, modelSetupRow } from './ComposerModelChips'
import { menuLabelClass, menuRowClass } from './ChatContextItems'
import { desktopLabels } from '../../utils/desktopPlatform'
import { ownDefaultConnectionId, useWorkModelChoices, useWorkModelSources } from './useWorkModelChoices'
import { saveRememberedModelPick } from './rememberedModelPick'

/**
 * New project's model menu (owner, 7 Dec, #6225): the same choices as a chat's model chip, before the project exists:
 * the program, the login it runs on (your own on this Mac first, or a company one from a connected server), the
 * model and its effort. The pick is the new project's "runs on", so its first chat starts on it; without a pick the
 * person's own login is named, not left to the server (which could pick a company login).
 */
export function NewProjectModelChip({ fallbackLabel, connection, machineLabel, onChange }: { fallbackLabel?: string; connection?: string; machineLabel?: string; onChange: (runsOn: RunsOnSelection | undefined) => void }) {
  const [open, setOpen] = useState(false)
  const [refreshing, setRefreshing] = useState(false)
  const [manage, setManage] = useState<{ provider?: string } | null>(null)
  const ssh = useConnectedWorkStore(state => connection ? state.connections.find(item => item.id === connection && item.kind === 'ssh') : undefined)
  const [pick, setPick] = useState<{ optionId?: string; connectionId?: string; modelId?: string; effort?: string }>({})
  const sources = useWorkModelSources({ profileId: 'work', accountProduct: 'work', workspacePath: '', connection })
  // When targeting a connected server / SSH machine, prefer a CLI that is actually installed and configured there
  // instead of defaulting to a missing CLI (e.g. Muse on a machine that only has Codex/Antigravity).
  const isOptionReady = (item: (typeof sources.options)[number]) => {
    const entry = sources.providerManifest.find(provider => provider.id === item.provider)
    if (entry?.runtime_available === false) return false
    return (sources.accounts || []).some(account => account.provider === item.provider && accountUsable(account) && accountConfigured(account))
  }
  const option = sources.options.find(item => item.id === pick.optionId)
    || (connection ? sources.options.find(item => item.default && isOptionReady(item)) || sources.options.find(isOptionReady) : undefined)
    || sources.options.find(item => item.default)
    || sources.options[0]
  const accounts = (sources.accounts || []).filter(account => account.provider === option?.provider && accountUsable(account) && accountConfigured(account))
  // This Mac's own login first (global:<provider>, what the server runs when no login is named); a company login synced
  // from a connected server only when picked or when it is the only one (#6229).
  const macLogin = accounts.find(account => account.id === `global:${option?.provider}` && !account.via_connection)?.id
  const connectionId = pick.connectionId || macLogin || ownDefaultConnectionId(sources.accounts, option?.provider) || accounts[0]?.id
  const choices = useWorkModelChoices(sources, { selectedOption: option, selectedConnectionId: connectionId, inUseConnectionId: connectionId, workspacePath: '', accountProduct: 'work', connection, fetchModels: open })
  const fallback = choices.defaultForOption(option, connectionId)
  const modelId = pick.modelId || fallback.modelId
  const levels = choices.levelsForModel(modelId)
  const agy = option?.provider === 'agy-cli' ? agyModelParts(modelId) : undefined
  const effort = agy?.effort || choices.effortForModel(modelId, pick.effort)
  const ready = Boolean(option?.provider && modelId)

  useEffect(() => {
    if (!ready || !option?.provider) { onChange(undefined); return }
    onChange({ provider: option.provider, modelId, reasoningEffort: effort, connectionId })
  // onChange is the parent's setter; the config only changes with these values.
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [ready, option?.provider, modelId, effort, connectionId])

  const models = choices.accountSelectionDisabled ? [] : choices.selectableModels.map(model => ({
    id: model.model_id, label: model.model_name || model.model_id, isFree: Boolean(model.is_free),
  }))
  const listed = models.find(model => model.id === modelId)?.label
  const modelLabel = ready ? (agy ? agyModelName(modelId, listed) : listed || modelId) : fallbackLabel || 'Model'
  const accountModels = choices.accountModels.filter(item => models.some(model => model.id === item.model_id))
  const effortChoices = agy?.effort ? agyEffortChoices(models, modelId) : levels
  const effortLabel = effortChoices.find(level => level.id === effort)?.label
  const account = accounts.find(item => item.id === connectionId)
  const machine = desktopLabels()
  const source = machineLabel || (account?.via_connection ? account.display_name.split(' · ')[0] : machine.ThisComputer)
  const SourceIcon = connection ? Terminal : account?.via_connection ? Server : Laptop
  const refresh = async () => {
    if (refreshing) return
    setRefreshing(true)
    try { await sources.refresh({ force: true }) }
    catch { console.warn('[NEW_MODEL] event=refresh_failed reason=accounts_unavailable') }
    finally { setRefreshing(false) }
  }
  const refreshButton = <RefreshAccountsButton refreshingAccounts={refreshing} refreshAccountsNow={refresh} />
  const pickModel = (id: string) => {
    setPick(previous => ({ ...previous, modelId: id, effort: undefined }))
    const pickedEffort = option?.provider === 'agy-cli' ? (agyModelParts(id).effort || undefined) : choices.effortForModel(id, undefined)
    saveRememberedModelPick({ scope: connection || 'local', provider: option?.provider || option?.id, connectionId }, { modelId: id, reasoningEffort: pickedEffort })
    setOpen(false)
  }
  return <div className="flex min-w-0 items-center gap-1">
    <Chip label={modelLabel} ariaLabel={`Model: ${modelLabel}, runs on ${source}`} disabled={!option} open={open} onOpenChange={setOpen}
      testId={TID.COMPOSER_MODEL_CHIP} menuTestId={TID.MODEL_SETUP_MENU} wide
      accentColor={account?.accent_color || ssh?.accent_color} tag={connection ? undefined : account?.via_connection ? 'server' : 'mac'}
      triggerData={{ 'data-cli': option?.provider || option?.id, 'data-model': modelId }}>
      <div className="flex items-center gap-1.5 px-2.5 py-1 text-xs text-muted-foreground">
        <SourceIcon className="h-3 w-3 shrink-0" /><span className="truncate">Runs on {source}{connection && ' (SSH machine)'}</span>
      </div>
      <div className="flex items-center justify-between gap-2 pr-1">
        <Menu.Label className={menuLabelClass}>Model setup</Menu.Label>{refreshButton}
      </div>
      <Menu.Sub>
        {modelSetupRow('Model', modelLabel, TID.MODEL_SETUP_MODEL)}
        <Menu.Portal><Menu.SubContent sideOffset={6} collisionPadding={12} className={contentClass}>
          {accountModels.length > 1
            ? <AccountModelPicker models={accountModels} selectedModelId={modelId} loading={choices.accountModelsLoading} onSelect={pickModel} />
            : models.length
              ? <ChoiceItems itemTestId={TID.MODEL_OPTION} choices={models} value={modelId} onPick={pickModel} />
              : <Menu.Item className={menuRowClass} disabled>{choices.accountModelsLoading ? 'Loading models…' : choices.accountModelsError || modelLabel}</Menu.Item>}
        </Menu.SubContent></Menu.Portal>
      </Menu.Sub>
      {option && <CliAccountMenu selected={option} accountId={connectionId} machineName={machineLabel}
        groups={modelCliGroups(sources.options, sources.accounts, choices.workProviderIds, option, connectionId)}
        loading={sources.accounts === null} refresh={refreshButton}
        isMissing={id => sources.providerManifest.some(item => item.id === id && item.runtime_available === false)}
        accountLabel={item => item.via_connection ? item.display_name.replace(/ \(yours, Mac \+ online\)$/, '')
          : accountRelation(item) === 'server' ? machineLabel || machine.ThisComputer : machineLabel ? item.display_name : accountOptionLabel(item)}
        colorDot={item => item.accent_color && <span className="ml-1.5 h-2 w-2 rounded-full" style={{ backgroundColor: item.accent_color }} />}
        openAccounts={provider => {
          if (connection) { if (ssh) setManage({ provider }); return }
          useCommandDialogStore.getState().openDialog('models')
        }}
        onPick={(next, id) => {
          if (next.id !== option.id || id !== connectionId) {
            setPick({ optionId: next.id, connectionId: id })
            console.info('[NEW_MODEL] event=selection', { provider: next.provider, remote: Boolean(connection), changed_cli: next.id !== option.id })
          }
          return false
        }} />}
    </Chip>
    {effortChoices.length > 1 && <Chip label={effortLabel || 'Effort'} ariaLabel={`Effort: ${effortLabel || 'Default'}`} disabled={false}
      testId={TID.COMPOSER_EFFORT_CHIP} triggerData={{ 'data-effort': effort }}>
      <ChoiceItems title="Effort" choices={effortChoices} value={effort} onPick={id => {
        const nextModelId = agy?.effort ? agyModelId(models, agy.base, id) : modelId
        setPick(previous => ({
          ...previous, ...(agy?.effort ? { modelId: nextModelId } : {}), effort: id,
        }))
        saveRememberedModelPick({ scope: connection || 'local', provider: option?.provider || option?.id, connectionId }, { modelId: nextModelId, reasoningEffort: id })
      }} />
    </Chip>}
    {manage && ssh && <MachineAIAccountsModal server={ssh} initialAddProvider={manage.provider}
      onClose={() => { setManage(null); void refresh() }} onChanged={() => void refresh()} />}
  </div>
}
