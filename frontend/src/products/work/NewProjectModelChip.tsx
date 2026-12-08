import { useEffect, useState } from 'react'
import * as Menu from '@radix-ui/react-dropdown-menu'
import type { RunsOnSelection } from './RunsOnPicker'
import { accountConfigured, accountOptionLabel, accountRelation, accountUsable } from '../../components/providers/ProviderAccounts'
import { ChevronRight } from 'lucide-react'
import { Chip, ChoiceItems, contentClass } from './ComposerModelChips'
import { menuRowClass } from './ChatContextItems'
import { desktopLabels } from '../../utils/desktopPlatform'
import { ownDefaultConnectionId, useWorkModelChoices, useWorkModelSources } from './useWorkModelChoices'

/**
 * New project's model menu (owner, 7 Dec, #6225): the same choices as a chat's model chip, before the project exists:
 * the program, the login it runs on (your own on this Mac first, or a company one from a connected server), the
 * model and its effort. The pick is the new project's "runs on", so its first chat starts on it; without a pick the
 * person's own login is named, not left to the server (which could pick a company login).
 */
export function NewProjectModelChip({ fallbackLabel, connection, machineLabel, onChange }: { fallbackLabel?: string; connection?: string; machineLabel?: string; onChange: (runsOn: RunsOnSelection | undefined) => void }) {
  const [open, setOpen] = useState(false)
  const [pick, setPick] = useState<{ optionId?: string; connectionId?: string; modelId?: string; effort?: string }>({})
  useEffect(() => { setPick({}) }, [connection])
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
  const effort = choices.effortForModel(modelId, pick.effort)
  const ready = Boolean(option?.provider && modelId)

  useEffect(() => {
    if (!ready || !option?.provider) { onChange(undefined); return }
    onChange({ provider: option.provider, modelId, reasoningEffort: effort, connectionId })
  // onChange is the parent's setter; the config only changes with these values.
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [ready, option?.provider, modelId, effort, connectionId])

  const programs = sources.options.filter(item => item.id === option?.id || choices.workProviderIds.includes(item.provider || item.id))
  const models = choices.selectableModels.map(model => ({ id: model.model_id, label: model.model_name || model.model_id }))
  const modelLabel = models.find(model => model.id === modelId)?.label || modelId
  const account = accounts.find(item => item.id === connectionId)
  const programLabel = option?.label || option?.provider || ''
  const label = ready ? `${programLabel} · ${modelLabel}${effort ? ` ${levels.find(level => level.id === effort)?.label || effort}` : ''}` : fallbackLabel || 'Model'
  const tag = account ? (account.via_connection ? 'server' : 'mac') : undefined
  // Logins as the chat's own menu names them: this Mac's (or SSH machine's) login first, a company one by server name.
  const machine = desktopLabels()
  const ownMachineLabel = machineLabel || machine.ThisComputer
  const loginLabel = (item: (typeof accounts)[number]) => item.via_connection ? (item.display_name.split(' · ')[0]?.trim() || 'Server')
    : accountRelation(item) === 'server' ? ownMachineLabel : accountOptionLabel(item)
  const row = (title: string, value: string) => <Menu.SubTrigger className={menuRowClass}>
    <span className="flex-1">{title}</span>
    <span className="min-w-0 max-w-40 truncate text-muted-foreground">{value}</span>
    <ChevronRight className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
  </Menu.SubTrigger>
  return <Chip label={label} ariaLabel="The model this project starts on" disabled={!option} open={open} onOpenChange={setOpen} wide tag={accounts.length > 1 ? tag : undefined}>
    {/* One row per choice, each opening its own list, as in the chat's model menu: a single long list scrolled the
        model or the CLIs out of sight (#6233). */}
    {models.length > 0 && <Menu.Sub>{row('Model', modelLabel)}<Menu.Portal><Menu.SubContent sideOffset={6} collisionPadding={12} className={contentClass}>
      <ChoiceItems choices={models} value={modelId} onPick={id => setPick(previous => ({ ...previous, modelId: id, effort: undefined }))} />
    </Menu.SubContent></Menu.Portal></Menu.Sub>}
    {levels.length > 1 && <Menu.Sub>{row('Effort', levels.find(level => level.id === effort)?.label || effort || '')}<Menu.Portal><Menu.SubContent sideOffset={6} collisionPadding={12} className={contentClass}>
      <ChoiceItems choices={levels.map(level => ({ id: level.id, label: level.label }))} value={effort} onPick={id => setPick(previous => ({ ...previous, effort: id }))} />
    </Menu.SubContent></Menu.Portal></Menu.Sub>}
    {accounts.length > 1 && <Menu.Sub>{row('Login', account ? loginLabel(account) : '')}<Menu.Portal><Menu.SubContent sideOffset={6} collisionPadding={12} className={contentClass}>
      <ChoiceItems choices={accounts.map(item => ({ id: item.id, label: loginLabel(item) }))} value={connectionId}
        onPick={id => setPick(previous => ({ optionId: previous.optionId, connectionId: id }))} />
    </Menu.SubContent></Menu.Portal></Menu.Sub>}
    {programs.length > 1 && <Menu.Sub>{row('CLI', programLabel)}<Menu.Portal><Menu.SubContent sideOffset={6} collisionPadding={12} className={contentClass}>
      <ChoiceItems choices={programs.map(item => ({ id: item.id, label: item.label || item.provider || item.id }))} value={option?.id} onPick={id => setPick({ optionId: id })} />
    </Menu.SubContent></Menu.Portal></Menu.Sub>}
  </Chip>
}
