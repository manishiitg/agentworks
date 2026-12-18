import api from '../services/api'
import type { TeamAudiencePerson, TeamOrgAudienceTeam } from '../generated/team'

export interface OrgBotFunctionSummary {
  name: string
  description?: string
  input_keys?: string[]
}

export type OrgAgentAudienceKind = 'organization' | 'scoped'

export interface OrgSharedBot {
  id: string
  project_id: string
  project_name: string
  chat_key: string
  tab: string
  address: string
  name: string
  maker_id: string
  maker_name: string
  mine: boolean
  can_manage: boolean
  online: boolean
  audience?: OrgAgentAudienceKind
  /** Populated only for managers/makers (never leaked to non-managers). */
  org_ask_teams?: TeamOrgAudienceTeam[]
  /** Populated only for managers/makers (never leaked to non-managers). */
  org_ask_people?: TeamAudiencePerson[]
  purpose: string
  examples: string[]
  questions_only: boolean
  when_others_ask?: string
  functions: OrgBotFunctionSummary[]
  connection_id?: string
  server_name?: string
  /** Online Agents v1 (#9057): the viewer maintains it (builds its project). */
  can_maintain?: boolean
  /** Online Agents v1: pinned by the viewer, saved on the server. */
  pinned?: boolean
}

export interface OrgSharedBotsResponse {
  bots: OrgSharedBot[]
  can_share_online: boolean
  unified_share?: boolean
  online_agents_v1?: boolean
  connection_id?: string
  server_name?: string
}

/** Fired after a pin changes so the left menu's Online agents section reloads. */
export const ONLINE_AGENTS_CHANGED_EVENT = 'agentworks:online-agents-changed'

export interface OrgAgentTargetTeam {
  team_id: string
  name: string
  members_count: number
}

export interface OrgAgentTargetPerson {
  user_id: string
  name: string
  username?: string
  avatar_url?: string
  avatar_color?: string
  avatar_icon?: string
}

export interface OrgAgentTargetsResponse {
  teams: OrgAgentTargetTeam[]
  people: OrgAgentTargetPerson[]
  connection_id?: string
  server_name?: string
}

export interface OrgAgentFunctionCallPayload {
  function: string
  input?: Record<string, unknown>
  submission_id?: string
  wait_seconds?: number
}

export const orgAgentsApi = {
  async list(query?: string, connectionId?: string): Promise<OrgSharedBotsResponse> {
    const params: Record<string, string> = {}
    if (query?.trim()) params.query = query.trim()
    if (connectionId?.trim()) params.connection_id = connectionId.trim()
    const res = await api.get<OrgSharedBotsResponse>('/api/org-agents', {
      params: Object.keys(params).length > 0 ? params : undefined,
      skipSessionContext: true,
    })
    return {
      bots: Array.isArray(res.data?.bots) ? res.data.bots : [],
      can_share_online: res.data?.can_share_online === true,
      unified_share: res.data?.unified_share === true,
      online_agents_v1: res.data?.online_agents_v1 === true,
      connection_id: res.data?.connection_id,
      server_name: res.data?.server_name,
    }
  },

  /** Pins or unpins an agent for the signed-in person; pins live on the organization server (#9057). */
  async pin(projectId: string, chatKey: string, pinned: boolean, connectionId?: string): Promise<void> {
    const params = connectionId?.trim() ? { connection_id: connectionId.trim() } : undefined
    await api.post('/api/agent-pins', { project: projectId, agent: chatKey, pinned }, { params, skipSessionContext: true })
    window.dispatchEvent(new Event(ONLINE_AGENTS_CHANGED_EVENT))
  },

  async targets(connectionId?: string): Promise<OrgAgentTargetsResponse> {
    const params = connectionId?.trim() ? { connection_id: connectionId.trim() } : undefined
    const res = await api.get<OrgAgentTargetsResponse>('/api/org-agents/targets', {
      params,
      skipSessionContext: true,
    })
    return {
      teams: Array.isArray(res.data?.teams) ? res.data.teams : [],
      people: Array.isArray(res.data?.people) ? res.data.people : [],
      connection_id: res.data?.connection_id,
      server_name: res.data?.server_name,
    }
  },

  async callFunction(
    projectId: string,
    agentId: string,
    payload: OrgAgentFunctionCallPayload,
    connectionId?: string,
  ): Promise<Record<string, unknown>> {
    const params = connectionId?.trim() ? { connection_id: connectionId.trim() } : undefined
    const res = await api.post<Record<string, unknown>>(
      `/api/org-agents/${encodeURIComponent(projectId)}/${encodeURIComponent(agentId)}/call`,
      payload,
      { params, skipSessionContext: true },
    )
    return res.data || {}
  },

  async turnOff(projectId: string, agentId: string, connectionId?: string): Promise<void> {
    const params = connectionId?.trim() ? { connection_id: connectionId.trim() } : undefined
    await api.post(
      `/api/org-agents/${encodeURIComponent(projectId)}/${encodeURIComponent(agentId)}/turn-off`,
      {},
      { params, skipSessionContext: true },
    )
  },
}
