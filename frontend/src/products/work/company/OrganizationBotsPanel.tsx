import * as DropdownMenu from '@radix-ui/react-dropdown-menu'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Bot, MoreHorizontal, Pin, PinOff, RefreshCw, Search } from 'lucide-react'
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
import { openListedOwnAgent } from '../openOwnOnlineAgent'
import { teamChanged } from '../teamApi'
import { useCompanyPageStore } from './companyPageStore'
import { errorText } from './signInApps'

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

/** Who an agent the person manages is shared with. */
function sharedWith(bot: OrgSharedBot): string {
  if (bot.audience !== 'scoped') return 'Everyone'
  const names = [...(bot.org_ask_teams || []), ...(bot.org_ask_people || [])].map(row => row.name).filter(Boolean)
  return names.length > 1 ? `${names[0]} +${names.length - 1}` : names[0] || ''
}

/** One section per company, in name order; one company needs no heading. */
function byCompany(bots: OrgSharedBot[]): { name: string; shared: OrgSharedBot[]; own: OrgSharedBot[] }[] {
  const companies = new Map<string, OrgSharedBot[]>()
  for (const bot of bots) {
    const key = bot.connection_id || ''
    companies.set(key, [...(companies.get(key) || []), bot])
  }
  return [...companies.values()]
    .map(rows => ({ name: rows[0].server_name || 'Organization', shared: rows.filter(row => !row.mine), own: rows.filter(row => row.mine) }))
    .sort((a, b) => a.name.localeCompare(b.name))
}

/**
 * Organization › Agents (#8903, replacing Organization › Bots #8828 under unified_share): directory
 * of the agents shared with the viewer and the ones the viewer shares, per company. Clicking a row asks the agent;
 * it never opens the maker's chat or exposes project files. Agents shared with nobody stay in their projects.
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
  const [unavailable, setUnavailable] = useState<string[]>(() => initialData?.unavailable_servers ?? [])
  const [busyId, setBusyId] = useState<string | null>(null)
  // Online Agents v1 (#9057), decided by the server: pins save on the server.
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
      setUnavailable(resp.unavailable_servers ?? [])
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
      if (!sharedHere(bot)) return false
      if (!q) return true
      const hay = [
        bot.name,
        bot.maker_name,
        bot.project_name,
        bot.server_name,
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
  }, [bots, query])

  const noun = unifiedShare ? 'agent' : 'bot'
  const plural = unifiedShare ? 'agents' : 'bots'

  const handleAsk = (bot: OrgSharedBot, question?: string) => {
    setActionError('')
    if (openListedOwnAgent(bot)) {
      closeOrg(false)
      return
    }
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

  const handleStopSharing = async (bot: OrgSharedBot) => {
    if (busyId) return
    setBusyId(bot.id)
    setActionError('')
    setNotice('')
    try {
      await orgAgentsApi.turnOff(bot.project_id, bot.id, bot.connection_id)
      setBots(prev => prev.filter(item => item.id !== bot.id))
      teamChanged()
      setNotice(`${bot.name} is no longer shared with the organization. It stays online.`)
    } catch (cause) {
      setActionError(errorText(cause, `Could not stop sharing ${bot.name}.`))
    } finally {
      setBusyId(null)
    }
  }

  const searching = Boolean(query.trim())
  const companies = byCompany(filtered)

  const togglePinned = (bot: OrgSharedBot, pinned: boolean) => {
    if (!onlineV1) {
      togglePin(toPinnedOrgAgent(bot))
      return
    }
    setBots(current => current.map(b => (b.id === bot.id ? { ...b, pinned: !pinned } : b)))
    orgAgentsApi.pin(bot.project_id, bot.chat_key, !pinned, bot.connection_id).catch(cause => {
      setBots(current => current.map(b => (b.id === bot.id ? { ...b, pinned } : b)))
      setActionError(errorText(cause, 'Could not save the pin. Try again.'))
    })
  }

  const row = (bot: OrgSharedBot) => {
    const pinned = onlineV1 ? bot.pinned === true : isPinned(bot.id) || isPinned(bot.address)
    return (
      <li key={bot.address || bot.id} className="flex items-center gap-1 rounded-lg pr-2 hover:bg-muted/60">
        <button
          type="button"
          aria-label={bot.mine ? `Open ${bot.name}` : `Ask ${bot.name}`}
          onClick={() => handleAsk(bot)}
          className="flex min-w-0 flex-1 items-center gap-3 rounded-lg px-3 py-2.5 text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          <span aria-hidden="true" className="grid h-8 w-8 shrink-0 place-items-center rounded-lg bg-primary/10 text-xs font-bold text-primary">
            {bot.name.trim().slice(0, 2).toUpperCase() || 'AG'}
          </span>
          <span className="min-w-0 flex-1">
            <span className="block truncate text-sm font-medium text-foreground">{bot.name}</span>
            <span className="block truncate text-xs text-muted-foreground">
              {bot.purpose || `In ${bot.project_name}`}
              {bot.questions_only ? ' · Answers set questions only' : ''}
            </span>
          </span>
          <span className="max-w-[35%] shrink-0 truncate text-xs text-muted-foreground">
            {bot.mine ? sharedWith(bot) : `From ${bot.maker_name}`}
          </span>
        </button>
        {unifiedShare && !bot.mine && (
          <button
            type="button"
            aria-pressed={pinned}
            aria-label={pinned ? `Unpin ${bot.name}` : `Pin ${bot.name}`}
            title={onlineV1 ? (pinned ? 'Remove from your Online agents' : 'Keep in your Online agents') : (pinned ? 'Remove from the left menu' : 'Keep in the left menu')}
            onClick={() => togglePinned(bot, pinned)}
            className={`grid h-7 w-7 shrink-0 place-items-center rounded-md hover:bg-muted ${pinned ? 'text-primary' : 'text-muted-foreground hover:text-foreground'}`}
          >
            {pinned ? <PinOff aria-hidden="true" className="h-3.5 w-3.5" /> : <Pin aria-hidden="true" className="h-3.5 w-3.5" />}
          </button>
        )}
        {bot.can_manage && (
          <DropdownMenu.Root>
            <DropdownMenu.Trigger
              aria-label={`More for ${bot.name}`}
              disabled={busyId === bot.id}
              className="grid h-7 w-7 shrink-0 place-items-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"
            >
              <MoreHorizontal aria-hidden="true" className="h-4 w-4" />
            </DropdownMenu.Trigger>
            <DropdownMenu.Portal>
              <DropdownMenu.Content align="end" sideOffset={4} collisionPadding={8} className="z-[9999] min-w-40 rounded-lg border border-border bg-background p-1 text-sm text-foreground shadow-lg">
                <DropdownMenu.Item onSelect={() => void handleStopSharing(bot)} className="cursor-pointer rounded-md px-2 py-1.5 text-destructive outline-none data-[highlighted]:bg-muted">
                  Stop sharing
                </DropdownMenu.Item>
              </DropdownMenu.Content>
            </DropdownMenu.Portal>
          </DropdownMenu.Root>
        )}
      </li>
    )
  }

  const group = (title: string, rows: OrgSharedBot[]) =>
    rows.length > 0 && (
      <section aria-label={title}>
        <h3 className="px-3 pb-1 text-xs font-medium text-muted-foreground">{title}</h3>
        <ul>{rows.map(row)}</ul>
      </section>
    )

  return (
    <div className="flex min-h-0 flex-1 flex-col overflow-y-auto px-4 py-4">
      <div className="mx-auto flex w-full max-w-3xl flex-col gap-4">
        <div className="flex items-center gap-2">
          <div className="relative min-w-0 flex-1">
            <Search aria-hidden="true" className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" />
            <input
              type="search"
              aria-label={`Search organization ${plural}`}
              value={query}
              onChange={e => setQuery(e.target.value)}
              placeholder={`Search ${plural}…`}
              className="h-8 w-full rounded-md border border-border bg-background pl-8 pr-3 text-xs text-foreground placeholder:text-muted-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
            />
          </div>
          <button
            type="button"
            aria-label="Refresh"
            title="Refresh"
            onClick={() => void load()}
            disabled={loading}
            className="grid h-8 w-8 shrink-0 place-items-center rounded-md border border-border bg-background text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"
          >
            <RefreshCw aria-hidden="true" className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} />
          </button>
        </div>
        <p className="text-xs text-muted-foreground">
          Click an {noun === 'agent' ? 'agent' : 'available bot'} to ask it a question. You only see its answers, not its chat or files. Your own open as normal chats.
        </p>

        {unavailable.length > 0 && !loadError && (
          <div role="status" className="rounded-lg border border-border bg-muted/50 px-3 py-2 text-xs text-foreground">
            Could not load {plural} from {unavailable.join(', ')}. Check that sign-in in Settings, then refresh.
          </div>
        )}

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
          <div role="status" aria-label={`Loading ${plural}`} className="space-y-2">
            {[0, 1, 2].map(item => (
              <div key={item} className="h-12 animate-pulse rounded-lg bg-muted" />
            ))}
          </div>
        ) : filtered.length === 0 ? (
          <div className="flex flex-col items-center gap-2 rounded-xl border border-dashed border-border px-5 py-10 text-center">
            <Bot aria-hidden="true" className="h-6 w-6 text-muted-foreground" />
            <h2 className="text-sm font-semibold text-foreground">{searching ? `No matching ${plural}` : `No shared ${plural} yet`}</h2>
            <p className="max-w-md text-xs text-muted-foreground">
              {searching
                ? 'Try a different search.'
                : `To share one, open an online agent and choose Share${unifiedShare ? ' › People' : ' › Organization'}.`}
            </p>
          </div>
        ) : (
          companies.map(company => (
            <div key={company.name + (company.own[0] || company.shared[0]).connection_id} className="flex flex-col gap-4">
              {companies.length > 1 && <h2 className="border-b border-border px-3 pb-1.5 text-sm font-semibold text-foreground">{company.name}</h2>}
              {group('Shared with you', company.shared)}
              {group('Shared by you', company.own)}
            </div>
          ))
        )}
      </div>
    </div>
  )
}
