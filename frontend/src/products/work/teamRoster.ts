import type { TeamTabAgent, TeamTabView, TeamPanelReachableAgent } from '../../generated/team'

// Derive display only from the current viewer's server response. Never use names,
// presence or in_team as evidence that somebody can open a chat.
type Access = {
  mine?: boolean; chat_invited?: boolean; can_pair_write?: boolean
  shared?: boolean; chat_private_line?: string; projectTab?: string
}

export function pairedPeer(row: Access) {
  return !row.mine && Boolean(row.chat_invited || row.can_pair_write)
}

/** Direct server project chat key: excludes :team: mirrors, :schedule: runs, and Mac relay keys. */
export function isDirectOnlineProjectChatKey(projectId?: string, key?: string): boolean {
  if (!projectId || !key) return false
  if (key === projectId) return true
  if (key.includes(':team:') || key.includes(':schedule:')) return false
  const prefix = `${projectId}:chat:`
  if (!key.startsWith(prefix)) return false
  const suffix = key.slice(prefix.length)
  return suffix.length > 0 && !suffix.startsWith('mac-')
}

/**
 * Whether the server's Team view confirms a shared online project where the viewer is a project builder
 * (owner or co-owner) reading another project builder's direct project chat without requiring Pair (#8491).
 * Never treats Mac Teams, personal spaces, regular Members, SSH/Mac tabs, or linked remote tabs as online builders.
 */
export function isOnlineProjectBuilderRead(args: {
  view?: TeamTabView
  projectId?: string
  key?: string
  ownerId?: string
  place?: string
  chatLocation?: string
  onlineProject?: unknown
}): boolean {
  const { view, projectId, key, ownerId, place, chatLocation, onlineProject } = args
  if (!view || view.panel_kind !== 'online_team' || view.team?.on || view.team?.change_on_mac) return false
  if (!ownerId || ownerId.startsWith('project:')) return false
  if (chatLocation === 'mac' || onlineProject) return false
  if (place && place !== 'server') return false
  if (!isDirectOnlineProjectChatKey(projectId, key)) return false
  const people = view.people || []
  // crewServerTeamTabFor only populates people (with you: true) for actual project builders (owner + co-owners).
  if (!people.some(person => person.you)) return false
  const ownerPerson = people.find(person => person.user_id === ownerId)
  if (!ownerPerson || ownerPerson.you) return false
  return ownerPerson.note === 'owner' || ownerPerson.note === 'co-owner'
}

export function teamRowAction(row: Access) {
  return !row.mine && !row.projectTab && !pairedPeer(row) && row.chat_private_line ? 'Ask' : 'Open'
}

// Keep the paired shortcut in the sidebar. Only independently shared chats
// also belong under the person. Always-on agents have their own project group.
export function inPeople(row: Access) {
  return !pairedPeer(row) || Boolean(row.shared)
}

function indexRoster(view?: TeamTabView) {
  const byId = new Map<string, TeamTabAgent>()
  const reachable = new Map<string, TeamPanelReachableAgent>()
  const paired: TeamTabAgent[] = []
  const onlineKeys = new Set<string>()
  const own: TeamTabAgent[] = []
  for (const row of view?.agents || []) {
    const id = row.id || row.key
    if (byId.has(id)) continue
    byId.set(id, row)
    if (row.mine) own.push(row)
    if (!pairedPeer(row)) continue
    paired.push(row)
    if (row.online_project && row.watch_key) onlineKeys.add(row.watch_key)
  }
  for (const row of view?.reachable || []) {
    if (!reachable.has(row.agent_id)) reachable.set(row.agent_id, row)
  }
  return { byId, reachable, own, paired, onlineKeys }
}

// One index per immutable Team tab snapshot, never shared across viewers or projects.
const snapshots = new WeakMap<TeamTabView, ReturnType<typeof indexRoster>>()
const empty = indexRoster()
export function teamRoster(view?: TeamTabView) {
  if (!view) return empty
  let rows = snapshots.get(view)
  if (!rows) {
    rows = indexRoster(view)
    snapshots.set(view, rows)
  }
  return rows
}
