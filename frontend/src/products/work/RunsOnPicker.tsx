import { useCallback, useEffect, useMemo, useState } from 'react'
import { CheckCircle2 } from 'lucide-react'
import { llmConfigService, type ProviderConnection } from '../../services/llm-config-api'
import { useLLMStore } from '../../stores/useLLMStore'
import { accountConfigured, accountRelation, accountUsable } from '../../components/providers/ProviderAccounts'
import { loadAgentProfileProviderOptions, type AgentProfileProviderOption } from '../../utils/agentProfileCapabilities'
import { readLastRunsOn } from './runsOnMemory'
import { ADMIN_MANAGED_ACCOUNT_LABEL } from '../../utils/providerAccountLabels'
import { readyCodingProviders } from '../../utils/providerCatalogFilter'

/** What a new Crew or Code runs on: the coding CLI, its model, and the account. */
export type RunsOnSelection = {
  provider: string
  modelId: string
  reasoningEffort?: string
  /** A person's own or shared account; empty means the server account. */
  connectionId?: string
}

type Choice = {
  option: AgentProfileProviderOption
  label: string
  /** Signed in and usable here; false means the person has to sign in first. */
  ready: boolean
  accountLabel: string
  connectionId?: string
  /** An admin-managed account is set up and usable for this person. */
  serverReady: boolean
}

const newestFirst = (a: ProviderConnection, b: ProviderConnection) => String(b.updated_at || '').localeCompare(String(a.updated_at || ''))

// The account a new project would run on for one CLI: your own signed-in account first (the server
// uses it by default too), then one shared with you, then the server account. None: sign in.
function choiceFor(option: AgentProfileProviderOption, records: ProviderConnection[]): Choice {
  const provider = option.provider || option.id
  const label = option.label || provider
  const usable = records.filter(record => record.provider === provider && accountUsable(record) && accountConfigured(record))
  const serverReady = usable.some(record => record.scope === 'global')
  const own = usable.filter(record => accountRelation(record) === 'own').sort(newestFirst)[0]
  if (own) return { option, label, ready: true, accountLabel: `your account${own.identity ? ` (${own.identity})` : ''}`, connectionId: own.id, serverReady }
  const shared = usable.filter(record => accountRelation(record).startsWith('shared')).sort(newestFirst)[0]
  if (shared) return { option, label, ready: true, accountLabel: `shared by ${shared.owner_name || 'a teammate'}`, connectionId: shared.id, serverReady }
  if (serverReady) return { option, label, ready: true, accountLabel: ADMIN_MANAGED_ACCOUNT_LABEL, serverReady }
  return { option, label, ready: false, accountLabel: 'not signed in', serverReady }
}

const optionEffort = (option: AgentProfileProviderOption) => {
  const effort = option.options?.reasoning_effort
  return typeof effort === 'string' ? effort : option.reasoning_efforts?.[0]
}

/**
 * The "Runs on" row of the create dialogs: which coding CLI and account a new Crew or Code uses.
 * It starts on the CLI used last, else one you are signed in to, so most people just click Create;
 * only installed CLIs with a ready account are offered. Setup lives in Providers.
 */
export function RunsOnPicker({ profileId, onChange, disabled, options: givenOptions, accountsProduct = profileId, saveAccount = 'never' }: {
  /** Crew/Code product id; also the key for remembering the last choice ("workflow" for workflows). */
  profileId: string
  onChange: (selection: RunsOnSelection | undefined) => void
  disabled?: boolean
  /** The CLIs to offer; when absent they are the product profile's provider options. */
  options?: AgentProfileProviderOption[]
  /** Product the account list is asked for; empty asks without one (workflows). */
  accountsProduct?: string
  /**
   * Whether the chosen account is saved on the new project. 'never' (Crew, Code): the server uses
   * your own signed-in account for your own chats by itself, and a private account saved on a
   * shared Crew would fail for everyone else it is not shared with. 'when-needed' (workflows, which
   * have no such default): saved only when no admin-managed account is usable for you.
   */
  saveAccount?: 'never' | 'when-needed'
}) {
  const providerManifest = useLLMStore(state => state.providerManifest)
  const providerManifestLoaded = useLLMStore(state => state.providerManifestLoaded)
  const loadProviderManifest = useLLMStore(state => state.loadProviderManifest)
  useEffect(() => { if (!providerManifestLoaded) void loadProviderManifest() }, [providerManifestLoaded, loadProviderManifest])

  const [options, setOptions] = useState<AgentProfileProviderOption[]>([])
  const [records, setRecords] = useState<ProviderConnection[]>([])
  const [loaded, setLoaded] = useState(false)
  const [picked, setPicked] = useState('')

  const refreshAccounts = useCallback(() => {
    void llmConfigService.getProviderConnections(accountsProduct ? { product: accountsProduct } : undefined).then(setRecords).catch(() => undefined)
  }, [accountsProduct])

  useEffect(() => {
    let cancelled = false
    void Promise.all([
      givenOptions ? Promise.resolve(givenOptions) : loadAgentProfileProviderOptions(profileId),
      llmConfigService.getProviderConnections(accountsProduct ? { product: accountsProduct } : undefined).catch(() => [] as ProviderConnection[]),
    ]).then(([nextOptions, nextRecords]) => {
      if (cancelled) return
      setOptions(nextOptions.filter(option => option.provider))
      setRecords(nextRecords)
      setLoaded(true)
    })
    return () => { cancelled = true }
  }, [profileId, givenOptions, accountsProduct])

  // Signing in or installing a CLI happens on the Providers screen; pick up the new state when the person is back.
  useEffect(() => {
    const onConnectionsChanged = () => {
      refreshAccounts()
      void loadProviderManifest()
    }
    window.addEventListener('provider-connections-changed', onConnectionsChanged)
    window.addEventListener('focus', refreshAccounts)
    return () => {
      window.removeEventListener('provider-connections-changed', onConnectionsChanged)
      window.removeEventListener('focus', refreshAccounts)
    }
  }, [refreshAccounts, loadProviderManifest])

  const choices = useMemo(() => {
    const readyIds = readyCodingProviders(providerManifest, records).map(provider => provider.id)
    return options.filter(option => readyIds.includes(option.provider || option.id))
      .map(option => choiceFor(option, records)).filter(choice => choice.ready)
  }, [options, records, providerManifest])

  // Start on the CLI used last, else one you are signed in to (your own account first), else the
  // product default, so the default is right for most people.
  const initial = useMemo(() => {
    if (choices.length === 0) return undefined
    const last = readLastRunsOn(profileId)
    return choices.find(choice => choice.option.id === last && choice.ready)
      || choices.find(choice => choice.ready && choice.accountLabel.startsWith('your account'))
      || choices.find(choice => choice.ready && choice.option.default)
      || choices[0]
  }, [choices, profileId])

  const current = choices.find(choice => choice.option.id === picked) || initial

  useEffect(() => {
    if (!current) { onChange(undefined); return }
    const option = current.option
    onChange({
      provider: option.provider || option.id,
      modelId: option.model_id || '',
      reasoningEffort: optionEffort(option),
      connectionId: saveAccount === 'when-needed' && !current.serverReady ? current.connectionId : undefined,
    })
  }, [current, onChange, saveAccount])

  if (!loaded || !providerManifestLoaded) return null
  if (!current) return (
    <div className="mt-4 text-xs text-muted-foreground" data-testid="runs-on-picker">
      No providers are ready to use. Connect an account in{' '}
      <button type="button" disabled={disabled} onClick={() => useLLMStore.getState().setShowLLMModal(true)} className="font-semibold text-primary hover:underline">Providers</button>.
    </div>
  )

  return (
    <div className="mt-4" data-testid="runs-on-picker">
      <label className="block text-xs font-semibold text-foreground" htmlFor={`runs-on-${profileId}`}>Runs on</label>
      <select
        id={`runs-on-${profileId}`}
        value={current.option.id}
        disabled={disabled}
        onChange={event => setPicked(event.target.value)}
        className="mt-2 h-10 w-full rounded-lg border border-border bg-background px-3 text-sm outline-none focus:border-primary focus:ring-2 focus:ring-primary/15"
      >
        {choices.map(choice => (
          <option key={choice.option.id} value={choice.option.id}>
            {choice.label} · {choice.accountLabel}
          </option>
        ))}
      </select>
      <p className="mt-1.5 flex items-center gap-1.5 text-[11px] text-muted-foreground">
        <CheckCircle2 className="h-3.5 w-3.5 text-emerald-600 dark:text-emerald-400" />
        {saveAccount === 'never' && current.accountLabel.startsWith('your account')
          ? `Uses ${current.accountLabel} for your chats.`
          : `Uses ${current.accountLabel}.`} You can change it later in each chat's message box.
      </p>
    </div>
  )
}
