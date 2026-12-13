import { pluginRemoved } from '../commands/defaultPlugins'
import { useMemo } from 'react'
import { create } from 'zustand'
import api, { agentApi } from '../services/api'
import { useChatStore } from '../stores/useChatStore'
import { forkChatTab } from './forkChatTab'
import { readyCodingProviders } from './providerCatalogFilter'
import type { AgentProfileProviderOption } from './agentProfileCapabilities'
import type { ProviderConnection, ProviderManifestEntry } from '../services/llm-config-api'
import { filterAllowedModels } from './allowedModels'
import { onChatIdentityInvalidate } from './chatIdentity'

// Second-model adversarial review ("Review with…" / /review).
// Runs one fresh, read-only turn on a hidden copy of the chat (review- key) using another connected model
// (or a clean-slate copy of the current model when only one provider is connected). The main chat keeps
// working uninterrupted; the person picks which findings matter and clicks "Send findings to chat".

export type ReviewSeverity = 'must_fix' | 'risk' | 'suggestion'
export type ReviewTarget = 'reply' | 'plan' | 'pr'
/** A pull request a 'pr' review reads (#5449). */
export interface ReviewPR { repository: string; number: number }
/** What a posted review left on GitHub. */
export interface ReviewPosted { url: string; event: string; lineComments: number; inSummary: number; postedAs?: string }
export type ReviewStatus = 'starting' | 'reviewing' | 'done' | 'failed'

export interface ReviewFinding {
  id: string
  severity: ReviewSeverity
  title: string
  where?: string
  detail: string
  suggestedFix?: string
  checked: boolean
}

export interface ReviewPreferredModel {
  engine: string
  provider: string
  model_id: string
  connection_id?: string
  chat_count: number
  last_used_at?: string
}

export interface ReviewModelOption {
  id: string
  engine: string
  provider: string
  modelId: string
  connectionId?: string
  label: string
  /** Provider name without the model ("Claude Code"), for relabelling when another model is picked. */
  providerLabel: string
  /** The provider's models this account allows; the reviewer may pick any of them. */
  models: { id: string; name: string; group?: string }[]
  subtitle: string
  isDifferentProvider: boolean
  recommended: boolean
}

function reviewOptionLabel(providerLabel: string, modelName: string): string {
  return modelName && !providerLabel.toLowerCase().includes(modelName.toLowerCase())
    ? `${providerLabel} · ${modelName}`
    : providerLabel
}

/** The same reviewer on another of its provider's models. */
export function withReviewModel(option: ReviewModelOption, modelId: string): ReviewModelOption {
  const model = option.models.find(entry => entry.id === modelId)
  if (!model || model.id === option.modelId) return option
  const label = reviewOptionLabel(option.providerLabel, model.name)
  return { ...option, modelId: model.id, label: option.isDifferentProvider ? label : `${label} (fresh chat)` }
}

export interface ReviewItem {
  id: string
  target: ReviewTarget
  focus: string
  planText?: string
  pr?: ReviewPR
  posted?: ReviewPosted
  modelLabel: string
  engine: string
  provider: string
  modelId: string
  connectionId?: string
  status: ReviewStatus
  summary: string
  findings: ReviewFinding[]
  structured: boolean
  rawAnswer: string
  error?: string
  at: number
  conversationKey?: string
  sessionId?: string
  name?: string
  prompt?: string
  reviewGuidelinesApplied?: boolean
  reviewGuidelinesSource?: string
  /** Rebuilt from the server after a reload: its label is the raw model until the panel names it. */
  restored?: boolean
}

export interface ReviewPickerRequest {
  target: ReviewTarget
  planText?: string
  pr?: ReviewPR
  initialFocus?: string
  nonce: number
}

export interface ReviewTabState {
  items: ReviewItem[]
  open: string | null
  picker: ReviewPickerRequest | null
}

type ReviewView =
  | { kind: 'picker'; picker: ReviewPickerRequest }
  | { kind: 'item'; item: ReviewItem }
  | null

export const REVIEW_PROMPT_ANCHOR = '[Second-model review]'

export const useSecondOpinionStore = create<{ byTab: Record<string, ReviewTabState>; preferredModels: ReviewPreferredModel[] }>(() => ({ byTab: {}, preferredModels: [] }))
onChatIdentityInvalidate(() => { useSecondOpinionStore.setState({ byTab: {}, preferredModels: [] }) })

const EMPTY: ReviewTabState = { items: [], open: null, picker: null }
const MAX_KEPT = 15

function updateTab(tabId: string, change: (tab: ReviewTabState) => ReviewTabState) {
  useSecondOpinionStore.setState(state => ({ byTab: { ...state.byTab, [tabId]: change(state.byTab[tabId] ?? EMPTY) } }))
}

function updateItem(tabId: string, id: string, change: Partial<ReviewItem>) {
  updateTab(tabId, tab => ({ ...tab, items: tab.items.map(item => item.id === id ? { ...item, ...change } : item) }))
}

export function secondOpinionView(tab: ReviewTabState | undefined): ReviewView {
  if (!tab) return null
  if (tab.picker) return { kind: 'picker', picker: tab.picker }
  if (!tab.open) return null
  const item = tab.items.find(entry => entry.id === tab.open)
  return item ? { kind: 'item', item } : null
}

export function useSecondOpinionView(tabId: string | null): ReviewView {
  const tab = useSecondOpinionStore(state => tabId ? state.byTab[tabId] : undefined)
  return useMemo(() => secondOpinionView(tab), [tab])
}

export function useReviewPreferredModels(): ReviewPreferredModel[] {
  return useSecondOpinionStore(state => state.preferredModels)
}

function recordLocalReviewPreference(pick: Pick<ReviewModelOption, 'engine' | 'provider' | 'modelId' | 'connectionId'>) {
  const provider = (pick.provider || pick.engine || '').trim()
  if (!provider || !pick.modelId) return
  const now = new Date().toISOString()
  useSecondOpinionStore.setState(state => {
    const existing = state.preferredModels.find(entry => (entry.provider || entry.engine) === provider)
    const updated: ReviewPreferredModel = {
      engine: pick.engine || existing?.engine || provider,
      provider,
      model_id: pick.modelId,
      connection_id: pick.connectionId || existing?.connection_id,
      chat_count: (existing?.chat_count ?? 0) + 1,
      last_used_at: now,
    }
    const rest = state.preferredModels.filter(entry => (entry.provider || entry.engine) !== provider)
    return { preferredModels: [updated, ...rest] }
  })
}

function sourceTab(tabId: string) {
  const tab = useChatStore.getState().chatTabs[tabId]
  const usable = tab?.metadata?.agentProfileId === 'work'
    && tab.metadata.agentProfileConversationKey
    && tab.metadata.agentProfileTabCanWrite !== false
    && !tab.metadata.isViewOnly
    && !tab.metadata.isScheduledRun
    && !tab.metadata.isBotRun
  return usable ? tab : undefined
}

export function reviewUnavailableReason(tabId: string): string | null {
  if (pluginRemoved('review', tabId)) return 'This command was removed. Restore it in Plugins → Manage built-ins.'
  return sourceTab(tabId) ? null : 'Open one of your own project chats to ask another model to review it.'
}

export function openReviewPicker(tabId: string, opts?: { target?: ReviewTarget; planText?: string; initialFocus?: string; pr?: ReviewPR }) {
  const reason = reviewUnavailableReason(tabId)
  if (reason) {
    useChatStore.getState().addToast(reason, 'info')
    return
  }
  updateTab(tabId, tab => ({
    ...tab,
    picker: {
      target: opts?.target ?? 'reply',
      planText: opts?.planText,
      pr: opts?.target === 'pr' ? opts.pr : undefined,
      initialFocus: opts?.initialFocus,
      nonce: Date.now(),
    },
  }))
}

export function closeReviewPicker(tabId: string) {
  updateTab(tabId, tab => ({ ...tab, picker: null }))
}

function providerShortLabel(option: AgentProfileProviderOption, manifestEntry?: ProviderManifestEntry): string {
  const raw = (option.label || manifestEntry?.display_name || option.provider || option.id || '').trim()
  return raw || option.id
}

function ownDefaultConnection(accounts: ProviderConnection[] | null, provider: string): string | undefined {
  const usableOwn = accounts
    ?.filter(account => account.provider === provider
      && (account.relation ?? (account.scope === 'global' ? 'server' : 'own')) === 'own'
      && account.usable !== false && account.configured !== false)
    .sort((a, b) => String(b.updated_at || '').localeCompare(String(a.updated_at || '')))
  return usableOwn?.find(account => !account.via_connection)?.id || usableOwn?.[0]?.id
}

function preferredProviderRank(provider: string, currentProvider: string | undefined): number {
  const cur = (currentProvider || '').toLowerCase()
  const p = provider.toLowerCase()
  if (cur.includes('claude')) {
    if (p.includes('codex')) return 0
    if (p.includes('agy') || p.includes('gemini')) return 1
    if (p.includes('cursor')) return 2
    return 3
  }
  if (p.includes('claude')) return 0
  if (p.includes('codex')) return 1
  if (p.includes('agy') || p.includes('gemini')) return 2
  return 3
}

/**
 * Builds the reviewer model list from the profile's options, live provider manifest, usable accounts,
 * and the owner's recent model usage (from backend conversation history + recent reviews, #7464).
 * Different providers are listed first (ranked by recent usage, falling back to preferredProviderRank),
 * each defaulting to the owner's recently used model on that provider; the current provider is kept
 * last as a clean-slate fresh-chat fallback.
 */
export function buildReviewModelOptions(
  profileOptions: AgentProfileProviderOption[],
  accounts: ProviderConnection[] | null,
  currentProvider: string | undefined,
  currentModelId: string | undefined,
  providerManifest: ProviderManifestEntry[],
  preferredModels: ReviewPreferredModel[] = [],
): { options: ReviewModelOption[]; hasDifferentProvider: boolean } {
  const ready = accounts === null ? [] : readyCodingProviders(providerManifest, accounts)
  const readyById = new Map(ready.map(entry => [entry.id, entry]))
  const preferredByProvider = new Map<string, { pref: ReviewPreferredModel; rank: number }>()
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
  const different: ReviewModelOption[] = []
  let sameProviderOption: ReviewModelOption | null = null

  for (const option of profileOptions) {
    const provider = (option.provider || option.id || '').trim()
    if (!provider || seenProviders.has(provider)) continue
    if (accounts !== null && !usableProviders.has(provider)) continue
    seenProviders.add(provider)

    const manifestEntry = readyById.get(provider) ?? providerManifest.find(entry => entry.id === provider)
    const isSame = Boolean(currentProvider && provider === currentProvider)
    const pref = preferredByProvider.get(provider)?.pref ?? preferredByProvider.get(option.id)?.pref
    const usablePrefConnection = pref?.connection_id
      && accounts?.some(a => a.id === pref.connection_id && a.provider === provider && a.usable !== false && a.configured !== false)
      ? pref.connection_id
      : undefined
    const connectionId = usablePrefConnection || ownDefaultConnection(accounts, provider)
    const allowed = accounts?.find(account => account.id === (connectionId || `global:${provider}`))?.allowed_models
    const models = filterAllowedModels(manifestEntry?.models ?? [], allowed)
      .map(model => ({ id: model.model_id, name: model.model_name || model.model_id }))
    const accountListed = provider === 'agy-cli' || provider === 'cursor-cli' || Boolean(manifestEntry?.capabilities?.includes('account_models'))
    // Never leak another provider's or disallowed model id into this provider's row.
    const fitsProvider = (candidate: string | undefined): candidate is string => Boolean(
      candidate && (
        models.some(model => model.id === candidate)
        || (accountListed
          && (!allowed?.length || allowed.includes(candidate))
          && !providerManifest.some(entry => entry.id !== provider && entry.models?.some(m => m.model_id === candidate)))
      ),
    )
    const preferredModelId = fitsProvider(pref?.model_id) ? pref!.model_id : ''
    const fallbackModelId = (fitsProvider(option.model_id) ? option.model_id : '')
      || models[0]?.id
      || option.model_id
      || manifestEntry?.models?.[0]?.model_id
      || ''
    const modelId = isSame
      ? ((fitsProvider(currentModelId) ? currentModelId : '') || preferredModelId || fallbackModelId)
      : (preferredModelId || fallbackModelId)
    const modelName = manifestEntry?.models?.find(m => m.model_id === modelId)?.model_name || modelId
    const baseLabel = providerShortLabel(option, manifestEntry)
    const displayLabel = reviewOptionLabel(baseLabel, modelName)
    if (modelId && !models.some(model => model.id === modelId)) models.unshift({ id: modelId, name: modelName })

    if (isSame) {
      sameProviderOption = {
        id: `${option.id}:fresh`,
        engine: option.id,
        provider,
        modelId,
        connectionId,
        label: `${displayLabel} (fresh chat)`,
        providerLabel: baseLabel,
        models,
        subtitle: 'Same provider, clean slate without earlier momentum',
        isDifferentProvider: false,
        recommended: false,
      }
    } else {
      different.push({
        id: option.id,
        engine: option.id,
        provider,
        modelId,
        connectionId,
        label: displayLabel,
        providerLabel: baseLabel,
        models,
        subtitle: 'Different provider · independent second look',
        isDifferentProvider: true,
        recommended: false,
      })
    }
  }

  different.sort((a, b) => {
    const rankA = preferredByProvider.get(a.provider)?.rank ?? preferredByProvider.get(a.engine)?.rank
    const rankB = preferredByProvider.get(b.provider)?.rank ?? preferredByProvider.get(b.engine)?.rank
    if (rankA !== undefined && rankB !== undefined && rankA !== rankB) return rankA - rankB
    if (rankA !== undefined && rankB === undefined) return -1
    if (rankA === undefined && rankB !== undefined) return 1
    return preferredProviderRank(a.provider, currentProvider) - preferredProviderRank(b.provider, currentProvider)
  })
  if (different.length > 0) different[0] = { ...different[0], recommended: true }

  const combined = sameProviderOption ? [...different, sameProviderOption] : different
  return { options: combined, hasDifferentProvider: different.length > 0 }
}

/**
 * Antigravity and Cursor list their models per account (including non-Gemini models like Claude on Antigravity),
 * so once the live list loads it replaces the static manifest fallback rather than burying new models beneath
 * stale manifest entries; the row's current model stays first when offered (#5573).
 */
export function withListedModels(
  options: ReviewModelOption[],
  listed: Record<string, Array<{ model_id: string; model_name?: string; group?: string }>>,
): ReviewModelOption[] {
  return options.map(option => {
    const models = listed[option.provider]
    if (!models?.length) return option
    const live: { id: string; name: string; group?: string }[] = []
    const seen = new Set<string>()
    for (const model of models) {
      if (!model.model_id || seen.has(model.model_id)) continue
      seen.add(model.model_id)
      live.push({ id: model.model_id, name: model.model_name || model.model_id, ...(model.group ? { group: model.group } : {}) })
    }
    if (!live.length) return option
    const currentIndex = live.findIndex(entry => entry.id === option.modelId)
    let nextModelId = option.modelId
    let nextLabel = option.label
    if (currentIndex > 0) {
      const [current] = live.splice(currentIndex, 1)
      live.unshift(current)
      const label = reviewOptionLabel(option.providerLabel, current.name)
      nextLabel = option.isDifferentProvider ? label : `${label} (fresh chat)`
    } else if (currentIndex === 0) {
      const label = reviewOptionLabel(option.providerLabel, live[0].name)
      nextLabel = option.isDifferentProvider ? label : `${label} (fresh chat)`
    } else if (!option.isDifferentProvider && option.modelId) {
      const fallbackName = option.models.find(entry => entry.id === option.modelId)?.name || option.modelId
      live.unshift({ id: option.modelId, name: fallbackName })
    } else {
      nextModelId = live[0].id
      const label = reviewOptionLabel(option.providerLabel, live[0].name)
      nextLabel = option.isDifferentProvider ? label : `${label} (fresh chat)`
    }
    const changed = nextModelId !== option.modelId
      || nextLabel !== option.label
      || live.length !== option.models.length
      || live.some((entry, idx) =>
        entry.id !== option.models[idx]?.id
        || entry.name !== option.models[idx]?.name
        || entry.group !== option.models[idx]?.group)
    return changed ? { ...option, modelId: nextModelId, label: nextLabel, models: live } : option
  })
}

/**
 * Matches `/review codex check edge cases`, `/review opus check edge cases` (a model of a listed provider) or
 * `/review check edge cases` against available reviewer options.
 */
export function parseReviewSlashArgs(
  rawArgs: string,
  options: ReviewModelOption[],
): { option?: ReviewModelOption; focus: string } {
  const trimmed = rawArgs.trim()
  if (!trimmed) return { option: options[0], focus: '' }
  const space = trimmed.indexOf(' ')
  const first = (space >= 0 ? trimmed.slice(0, space) : trimmed).toLowerCase()
  const rest = space >= 0 ? trimmed.slice(space + 1).trim() : ''

  const matched = options.find(opt => {
    const tokens = [opt.engine, opt.provider, opt.label, opt.modelId].join(' ').toLowerCase()
    return first.length >= 3 && tokens.includes(first)
  })
  if (matched) return { option: matched, focus: rest }
  if (first.length >= 3) {
    for (const opt of options) {
      const model = opt.models.find(entry => `${entry.id} ${entry.name}`.toLowerCase().includes(first))
      if (model) return { option: withReviewModel(opt, model.id), focus: rest }
    }
  }
  return { option: options[0], focus: trimmed }
}

function normalizeSeverity(raw: unknown): ReviewSeverity {
  const value = String(raw ?? '').trim().toLowerCase().replace(/[\s-]+/g, '_')
  if (value === 'must_fix' || value === 'critical' || value === 'high' || value === 'blocker' || value === 'error' || value === 'bug') {
    return 'must_fix'
  }
  if (value === 'risk' || value === 'medium' || value === 'warning' || value === 'warn') {
    return 'risk'
  }
  return 'suggestion'
}

export function severityLabel(severity: ReviewSeverity): string {
  if (severity === 'must_fix') return 'Must fix'
  if (severity === 'risk') return 'Risk'
  return 'Suggestion'
}

/**
 * Parses the fenced ```review-findings JSON block (or fallback JSON object) from a reviewer reply.
 * Returns structured:false when the model responded in plain prose so the UI can render Markdown cleanly.
 */
export function parseReviewFindings(raw: string): { summary: string; findings: ReviewFinding[]; structured: boolean } {
  const text = raw.trim()
  if (!text) return { summary: '', findings: [], structured: false }

  const candidates: string[] = []
  const fenced = text.match(/```(?:review-findings|json)\s*([\s\S]*?)```/i)
  if (fenced?.[1]) candidates.push(fenced[1].trim())
  const firstBrace = text.indexOf('{')
  const lastBrace = text.lastIndexOf('}')
  if (firstBrace >= 0 && lastBrace > firstBrace) candidates.push(text.slice(firstBrace, lastBrace + 1))

  for (const candidate of candidates) {
    try {
      const parsed = JSON.parse(candidate) as { summary?: unknown; findings?: unknown }
      if (!parsed || typeof parsed !== 'object' || !Array.isArray(parsed.findings)) continue
      const summary = typeof parsed.summary === 'string' ? parsed.summary.trim() : ''
      const findings: ReviewFinding[] = []
      parsed.findings.forEach((entry, index) => {
        if (!entry || typeof entry !== 'object') return
        const row = entry as Record<string, unknown>
        const title = String(row.title ?? '').trim()
        const detail = String(row.detail ?? row.description ?? '').trim()
        if (!title && !detail) return
        const severity = normalizeSeverity(row.severity)
        const where = String(row.where ?? row.location ?? '').trim() || undefined
        const suggestedFix = String(row.suggested_fix ?? row.suggestedFix ?? row.fix ?? '').trim() || undefined
        findings.push({
          id: `finding-${index + 1}`,
          severity,
          title: title || detail.slice(0, 90),
          where,
          detail: detail || title,
          suggestedFix,
          checked: severity !== 'suggestion',
        })
      })
      return { summary, findings, structured: true }
    } catch {
      // Try next candidate or fall back to raw prose.
    }
  }
  return { summary: '', findings: [], structured: false }
}

function errorText(cause: unknown, fallback: string): string {
  const detail = (cause as { response?: { data?: { error?: string | { message?: string } } } })?.response?.data?.error
  const message = typeof detail === 'string' ? detail : detail?.message
  return message || fallback
}

export async function startSecondOpinion(
  tabId: string,
  pick: ReviewModelOption,
  opts?: { target?: ReviewTarget; focus?: string; planText?: string; pr?: ReviewPR },
): Promise<void> {
  const sourceKey = sourceTab(tabId)?.metadata?.agentProfileConversationKey
  if (!sourceKey) return
  const target: ReviewTarget = opts?.target ?? 'reply'
  const focus = (opts?.focus ?? '').trim()
  const planText = opts?.planText
  const pr = target === 'pr' ? opts?.pr : undefined
  if (target === 'pr' && !pr) return
  const id = `review-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`
  const item: ReviewItem = {
    id,
    target,
    focus,
    planText,
    pr,
    modelLabel: pick.label,
    engine: pick.engine,
    provider: pick.provider,
    modelId: pick.modelId,
    connectionId: pick.connectionId,
    status: 'starting',
    summary: '',
    findings: [],
    structured: false,
    rawAnswer: '',
    at: Date.now(),
  }
  updateTab(tabId, tab => ({ items: [item, ...tab.items].slice(0, MAX_KEPT), open: id, picker: null }))

  try {
    const { data } = await api.post<{
      conversation_key: string
      session_id: string
      name: string
      prompt?: string
      model_id?: string
      provider?: string
      review_guidelines_applied?: boolean
      review_guidelines_source?: string
    }>('/api/agent-profiles/work/conversation/fork', {
      conversation_key: sourceKey,
      review: {
        engine: pick.engine,
        model_id: pick.modelId || undefined,
        connection_id: pick.connectionId || undefined,
        focus: focus || undefined,
        target,
        plan_text: target === 'plan' ? planText : undefined,
        pr: pr ? { repository: pr.repository, number: pr.number } : undefined,
      },
    })
    if (pr) rememberReviewPR(data.conversation_key, pr)
    recordLocalReviewPreference({
      engine: pick.engine,
      provider: data.provider || pick.provider,
      modelId: data.model_id || pick.modelId,
      connectionId: pick.connectionId,
    })
    updateItem(tabId, id, {
      status: 'reviewing',
      conversationKey: data.conversation_key,
      sessionId: data.session_id,
      name: data.name,
      prompt: data.prompt || REVIEW_PROMPT_ANCHOR,
      ...(data.model_id ? { modelId: data.model_id } : {}),
      ...(data.provider ? { provider: data.provider } : {}),
      ...(data.review_guidelines_applied ? { reviewGuidelinesApplied: true, reviewGuidelinesSource: data.review_guidelines_source } : {}),
    })
  } catch (cause) {
    updateItem(tabId, id, {
      status: 'failed',
      error: errorText(cause, `Could not start review with ${pick.label}. Try another model or retry.`),
    })
  }
}

/** One review copy's state as the server decides it (GET conversation/btw?kind=review), from the copy's messages
 * after its fork marker and whether its turn still runs. The panel used to search the copy's recent events for its
 * prompt and kept waiting when the prompt fell outside them. */
export interface ServerReviewItem {
  conversation_key: string
  session_id?: string
  name?: string
  status: 'answering' | 'done' | 'failed'
  answer?: string
  error?: string
  asked_at?: string
  provider?: string
  model_id?: string
}

/** A review the server still holds that this panel does not (after a reload): rebuilt from the copy's state. */
function serverReviewItem(server: ServerReviewItem): ReviewItem {
  const name = (server.name ?? '').trim()
  const answer = (server.answer ?? '').trim()
  const parsed = server.status === 'done' && answer ? parseReviewFindings(answer) : { summary: '', findings: [], structured: false }
  const asked = Date.parse(server.asked_at ?? '')
  return {
    id: server.conversation_key,
    target: name.endsWith(': plan') ? 'plan' : /: PR #\d+/.test(name) ? 'pr' : 'reply',
    pr: recalledReviewPR(server.conversation_key),
    focus: '',
    modelLabel: server.model_id || name.match(/^Review \((.+?)\)/)?.[1] || 'another model',
    engine: '',
    provider: server.provider ?? '',
    modelId: server.model_id ?? '',
    restored: true,
    status: server.status === 'answering' ? 'reviewing' : server.status === 'done' && answer ? 'done' : 'failed',
    summary: parsed.summary,
    findings: parsed.findings,
    structured: parsed.structured,
    rawAnswer: answer,
    error: server.status === 'done' && answer ? undefined : server.error || (server.status === 'answering' ? undefined : 'The review ended without an answer.'),
    at: Number.isFinite(asked) ? asked : Date.now(),
    conversationKey: server.conversation_key,
    sessionId: server.session_id,
    name: name || undefined,
  }
}

/** Adds the server's reviews this panel lost (a reload) and opens the newest when nothing is open. */
export function mergeServerReviews(tab: ReviewTabState, server: ServerReviewItem[]): ReviewTabState {
  const known = new Set(tab.items.map(item => item.conversationKey).filter(Boolean))
  const added = server.filter(entry => !known.has(entry.conversation_key)).map(serverReviewItem)
  if (added.length === 0) return tab
  const items = [...added, ...tab.items].sort((a, b) => b.at - a.at).slice(0, MAX_KEPT)
  return { ...tab, items, open: tab.open ?? (tab.picker ? null : items[0]?.id ?? null) }
}

/** Rebuilds this chat's reviews and preferred models from the server (the panel keeps them only in memory). */
export async function syncSecondOpinions(tabId: string): Promise<void> {
  const sourceKey = sourceTab(tabId)?.metadata?.agentProfileConversationKey
  if (!sourceKey) return
  const { data } = await api.get<{ items?: ServerReviewItem[]; preferred_models?: ReviewPreferredModel[] }>('/api/agent-profiles/work/conversation/btw', { params: { conversation_key: sourceKey, kind: 'review' } })
  if (Array.isArray(data.preferred_models)) {
    useSecondOpinionStore.setState({ preferredModels: data.preferred_models })
  }
  updateTab(tabId, tab => mergeServerReviews(tab, data.items ?? []))
}

export async function pollSecondOpinion(tabId: string, item: ReviewItem): Promise<boolean> {
  if (!item.conversationKey || item.status !== 'reviewing') return false
  const sourceKey = sourceTab(tabId)?.metadata?.agentProfileConversationKey
  if (!sourceKey) return false
  const { data } = await api.get<{ items?: ServerReviewItem[] }>('/api/agent-profiles/work/conversation/btw', { params: { conversation_key: sourceKey, kind: 'review' } })
  const server = (data.items ?? []).find(entry => entry.conversation_key === item.conversationKey)
  if (!server) {
    // A copy just made may not be listed yet; one that stays missing was removed.
    if (Date.now() - item.at < 120_000) return true
    updateItem(tabId, item.id, { status: 'failed', error: 'The review copy is gone. Run the review again.' })
    return false
  }
  const answer = (server.answer ?? '').trim()
  if (server.status === 'done' && answer) {
    const parsed = parseReviewFindings(answer)
    updateItem(tabId, item.id, { status: 'done', rawAnswer: answer, summary: parsed.summary, findings: parsed.findings, structured: parsed.structured })
    return false
  }
  if (server.status === 'failed' || server.status === 'done') {
    updateItem(tabId, item.id, { status: 'failed', error: server.error || 'The review ended without an answer.' })
    return false
  }
  if (answer && answer !== item.rawAnswer) updateItem(tabId, item.id, { rawAnswer: answer })
  return true
}

/** Names a review rebuilt after a reload the way the picker does ("Codex · GPT-6 Astra"). */
export function nameRestoredReview(tabId: string, item: ReviewItem, options: ReviewModelOption[]) {
  if (!item.restored || !item.provider) return
  const option = options.find(entry => entry.provider === item.provider)
  if (!option) return
  const model = option.models.find(entry => entry.id === item.modelId)?.name || item.modelId
  updateItem(tabId, item.id, { modelLabel: model ? `${option.providerLabel} · ${model}` : option.providerLabel, engine: option.engine, restored: false })
}

export function toggleReviewFinding(tabId: string, reviewId: string, findingId: string) {
  updateTab(tabId, tab => ({
    ...tab,
    items: tab.items.map(item => item.id !== reviewId ? item : {
      ...item,
      findings: item.findings.map(f => f.id === findingId ? { ...f, checked: !f.checked } : f),
    }),
  }))
}

export function selectReviewFindings(tabId: string, reviewId: string, mode: 'all' | 'issues' | 'none') {
  updateTab(tabId, tab => ({
    ...tab,
    items: tab.items.map(item => item.id !== reviewId ? item : {
      ...item,
      findings: item.findings.map(f => ({
        ...f,
        checked: mode === 'all' ? true : mode === 'issues' ? f.severity !== 'suggestion' : false,
      })),
    }),
  }))
}

async function removeReviewCopy(conversationKey: string, sessionId?: string) {
  if (sessionId) await agentApi.stopSession(sessionId).catch(() => undefined)
  for (let attempt = 0; attempt < 6; attempt += 1) {
    try {
      const preview = await agentApi.previewAgentRemoval('work', conversationKey)
      await agentApi.closeAgentProfileSideChat('work', conversationKey, preview.confirmation, {})
      return
    } catch {
      await new Promise(resolve => setTimeout(resolve, 1000))
    }
  }
}

export function dismissSecondOpinion(tabId: string, id: string) {
  const item = useSecondOpinionStore.getState().byTab[tabId]?.items.find(entry => entry.id === id)
  updateTab(tabId, tab => ({ ...tab, open: tab.open === id ? null : tab.open }))
  if (!item?.conversationKey) return
  const { conversationKey, sessionId } = item
  updateItem(tabId, id, {
    conversationKey: undefined,
    sessionId: undefined,
    ...(item.status === 'reviewing' ? { status: 'failed', error: 'Cancelled before the review finished.' } : {}),
  })
  void removeReviewCopy(conversationKey, item.status === 'reviewing' ? sessionId : undefined)
}

export async function keepSecondOpinionAsTab(tabId: string, id: string): Promise<void> {
  const item = useSecondOpinionStore.getState().byTab[tabId]?.items.find(entry => entry.id === id)
  if (!item?.conversationKey || item.status !== 'done') return
  const kept = await forkChatTab(tabId, {
    conversationKey: item.conversationKey,
    name: item.name || `Review (${item.modelLabel})`,
  })
  if (kept) dismissSecondOpinion(tabId, id)
}

/** Formats selected findings (or the raw prose review) into one clear follow-up message for the main chat. */
export function formatReviewFindingsForChat(
  item: Pick<ReviewItem, 'modelLabel' | 'target' | 'findings' | 'structured' | 'rawAnswer'> & { pr?: ReviewPR },
): string {
  const chosen = item.findings.filter(f => f.checked)
  if (item.structured && chosen.length > 0) {
    const scope = item.target === 'plan' ? 'for the proposed plan' : item.pr ? `on pull request #${item.pr.number} in ${item.pr.repository}` : ''
    const header = `Please address ${chosen.length === 1 ? 'this finding' : `these ${chosen.length} findings`} from ${item.modelLabel}${scope ? ` ${scope}` : ''}:`
    const lines = chosen.map((f, index) => {
      const where = f.where ? ` (${f.where})` : ''
      const fix = f.suggestedFix ? ` — ${f.suggestedFix}` : f.detail && f.detail !== f.title ? ` — ${f.detail}` : ''
      return `${index + 1}. [${severityLabel(f.severity)}] ${f.title}${where}${fix}`
    })
    return `${header}\n${lines.join('\n')}`
  }
  const quote = item.rawAnswer.trim().split('\n').map(line => `> ${line}`).join('\n')
  return `Second-model review from ${item.modelLabel}:\n${quote}\n\nPlease address any valid points above.`
}

// A PR review's pull request outlives a reload in this browser session, so a
// review rebuilt from the server can still be posted.
const REVIEW_PR_KEY = 'agentworks:review-pr:'
function rememberReviewPR(conversationKey: string, pr: ReviewPR) {
  try { window.sessionStorage.setItem(REVIEW_PR_KEY + conversationKey, JSON.stringify(pr)) } catch { /* storage full or blocked */ }
}
function recalledReviewPR(conversationKey: string): ReviewPR | undefined {
  try {
    const raw = window.sessionStorage.getItem(REVIEW_PR_KEY + conversationKey)
    const pr = raw ? JSON.parse(raw) as ReviewPR : undefined
    return pr && typeof pr.repository === 'string' && Number.isInteger(pr.number) ? pr : undefined
  } catch { return undefined }
}

/** `src/a.go:12` (also `src/a.go:12-14`, backticks, a leading ./) → a file and the line a comment goes on. */
export function parseFindingLocation(where: string | undefined): { path: string; line: number } | null {
  const text = (where ?? '').trim().replace(/^`|`$/g, '').replace(/^\.\//, '')
  const match = text.match(/^([^\s:`]+\.[^\s:`/]+|[^\s:`]+\/[^\s:`]+):(\d+)(?:[-–]\d+)?$/)
  if (!match) return null
  const line = Number(match[2])
  return line > 0 ? { path: match[1], line } : null
}

export type PRReviewEvent = 'COMMENT' | 'REQUEST_CHANGES'

export interface PRReviewPost {
  repository: string
  number: number
  event: PRReviewEvent
  body: string
  comments: { path: string; line: number; body: string }[]
}

export function defaultPRReviewSummary(item: Pick<ReviewItem, 'modelLabel' | 'summary'>): string {
  const lead = `Second-model review by ${item.modelLabel}, run from AgentWorks.`
  return item.summary ? `${lead}\n\n${item.summary}` : lead
}

function findingCommentBody(finding: ReviewFinding): string {
  const parts = [`**[${severityLabel(finding.severity)}] ${finding.title}**`]
  if (finding.detail && finding.detail !== finding.title) parts.push(finding.detail)
  if (finding.suggestedFix) parts.push(`Suggested fix: ${finding.suggestedFix}`)
  return parts.join('\n\n')
}

/** The review to post: chosen findings with a file:line become line comments (the server moves any not on a
 * diff line into the summary); the rest go in the summary. An unstructured answer is posted as the summary. */
export function buildPRReviewPost(
  item: Pick<ReviewItem, 'pr' | 'findings' | 'structured' | 'rawAnswer'>,
  summary: string,
  event: PRReviewEvent,
): PRReviewPost | null {
  if (!item.pr) return null
  const chosen = item.structured ? item.findings.filter(f => f.checked) : []
  const comments = chosen.map(finding => {
    const location = parseFindingLocation(finding.where)
    const body = location ? findingCommentBody(finding) : `${findingCommentBody(finding)}${finding.where ? `\n\n(${finding.where})` : ''}`
    return { path: location?.path ?? '', line: location?.line ?? 0, body }
  })
  let body = summary.trim()
  if (!item.structured && item.rawAnswer.trim()) body = `${body}\n\n${item.rawAnswer.trim()}`.trim()
  return { repository: item.pr.repository, number: item.pr.number, event: event === 'REQUEST_CHANGES' ? 'REQUEST_CHANGES' : 'COMMENT', body, comments }
}

export function markReviewPosted(tabId: string, id: string, posted: ReviewPosted) {
  updateItem(tabId, id, { posted })
}

/** The chat's own session for a tab (the server checks the PR belongs to this chat's repositories). */
export function reviewSessionId(tabId: string): string | undefined {
  return useChatStore.getState().chatTabs[tabId]?.sessionId || undefined
}

/** The open tab showing a chat session, else the active tab. */
export function tabForSession(sessionId: string | undefined): string | null {
  const state = useChatStore.getState()
  const match = sessionId ? Object.entries(state.chatTabs).find(([, tab]) => tab?.sessionId === sessionId)?.[0] : undefined
  return match ?? state.activeTabId ?? null
}
