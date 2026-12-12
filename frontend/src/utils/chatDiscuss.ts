import { useMemo } from 'react'
import { create } from 'zustand'
import api from '../services/api'
import { useChatStore } from '../stores/useChatStore'
import { forkChatTab } from './forkChatTab'
import { onChatIdentityInvalidate } from './chatIdentity'
import type { ReviewModelOption } from './secondOpinionReview'

// Inline multi-LLM discussion (/discuss, #7219).
// Supports three server-orchestrated modes (second_opinion, debate, solve_together)
// across 2-4 connected models running in hidden read-only (PlanMode) copies of this chat.

export type DiscussMode = 'second_opinion' | 'debate' | 'solve_together'
export type DiscussStatus = 'running' | 'paused' | 'synthesizing' | 'done' | 'failed'
export type DiscussPanelistStatus = 'pending' | 'running' | 'done' | 'failed' | 'stopped'

export interface DiscussModelSpec {
  engine: string
  model_id?: string
  connection_id?: string
  label?: string
  provider?: string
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
  mode: DiscussMode
  question: string
  last_answer?: string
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
}

export const DISCUSS_MODES: DiscussModeMeta[] = [
  {
    id: 'second_opinion',
    title: 'Second opinion',
    subtitle: 'Check the last answer independently.',
    startLabel: 'Check the proposed fix',
    hint: 'Reviewers see the last answer and check it separately.',
  },
  {
    id: 'debate',
    title: 'Debate',
    subtitle: 'Compare alternatives and challenge assumptions.',
    startLabel: 'Compare fixes',
    hint: 'Models answer independently, then critique anonymous proposals. Stops early when resolved.',
  },
  {
    id: 'solve_together',
    title: 'Solve together',
    subtitle: 'Split the work and combine findings.',
    startLabel: 'Divide the investigation',
    hint: 'Models investigate distinct tracks in parallel, then share findings to converge.',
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

export function discussModeMeta(mode: DiscussMode): DiscussModeMeta {
  return DISCUSS_MODES.find(m => m.id === mode) ?? DISCUSS_MODES[1]
}

export function estimateDiscussCost(mode: DiscussMode, modelCount: number, maxRounds: number): { min: number; max: number } {
  if (modelCount < 1) return { min: 0, max: 0 }
  const rounds = mode === 'second_opinion' ? 1 : Math.max(1, maxRounds)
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
  connectionId?: string
  label: string
  providerLabel: string
  models: { id: string; name: string }[]
}

/**
 * Turns connected reviewer options into selectable discussion panelists.
 * When only one provider is connected and `includeSecondSameProvider` is true,
 * exposes up to 2 distinct models from that provider so the person can still compare.
 */
export function buildDiscussModelChoices(
  options: ReviewModelOption[],
  includeSecondSameProvider = false,
): { choices: DiscussSelectableModel[]; providerCount: number } {
  const uniqueProviders = new Set(options.map(o => o.provider || o.engine))
  const choices: DiscussSelectableModel[] = options.map(opt => ({
    key: opt.id,
    engine: opt.engine,
    provider: opt.provider,
    modelId: opt.modelId,
    connectionId: opt.connectionId,
    label: opt.label.replace(/\s*\(fresh chat\)$/, ''),
    providerLabel: opt.providerLabel,
    models: opt.models,
  }))

  if (includeSecondSameProvider && uniqueProviders.size === 1 && choices.length === 1) {
    const first = choices[0]
    const alt = first.models.find(m => m.id !== first.modelId)
    if (alt) {
      choices.push({
        key: `${first.key}:alt`,
        engine: first.engine,
        provider: first.provider,
        modelId: alt.id,
        connectionId: first.connectionId,
        label: `${first.providerLabel} · ${alt.name}`,
        providerLabel: first.providerLabel,
        models: first.models,
      })
    }
  }

  return { choices, providerCount: uniqueProviders.size }
}

const REMEMBERED_GROUP_KEY = 'agentworks-discuss-group-v1'

export interface RememberedDiscussGroup {
  remember: boolean
  /** Saved provider/engine keys (or engine:modelId pairs). */
  engines: string[]
}

export function loadRememberedDiscussGroup(): RememberedDiscussGroup {
  try {
    const raw = window.localStorage.getItem(REMEMBERED_GROUP_KEY)
    if (!raw) return { remember: false, engines: [] }
    const parsed = JSON.parse(raw) as { remember?: unknown; engines?: unknown }
    const engines = Array.isArray(parsed.engines) ? parsed.engines.filter((v): v is string => typeof v === 'string' && v.length > 0) : []
    return { remember: Boolean(parsed.remember && engines.length > 0), engines }
  } catch {
    return { remember: false, engines: [] }
  }
}

export function saveRememberedDiscussGroup(remember: boolean, engines: string[]): void {
  try {
    if (!remember || engines.length === 0) {
      window.localStorage.removeItem(REMEMBERED_GROUP_KEY)
      return
    }
    window.localStorage.setItem(REMEMBERED_GROUP_KEY, JSON.stringify({ remember: true, engines }))
  } catch {
    // Storage unavailable in private/sandboxed views.
  }
}

export interface DiscussTabState {
  items: ChatDiscussion[]
  openId: string | null
  setupOpen: boolean
  setupQuestion: string
  setupNonce: number
  refusedOpen: boolean
  canStart: boolean
  ownerId?: string
  starting: boolean
  error?: string
}

type DiscussView =
  | { kind: 'refused'; ownerId?: string }
  | { kind: 'setup'; initialQuestion: string; nonce: number; error?: string; starting: boolean }
  | { kind: 'discussion'; discussion: ChatDiscussion; canStart: boolean }
  | null

const EMPTY_TAB: DiscussTabState = {
  items: [],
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
    return { kind: 'setup', initialQuestion: tab.setupQuestion, nonce: tab.setupNonce, error: tab.error, starting: tab.starting }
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

export function openDiscussSetup(tabId: string, initialQuestion?: string): void {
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
  const { data } = await api.get<{ items?: ChatDiscussion[]; can_start?: boolean; owner_id?: string }>(
    '/api/agent-profiles/work/conversation/discuss',
    { params: { conversation_key: key } },
  )
  const serverItems = data.items ?? []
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
  params: { mode: DiscussMode; question: string; maxRounds: number; models: DiscussModelSpec[] },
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
        max_rounds: params.mode === 'second_opinion' ? 1 : params.maxRounds,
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
    `Multi-model discussion (${modeLabel} · ${models}):`,
    `Question: ${discussion.question}`,
  ]
  if (synth) {
    if (synth.headline) lines.push('', `Decision: ${synth.headline}`)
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
