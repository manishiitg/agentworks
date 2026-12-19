import { useEffect, useMemo, useState } from 'react'
import { ONLINE_AGENTS_CHANGED_EVENT, orgAgentsApi, type OnlineAgentPinChange, type OrgSharedBot } from '../../api/orgAgents'
import type { TeamPanelAgent } from './TeamPanel'
import type { PinnedAskAgent } from './sharedAgentPins'

const nameKey = (connection: string | undefined, project: string | undefined, person: string | undefined, name: string) =>
  [connection || '', (project || '').replace(/^project:/, ''), person || '', name.trim().toLowerCase()].join('\n')

/** Other people's online agents on the person's AI Teammates list: the ones they look after, most recently used first, then
 * the ones they pinned; never their own. Chats with the same name in one project show once, as the latest. Workers stay with the agent they work for:
 * in the left menu and its "What it runs" (#9057). */
export function onlineAgentRows(bots: OrgSharedBot[]): OrgSharedBot[] {
  const pinned = bots.filter(bot => !bot.mine && !bot.can_maintain && bot.pinned)
  return [...latestByName(bots.filter(bot => !bot.mine && bot.can_maintain && !bot.worker_for)), ...pinned]
}

/** Most recently used first; chats with the same name in one project once, as the latest. */
function latestByName(bots: OrgSharedBot[]): OrgSharedBot[] {
  const seen = new Set<string>()
  return [...bots].sort((a, b) => (b.last_active_at || '').localeCompare(a.last_active_at || '')).filter(bot => {
    const key = nameKey(bot.connection_id, bot.project_id, bot.maker_id, bot.name)
    if (seen.has(key)) return false
    seen.add(key)
    return true
  })
}

/** What the left menu already shows, and where an online project's agents are listed. */
export type MenuProjects = {
  shown: ReadonlySet<string>
  /** The project that lists this online project's agents: itself, or the Mac project it belongs to. Undefined until the
   * server's projects are read, so an agent never shows twice for a moment. */
  homeOf: (bot: OrgSharedBot) => { id: string; name: string; connection: string } | undefined
}
export type OwnOnlineGroup = { id: string; name: string; connection: string; agents: OrgSharedBot[] }

/** The person's own online agents that no project in the left menu lists yet, under their own project, most recently used
 * first (owner, 19 Dec). Pinned ones already have a row; workers stay with the agent they work for. */
export function ownOnlineAgentGroups(bots: OrgSharedBot[], menu: MenuProjects): OwnOnlineGroup[] {
  const groups = new Map<string, OwnOnlineGroup>()
  for (const bot of latestByName(bots.filter(bot => bot.mine && !bot.worker_for))) {
    const home = menu.homeOf(bot)
    if (!home || bot.pinned || menu.shown.has(home.id)) continue
    const group = groups.get(home.id) || { ...home, agents: [] }
    group.agents.push(bot)
    groups.set(home.id, group)
  }
  return [...groups.values()]
}

/** Whether a Team row and an online agent are the same agent: its chat or address, or its name, project and person. */
export function sameAgent(row: TeamPanelAgent, bot: OrgSharedBot): boolean {
  if (row.watch_key === bot.chat_key || row.id === bot.chat_key || (!!row.address && row.address === bot.address)) return true
  return !!row.online_project && !!row.person_id && nameKey('', row.online_project, row.person_id, row.name) === nameKey('', bot.project_id, bot.maker_id, bot.name)
}

/** An online agent as a row of the AI Teammates list, with the same card as a Team agent. */
export function onlineAgentRow(bot: OrgSharedBot): TeamPanelAgent {
  return {
    id: bot.id, watch_key: bot.chat_key, address: bot.address, name: bot.name, person: bot.maker_name, person_id: bot.maker_id,
    connection: bot.connection_id, online_project: bot.project_id, mine: bot.mine, online: true, place: 'server',
    can_message: true, shared: true, icon: bot.icon, purpose: bot.purpose || undefined, examples: bot.examples,
    when_others_ask: bot.when_others_ask, questions_only: bot.questions_only, runs: bot.runs,
  }
}

export function onlineAskTarget(bot: OrgSharedBot): PinnedAskAgent {
  return {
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
  }
}

// Whether this screen has shown the list before: only then does a failed load say so instead of staying out of the way.
const SEEN_KEY = 'agentworks:online-agents-seen'
function seenBefore(): boolean {
  try { return localStorage.getItem(SEEN_KEY) === '1' } catch { return false }
}

/** One read of the agents the person can reach online; a failed one is tried again every 30 seconds. A pin shows at once,
 * on every screen that lists the agent. */
export function useOnlineAgents() {
  const [failed, setFailed] = useState(false)
  const [attempt, setAttempt] = useState(0)
  const [state, setState] = useState<{ v1: boolean; bots: OrgSharedBot[] } | null>(null)

  useEffect(() => {
    let alive = true
    let timer: ReturnType<typeof setTimeout> | undefined
    const load = () => {
      orgAgentsApi
        .list()
        .then(resp => {
          if (!alive) return
          setFailed(false)
          setState({ v1: resp.online_agents_v1 === true, bots: resp.bots })
          try { localStorage.setItem(SEEN_KEY, resp.online_agents_v1 === true ? '1' : '0') } catch { /* this screen only */ }
        })
        .catch(() => {
          if (!alive) return
          setFailed(true)
          setState(current => current ?? { v1: seenBefore(), bots: [] })
          clearTimeout(timer)
          timer = setTimeout(load, 30000)
        })
    }
    const changed = (event: Event) => {
      const change = (event as CustomEvent<OnlineAgentPinChange | null>).detail
      if (!change) { load(); return }
      setState(current => current && { ...current, bots: current.bots.map(bot =>
        bot.project_id === change.projectId && bot.chat_key === change.chatKey ? { ...bot, pinned: change.pinned } : bot) })
    }
    load()
    window.addEventListener(ONLINE_AGENTS_CHANGED_EVENT, changed)
    return () => {
      alive = false
      clearTimeout(timer)
      window.removeEventListener(ONLINE_AGENTS_CHANGED_EVENT, changed)
    }
  }, [attempt])

  const bots = state?.bots
  const rows = useMemo(() => onlineAgentRows(bots || []), [bots])
  return { v1: state?.v1 === true, loaded: state !== null, bots: bots || [], rows, failed, retry: () => setAttempt(n => n + 1) }
}
