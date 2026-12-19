import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Bot, Globe, Lock, MessageSquare, Pin, PinOff, RefreshCw, Search, Users } from 'lucide-react'
import { orgAgentsApi, type OrgBotFunctionSummary, type OrgSharedBot, type OrgSharedBotsResponse } from '../../../api/orgAgents'
import { CHAT_INSERT_QUOTE_EVENT, withInsert, type InsertQuoteDetail } from '../../../components/chat/ReplyQuote'
import { useAuthStore } from '../../../stores/useAuthStore'
import { useChatStore } from '../../../stores/useChatStore'
import { useConnectedWorkStore } from '../../../stores/useConnectedWorkStore'
import { useProductSurfaceStore } from '../../../stores/useProductSurfaceStore'
import { CHAT_FOCUS_COMPOSER_EVENT } from '../../../utils/workspacePaneChat'
import {
  launchDirectAskAgent,
  ORG_SHARED_PIN_PROJECT,
  resolveSharedPinScope,
  useSharedAgentPins,
  useSharedAgentPinsStore,
  type PinnedAskAgent,
} from '../sharedAgentPins'
import { teamChanged } from '../teamApi'
import { useCompanyPageStore } from './companyPageStore'
import { errorText } from './signInApps'

type BotFilter = 'all' | 'free' | 'fixed' | 'mine' | 'ask' | 'maintain'

export interface OrgAgentDirectAskDetail {
  id: string
  name: string
  ownerName: string
  purpose?: string
  address: string
  target: { project: string; connection?: string }
  online: boolean
  questions: string[]
  questionsOnly: boolean
  functions: OrgBotFunctionSummary[]
  source: 'org'
  initialQuestion?: string
}

export interface OrganizationAgentsPanelProps {
  unifiedShare?: boolean
  initialData?: OrgSharedBotsResponse | null
  onUnifiedShareChange?: (on: boolean) => void
  onLoaded?: (resp: OrgSharedBotsResponse) => void
  onOpenAsk?: (detail: OrgAgentDirectAskDetail) => boolean | void
}

function draftAskInActiveChat(bot: OrgSharedBot, question?: string): boolean {
  const store = useChatStore.getState()
  const tabId = store.activeTabId
  if (!tabId) return false
  const text = question?.trim()
    ? `Ask #${bot.name}: ${question.trim()}`
    : `#${bot.name} `
  const detail: InsertQuoteDetail = { tabId, text, plain: true }
  window.dispatchEvent(new CustomEvent<InsertQuoteDetail>(CHAT_INSERT_QUOTE_EVENT, { detail }))
  if (!detail.handled) {
    store.setTabConfig(tabId, {
      inputText: withInsert(store.getTabConfig(tabId)?.inputText || '', detail),
    })
    window.setTimeout(() => window.dispatchEvent(new CustomEvent(CHAT_FOCUS_COMPOSER_EVENT)), 30)
  }
  return true
}

/** Whether this agent is shared through the Organization. Only its manager gets the list of who it is shared with. */
function sharedHere(bot: OrgSharedBot): boolean {
  return bot.audience !== 'scoped' || !bot.can_manage || !!bot.org_ask_teams?.length || !!bot.org_ask_people?.length
}

function audienceBadgeLabel(bot: OrgSharedBot): string {
  if (!sharedHere(bot)) return 'Not shared with the organization'
  if (bot.audience !== 'scoped') return 'Everyone in Organization'
  const names = [
    ...(bot.org_ask_teams || []).map(t => t.name),
    ...(bot.org_ask_people || []).map(p => p.name),
  ].filter(Boolean)
  if (names.length === 0) return 'Shared with your Team or you'
  if (names.length === 1) return names[0]
  return `${names[0]} +${names.length - 1}`
}

/**
 * Organization › Agents (#8903, replacing Organization › Bots #8828 under unified_share): directory
 * of verified Online 24/7 agents admitted for the viewer via Everyone in Organization or chosen
 * Organization Teams & People. Never opens the maker's chat or exposes project files.
 */
export function OrganizationAgentsPanel({
  unifiedShare: initialUnifiedShare,
  initialData,
  onUnifiedShareChange,
  onLoaded,
  onOpenAsk,
}: OrganizationAgentsPanelProps = {}) {
  const closeOrg = useCompanyPageStore(state => state.setOpen)
  const authUserId = useAuthStore(state => state?.user?.id) || ''
  const connections = useConnectedWorkStore(state => state?.connections)
  const selectedProjectId = useProductSurfaceStore(state => state?.selectedWorkProjectId) || ''
  const [bots, setBots] = useState<OrgSharedBot[]>(() => initialData?.bots ?? [])
  const [serverConnectionId, setServerConnectionId] = useState<string | undefined>(() => initialData?.connection_id)
  const [unifiedShare, setUnifiedShare] = useState(() =>
    typeof initialData?.unified_share === 'boolean' ? initialData.unified_share : Boolean(initialUnifiedShare),
  )
  const [loading, setLoading] = useState(() => !initialData)
  const [loadError, setLoadError] = useState('')
  const [actionError, setActionError] = useState('')
  const [notice, setNotice] = useState('')
  const [query, setQuery] = useState('')
  const [filter, setFilter] = useState<BotFilter>('all')
  const [busyId, setBusyId] = useState<string | null>(null)
  // Online Agents v1 (#9057), decided by the server: pins save on the server; filters All, Can ask, I maintain.
  const [onlineV1, setOnlineV1] = useState(() => initialData?.online_agents_v1 === true)
  const unifiedShareRef = useRef(unifiedShare)
  unifiedShareRef.current = unifiedShare
  const onUnifiedShareChangeRef = useRef(onUnifiedShareChange)
  onUnifiedShareChangeRef.current = onUnifiedShareChange
  const onLoadedRef = useRef(onLoaded)
  onLoadedRef.current = onLoaded
  const initialDataRef = useRef(initialData)
  initialDataRef.current = initialData
  const hydratedInitialRef = useRef(false)

  const pinScope = useMemo(() => {
    const conn = serverConnectionId
      ? (Array.isArray(connections) ? connections.find(c => c.id === serverConnectionId) : undefined)
      : undefined
    const viewer = conn?.user?.id || authUserId
    const server = serverConnectionId || 'local'
    return resolveSharedPinScope({ viewer, server, project: ORG_SHARED_PIN_PROJECT })
  }, [authUserId, connections, serverConnectionId])

  const { isPinned, togglePin } = useSharedAgentPins(pinScope)

  const toPinnedOrgAgent = useCallback(
    (bot: OrgSharedBot): PinnedAskAgent => ({
      id: bot.id,
      address: bot.address,
      name: bot.name,
      ownerId: bot.maker_id,
      ownerName: bot.maker_name,
      purpose: bot.purpose || undefined,
      examples: bot.examples,
      questionsOnly: bot.questions_only,
      functions: bot.functions,
      online: bot.online,
      projectId: bot.project_id,
      projectName: bot.project_name,
      connection: bot.connection_id,
      source: 'org',
    }),
    [],
  )

  useEffect(() => {
    if (typeof initialUnifiedShare === 'boolean') setUnifiedShare(initialUnifiedShare)
  }, [initialUnifiedShare])

  const applyResponse = useCallback(
    (resp: OrgSharedBotsResponse) => {
      setBots(resp.bots)
      setOnlineV1(resp.online_agents_v1 === true)
      setServerConnectionId(resp.connection_id)
      const flagOn = resp.unified_share === true
      setUnifiedShare(flagOn)
      onUnifiedShareChangeRef.current?.(flagOn)
      onLoadedRef.current?.(resp)
      const currentConnections = useConnectedWorkStore.getState?.()?.connections
      const conn = resp.connection_id
        ? (Array.isArray(currentConnections) ? currentConnections.find(c => c.id === resp.connection_id) : undefined)
        : undefined
      const liveScope = resolveSharedPinScope({
        viewer: conn?.user?.id || authUserId,
        server: resp.connection_id || 'local',
        project: ORG_SHARED_PIN_PROJECT,
      })
      const liveIds = new Set<string>()
      const updates = new Map<string, Partial<PinnedAskAgent>>()
      for (const bot of resp.bots) {
        liveIds.add(bot.id)
        if (bot.address) liveIds.add(bot.address)
        const mapped = toPinnedOrgAgent(bot)
        updates.set(bot.id, mapped)
        if (bot.address) updates.set(bot.address, mapped)
      }
      useSharedAgentPinsStore.getState().reconcile(liveScope, liveIds, { source: 'org', updates })
    },
    [authUserId, toPinnedOrgAgent],
  )

  // Keep load's deps independent of unifiedShare/connections/callbacks so flipping unified_share
  // from the first response never triggers a second /api/org-agents fetch (#9088).
  const load = useCallback(async () => {
    setLoading(true)
    setLoadError('')
    try {
      const resp = await orgAgentsApi.list()
      applyResponse(resp)
    } catch (cause) {
      setLoadError(errorText(cause, unifiedShareRef.current ? 'Could not load organization agents.' : 'Could not load organization bots.'))
    } finally {
      setLoading(false)
    }
  }, [applyResponse])

  useEffect(() => {
    if (hydratedInitialRef.current) return
    hydratedInitialRef.current = true
    if (initialDataRef.current) {
      applyResponse(initialDataRef.current)
      setLoading(false)
      return
    }
    void load()
  }, [applyResponse, load])

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase()
    return bots.filter(bot => {
      if (filter === 'fixed' && !bot.questions_only) return false
      if (filter === 'free' && bot.questions_only) return false
      if (filter === 'mine' && !bot.mine) return false
      if (filter === 'ask' && bot.can_maintain) return false
      if (filter === 'maintain' && !bot.can_maintain) return false
      if (!q) return true
      const hay = [
        bot.name,
        bot.maker_name,
        bot.project_name,
        bot.purpose,
        ...(bot.org_ask_teams || []).map(t => t.name),
        ...(bot.org_ask_people || []).map(p => p.name),
        ...bot.examples,
        ...bot.functions.map(fn => `${fn.name} ${fn.description || ''}`),
      ]
        .join(' ')
        .toLowerCase()
      return hay.includes(q)
    })
  }, [bots, query, filter])

  const noun = unifiedShare ? 'agent' : 'bot'
  const plural = unifiedShare ? 'agents' : 'bots'

  const handleAsk = (bot: OrgSharedBot, question?: string) => {
    setActionError('')
    if (unifiedShare) {
      const detail: OrgAgentDirectAskDetail = {
        id: bot.id,
        name: bot.name,
        ownerName: bot.maker_name,
        purpose: bot.purpose || undefined,
        address: bot.address,
        target: { project: bot.project_id, ...(bot.connection_id ? { connection: bot.connection_id } : {}) },
        online: bot.online,
        questions: bot.examples,
        questionsOnly: bot.questions_only,
        functions: bot.functions,
        source: 'org',
        initialQuestion: question,
      }
      if (onOpenAsk) {
        if (onOpenAsk(detail) !== false) {
          closeOrg(false)
          return
        }
      } else {
        launchDirectAskAgent(
          selectedProjectId || bot.project_id,
          { project: bot.project_id, ...(bot.connection_id ? { connection: bot.connection_id } : {}) },
          {
            ...toPinnedOrgAgent(bot),
            initialQuestion: question,
          },
        )
        closeOrg(false)
        return
      }
    }
    if (draftAskInActiveChat(bot, question)) {
      closeOrg(false)
      return
    }
    setNotice(`Open any chat and mention #${bot.name}${question ? ` (${question})` : ''} to ask this ${noun}.`)
  }

  const handleTurnOff = async (bot: OrgSharedBot) => {
    if (busyId) return
    setBusyId(bot.id)
    setActionError('')
    setNotice('')
    try {
      await orgAgentsApi.turnOff(bot.project_id, bot.id, bot.connection_id)
      setBots(prev => prev.filter(item => item.id !== bot.id))
      teamChanged()
      setNotice(`Turned off organization sharing for ${bot.name}. Access was revoked immediately.`)
    } catch (cause) {
      setActionError(errorText(cause, `Could not turn off ${bot.name}.`))
    } finally {
      setBusyId(null)
    }
  }

  const hasFilters = Boolean(query.trim()) || filter !== 'all'

  return (
    <div className="flex min-h-0 flex-1 flex-col overflow-y-auto px-4 py-4">
      <div className="mx-auto flex w-full max-w-5xl flex-col gap-4">
        <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-border bg-muted/40 px-3 py-2.5 text-xs text-muted-foreground">
          <span>
            <strong className="font-semibold text-foreground">Organization {plural}</strong> run{' '}
            <strong className="font-semibold text-foreground">Online 24/7</strong> and answer questions from{' '}
            {unifiedShare ? 'chosen Organization Teams, people, or everyone here' : 'anyone here'} (or their agent).
            Chats and project files stay private.
          </span>
          <button
            type="button"
            onClick={() => void load()}
            disabled={loading}
            className="inline-flex items-center gap-1 rounded-md border border-border bg-background px-2 py-1 text-[11px] font-medium text-foreground hover:bg-muted disabled:opacity-50"
          >
            <RefreshCw aria-hidden="true" className={`h-3 w-3 ${loading ? 'animate-spin' : ''}`} />
            Refresh
          </button>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <div className="relative min-w-[220px] flex-1">
            <Search aria-hidden="true" className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" />
            <input
              type="search"
              aria-label={`Search organization ${plural}`}
              value={query}
              onChange={e => setQuery(e.target.value)}
              placeholder={`Search ${plural} by name, purpose, question, or function…`}
              className="h-8 w-full rounded-md border border-border bg-background pl-8 pr-3 text-xs text-foreground placeholder:text-muted-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
            />
          </div>
          <div role="group" aria-label={`Filter organization ${plural}`} className="flex flex-wrap gap-1">
            {(
              (onlineV1
                ? [
                    ['all', 'All'],
                    ['ask', 'Can ask'],
                    ['maintain', 'I maintain'],
                  ]
                : [
                    ['all', 'All'],
                    ['free', 'Free-form'],
                    ['fixed', 'Fixed questions'],
                    ['mine', 'Mine'],
                  ]) as ReadonlyArray<readonly [BotFilter, string]>
            ).map(([id, label]) => (
              <button
                key={id}
                type="button"
                aria-pressed={filter === id}
                onClick={() => setFilter(id)}
                className={`rounded-full border px-2.5 py-1 text-[11.5px] font-medium transition-colors ${
                  filter === id
                    ? 'border-primary bg-primary/10 text-primary'
                    : 'border-border bg-background text-muted-foreground hover:bg-muted hover:text-foreground'
                }`}
              >
                {label}
              </button>
            ))}
          </div>
        </div>

        {notice && (
          <div role="status" className="rounded-lg border border-border bg-muted/50 px-3 py-2 text-xs text-foreground">
            {notice}
          </div>
        )}

        {actionError && (
          <div role="alert" className="rounded-lg border border-destructive/40 bg-destructive/10 px-3 py-2 text-xs text-destructive">
            {actionError}
          </div>
        )}

        {loadError ? (
          <div role="alert" className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-destructive/40 bg-destructive/10 px-3 py-3 text-xs text-destructive">
            <span>{loadError}</span>
            <button
              type="button"
              onClick={() => void load()}
              className="rounded-md border border-destructive/40 bg-background px-2.5 py-1 font-medium text-foreground hover:bg-muted"
            >
              Retry
            </button>
          </div>
        ) : loading ? (
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3">
            {[0, 1, 2].map(item => (
              <div key={item} className="flex flex-col gap-3 rounded-xl border border-border bg-card p-3.5">
                <div className="flex items-center gap-2.5">
                  <div className="h-8 w-8 animate-pulse rounded-lg bg-muted" />
                  <div className="flex-1 space-y-1.5">
                    <div className="h-3.5 w-2/3 animate-pulse rounded bg-muted" />
                    <div className="h-2.5 w-1/2 animate-pulse rounded bg-muted" />
                  </div>
                </div>
                <div className="h-3 w-full animate-pulse rounded bg-muted" />
                <div className="h-3 w-4/5 animate-pulse rounded bg-muted" />
              </div>
            ))}
          </div>
        ) : filtered.length === 0 ? (
          <div className="flex flex-col items-center gap-2 rounded-xl border border-dashed border-border px-5 py-10 text-center">
            <Bot aria-hidden="true" className="h-6 w-6 text-muted-foreground" />
            <h2 className="text-sm font-semibold text-foreground">
              {hasFilters ? `No matching ${plural}` : `No organization ${plural} yet`}
            </h2>
            <p className="max-w-md text-xs text-muted-foreground">
              {hasFilters
                ? `Try a different search or clear your filter to see all online ${plural} shared with you.`
                : unifiedShare
                  ? 'Open any Online 24/7 agent and choose an Organization audience under Share › People to make it available here.'
                  : 'Open any Online 24/7 agent and turn on Share › Organization to make it available here for everyone in the organization.'}
            </p>
            {hasFilters && (
              <button
                type="button"
                onClick={() => {
                  setQuery('')
                  setFilter('all')
                }}
                className="mt-1 rounded-md border border-border bg-background px-3 py-1.5 text-xs font-medium text-foreground hover:bg-muted"
              >
                Clear filters
              </button>
            )}
          </div>
        ) : (
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3">
            {filtered.map(bot => {
              const initials = bot.name.trim().slice(0, 2).toUpperCase() || 'AG'
              const isScoped = bot.audience === 'scoped'
              return (
                <article
                  key={bot.address || bot.id}
                  className="flex flex-col gap-2.5 rounded-xl border border-border bg-card p-3.5 transition-colors hover:border-primary/40"
                >
                  <div className="flex items-start gap-2.5">
                    <div
                      aria-hidden="true"
                      className="grid h-8 w-8 shrink-0 place-items-center rounded-lg bg-primary/10 text-xs font-bold text-primary"
                    >
                      {initials}
                    </div>
                    <div className="min-w-0 flex-1">
                      <h3 className="truncate text-sm font-semibold text-foreground">{bot.name}</h3>
                      <p className="truncate text-[11.5px] text-muted-foreground">
                        {bot.mine ? 'You' : bot.maker_name} · {bot.project_name}
                      </p>
                    </div>
                  </div>

                  <div className="flex flex-wrap gap-1.5">
                    <span className="inline-flex items-center gap-1 rounded-full bg-success/10 px-2 py-0.5 text-[10.5px] font-semibold text-success">
                      <span aria-hidden="true" className="h-1.5 w-1.5 rounded-full bg-current" />
                      Online 24/7
                    </span>
                    {unifiedShare && (
                      <span className="inline-flex items-center gap-1 rounded-full bg-primary/10 px-2 py-0.5 text-[10.5px] font-medium text-primary">
                        {isScoped ? <Users aria-hidden="true" className="h-2.5 w-2.5" /> : <Globe aria-hidden="true" className="h-2.5 w-2.5" />}
                        {audienceBadgeLabel(bot)}
                      </span>
                    )}
                    {bot.questions_only && (
                      <span className="inline-flex items-center gap-1 rounded-full bg-warning/10 px-2 py-0.5 text-[10.5px] font-semibold text-warning">
                        <Lock aria-hidden="true" className="h-2.5 w-2.5" />
                        Fixed questions only
                      </span>
                    )}
                    {bot.functions.map(fn => (
                      <span
                        key={fn.name}
                        className="rounded-full bg-muted px-2 py-0.5 font-mono text-[10.5px] text-muted-foreground"
                        title={fn.description || fn.name}
                      >
                        {fn.name}()
                      </span>
                    ))}
                  </div>

                  {bot.purpose && <p className="text-xs leading-relaxed text-foreground [overflow-wrap:anywhere]">{bot.purpose}</p>}

                  {bot.examples.length > 0 && (
                    <div role="group" aria-label="Questions you can ask" className="flex flex-wrap gap-1.5">
                      {bot.examples.map(q => (
                        <button
                          key={q}
                          type="button"
                          onClick={() => handleAsk(bot, q)}
                          title={q}
                          className="max-w-full truncate rounded-full border border-border bg-muted/40 px-2.5 py-0.5 text-left text-[11px] text-foreground transition-colors hover:border-primary hover:bg-primary/10 hover:text-primary"
                        >
                          {q}
                        </button>
                      ))}
                    </div>
                  )}

                  <div className="mt-auto flex items-center justify-between gap-2 border-t border-border pt-2.5">
                    <div className="flex items-center gap-1.5">
                      <button
                        type="button"
                        onClick={() => handleAsk(bot)}
                        className="inline-flex items-center gap-1.5 rounded-md bg-primary px-3 py-1.5 text-xs font-semibold text-primary-foreground hover:brightness-105"
                      >
                        <MessageSquare aria-hidden="true" className="h-3 w-3" />
                        Ask
                      </button>
                      {unifiedShare && !bot.mine && !(onlineV1 && bot.can_maintain) && (() => {
                        const pinned = onlineV1 ? bot.pinned === true : isPinned(bot.id) || isPinned(bot.address)
                        return (
                          <button
                            type="button"
                            aria-pressed={pinned}
                            aria-label={pinned ? `Unpin ${bot.name}` : `Pin ${bot.name}`}
                            title={pinned ? 'Remove from Shared with you' : 'Pin to Shared with you'}
                            onClick={() => {
                              if (!onlineV1) {
                                togglePin(toPinnedOrgAgent(bot))
                                return
                              }
                              setBots(current => current.map(b => (b.id === bot.id ? { ...b, pinned: !pinned } : b)))
                              orgAgentsApi.pin(bot.project_id, bot.chat_key, !pinned, bot.connection_id).catch(cause => {
                                setBots(current => current.map(b => (b.id === bot.id ? { ...b, pinned } : b)))
                                setActionError(errorText(cause, 'Could not save the pin. Try again.'))
                              })
                            }}
                            className={`inline-flex items-center gap-1 rounded-md border px-2 py-1.5 text-xs font-medium transition-colors ${
                              pinned
                                ? 'border-primary/40 bg-primary/10 text-primary'
                                : 'border-border bg-background text-muted-foreground hover:bg-muted hover:text-foreground'
                            }`}
                          >
                            {pinned ? <PinOff aria-hidden="true" className="h-3 w-3" /> : <Pin aria-hidden="true" className="h-3 w-3" />}
                            {pinned ? 'Pinned' : 'Pin'}
                          </button>
                        )
                      })()}
                    </div>
                    {bot.can_manage ? sharedHere(bot) && (
                      <button
                        type="button"
                        disabled={busyId === bot.id}
                        onClick={() => void handleTurnOff(bot)}
                        className="text-xs font-medium text-destructive hover:underline disabled:opacity-50"
                      >
                        {busyId === bot.id ? 'Turning off…' : 'Turn off'}
                      </button>
                    ) : (
                      <span className="text-[11px] text-muted-foreground">Ask-only · chat stays private</span>
                    )}
                  </div>
                </article>
              )
            })}
          </div>
        )}
      </div>
    </div>
  )
}
