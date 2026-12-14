import axios from 'axios'
import { getApiBaseUrl, getAuthToken } from '../services/api'
import type { RunEvidenceResponse, RunPythonEvidence } from '../generated/workflow-state'

/** One check() or notify() a run made, as the server persisted it (bounded, redacted). */
export type RunEvidenceItem = RunPythonEvidence

function config() {
  const token = getAuthToken()
  return { baseURL: getApiBaseUrl(), headers: token ? { Authorization: `Bearer ${token}` } : {} }
}

export const runEvidenceApi = {
  get: (workspacePath: string, runFolder: string) => axios.get<RunEvidenceResponse>('/api/workspace/run-evidence', { ...config(), params: { workspace_path: workspacePath, run_folder: runFolder } }).then(response => response.data.items),
}
