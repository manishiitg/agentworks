import { useCallback, useEffect, useMemo, useState } from 'react'
import { useLLMStore } from '../../stores/useLLMStore'
import { buildAgentProfileEngineGroups, loadAgentProfileProviderOptions, modelReasoningLevels, type AgentProfileProviderOption } from '../../utils/agentProfileCapabilities'
import { llmConfigService, type ByokModel, type DynamicModelEntry, type ModelMetadata, type ProviderConnection, type ProviderManifestEntry } from '../../services/llm-config-api'
import { byokServiceOf } from '../../utils/byok'
import { readyCodingProviders } from '../../utils/providerCatalogFilter'
import { filterAllowedModels } from '../../utils/allowedModels'
import { agyModelParts } from '../../utils/agyModels'
import { desktopLabels } from '../../utils/desktopPlatform'
import { useMacProjectModelSourcesStore } from './useWorkChatModels'
import { resolveDefaultModelPick } from './rememberedModelPick'

/** Fallback set of programs whose models come from the selected account itself; servers also advertise `account_models` in `providerManifest[].capabilities` (#6808). */
export const ACCOUNT_LISTED_PROVIDERS = new Set(['cursor-cli', 'agy-cli'])

const REASONING_EFFORT_RANK: Record<string, number> = {
  minimal: 1,
  low: 2,
  medium: 3,
  high: 4,
  xhigh: 5,
  max: 6,
  ultra: 7,
  persistent: 8,
}

export function filterReasoningLevelsByMaxEffort<T extends { id: string }>(levels: T[], maxEffort?: string): T[] {
  const cap = (maxEffort || '').trim().toLowerCase()
  const maxRank = REASONING_EFFORT_RANK[cap]
  if (!maxRank || levels.length === 0) return levels
  const kept = levels.filter(level => {
    const rank = REASONING_EFFORT_RANK[level.id.trim().toLowerCase()]
    return !rank || rank <= maxRank
  })
  return kept.length > 0 ? kept : levels
}

/** Pick the effective reasoning effort for the allowed levels; if a requested effort was
 *  filtered out above the cap, clamp to the highest remaining level rather than dropping to the lowest. */
export function resolveEffortForLevels<T extends { id: string }>(
  levels: T[],
  requested: string | undefined,
  fallbackDefault?: string,
): string | undefined {
  if (levels.length === 0) return undefined
  const highest = levels[levels.length - 1]?.id
  const lowest = levels[0]?.id
  if (requested) {
    if (levels.some(level => level.id === requested)) return requested
    const reqRank = REASONING_EFFORT_RANK[requested.trim().toLowerCase()]
    const lowRank = lowest ? REASONING_EFFORT_RANK[lowest.trim().toLowerCase()] : undefined
    if (reqRank && lowRank && reqRank < lowRank && lowest) return lowest
    if (highest) return highest
  }
  if (fallbackDefault) {
    if (levels.some(level => level.id === fallbackDefault)) return fallbackDefault
    const defRank = REASONING_EFFORT_RANK[fallbackDefault.trim().toLowerCase()]
    const highRank = highest ? REASONING_EFFORT_RANK[highest.trim().toLowerCase()] : undefined
    if (defRank && highRank && defRank > highRank && highest) return highest
  }
  return lowest
}

interface CachedAccountModels {
  models: DynamicModelEntry[]
  error: string
  selectionDisabled: boolean
}

const accountModelResponseCache = new Map<string, CachedAccountModels>()
const accountModelInFlight = new Map<string, Promise<CachedAccountModels>>()

function accountModelClientKey(
  provider: string,
  params: { connection_id: string; workspace_path: string; product: string; connection?: string; mac_project?: string },
): string {
  return `${params.connection || params.mac_project || 'local'}|${provider}|${params.connection_id}|${params.product}`
}

export function peekAccountModelsCache(
  provider: string,
  params: { connection_id: string; workspace_path: string; product: string; connection?: string; mac_project?: string },
): CachedAccountModels | undefined {
  return accountModelResponseCache.get(accountModelClientKey(provider, params))
}

/** Fetches account-listed models with client-side cache + in-flight deduplication (#6829). */
export function fetchAccountModelsCached(
  provider: string,
  params: { connection_id: string; workspace_path: string; product: string; connection?: string; mac_project?: string },
): Promise<CachedAccountModels> {
  const key = accountModelClientKey(provider, params)
  const existing = accountModelInFlight.get(key)
  if (existing) return existing
  const promise = llmConfigService.getProviderModels(provider, false, false, params).then(result => {
    const entry: CachedAccountModels = {
      models: result.models || [],
      error: result.error || '',
      selectionDisabled: result.selection_disabled === true,
    }
    if (entry.models.length > 0 && !entry.selectionDisabled) {
      accountModelResponseCache.set(key, entry)
    } else {
      accountModelResponseCache.delete(key)
    }
    return entry
  }).finally(() => {
    if (accountModelInFlight.get(key) === promise) accountModelInFlight.delete(key)
  })
  accountModelInFlight.set(key, promise)
  return promise
}

export function clearAccountModelClientCache(): void {
  accountModelResponseCache.clear()
  accountModelInFlight.clear()
}

/** Reports whether a provider lists runnable models directly from the selected account/CLI. */
export function isAccountListedProvider(
  provider: string | undefined,
  providerManifest?: ProviderManifestEntry[],
): boolean {
  if (!provider) return false
  if (ACCOUNT_LISTED_PROVIDERS.has(provider)) return true
  return Boolean(providerManifest?.some(entry => entry.id === provider && entry.capabilities?.includes('account_models')))
}

/** Read the server's plain-text or JSON error reason from an axios failure. */
export function accountModelLoadError(cause: unknown): string {
  const data = (cause as { response?: { data?: unknown } })?.response?.data
  if (typeof data === 'string' && data.trim()) {
    return data.trim()
  }
  if (data && typeof data === 'object') {
    const msg = (data as { error?: unknown; message?: unknown }).error
      ?? (data as { message?: unknown }).message
    if (typeof msg === 'string' && msg.trim()) {
      return msg.trim()
    }
  }
  return 'Models could not be loaded. Check this account in Settings → AI accounts, then refresh.'
}

/** Build an honest, OS-accurate explanation when a provider's local CLI binary is missing. */
export function runtimeUnavailableMessage(
  provider: ProviderManifestEntry | undefined,
  fallbackName: string,
  isLocalDesktop: boolean,
): string {
  if (provider?.runtime_available !== false) return ''
  const name = provider.display_name || fallbackName || provider.id
  if (!isLocalDesktop) return `${name} is not installed on this server.`
  const labels = desktopLabels()
  if (provider.install_available) {
    return `${name} is not installed on ${labels.thisComputer}. Install it in Settings → AI accounts.`
  }
  if (provider.install_command) {
    const shell = labels.platform === 'win32' ? 'PowerShell' : 'your terminal'
    return `${name} is not installed on ${labels.thisComputer}. Run \`${provider.install_command}\` in ${shell} (or open Settings → AI accounts).`
  }
  return `${name} is not available locally on ${labels.thisComputer}. Use an online/server project or switch to an installed CLI.`
}

// The server data both the Models page and the composer chips choose from:
// the profile's provider options, the provider catalog and this person's accounts.
export function useWorkModelSources({ profileId, profileVersion, accountProduct, workspacePath, connection, macProject, enabled = true }: {
  profileId: string
  profileVersion?: number
  accountProduct: string
  workspacePath: string
  /** When set (an online agent tab inside a Mac project), read accounts and manifest from that connected server. */
  connection?: string
  /** When set (Mac-relayed project opened on mobile/web), use the Mac's relayed options, accounts and manifest (#6517). */
  macProject?: string
  enabled?: boolean
}) {
  const macSources = useMacProjectModelSourcesStore(state => macProject ? state.byProject[macProject] : undefined)
  const localProviderManifest = useLLMStore(state => state.providerManifest)
  const providerManifestLoaded = useLLMStore(state => state.providerManifestLoaded)
  const loadProviderManifest = useLLMStore(state => state.loadProviderManifest)
  const [remoteManifest, setRemoteManifest] = useState<ProviderManifestEntry[]>([])
  const [options, setOptions] = useState<AgentProfileProviderOption[]>([])
  const [accounts, setAccounts] = useState<ProviderConnection[] | null>(null)
  const effectiveWorkspacePath = connection ? '' : workspacePath
  const providerManifest = macSources ? macSources.providerManifest : connection ? remoteManifest : localProviderManifest
  const fetchLocally = enabled && !macProject

  useEffect(() => {
    if (!fetchLocally) return
    let cancelled = false
    void loadAgentProfileProviderOptions(profileId, profileVersion).then(loaded => {
      if (!cancelled) setOptions(loaded)
    })
    return () => { cancelled = true }
  }, [profileId, profileVersion, fetchLocally])

  useEffect(() => {
    if (!fetchLocally) return
    if (connection) {
      let cancelled = false
      void llmConfigService.getProviderManifest(connection).then(manifest => {
        if (!cancelled) setRemoteManifest(manifest.providers || [])
      }).catch(() => { if (!cancelled) setRemoteManifest([]) })
      return () => { cancelled = true }
    }
    if (!providerManifestLoaded) void loadProviderManifest()
  }, [loadProviderManifest, providerManifestLoaded, connection, fetchLocally])

  useEffect(() => {
    if (!fetchLocally) return
    let cancelled = false
    setAccounts(null)
    const refreshAccounts = (event?: Event) => {
      const force = Boolean((event as CustomEvent<{ refresh?: boolean }> | undefined)?.detail?.refresh)
      void llmConfigService.getProviderConnections({ workspacePath: effectiveWorkspacePath, product: accountProduct, connection, ...(force ? { refresh: true } : {}) }).then(records => {
        if (!cancelled) setAccounts(records)
      }).catch(() => { if (!cancelled) setAccounts([]) })
      if (event) {
        clearAccountModelClientCache()
        if (connection) {
          void llmConfigService.getProviderManifest(connection).then(manifest => {
            if (!cancelled) setRemoteManifest(manifest.providers || [])
          }).catch(() => undefined)
        } else {
          void loadProviderManifest()
        }
      }
    }
    refreshAccounts()
    window.addEventListener('provider-connections-changed', refreshAccounts)
    return () => { cancelled = true; window.removeEventListener('provider-connections-changed', refreshAccounts) }
  }, [effectiveWorkspacePath, accountProduct, connection, fetchLocally, loadProviderManifest])

  const refresh = useCallback(async (opts?: { force?: boolean }) => {
    if (macProject) return
    const [loaded, records] = await Promise.all([
      loadAgentProfileProviderOptions(profileId, profileVersion),
      llmConfigService.getProviderConnections({ workspacePath: effectiveWorkspacePath, product: accountProduct, connection, ...(opts?.force ? { refresh: true } : {}) }),
      connection
        ? llmConfigService.getProviderManifest(connection).then(manifest => setRemoteManifest(manifest.providers || [])).catch(() => undefined)
        : loadProviderManifest(),
    ])
    setOptions(loaded)
    setAccounts(records)
  }, [loadProviderManifest, profileId, profileVersion, accountProduct, effectiveWorkspacePath, connection, macProject])

  return {
    options: macSources ? macSources.options : options,
    accounts: macSources ? macSources.accounts : accounts,
    providerManifest,
    refresh,
  }
}

/** The person's newest usable own account on this machine/server for a provider (excludes accounts synced from a connected server). */
export function ownDefaultConnectionId(accounts: ProviderConnection[] | null, provider: string | undefined) {
  return accounts
    ?.filter(account => account.provider === provider && !account.via_connection
      && (account.relation ?? (account.scope === 'global' ? 'server' : 'own')) === 'own'
      && account.usable !== false && account.configured !== false)
    .sort((a, b) => String(b.updated_at || '').localeCompare(String(a.updated_at || '')))[0]?.id
}

// The models and reasoning levels offered for one provider option on one account.
type SelectableModelMetadata = ModelMetadata & { is_free?: boolean }

function toModelMetadata(base: {
  model_id: string
  model_name: string
  provider: string
  context_window: number
  input_cost_per_1m: number
  output_cost_per_1m: number
}): ModelMetadata {
  return {
    ...base,
    reasoning_cost_per_1m: 0,
    cached_input_cost_per_1m: 0,
    cached_input_cost_write_per_1m: 0,
    supports_tool_calls: false,
    supports_json_mode: false,
    supports_thinking_level: false,
    thinking_levels: [],
    supports_reasoning_effort: false,
    reasoning_effort_levels: [],
    supports_thinking_budget: false,
  }
}

export function useWorkModelChoices({ options, accounts, providerManifest }: ReturnType<typeof useWorkModelSources>, { selectedOption, selectedConnectionId, inUseConnectionId, workspacePath, accountProduct, connection, macProject, fetchModels = true }: {
  selectedOption: AgentProfileProviderOption | undefined
  /** The account the saved choice names (allowed-model limits follow it). */
  selectedConnectionId: string | undefined
  /** The account the chat actually runs on. */
  inUseConnectionId: string | undefined
  workspacePath: string
  accountProduct: string
  /** When set (an online agent tab inside a Mac project), query dynamic models on that connected server. */
  connection?: string
  /** When set (Mac-relayed project opened on mobile/web), relay dynamic model listing to the owner's Mac (#6517). */
  macProject?: string
  /** Defer live CLI/BYOK model discovery until the picker/menu is actually open. */
  fetchModels?: boolean
}) {
  const [accountModels, setAccountModels] = useState<DynamicModelEntry[]>([])
  const accountListedProvider = isAccountListedProvider(selectedOption?.provider, providerManifest) ? selectedOption?.provider : undefined
  const readyProviders = useMemo(() => accounts === null ? [] : readyCodingProviders(providerManifest, accounts), [providerManifest, accounts])
  const modelCatalog = useMemo(() => {
    // The selected account's own list is authoritative for account-listed providers: the static catalog must not
    // reintroduce models the account cannot run, nor hide ones it can (PLAT-872 / PLAT-387 / #6808).
    const liveProvider = accountModels.length ? accountListedProvider : undefined
    const staticById = new Map(
      (liveProvider ? readyProviders.filter(provider => provider.id === liveProvider).flatMap(provider => provider.models || []) : [])
        .map(model => [model.model_id.toLowerCase(), model]),
    )
    const defaultReasoningSupported = Boolean(
      liveProvider && liveProvider !== 'agy-cli' && liveProvider !== 'cursor-cli' && selectedOption?.reasoning_efforts?.length,
    )
    const models = readyProviders.flatMap(provider => provider.id === 'cursor-cli' || provider.id === liveProvider ? [] : provider.models || [])
    for (const model of liveProvider ? accountModels : []) {
      const staticMeta = staticById.get(model.model_id.toLowerCase())
      models.push({
        ...toModelMetadata({
          provider: liveProvider!,
          model_id: model.model_id,
          model_name: model.model_name || staticMeta?.model_name || model.model_id,
          context_window: model.context_window || staticMeta?.context_window || 0,
          input_cost_per_1m: model.cost_input || staticMeta?.input_cost_per_1m || 0,
          output_cost_per_1m: model.cost_output || staticMeta?.output_cost_per_1m || 0,
        }),
        cached_input_cost_per_1m: staticMeta?.cached_input_cost_per_1m || 0,
        supports_tool_calls: Boolean(model.supports_tools || staticMeta?.supports_tool_calls),
        supports_reasoning_effort: staticMeta ? staticMeta.supports_reasoning_effort : defaultReasoningSupported,
        reasoning_effort_levels: staticMeta?.reasoning_effort_levels ?? [],
      })
    }
    return models
  }, [readyProviders, accountModels, accountListedProvider, selectedOption?.reasoning_efforts])
  const engineGroups = useMemo(
    // Use the platform catalog; account-listed providers come from this account.
    // Do not reinsert a profile default that the account did not offer.
    () => buildAgentProfileEngineGroups(options
      .filter(option => readyProviders.some(provider => provider.id === option.provider))
      .map(option => ({ ...option, models: undefined, model_id: isAccountListedProvider(option.provider, providerManifest) ? '' : option.model_id })), modelCatalog),
    [readyProviders, modelCatalog, options, providerManifest],
  )
  // Only providers this person may run here: one with a usable account (the server's, if it is available to them,
  // or one of their own or shared with them). Offering Codex to someone it is closed to saved a model every turn then
  // refused ("the codex-cli server account is not available to you here", server B 2026-10-07).
  const workProviderIds = useMemo(() => {
    const all = options.map(option => option.provider || option.id)
    if (accounts === null) return all
    return all.filter(provider => accounts.some(account => account.provider === provider && account.usable !== false))
  }, [options, accounts])

  // A model key account (PLAT-717): its own models (the person's picks), with the live catalog's free and price data.
  const inUseAccount = accounts?.find(account => account.id === inUseConnectionId)
  const listedAccountId = accountListedProvider ? inUseConnectionId || `global:${accountListedProvider}` : undefined
  const [accountModelsError, setAccountModelsError] = useState('')
  const [accountSelectionDisabled, setAccountSelectionDisabled] = useState(false)
  // Listing runs the program (agy takes seconds); until it answers only the default models are known.
  const [accountModelsLoading, setAccountModelsLoading] = useState(false)
  useEffect(() => {
    let cancelled = false
    if (!fetchModels || !accountListedProvider || !listedAccountId) {
      setAccountModels([]); setAccountModelsError(''); setAccountSelectionDisabled(false); setAccountModelsLoading(false)
      return () => { cancelled = true }
    }
    const params = {
      connection_id: listedAccountId,
      workspace_path: connection || macProject ? '' : workspacePath,
      product: accountProduct,
      connection,
      mac_project: macProject,
    }
    const cached = peekAccountModelsCache(accountListedProvider, params)
    if (cached && cached.models.length > 0) {
      setAccountModels(cached.models)
      setAccountModelsError(cached.error)
      setAccountSelectionDisabled(cached.selectionDisabled)
      setAccountModelsLoading(false)
    } else {
      setAccountModels([]); setAccountModelsError(''); setAccountSelectionDisabled(false); setAccountModelsLoading(true)
    }
    void fetchAccountModelsCached(accountListedProvider, params).then(result => {
      if (!cancelled) {
        setAccountModels(result.models)
        setAccountModelsError(result.error)
        setAccountSelectionDisabled(result.selectionDisabled)
      }
    }).catch((cause: unknown) => { if (!cancelled) setAccountModelsError(accountModelLoadError(cause)) })
      .finally(() => { if (!cancelled) setAccountModelsLoading(false) })
    return () => { cancelled = true }
  }, [fetchModels, accountListedProvider, listedAccountId, workspacePath, accountProduct, connection, macProject])

  // On a desktop app, a connected server's account can appear in the picker even before the CLI binary is installed locally.
  // Surface why no models are selectable and give OS-accurate setup guidance instead of an empty disabled dropdown (#5246, #6166).
  const selectedProviderManifest = providerManifest.find(provider => provider.id === selectedOption?.provider)
  const isLocalDesktop = !connection && window.electronAPI?.getDesktopConnection?.() === 'local'
  const runtimeUnavailable = selectedProviderManifest?.runtime_available === false
  const runtimeUnavailableError = runtimeUnavailableMessage(
    selectedProviderManifest,
    selectedOption?.label || selectedOption?.provider || '',
    isLocalDesktop,
  )
  const effectiveAccountModelsError = accountModelsError || runtimeUnavailableError

  const keyService = selectedOption?.provider === 'pi-cli' ? byokServiceOf(inUseAccount) : undefined
  const [keyModels, setKeyModels] = useState<ByokModel[]>([])
  const keyAccountId = keyService ? inUseAccount?.id : undefined
  useEffect(() => {
    let cancelled = false
    setKeyModels([])
    if (fetchModels && keyAccountId) {
      void llmConfigService.byokModels({ connection_id: keyAccountId, workspace_path: connection ? '' : workspacePath }, connection).then(result => {
        if (!cancelled) setKeyModels(result.models || [])
      }).catch(() => undefined)
    }
    return () => { cancelled = true }
  }, [fetchModels, keyAccountId, workspacePath, connection])

  // The models an account allows (absent = every model): the account the project names, else the server's.
  const allowedModelsFor = useCallback((provider: string | undefined, connectionId: string | undefined) => (
    provider ? accounts?.find(account => account.id === (connectionId || `global:${provider}`))?.allowed_models : undefined
  ), [accounts])

  const currentGroup = engineGroups.find(group => group.option.id === selectedOption?.id)
  const selectedAllowedModels = keyService ? inUseAccount?.allowed_models : allowedModelsFor(selectedOption?.provider, selectedConnectionId)
  const keyModelChoices = useMemo<SelectableModelMetadata[] | null>(() => {
    if (!keyService) return null
    const byId = new Map(keyModels.map(model => [model.model_id, model]))
    const picks = inUseAccount?.allowed_models?.length ? inUseAccount.allowed_models : keyModels.filter(model => model.recommended).slice(0, 12).map(model => model.model_id)
    return picks.map(id => {
      const meta = byId.get(id)
      return {
        ...toModelMetadata({
          model_id: id, model_name: meta?.model_name || id.slice(id.indexOf('/') + 1), provider: 'pi-cli',
          context_window: meta?.context_window || 0, input_cost_per_1m: meta?.cost_input || 0, output_cost_per_1m: meta?.cost_output || 0,
        }),
        is_free: meta?.is_free,
      } satisfies SelectableModelMetadata
    }).sort((a, b) => Number(Boolean(b.is_free)) - Number(Boolean(a.is_free)))
  }, [keyService, keyModels, inUseAccount?.allowed_models])
  const selectableModels = useMemo<SelectableModelMetadata[]>(() => {
    if (keyModelChoices) return keyModelChoices
    const metadataById = new Map(modelCatalog.map(model => [model.model_id, model]))
    if (selectedOption?.provider === 'pi-cli' && inUseAccount?.via_connection && selectedAllowedModels?.length) {
      return selectedAllowedModels.map(id => metadataById.get(id) || toModelMetadata({
        model_id: id,
        model_name: id.includes('/') ? id.slice(id.indexOf('/') + 1) : id,
        provider: 'pi-cli',
        context_window: 0,
        input_cost_per_1m: 0,
        output_cost_per_1m: 0,
      }))
    }
    return filterAllowedModels((currentGroup?.models || []).map(({ id, label }) => metadataById.get(id) || toModelMetadata({
      model_id: id,
      model_name: label,
      provider: selectedOption?.provider || '',
      context_window: 0,
      input_cost_per_1m: 0,
      output_cost_per_1m: 0,
    })), selectedAllowedModels)
  }, [keyModelChoices, currentGroup?.models, modelCatalog, selectedOption?.provider, inUseAccount?.via_connection, selectedAllowedModels])
  const memoryScope = connection || macProject || 'local'
  const defaultForOption = useCallback((option: AgentProfileProviderOption | undefined, connectionId?: string) => {
    if (!option) return { modelId: '', reasoningEffort: undefined as string | undefined }
    const defaults = providerManifest.find(provider => provider.id === option.provider)?.default_tier_models?.main
    const profileEffort = typeof option.options?.reasoning_effort === 'string' ? option.options.reasoning_effort : undefined
    const manifestEffort = typeof defaults?.options?.reasoning_effort === 'string' ? defaults.options.reasoning_effort : undefined
    const sameSelectedAccount = option.id === selectedOption?.id
      && (!connectionId || connectionId === selectedConnectionId || connectionId === inUseConnectionId)
    let availableModelIds: string[] | undefined
    if (sameSelectedAccount && selectableModels.length > 0) {
      availableModelIds = selectableModels.map(model => model.model_id)
    } else if (!isAccountListedProvider(option.provider, providerManifest) && option.provider !== 'pi-cli') {
      const groupModels = engineGroups.find(candidate => candidate.option.id === option.id)?.models
      if (groupModels?.length) availableModelIds = groupModels.map(model => model.id)
    }
    return resolveDefaultModelPick({
      target: { scope: memoryScope, provider: option.provider || option.id, connectionId },
      fallbackModelId: defaults?.model_id || option.model_id || '',
      allowedModels: allowedModelsFor(option.provider, connectionId),
      availableModelIds,
      supportedEfforts: option.reasoning_efforts,
      fallbackEfforts: [profileEffort, manifestEffort, option.reasoning_efforts?.[0]],
    })
  }, [providerManifest, allowedModelsFor, memoryScope, selectedOption?.id, selectedConnectionId, inUseConnectionId, selectableModels, engineGroups])
  // The account a switch to another provider names: the person's own, else none (the server's, which the server
  // picks), else one shared with them, which the server only uses when named.
  const switchAccountFor = (option: AgentProfileProviderOption) => {
    const usable = (accounts || []).filter(account => account.provider === option.provider && account.usable !== false)
    return ownDefaultConnectionId(accounts, option.provider)
      || (usable.some(account => account.id === `global:${option.provider}` && account.configured !== false)
        ? undefined
        : usable.find(account => account.configured !== false)?.id || usable[0]?.id)
  }
  // Another provider's models for the composer's switcher, as allowed on the account it would switch to.
  // Cursor, Antigravity and key accounts list their models per account; switching to them starts on their default model.
  const modelsForOption = (option: AgentProfileProviderOption) => {
    if (option.id === selectedOption?.id) return selectableModels
    if (isAccountListedProvider(option.provider, providerManifest) || option.provider === 'pi-cli') return []
    const group = engineGroups.find(candidate => candidate.option.id === option.id)
    return filterAllowedModels((group?.models || []).map(({ id, label }) => toModelMetadata({
      model_id: id, model_name: label, provider: option.provider || '', context_window: 0, input_cost_per_1m: 0, output_cost_per_1m: 0,
    })), allowedModelsFor(option.provider, switchAccountFor(option)))
  }
  const levelsForModel = (modelId: string, option = selectedOption) => {
    const base = modelReasoningLevels(option,
      modelCatalog.find(model => model.provider === option?.provider && model.model_id === modelId))
    const activeAccount = option?.id === selectedOption?.id
      ? inUseAccount
      : (option ? accounts?.find(account => account.id === (switchAccountFor(option) || `global:${option.provider}`)) : undefined)
    return filterReasoningLevelsByMaxEffort(base, activeAccount?.max_effort)
  }
  const effortForModel = (modelId: string, requested: string | undefined, option = selectedOption, targetConnectionId?: string) => {
    const levels = levelsForModel(modelId, option)
    const conn = targetConnectionId ?? (option?.id === selectedOption?.id ? (selectedConnectionId || inUseConnectionId) : undefined)
    return resolveEffortForLevels(levels, requested, defaultForOption(option, conn).reasoningEffort)
  }
  // The reasoning level saved with a newly picked model; Antigravity encodes it in the model id.
  const effortForPick = (modelId: string, requested: string | undefined, option = selectedOption) => option?.provider === 'agy-cli'
    ? (agyModelParts(modelId).effort || undefined)
    : effortForModel(modelId, requested, option)

  return {
    workProviderIds, inUseAccount, keyService, accountModels, accountModelsError: effectiveAccountModelsError, accountModelsLoading, accountSelectionDisabled, runtimeUnavailable,
    defaultForOption, selectedAllowedModels, selectableModels, modelsForOption, switchAccountFor, levelsForModel, effortForModel, effortForPick,
  }
}
