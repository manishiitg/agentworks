import axios from 'axios'
import { getApiBaseUrl, getAuthToken } from '../services/api'

/** One thing an AI step's agent did (#6485), as the server summarised it from the call's transcript. */
export interface AgentActivityItem {
  at: string
  kind: 'tool' | 'said' | 'asked' | 'thinking'
  /** Tool start and end share it: the later one replaces the earlier. */
  id?: string
  tool?: string
  text: string
  args?: string
  status?: 'running' | 'completed' | 'error'
  result?: string
  full_result?: string
  delta?: boolean
}

function config() {
  const token = getAuthToken()
  return { baseURL: getApiBaseUrl(), headers: token ? { Authorization: `Bearer ${token}` } : {} }
}

export const runAgentActivityApi = {
  /** Reads from byte offset `after`; returns new items and the offset to continue from. */
  get: (workspacePath: string, runFolder: string, agentId: string, after: number) =>
    axios.get<{ items: AgentActivityItem[]; next: number }>('/api/workspace/run-agent-activity', { ...config(), params: { workspace_path: workspacePath, run_folder: runFolder, agent_id: agentId, after } })
      .then(response => ({ items: response.data.items ?? [], next: response.data.next ?? after })),
}
