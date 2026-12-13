import api from '../../../services/api'
import type { AvatarFields } from '../../../components/ui/Avatar'
import { folderConnection } from '../../../utils/remoteSessions'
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

/** Bots changed (made, changed or stopped): the Company page's Bots tab reads them again. */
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

export async function readBotState(workspace: string, agent: string, connection = folderConnection(workspace)): Promise<BotState> {
  const { data } = await api.get<BotState>('/api/bots/agent', { params: { workspace, agent }, connection })
  return data
}

export async function saveBot(workspace: string, agent: string, change: BotChange, connection = folderConnection(workspace)): Promise<BotState> {
  const { data } = await api.put<BotState>('/api/bots/agent', { workspace, agent, ...change }, { connection })
  botsChanged()
  return data
}

/** The server's refusal text, for a plain message. */
export function botError(reason: unknown, fallback: string): string {
  const message = (reason as { response?: { data?: { error?: { message?: string }; message?: string } } })?.response?.data
  return message?.error?.message || message?.message || fallback
}
