import { captureChatIdentity } from '../utils/chatIdentity'
import api, { getApiBaseUrl, getAuthToken } from './api'
import type { WorkspaceReturnState } from '../generated/workspace-return'
// Wire types are generated from agent_go/pkg/apicontract/workspace_return.go.
export type { WorkspaceChat, WorkspaceDestination, WorkspaceLayout } from '../generated/workspace-return'
export type WorkspaceState = WorkspaceReturnState
export const workspaceStateApi = {
  get: async (signal?: AbortSignal): Promise<WorkspaceState> => (await api.get('/api/workspace-state', { signal, skipSessionContext: true, chatIdentityGeneration: captureChatIdentity() })).data,
  save: async (state: WorkspaceState, signal?: AbortSignal): Promise<WorkspaceState> => (await api.put('/api/workspace-state', { version: 1, revision: state.revision, last: state.last }, { signal, skipSessionContext: true, chatIdentityGeneration: captureChatIdentity() })).data,
}

// Flush a settled pending snapshot when the document leaves. Keepalive uses the
// same authenticated API origin, without a current chat's session header.
export function saveWorkspaceStateOnExit(state: WorkspaceState) {
  const token = getAuthToken()
  return fetch(`${getApiBaseUrl()}/api/workspace-state`, {
    method: 'PUT', keepalive: true, credentials: 'include',
    headers: { 'Content-Type': 'application/json', ...(token ? { Authorization: `Bearer ${token}` } : {}) },
    body: JSON.stringify({ version: 1, revision: state.revision, last: state.last }),
  }).catch(() => undefined)
}
