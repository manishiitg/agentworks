import axios from 'axios'
import { getApiBaseUrl, getAuthToken } from '../services/api'
import type { RunFolderInfo } from '../services/api-types'

/** The Runs card's header line, counted by the server over every run of the workflow (#6485). */
export interface WorkflowRunsSummary {
  week_runs: number
  week_failed: number
  running: number
  failed: number
  total: number
}

export interface WorkflowRunsPage {
  folders: RunFolderInfo[]
  /** Runs matching the filter; `folders` is the newest `limit` of them. */
  matched: number
  summary: WorkflowRunsSummary
  /** Saved settings (tasks) the runs used, for the task filter. */
  tasks: string[]
}

function config() {
  const token = getAuthToken()
  return { baseURL: getApiBaseUrl(), headers: token ? { Authorization: `Bearer ${token}` } : {} }
}

export const workflowRunsApi = {
  list: (workspacePath: string, options: { status?: 'failed' | 'running'; task?: string; limit: number; connection?: string }) =>
    axios.get<WorkflowRunsPage>('/api/workflow/runs', { ...config(), ...(options.connection ? { connection: options.connection } : {}), params: { workspace_path: workspacePath, status: options.status || undefined, task: options.task || undefined, limit: options.limit } })
      .then(response => ({ ...response.data, folders: response.data.folders ?? [], tasks: response.data.tasks ?? [] })),
}
