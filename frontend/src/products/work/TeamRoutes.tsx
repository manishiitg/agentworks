import { lazy, Suspense, useEffect, useMemo, useState } from 'react'
import { AgentCardOnHover } from './AgentCardPreview'
import { Bot, Pin } from 'lucide-react'
import { Avatar } from '../../components/ui/Avatar'
import type { TeamPanelAgent } from './TeamPanel'
import { TeamPanelRow } from './TeamPanelRow'
import { pairedPeer } from './teamRoster'
import type { TeamTarget } from './teamApi'
import type { TeamSharedAgent } from '../../generated/team'
import { orgAgentsApi, type OrgSharedBot } from '../../api/orgAgents'
import { useChatStore } from '../../stores/useChatStore'
import { AgentFace } from './AgentFace'
import { agentPlace, AgentPlaceIcon } from './AgentPlaceIcon'
import { onlineAgentRow, onlineAskTarget, sameAgent, useOnlineAgents } from './onlineAgents'
import { openListedOwnAgent } from './openOwnOnlineAgent'
import { useCompanyPageStore } from './company/companyPageStore'
import { closeSidebarToolTab } from './sidebarToolTabs'
import {
  formatRemainingMinutes,
  isPairExpired,
  launchDirectAskAgent,
  TEAMMATE_ACCESS_LABEL,
  teammateAccessLevel,
  useSharedAgentPins,
  type PinnedAskAgent,
  type SharedPinScope,
} from './sharedAgentPins'

const FIRST_ROWS = 8
const NO_PROJECTS: string[] = []
const NO_SHARED: TeamSharedAgent[] = []
/** What a click does, in one word at the end of the row. */
const ACTION_WORD = { collaborate: 'Collaborate', view: 'View', ask: 'Ask' }

/** One row: a Team agent, an online agent, or one that is both. */
type ListedAgent = { key: string; row: TeamPanelAgent; bot?: OrgSharedBot; team: boolean }

/** An agent shared with this Team from another online project, before the person's own list has loaded it. */
function sharedAgentBot(agent: TeamSharedAgent, connection?: string): OrgSharedBot {
  return {
    id: agent.id, address: agent.address, name: agent.name, purpose: agent.purpose || '', chat_key: agent.chat_key, tab: '',
    project_id: agent.project_id, project_name: agent.project_name, connection_id: connection, maker_id: '', maker_name: '',
    mine: false, can_manage: false, online: true, examples: [], questions_only: false, functions: [],
  }
}

const Thread = lazy(() => import('./TeamAgentAsk').then(module => ({default: module.AgentAskThread})))

export function teamPanelAgentToPinned(
  row: TeamPanelAgent,
  projectId: string,
  connection?: string,
  now = Date.now(),
  folderIdentity?: string,
): PinnedAskAgent {
  const access = teammateAccessLevel(row, now) || 'ask'
  const activeExpiry =
    access !== 'ask' && row.pair_expires_at && !isPairExpired(row.pair_expires_at, now)
      ? row.pair_expires_at
      : undefined
  const watchKey = row.watch_key || (!row.address && !row.projectTab && !row.terminal ? row.id : undefined)
  return {
    id: row.id,
    address: row.address || '',
    name: row.name,
    ...(watchKey ? { watchKey } : {}),
    ...(row.projectTab ? { projectTab: row.projectTab } : {}),
    ...(row.terminal ? { terminal: true } : {}),
    access,
    pairExpiresAt: activeExpiry,
    ...(row.co_owner_read ? { coOwnerRead: true } : {}),
    ownerId: row.person_id,
    ownerName: row.person,
    avatarUrl: row.avatar_url,
    avatarColor: row.avatar_color,
    avatarIcon: row.avatar_icon,
    purpose: row.purpose,
    examples: row.examples,
    questionsOnly: row.questions_only,
    online: row.online,
    place: row.place,
    machineName: row.machine_name,
    machineKind: row.machine_kind,
    folderIdentity,
    projectId,
    connection: connection ?? row.connection,
    source: 'team',
  }
}

/**
 * The right panel's one Agents list (owner, 19 Dec): this Team's agents, then the person's other online agents and the
 * ones they pinned. Every row is the same: photo (its card), name (opens it), where it runs, what a click does, pin.
 */
export function TeamRoutes({
  agents, target, scope, openOwn, onOpenTeammate, onHide, defaultExpanded = false,
  unifiedShare = false, pinScope, projectId, hasNoOwnChats, keepPin, teamProjects = NO_PROJECTS, sharedWithTeam = NO_SHARED,
}: {
  /** This Team's online projects: their agents come before the person's others. */
  teamProjects?: string[]
  /** Agents other online projects shared with this Team. */
  sharedWithTeam?: TeamSharedAgent[]
  agents: TeamPanelAgent[]; target: TeamTarget; scope: string; openOwn: (row: TeamPanelAgent) => void; onOpenTeammate?: (row: TeamPanelAgent) => void; onHide?: () => void; defaultExpanded?: boolean
  unifiedShare?: boolean; pinScope?: SharedPinScope; projectId?: string; hasNoOwnChats?: boolean; keepPin?: (pin: PinnedAskAgent) => boolean
}) {
  const [userChoice, setUserChoice] = useState<{ scope: string; expanded: boolean } | null>(null)
  const [question, setQuestion] = useState('')
  const [now, setNow] = useState(() => Date.now())
  const [showAll, setShowAll] = useState(false)
  const online = useOnlineAgents()
  const { isPinned, togglePin, reconcile } = useSharedAgentPins(unifiedShare ? pinScope : undefined)

  // Tick at the soonest pre-existing temporary Pair expiry so the list and pins fall back or prune live (#9006).
  const soonestExpiry = useMemo(() => {
    if (!unifiedShare) return 0
    let earliest = Infinity
    for (const row of agents) {
      if (row.mine || !row.pair_expires_at) continue
      const ts = Date.parse(row.pair_expires_at)
      if (Number.isFinite(ts) && ts > now && ts < earliest) earliest = ts
    }
    return earliest < Infinity ? earliest : 0
  }, [unifiedShare, agents, now])

  useEffect(() => {
    if (!soonestExpiry) return
    const remaining = soonestExpiry - Date.now()
    if (remaining <= 0) {
      setNow(Date.now())
      window.dispatchEvent(new CustomEvent('agentworks:team-updated', { detail: { own: true, project: projectId || target.project } }))
      return
    }
    const delay = Math.min(30_000, Math.max(250, remaining + 50))
    const timer = window.setTimeout(() => {
      const current = Date.now()
      setNow(current)
      if (current >= soonestExpiry) {
        window.dispatchEvent(new CustomEvent('agentworks:team-updated', { detail: { own: true, project: projectId || target.project } }))
      }
    }, delay)
    return () => window.clearTimeout(timer)
  }, [soonestExpiry, projectId, target.project])

  // Under unifiedShare (#9006), this is the single directory for every accessible teammate agent
  // (Ask, View only, Read & reply — including full-chat-only, dual-access, inherited Co-owner, and empty-purpose rows),
  // deduplicated so each agent appears once. Legacy mode preserves Ask-only filtering.
  const specialists = useMemo(() => {
    if (!unifiedShare) {
      return agents.filter(row => {
        if (row.worker || !row.id) return false
        if (row.mine) return row.shared
        if (!row.can_message || !row.address) return false
        return row.shared || (!pairedPeer(row) && !row.chat_readable && !!row.chat_private_line)
      })
    }
    const seen = new Set<string>()
    const out: TeamPanelAgent[] = []
    for (const row of agents) {
      if (row.worker || !row.id) continue
      if (row.mine) {
        if (!row.shared) continue
      } else if (!teammateAccessLevel(row, now)) {
        continue
      }
      const dedupeKeys = [row.id, row.watch_key].filter((k): k is string => Boolean(k))
      if (dedupeKeys.some(k => seen.has(k))) continue
      for (const k of dedupeKeys) seen.add(k)
      out.push(row)
    }
    return out
  }, [agents, unifiedShare, now])

  // Keep pinned teammate agents reconciled with live server access, expiry fallback, and metadata (#9006).
  const liveProjectId = projectId || target.project
  const reconcileSummary = useMemo(() => {
    if (!unifiedShare || !pinScope) return ''
    return specialists
      .filter(row => !row.mine)
      .map(row => {
        const access = teammateAccessLevel(row, now) || ''
        const exp = access !== 'ask' && row.pair_expires_at && !isPairExpired(row.pair_expires_at, now) ? row.pair_expires_at : ''
        return `${row.id}|${row.watch_key || ''}|${row.address || ''}|${row.projectTab || ''}|${access}|${exp}|${row.name}|${row.person}|${row.online ? 1 : 0}|${row.purpose || ''}|${row.questions_only ? 1 : 0}|${row.co_owner_read ? 1 : 0}`
      })
      .sort()
      .join('\n')
  }, [unifiedShare, pinScope, specialists, now])

  useEffect(() => {
    if (!unifiedShare || !pinScope) return
    const liveIds = new Set<string>()
    const updates = new Map<string, Partial<PinnedAskAgent>>()
    for (const row of specialists) {
      if (row.mine || !row.id) continue
      const access = teammateAccessLevel(row, now)
      if (!access) continue
      const payload = teamPanelAgentToPinned(row, liveProjectId, target.connection, now, pinScope.folder)
      const keys = [row.id, row.watch_key, row.address, row.projectTab].filter((k): k is string => Boolean(k))
      for (const key of keys) {
        liveIds.add(key)
        updates.set(key, payload)
      }
    }
    reconcile(liveIds, { updates, source: 'team', keep: keepPin })
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [unifiedShare, pinScope?.viewer, pinScope?.server, pinScope?.project, pinScope?.machine, pinScope?.folder, liveProjectId, target.connection, reconcileSummary, reconcile, keepPin])

  // Day-one newcomer default (#8903, #9006): auto-expand only when the viewer has 0 own chats yet,
  // then collapse automatically with count once active (while respecting any explicit click).
  const ownChatsEmpty = hasNoOwnChats ?? !agents.some(row => row.mine && !row.worker)
  const dayOneAutoExpand = unifiedShare && ownChatsEmpty && specialists.some(row => !row.mine)
  const manual = userChoice?.scope === scope ? userChoice.expanded : undefined
  const expanded = manual ?? (defaultExpanded || dayOneAutoExpand || online.v1)

  const listed = useMemo<ListedAgent[]>(() => {
    const out: ListedAgent[] = specialists.map(row => ({ key: row.id, row, team: true, bot: online.v1 ? online.bots.find(bot => sameAgent(row, bot)) : undefined }))
    if (!online.v1) return out
    const add = (bot: OrgSharedBot) => {
      if (out.some(item => item.bot?.chat_key === bot.chat_key || sameAgent(item.row, bot))) return
      out.push({ key: `${bot.connection_id || 'local'}:${bot.id}`, row: onlineAgentRow(bot), bot, team: false })
    }
    for (const agent of sharedWithTeam) add(online.bots.find(bot => bot.chat_key === agent.chat_key) || sharedAgentBot(agent, target.connection))
    const inTeam = (bot: OrgSharedBot) => teamProjects.includes(bot.project_id)
    online.rows.filter(inTeam).forEach(add)
    online.rows.filter(bot => !inTeam(bot)).forEach(add)
    return out
  }, [specialists, online.v1, online.bots, online.rows, sharedWithTeam, teamProjects, target.connection])

  // What the list shows, when it changes, so "where is my agent" can be answered from the log.
  const teamCount = specialists.length
  useEffect(() => {
    if (online.loaded) console.info('[AGENTS_LIST] event=shown', { project: liveProjectId, team: teamCount, online: listed.length - teamCount, online_agents_v1: online.v1, failed: online.failed })
  }, [liveProjectId, teamCount, listed.length, online.loaded, online.v1, online.failed])

  if (!listed.length && !online.v1) return null

  const openOnline = (bot: OrgSharedBot) => {
    useCompanyPageStore.getState().setOpen(false)
    closeSidebarToolTab()
    if (openListedOwnAgent(bot)) return
    launchDirectAskAgent(liveProjectId || bot.project_id, { project: bot.project_id, connection: bot.connection_id }, onlineAskTarget(bot))
  }
  const savePin = (bot: OrgSharedBot, pinned: boolean) => {
    orgAgentsApi.pin(bot.project_id, bot.chat_key, pinned, bot.connection_id)
      .catch(() => useChatStore.getState().addToast('Could not save the pin. Try again.', 'error'))
  }

  return <section aria-label="Agents" data-testid="agents-list">
    <TeamPanelRow icon={Bot} label="Agents" count={listed.length || undefined}
      expanded={expanded} onClick={() => setUserChoice({ scope, expanded: !expanded })}
      action={onHide && <button type="button" aria-label="Hide Agents" title="Hide Agents into ⚙" onClick={onHide}
        className="shrink-0 rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground">Hide</button>} />
    {expanded && online.v1 && online.failed && <p className="px-1.5 text-[11px] text-muted-foreground">
      Could not load online agents.{' '}
      <button type="button" onClick={online.retry} className="underline hover:text-foreground">Try again</button>
    </p>}
    {expanded && !listed.length && !online.failed && <p className="px-1.5 text-[11px] text-muted-foreground">None yet. Use the cloud icon on a chat to put it online.</p>}
    {/* Preserve an open Ask draft on collapse without mounting the list on first load. */}
    {(expanded || question) && listed.length > 0 && <div hidden={!expanded} className="mx-1.5 divide-y divide-border">
      {(showAll ? listed : listed.slice(0, FIRST_ROWS)).map(({ key, row, bot, team }) => {
        const access = unifiedShare && !row.mine ? (teammateAccessLevel(row, now) || 'ask') : 'ask'
        const timer = unifiedShare && !row.mine && access !== 'ask' ? formatRemainingMinutes(row.pair_expires_at, now) : null
        const pinPayload = team && unifiedShare && !row.mine && pinScope ? teamPanelAgentToPinned(row, liveProjectId, target.connection, now, pinScope.folder) : undefined
        const pinnedHere = Boolean(pinPayload) && [row.id, row.watch_key, row.address, row.projectTab].some(id => id && isPinned(id))
        const pinned = pinnedHere || bot?.pinned === true
        const canPin = Boolean(pinPayload || bot)
        const onPin = () => {
          if (pinned) {
            if (pinnedHere && pinPayload) togglePin(pinPayload)
            if (bot?.pinned) savePin(bot, false)
          } else if (pinPayload) togglePin(pinPayload)
          else if (bot) savePin(bot, true)
        }
        const word = row.mine ? 'Open' : ACTION_WORD[access]
        const actionLabel = row.mine || access !== 'ask' ? 'Open' : 'Ask'
        const owner = row.mine ? 'You' : row.person || 'Teammate'
        const accessHint = access === 'collaborate' ? `Paired · ${TEAMMATE_ACCESS_LABEL.collaborate}` : access === 'view' ? TEAMMATE_ACCESS_LABEL.view : 'Shared · Ask only'
        const place = agentPlace(row)
        return <div key={key} data-testid="team-agent-row" data-id={row.id} data-access={unifiedShare && !row.mine ? access : undefined}>
        <AgentCardOnHover agent={row} disabled={!expanded}>
          {({visible, toggle, hide}) => <div className="flex min-w-0 items-center gap-1.5 py-1.5">
            <button type="button" aria-label={'View profile for ' + row.name} aria-description={owner}
              aria-expanded={visible} onClick={toggle} title={owner}
              className={`inline-flex size-6 shrink-0 items-center justify-center rounded-full focus-visible:ring-2 focus-visible:ring-ring ${place?.off ? 'opacity-50' : ''}`}>
              <AgentFace icon={row.icon} className="size-5 text-sm"><Avatar name={row.person || owner} avatar_url={row.avatar_url} avatar_color={row.avatar_color}
                avatar_icon={row.avatar_icon} connection={row.connection ?? target.connection} className="size-5 text-[10px]" /></AgentFace>
            </button>
            <button type="button" className={`flex min-w-0 flex-1 items-center gap-1.5 rounded-md py-1 text-left hover:bg-muted focus-visible:ring-2 focus-visible:ring-ring ${place?.off ? 'opacity-60' : ''}`}
              aria-expanded={!team || row.mine || unifiedShare ? undefined : question === row.id} aria-label={`${actionLabel} ${row.name}`}
              aria-description={[owner, place?.label, place?.off, !row.mine && accessHint, timer, row.purpose].filter(Boolean).join(' · ')}
              onClick={() => {
                hide()
                if (!team && bot) openOnline(bot)
                else if (row.mine) openOwn(row)
                else if (unifiedShare) {
                  if (access === 'ask') launchDirectAskAgent(liveProjectId, target, teamPanelAgentToPinned(row, liveProjectId, target.connection, now, pinScope?.folder))
                  else (onOpenTeammate || openOwn)(row)
                }
                else setQuestion(question === row.id ? '' : row.id)
              }}>
              <span className="min-w-0 flex-1 font-medium leading-4 [overflow-wrap:anywhere]">{row.name}</span>
              <AgentPlaceIcon agent={row} />
              {timer && <span data-testid="team-agent-timer" className="shrink-0 text-[10px] tabular-nums text-muted-foreground">⏱ {timer}</span>}
              {place?.off
                ? <span data-testid="team-agent-off" className="shrink-0 text-[11px] text-muted-foreground">{place.off}</span>
                : <span data-testid="team-agent-access" data-access={row.mine ? 'own' : access} title={row.mine ? undefined : accessHint} className="shrink-0 text-xs font-medium text-primary">{word}</span>}
            </button>
            {canPin ? (
              <button
                type="button"
                aria-pressed={pinned}
                aria-label={(pinned ? 'Unpin ' : 'Pin ') + row.name}
                title={pinned ? 'Unpin from left menu' : 'Pin to left menu'}
                onClick={onPin}
                className={`inline-flex h-6 w-6 shrink-0 items-center justify-center rounded-md transition-colors hover:bg-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring ${pinned ? 'text-primary' : 'text-muted-foreground hover:text-foreground'}`}
              >
                <Pin aria-hidden="true" className={`h-3.5 w-3.5 ${pinned ? 'fill-current' : ''}`} />
              </button>
            ) : unifiedShare && <span aria-hidden="true" className="w-6 shrink-0" />}
          </div>}
        </AgentCardOnHover>
        {team && !unifiedShare && !row.mine && question === row.id && <Suspense fallback={<p>Opening…</p>}>
          <div className="mt-2 flex max-h-80 min-h-32 flex-col overflow-auto">
            <Thread target={target} address={row.address} enabled={expanded} label={'Ask ' + row.name}
              sender={row.name} scope={scope + ':' + row.id} thread="agent" placeholder="Ask a question…" questions={row.examples} />
          </div>
        </Suspense>}
      </div>})}
      {listed.length > FIRST_ROWS && <button type="button" aria-expanded={showAll} onClick={() => setShowAll(value => !value)}
        className="w-full rounded-md py-1.5 text-left text-[11px] text-muted-foreground hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
        {showAll ? 'Show fewer' : `Show all ${listed.length}`}
      </button>}
    </div>}
  </section>
}
