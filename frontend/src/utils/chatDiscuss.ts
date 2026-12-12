import { useMemo } from 'react'
import { create } from 'zustand'
import api from '../services/api'
import { useChatStore } from '../stores/useChatStore'
import { forkChatTab } from './forkChatTab'
import { onChatIdentityInvalidate } from './chatIdentity'
import { readyCodingProviders } from './providerCatalogFilter'
import { filterAllowedModels } from './allowedModels'
import type { AgentProfileProviderOption } from './agentProfileCapabilities'
import type { ProviderConnection, ProviderManifestEntry } from '../services/llm-config-api'

// Inline multi-LLM discussion (/discuss, #7219).
// Three agentic modes (review, debate, solve_together) across 2-4 connected models
// running in hidden read-only (PlanMode) copies of this chat.

export type DiscussMode = 'review' | 'debate' | 'solve_together'
export type DiscussStatus = 'running' | 'paused' | 'synthesizing' | 'done' | 'failed'
export type DiscussPanelistStatus = 'pending' | 'running' | 'done' | 'failed' | 'stopped'

export interface DiscussModelSpec {
  engine: string
  model_id?: string
  connection_id?: string
  label?: string
  provider?: string
}

export interface DiscussPreferredModel {
  engine: string
  provider: string
  model_id: string
  connection_id?: string
  chat_count: number
  last_used_at?: string
}

export interface DiscussRoundEntry {
  round: number
  answer: string
  stance?: string
  resolved?: boolean
  split_note?: string
  steps?: string[]
  cost_usd?: number
  duration_ms?: number
  started_at: string
  completed_at?: string
  error?: string
}

export interface DiscussPanelist {
  id: string
  alias: string
  role?: string
  engine: string
  provider: string
  model_id: string
  connection_id?: string
  label: string
  conversation_key?: string
  session_id?: string
  status: DiscussPanelistStatus
  error?: string
  cost_usd?: number
  rounds?: DiscussRoundEntry[]
}

export interface DiscussSteeringNote {
  id: string
  round: number
  text: string
  created_at: string
}

export interface DiscussDisagreement {
  topic: string
  majority: string
  minority: string
  who_split?: string
}

export interface DiscussSynthesis {
  headline: string
  recommendation: string
  agreed?: string[]
  disagreements?: DiscussDisagreement[]
  minority_view?: string
  still_open?: string
  next_action?: string
  raw_markdown?: string
  cost_usd?: number
}

export interface ChatDiscussion {
  id: string
  source_conversation_key: string
  source_session_id: string
  project_id: string
  owner_id: string
  mode: DiscussMode | 'second_opinion'
  question: string
  last_answer?: string
  review_guidelines_applied?: boolean
  max_rounds: number
  current_round: number
  phase_label: string
  status: DiscussStatus
  stopped_early?: boolean
  stop_reason?: string
  error?: string
  panelists: DiscussPanelist[]
  steering_notes?: DiscussSteeringNote[]
  synthesis?: DiscussSynthesis
  total_cost_usd?: number
  estimated_cost_min_usd?: number
  estimated_cost_max_usd?: number
  created_at: string
  updated_at: string
  completed_at?: string
}

export interface DiscussModeMeta {
  id: DiscussMode
  title: string
  subtitle: string
  startLabel: string
  hint: string
  placeholder: string
  questionOptional?: boolean
}

export const DISCUSS_MODES: DiscussModeMeta[] = [
  {
    id: 'review',
    title: 'Review',
    subtitle: 'Audit changed code, plan, or last answer independently.',
    startLabel: 'Start review',
    hint: 'Audits actual diffs, files, and latest answer in parallel — cross-checks findings only if issues are raised.',
    placeholder: 'Optional focus (e.g. edge cases, rollback safety, missing tests)…',
    questionOptional: true,
  },
  {
    id: 'debate',
    title: 'Debate',
    subtitle: 'Compare alternatives and challenge assumptions.',
    startLabel: 'Start debate',
    hint: 'Blind proposals, then anonymous critique — models converge and stop automatically.',
    placeholder: 'What decision, architecture trade-off, or hard bug should the models debate?',
  },
  {
    id: 'solve_together',
    title: 'Solve together',
    subtitle: 'Split the work and combine findings.',
    startLabel: 'Divide & solve',
    hint: 'Models investigate distinct tracks in parallel, share findings, and stop once gaps are closed.',
    placeholder: 'What hard problem should the models split up and solve together?',
  },
]

const SOLVE_ROLES = [
  'Trace & investigate',
  'Check guarantees & edge cases',
  'Verify recovery & tests',
  'Assess latency & trade-offs',
]

export function discussSolveRoleFor(index: number, total: number): string {
  if (index < 0 || index >= SOLVE_ROLES.length) return `Track ${index + 1}`
  if (total === 2 && index === 1) return 'Check guarantees & verify recovery'
  return SOLVE_ROLES[index]
}

export function discussModeMeta(mode: DiscussMode | 'second_opinion'): DiscussModeMeta {
  if (mode === 'second_opinion') return DISCUSS_MODES[0]
  return DISCUSS_MODES.find(m => m.id === mode) ?? DISCUSS_MODES[1]
}

export function estimateDiscussCost(mode: DiscussMode, modelCount: number): { min: number; max: number } {
  if (modelCount < 1) return { min: 0, max: 0 }
  const rounds = mode === 'review' ? 2 : 3
  return {
    min: Number((modelCount * 0.04).toFixed(2)),
    max: Number(((modelCount * rounds + 1) * 0.09).toFixed(2)),
  }
}

export interface DiscussSelectableModel {
  key: string
  engine: string
  provider: string
  modelId: string
  modelName: string
  connectionId?: string
  label: string
  providerLabel: string
  models: { id: string; name: string }[]
  usageCount: number
}

/** Converts raw slug model IDs (e.g. `gemini-4-neon-high`, `claude-opus-4-8`) into clean readable names when metadata lacks one. */
export function formatDiscussModelName(modelId: string, modelName?: string): string {
  const name = (modelName || '').trim()
  if (name && name !== modelId) return name
  const raw = (modelId || '').trim()
  if (!raw) return ''
  // Already looks human-formatted (contains spaces or uppercase letters).
  if (/[A-Z\s]/.test(raw)) return raw
  const effortMatch = raw.match(/^(.*)-(low|medium|high|max|xhigh)$/i)
  const base = effortMatch ? effortMatch[1] : raw
  const effort = effortMatch ? effortMatch[2][0].toUpperCase() + effortMatch[2].slice(1).toLowerCase() : ''
  const words = base.split('-').filter(Boolean).map(part => {
    if (part === 'gpt') return 'GPT'
    if (part === 'cli') return 'CLI'
    if (/^\d+(\.\d+)?$/.test(part)) return part
    return part[0].toUpperCase() + part.slice(1)
  })
  // Join adjacent version numbers like "4", "8" -> "4.8" when trailing after a word.
  const merged: string[] = []
  for (let i = 0; i < words.length; i++) {
    if (i > 0 && /^\d+$/.test(words[i]) && /^\d+$/.test(merged[merged.length - 1])) {
      merged[merged.length - 1] = `${merged[merged.length - 1]}.${words[i]}`
    } else {
      merged.push(words[i])
    }
  }
  const readable = merged.join(' ')
  return effort ? `${readable} (${effort})` : readable
}

function defaultProviderRank(provider: string): number {
  const p = provider.toLowerCase()
  if (p.includes('claude')) return 0
  if (p.includes('codex')) return 1
  if (p.includes('agy') || p.includes('gemini')) return 2
  if (p.includes('cursor')) return 3
  if (p.includes('pi')) return 4
  if (p.includes('muse')) return 5
  return 6
}

function ownDefaultConnection(accounts: ProviderConnection[] | null, provider: string): string | undefined {
  return accounts
    ?.filter(account => account.provider === provider
      && (account.relation ?? (account.scope === 'global' ? 'server' : 'own')) === 'own'
      && account.usable !== false && account.configured !== false)
    .sort((a, b) => String(b.updated_at || '').localeCompare(String(a.updated_at || '')))[0]?.id
}

/**
 * Builds connected discussion panelists strictly per provider (never mixing another provider's
 * current chat model onto a different provider). Uses the user's real last-used / most-used
 * model per provider from previous chats first, then falls back to provider tier defaults.
 */
export function buildDiscussModelChoices(params: {
  profileOptions: AgentProfileProviderOption[]
  accounts: ProviderConnection[] | null
  providerManifest: ProviderManifestEntry[]
  listedModels?: Record<string, Array<{ model_id: string; model_name?: string }>>
  preferredModels?: DiscussPreferredModel[]
  includeSecondSameProvider?: boolean
}): { choices: DiscussSelectableModel[]; providerCount: number } {
  const {
    profileOptions,
    accounts,
    providerManifest,
    listedModels = {},
    preferredModels = [],
    includeSecondSameProvider = false,
  } = params

  const ready = accounts === null ? [] : readyCodingProviders(providerManifest, accounts)
  const readyById = new Map(ready.map(entry => [entry.id, entry]))
  const preferredByProvider = new Map<string, { pref: DiscussPreferredModel; rank: number }>()
  preferredModels.forEach((pref, index) => {
    const p = (pref.provider || pref.engine || '').trim()
    if (p && !preferredByProvider.has(p)) preferredByProvider.set(p, { pref, rank: index })
  })

  const usableProviders = new Set(
    accounts === null
      ? []
      : profileOptions
        .map(option => option.provider || option.id)
        .filter(provider => readyById.has(provider) && accounts.some(a => a.provider === provider && a.usable !== false && a.configured !== false)),
  )

  const seenProviders = new Set<string>()
  const choices: DiscussSelectableModel[] = []

  for (const option of profileOptions) {
    const provider = (option.provider || option.id || '').trim()
    if (!provider || seenProviders.has(provider)) continue
    if (accounts !== null && !usableProviders.has(provider)) continue
    seenProviders.add(provider)

    const manifestEntry = readyById.get(provider) ?? providerManifest.find(entry => entry.id === provider)
    const providerLabel = (option.label || manifestEntry?.display_name || provider).trim()
    const prefInfo = preferredByProvider.get(provider) ?? preferredByProvider.get(option.id)
    const pref = prefInfo?.pref
    const connectionId = pref?.connection_id || ownDefaultConnection(accounts, provider)
    const allowed = accounts?.find(account => account.id === (connectionId || `global:${provider}`))?.allowed_models

    const rawModels: { id: string; name: string }[] = filterAllowedModels(manifestEntry?.models ?? [], allowed)
      .map(model => ({ id: model.model_id, name: formatDiscussModelName(model.model_id, model.model_name) }))

    for (const listed of listedModels[provider] ?? []) {
      if (!listed.model_id) continue
      const existing = rawModels.find(m => m.id === listed.model_id)
      const formatted = formatDiscussModelName(listed.model_id, listed.model_name)
      if (existing) {
        if (listed.model_name) existing.name = formatted
      } else if (!allowed?.length || allowed.includes(listed.model_id)) {
        rawModels.push({ id: listed.model_id, name: formatted })
      }
    }

    const tierDefault = (manifestEntry as { default_tier_models?: { main?: { model_id?: string } } } | undefined)
      ?.default_tier_models?.main?.model_id?.trim()

    // Strict per-provider model priority:
    // 1. User's last-used model for this provider (from previous chats, if allowed)
    // 2. Provider's main tier default (if allowed)
    // 3. Profile option's default / first allowed model
    const isAllowed = (id: string | undefined): id is string =>
      Boolean(id && (!allowed?.length || allowed.includes(id)))
    const matchesProviderList = (id: string | undefined): id is string =>
      Boolean(id && isAllowed(id) && (rawModels.length === 0 || rawModels.some(m => m.id === id) || Boolean(listedModels[provider]?.length === 0)))

    let chosenModelId = ''
    if (pref?.model_id && matchesProviderList(pref.model_id)) {
      chosenModelId = pref.model_id
    } else if (tierDefault && isAllowed(tierDefault) && (rawModels.length === 0 || rawModels.some(m => m.id === tierDefault))) {
      chosenModelId = tierDefault
    } else if (option.model_id && isAllowed(option.model_id)) {
      chosenModelId = option.model_id
    } else if (rawModels[0]?.id) {
      chosenModelId = rawModels[0].id
    }

    const existingChosen = rawModels.find(m => m.id === chosenModelId)
    const modelName = existingChosen?.name || formatDiscussModelName(chosenModelId)
    if (chosenModelId && !existingChosen) {
      rawModels.unshift({ id: chosenModelId, name: modelName })
    }

    const label = modelName && !providerLabel.toLowerCase().includes(modelName.toLowerCase())
      ? `${providerLabel} · ${modelName}`
      : providerLabel

    choices.push({
      key: option.id,
      engine: option.id,
      provider,
      modelId: chosenModelId,
      modelName,
      connectionId,
      label,
      providerLabel,
      models: rawModels,
      usageCount: pref?.chat_count ?? 0,
    })
  }

  // Sort by user's real usage (most-used / most-recent providers first), then sensible default order.
  choices.sort((a, b) => {
    const aPref = preferredByProvider.get(a.provider) ?? preferredByProvider.get(a.engine)
    const bPref = preferredByProvider.get(b.provider) ?? preferredByProvider.get(b.engine)
    if (aPref && bPref) return aPref.rank - bPref.rank
    if (aPref) return -1
    if (bPref) return 1
    return defaultProviderRank(a.provider) - defaultProviderRank(b.provider)
  })

  const providerCount = choices.length
  if (includeSecondSameProvider && providerCount === 1) {
    const first = choices[0]
    const alt = first.models.find(m => m.id !== first.modelId)
    if (alt) {
      choices.push({
        key: `${first.key}:alt`,
        engine: first.engine,
        provider: first.provider,
        modelId: alt.id,
        modelName: alt.name,
        connectionId: first.connectionId,
        label: `${first.providerLabel} · ${alt.name}`,
        providerLabel: first.providerLabel,
        models: first.models,
        usageCount: first.usageCount,
      })
    }
  }

  return { choices, providerCount }
}

const REMEMBERED_GROUP_KEY = 'agentworks-discuss-group-v2'

export interface RememberedDiscussGroup {
  remember: boolean
  engines: string[]
  modelsByKey: Record<string, string>
}

export function loadRememberedDiscussGroup(): RememberedDiscussGroup {
  try {
    const raw = window.localStorage.getItem(REMEMBERED_GROUP_KEY)
    if (!raw) return { remember: false, engines: [], modelsByKey: {} }
    const parsed = JSON.parse(raw) as { remember?: unknown; engines?: unknown; modelsByKey?: unknown }
    const engines = Array.isArray(parsed.engines) ? parsed.engines.filter((v): v is string => typeof v === 'string' && v.length > 0) : []
    const modelsByKey = parsed.modelsByKey && typeof parsed.modelsByKey === 'object'
      ? parsed.modelsByKey as Record<string, string>
      : {}
    return { remember: Boolean(parsed.remember && engines.length > 0), engines, modelsByKey }
  } catch {
    return { remember: false, engines: [], modelsByKey: {} }
  }
}

export function saveRememberedDiscussGroup(remember: boolean, engines: string[], modelsByKey: Record<string, string> = {}): void {
  try {
    if (!remember || engines.length === 0) {
      window.localStorage.removeItem(REMEMBERED_GROUP_KEY)
      return
    }
    window.localStorage.setItem(REMEMBERED_GROUP_KEY, JSON.stringify({ remember: true, engines, modelsByKey }))
  } catch {
    // Storage unavailable in private/sandboxed views.
  }
}

export interface DiscussTabState {
  items: ChatDiscussion[]
  preferredModels: DiscussPreferredModel[]
  openId: string | null
  setupOpen: boolean
  setupQuestion: string
  setupMode?: DiscussMode
  setupNonce: number
  refusedOpen: boolean
  canStart: boolean
  ownerId?: string
  starting: boolean
  error?: string
}

type DiscussView =
  | { kind: 'refused'; ownerId?: string }
  | { kind: 'setup'; initialQuestion: string; initialMode?: DiscussMode; nonce: number; error?: string; starting: boolean }
  | { kind: 'discussion'; discussion: ChatDiscussion; canStart: boolean }
  | null

const EMPTY_TAB: DiscussTabState = {
  items: [],
  preferredModels: [],
  openId: null,
  setupOpen: false,
  setupQuestion: '',
  setupNonce: 0,
  refusedOpen: false,
  canStart: true,
  starting: false,
}

export const useDiscussStore = create<{ byTab: Record<string, DiscussTabState> }>(() => ({ byTab: {} }))
onChatIdentityInvalidate(() => { useDiscussStore.setState({ byTab: {} }) })

function updateTab(tabId: string, change: (tab: DiscussTabState) => DiscussTabState) {
  useDiscussStore.setState(state => ({ byTab: { ...state.byTab, [tabId]: change(state.byTab[tabId] ?? EMPTY_TAB) } }))
}

export function discussView(tab: DiscussTabState | undefined): DiscussView {
  if (!tab) return null
  if (tab.refusedOpen) return { kind: 'refused', ownerId: tab.ownerId }
  if (tab.setupOpen) {
    return { kind: 'setup', initialQuestion: tab.setupQuestion, initialMode: tab.setupMode, nonce: tab.setupNonce, error: tab.error, starting: tab.starting }
  }
  if (!tab.openId) return null
  const found = tab.items.find(item => item.id === tab.openId)
  return found ? { kind: 'discussion', discussion: found, canStart: tab.canStart } : null
}

export function useDiscussView(tabId: string | null): DiscussView {
  const tab = useDiscussStore(state => (tabId ? state.byTab[tabId] : undefined))
  return useMemo(() => discussView(tab), [tab])
}

function chatTabRecord(tabId: string) {
  return useChatStore.getState().chatTabs[tabId]
}

function conversationKeyForTab(tabId: string): string | undefined {
  const tab = chatTabRecord(tabId)
  if (!tab || tab.metadata?.agentProfileId !== 'work') return undefined
  if (tab.metadata.isScheduledRun || tab.metadata.isBotRun) return undefined
  return tab.metadata.agentProfileConversationKey || undefined
}

export function isTabSharedReadOnly(tabId: string): boolean {
  const tab = chatTabRecord(tabId)
  return Boolean(tab && (tab.metadata?.agentProfileTabCanWrite === false || tab.metadata?.isViewOnly))
}

export function discussUnavailableReason(tabId: string): string | null {
  const key = conversationKeyForTab(tabId)
  return key ? null : 'Open a project chat to start a multi-model discussion.'
}

export function openDiscussSetup(tabId: string, initialQuestion?: string, initialMode?: DiscussMode): void {
  const reason = discussUnavailableReason(tabId)
  if (reason) {
    useChatStore.getState().addToast(reason, 'info')
    return
  }
  if (isTabSharedReadOnly(tabId)) {
    updateTab(tabId, tab => ({ ...tab, refusedOpen: true, setupOpen: false, canStart: false }))
    return
  }
  updateTab(tabId, tab => ({
    ...tab,
    setupOpen: true,
    refusedOpen: false,
    setupQuestion: initialQuestion ?? tab.setupQuestion,
    setupMode: initialMode ?? tab.setupMode,
    setupNonce: Date.now(),
    error: undefined,
  }))
}

export function closeDiscussPanel(tabId: string): void {
  updateTab(tabId, tab => ({ ...tab, setupOpen: false, refusedOpen: false, openId: null, error: undefined }))
}

export function showDiscussSetupFromRun(tabId: string): void {
  openDiscussSetup(tabId)
}

export function selectDiscussion(tabId: string, discussionId: string): void {
  updateTab(tabId, tab => ({ ...tab, openId: discussionId, setupOpen: false, refusedOpen: false }))
}

function upsertDiscussion(tab: DiscussTabState, next: ChatDiscussion, open = false): DiscussTabState {
  const exists = tab.items.some(item => item.id === next.id)
  const items = exists
    ? tab.items.map(item => (item.id === next.id ? next : item))
    : [next, ...tab.items]
  return {
    ...tab,
    items,
    openId: open ? next.id : tab.openId,
    setupOpen: open ? false : tab.setupOpen,
    starting: false,
    error: undefined,
  }
}

function errorMessage(cause: unknown, fallback: string): string {
  const detail = (cause as { response?: { data?: { error?: string | { message?: string } } } })?.response?.data?.error
  const message = typeof detail === 'string' ? detail : detail?.message
  return message || fallback
}

export async function syncDiscussions(tabId: string): Promise<void> {
  const key = conversationKeyForTab(tabId)
  if (!key) return
  const { data } = await api.get<{ items?: ChatDiscussion[]; can_start?: boolean; owner_id?: string; preferred_models?: DiscussPreferredModel[] }>(
    '/api/agent-profiles/work/conversation/discuss',
    { params: { conversation_key: key } },
  )
  const serverItems = data.items ?? []
  const preferredModels = data.preferred_models ?? []
  updateTab(tabId, tab => {
    const canStart = data.can_start ?? !isTabSharedReadOnly(tabId)
    const active = serverItems.find(item => item.status === 'running' || item.status === 'synthesizing')
    const nextOpen = tab.openId && serverItems.some(i => i.id === tab.openId)
      ? tab.openId
      : tab.setupOpen || tab.refusedOpen
        ? tab.openId
        : active?.id ?? null
    return {
      ...tab,
      items: serverItems,
      preferredModels,
      canStart,
      ownerId: data.owner_id,
      openId: nextOpen,
    }
  })
}

export async function pollDiscussion(tabId: string, discussionId: string): Promise<boolean> {
  const key = conversationKeyForTab(tabId)
  if (!key) return false
  const { data } = await api.get<{ discussion?: ChatDiscussion }>(
    `/api/agent-profiles/work/conversation/discuss/${encodeURIComponent(discussionId)}`,
    { params: { conversation_key: key } },
  )
  if (!data.discussion) return false
  updateTab(tabId, tab => upsertDiscussion(tab, data.discussion!, false))
  return data.discussion.status === 'running' || data.discussion.status === 'synthesizing'
}

export async function startDiscussion(
  tabId: string,
  params: { mode: DiscussMode; question: string; models: DiscussModelSpec[] },
): Promise<boolean> {
  const key = conversationKeyForTab(tabId)
  if (!key) return false
  updateTab(tabId, tab => ({ ...tab, starting: true, error: undefined }))
  try {
    const { data } = await api.post<{ discussion: ChatDiscussion }>(
      '/api/agent-profiles/work/conversation/discuss',
      {
        conversation_key: key,
        mode: params.mode,
        question: params.question.trim(),
        models: params.models,
      },
    )
    updateTab(tabId, tab => upsertDiscussion(tab, data.discussion, true))
    return true
  } catch (cause) {
    const msg = errorMessage(cause, 'Could not start the discussion. Check your selected models and try again.')
    updateTab(tabId, tab => ({ ...tab, starting: false, error: msg }))
    return false
  }
}

export async function steerDiscussion(tabId: string, discussionId: string, text: string): Promise<boolean> {
  const trimmed = text.trim()
  if (!trimmed) return false
  try {
    const { data } = await api.post<{ discussion: ChatDiscussion }>(
      `/api/agent-profiles/work/conversation/discuss/${encodeURIComponent(discussionId)}/steer`,
      { text: trimmed },
    )
    updateTab(tabId, tab => upsertDiscussion(tab, data.discussion, false))
    return true
  } catch (cause) {
    useChatStore.getState().addToast(errorMessage(cause, 'Could not add steering note.'), 'error')
    return false
  }
}

export async function stopDiscussion(tabId: string, discussionId: string): Promise<void> {
  try {
    const { data } = await api.post<{ discussion: ChatDiscussion }>(
      `/api/agent-profiles/work/conversation/discuss/${encodeURIComponent(discussionId)}/stop`,
      {},
    )
    updateTab(tabId, tab => upsertDiscussion(tab, data.discussion, false))
  } catch (cause) {
    useChatStore.getState().addToast(errorMessage(cause, 'Could not stop discussion.'), 'error')
  }
}

export async function resumeDiscussion(tabId: string, discussionId: string): Promise<void> {
  try {
    const { data } = await api.post<{ discussion: ChatDiscussion }>(
      `/api/agent-profiles/work/conversation/discuss/${encodeURIComponent(discussionId)}/resume`,
      {},
    )
    updateTab(tabId, tab => upsertDiscussion(tab, data.discussion, false))
  } catch (cause) {
    useChatStore.getState().addToast(errorMessage(cause, 'Could not resume discussion.'), 'error')
  }
}

export async function retryDiscussion(tabId: string, discussionId: string, panelistId?: string): Promise<void> {
  try {
    const { data } = await api.post<{ discussion: ChatDiscussion }>(
      `/api/agent-profiles/work/conversation/discuss/${encodeURIComponent(discussionId)}/retry`,
      panelistId ? { panelist_id: panelistId } : {},
    )
    updateTab(tabId, tab => upsertDiscussion(tab, data.discussion, false))
  } catch (cause) {
    useChatStore.getState().addToast(errorMessage(cause, 'Could not retry failed model.'), 'error')
  }
}

export async function runNextDiscussionRound(tabId: string, discussionId: string, focus?: string): Promise<void> {
  try {
    const { data } = await api.post<{ discussion: ChatDiscussion }>(
      `/api/agent-profiles/work/conversation/discuss/${encodeURIComponent(discussionId)}/next-round`,
      focus?.trim() ? { focus: focus.trim() } : {},
    )
    updateTab(tabId, tab => upsertDiscussion(tab, data.discussion, false))
  } catch (cause) {
    useChatStore.getState().addToast(errorMessage(cause, 'Could not start another round.'), 'error')
  }
}

export async function dismissDiscussion(tabId: string, discussionId: string): Promise<void> {
  updateTab(tabId, tab => ({
    ...tab,
    items: tab.items.filter(item => item.id !== discussionId),
    openId: tab.openId === discussionId ? null : tab.openId,
  }))
  try {
    await api.delete(`/api/agent-profiles/work/conversation/discuss/${encodeURIComponent(discussionId)}`)
  } catch {
    // Already removed locally.
  }
}

export async function openPanelistAsTab(tabId: string, panelist: DiscussPanelist): Promise<boolean> {
  if (!panelist.conversation_key) {
    useChatStore.getState().addToast('This panelist does not have a session yet.', 'info')
    return false
  }
  return forkChatTab(tabId, {
    conversationKey: panelist.conversation_key,
    name: `Discuss (${panelist.label})`,
  })
}

export function formatDiscussionForChat(discussion: ChatDiscussion): string {
  const modeLabel = discussModeMeta(discussion.mode).title
  const models = discussion.panelists.map(p => p.label).join(', ')
  const synth = discussion.synthesis
  const lines: string[] = [
    `Multi-model ${modeLabel.toLowerCase()} (${models}):`,
    `Focus: ${discussion.question}`,
  ]
  if (synth) {
    if (synth.headline) lines.push('', `Verdict: ${synth.headline}`)
    if (synth.recommendation) lines.push(synth.recommendation)
    if (synth.agreed && synth.agreed.length > 0) {
      lines.push('', 'Agreed:')
      for (const item of synth.agreed) lines.push(`- ${item}`)
    }
    if (synth.minority_view) lines.push('', `Minority view to keep in mind: ${synth.minority_view}`)
    if (synth.still_open) lines.push('', `Still open: ${synth.still_open}`)
  }
  lines.push('', 'Please proceed with the recommended plan above.')
  return lines.join('\n')
}
