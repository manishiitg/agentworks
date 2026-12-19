import api from '../services/api'
import type {
  OrgAgentAudienceKind,
  OrgAgentTargetPerson,
  OrgAgentTargetTeam,
  OrgAgentTargetsResponse,
  OrgBotFunctionSummary,
  OrgSharedBot,
  OrgSharedBotsResponse,
} from '../generated/team'

export type {
  OrgAgentAudienceKind,
  OrgAgentTargetPerson,
  OrgAgentTargetTeam,
  OrgAgentTargetsResponse,
  OrgBotFunctionSummary,
  OrgSharedBot,
  OrgSharedBotsResponse,
}

/** Fired after a change so every list of online agents reloads; with a pin change as its detail, the lists show it at once. */
export const ONLINE_AGENTS_CHANGED_EVENT = 'agentworks:online-agents-changed'
export type OnlineAgentPinChange = { projectId: string; chatKey: string; pinned: boolean }

export interface OrgAgentFunctionCallPayload {
  function: string
  input?: Record<string, unknown>
  submission_id?: string
  wait_seconds?: number
}

// Coalesce concurrent identical GET /api/org-agents calls on mount (#9088) without stale caching.
const inflightList = new Map<string, Promise<OrgSharedBotsResponse>>()

export const orgAgentsApi = {
  list(query?: string, connectionId?: string): Promise<OrgSharedBotsResponse> {
    const cleanQuery = query?.trim() || ''
    const cleanConn = connectionId?.trim() || ''
    const key = `${cleanConn}\0${cleanQuery}`
    const existing = inflightList.get(key)
    if (existing) return existing

    const params: Record<string, string> = {}
    if (cleanQuery) params.query = cleanQuery
    if (cleanConn) params.connection_id = cleanConn
    const promise = api
      .get<OrgSharedBotsResponse>('/api/org-agents', {
        params: Object.keys(params).length > 0 ? params : undefined,
        skipSessionContext: true,
      })
      .then(res => ({
        bots: Array.isArray(res.data?.bots) ? res.data.bots : [],
        can_share_online: res.data?.can_share_online === true,
        unified_share: res.data?.unified_share === true,
        online_agents_v1: res.data?.online_agents_v1 === true,
        connection_id: res.data?.connection_id,
        server_name: res.data?.server_name,
        unavailable_servers: res.data?.unavailable_servers,
      }))
      .finally(() => {
        if (inflightList.get(key) === promise) inflightList.delete(key)
      })
    inflightList.set(key, promise)
    return promise
  },

  /** Pins or unpins an agent for the signed-in person; pins live on the organization server (#9057). */
  async pin(projectId: string, chatKey: string, pinned: boolean, connectionId?: string): Promise<void> {
    const params = connectionId?.trim() ? { connection_id: connectionId.trim() } : undefined
    const show = (value: boolean) => window.dispatchEvent(new CustomEvent<OnlineAgentPinChange>(ONLINE_AGENTS_CHANGED_EVENT, { detail: { projectId, chatKey, pinned: value } }))
    show(pinned)
    try {
      await api.post('/api/agent-pins', { project: projectId, agent: chatKey, pinned }, { params, skipSessionContext: true })
    } catch (cause) {
      show(!pinned)
      throw cause
    }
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
    window.dispatchEvent(new Event(ONLINE_AGENTS_CHANGED_EVENT))
  },
}
