import api from '../../../services/api'
import type { AvatarFields } from '../../../components/ui/Avatar'
import { folderConnection, remoteProjectConnection } from '../../../utils/remoteSessions'
import { isLocalDeployment } from '../../productSurfaceConfig'
import { connectedLocations, useConnectedWorkStore } from '../../../stores/useConnectedWorkStore'

/** A server this Mac is signed in to (its saved sign-in's connection id and name). */
export type BotServer = { id: string; name: string }

/** Bots live on servers (#4545). The Mac app reaches every server it is signed in to and connected to, through each
 * saved sign-in; the website is the server itself (undefined). */
export function botsServers(): BotServer[] | undefined {
  if (!isLocalDeployment()) return undefined
  const state = useConnectedWorkStore.getState()
  return connectedLocations(state)
    .filter(connection => connection.id !== 'local' && state.inventory[connection.id]?.status === 'connected')
    .map(connection => ({ id: connection.id, name: connection.name }))
}

/** Where a project's bot requests go: its own server. On a Mac, a server project goes to that server through the
 * saved sign-in, and a project on this Mac to this Mac (it makes no bots). */
const projectConnection = (projectId: string) => isLocalDeployment() ? remoteProjectConnection(projectId) : undefined

/** A function of a bot: other agents call it by name ("ask", its chat, is always first). */
export type BotFunction = { name: string; description?: string; /** The project workflow it runs, for a workflow function. */ workflow?: string; input_schema?: { properties?: Record<string, { type?: string; description?: string }>; required?: string[] } }

/** A bot as GET /api/bots lists it (#4545). The server decides who sees which bot. */
export type Bot = AvatarFields & {
  id: string; name: string; purpose?: string; icon?: string
  project_id: string; project_title: string; workspace: string; maker_name: string
  mine?: boolean; functions: BotFunction[]
  everyone?: boolean; people?: string[]; teams?: string[]
  /** On a Mac: the server it lives on. */
  server?: BotServer
}

/** Bots changed (made, changed or stopped): the Bots page and the right menu read them again. */
export const BOTS_CHANGED_EVENT = 'agentworks:bots-changed'
export const botsChanged = () => window.dispatchEvent(new Event(BOTS_CHANGED_EVENT))

/** The maker's card for one of their agents (GET /api/bots/agent). */
export type BotState = AvatarFields & {
  /** The icons a bot's picture may use. */
  avatar_icons?: string[]
  on: boolean; agent: string; name: string; purpose?: string; icon?: string
  everyone: boolean; people: { user_id: string; name: string }[]; teams: string[]; functions: string[]
  available_functions: BotFunction[]; team_choices: { team_id: string; name: string }[]
}

/** A picture change: a photo (base64), or an icon and colour; remove goes back to the emoji. */
export type BotAvatarChange = { operation: 'set' | 'remove'; icon?: string; color?: string; image_base64?: string }
export type BotChange = Partial<{ avatar: BotAvatarChange; on: boolean; icon: string; name: string; purpose: string; everyone: boolean; people: string[]; teams: string[]; functions: string[] }>

/** The bots shared with you (#4545): you and your agents use them in any project, with nothing to add first. On a Mac:
 * from every server you are signed in to, each bot tagged with its server. */
export async function listBots(): Promise<Bot[]> {
  const servers = botsServers()
  if (!servers) {
    const { data } = await api.get<{ bots?: Bot[] }>('/api/bots')
    return data.bots ?? []
  }
  const lists = await Promise.allSettled(servers.map(server => api.get<{ bots?: Bot[] }>('/api/bots', { connection: server.id }).then(({ data }) => ({ server, data }))))
  const loaded = lists.flatMap(item => item.status === 'fulfilled' ? [item.value] : [])
  if (servers.length && !loaded.length) throw (lists.find(item => item.status === 'rejected') as PromiseRejectedResult).reason
  return loaded.flatMap(({ server, data }) => (data.bots ?? []).map(bot => ({ ...bot, server })))
}

/** One of a project's own agents that is a bot, as its right menu lists it. `line` is worded by the server. */
export type MadeBot = AvatarFields & { id: string; name: string; icon?: string; line: string }

/** The bots made from a project's own agents ("Bots made here"); a project on a Mac makes none. */
export async function readMadeBots(projectId: string): Promise<MadeBot[]> {
  const { data } = await api.get<{ bots?: MadeBot[] }>('/api/bots/project', { params: { project_id: projectId }, connection: projectConnection(projectId) })
  return data.bots ?? []
}

export async function readBotState(workspace: string, agent: string): Promise<BotState> {
  const { data } = await api.get<BotState>('/api/bots/agent', { params: { workspace, agent }, connection: folderConnection(workspace) })
  return data
}

export async function saveBot(workspace: string, agent: string, change: BotChange): Promise<BotState> {
  const { data } = await api.put<BotState>('/api/bots/agent', { workspace, agent, ...change }, { connection: folderConnection(workspace) })
  botsChanged()
  return data
}

/** The server's refusal text, for a plain message. */
export function botError(reason: unknown, fallback: string): string {
  const message = (reason as { response?: { data?: { error?: { message?: string }; message?: string } } })?.response?.data
  return message?.error?.message || message?.message || fallback
}
