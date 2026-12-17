import api from '../services/api'

export interface OrgBotFunctionSummary {
  name: string
  description?: string
  input_keys?: string[]
}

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
  purpose: string
  examples: string[]
  questions_only: boolean
  when_others_ask?: string
  functions: OrgBotFunctionSummary[]
  connection_id?: string
  server_name?: string
}

export interface OrgSharedBotsResponse {
  bots: OrgSharedBot[]
  can_share_online: boolean
  connection_id?: string
  server_name?: string
}

export const orgAgentsApi = {
  async list(query?: string): Promise<OrgSharedBotsResponse> {
    const params = query?.trim() ? { query: query.trim() } : undefined
    const res = await api.get<OrgSharedBotsResponse>('/api/org-agents', {
      params,
      skipSessionContext: true,
    })
    return {
      bots: Array.isArray(res.data?.bots) ? res.data.bots : [],
      can_share_online: res.data?.can_share_online === true,
      connection_id: res.data?.connection_id,
      server_name: res.data?.server_name,
    }
  },

  async turnOff(projectId: string, agentId: string): Promise<void> {
    await api.post(
      `/api/org-agents/${encodeURIComponent(projectId)}/${encodeURIComponent(agentId)}/turn-off`,
      {},
      { skipSessionContext: true },
    )
  },
}
