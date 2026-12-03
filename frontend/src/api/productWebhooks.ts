import axios from 'axios'
import { getApiBaseUrl, getAuthToken } from '../services/api'
import type { ListScheduledJobRunsResponse } from '../services/api-types'

/** A project chat webhook (public URL delivering directly into a project chat) or internal caller binding (#5562). */
export interface ProductAPITrigger {
  id: string
  name: string
  enabled: boolean
  message: string
  auth_mode?: 'bearer' | 'github'
  path?: string
  secret?: string
  chat_id?: string
  run_destination: 'chat' | 'isolated' | 'new'
  event_filter?: string[]
  kind?: string
  caller?: { type: string; id: string; profile_id?: string }
  /** The server's "Changed by <name>, <date>": who last changed this webhook, else who made it. */
  changed_by?: string
}

export interface ProductAPITriggerSaveInput {
  name: string
  enabled: boolean
  message: string
  auth_mode?: 'bearer' | 'github'
  rotate_secret?: boolean
  run_destination?: 'chat' | 'new'
  chat_id?: string
  event_filter?: string[]
}

/** One place a trigger's messages can run, from the server's shared list of choices. */
export interface RunDestinationChoice { id: string; label: string }

export type ProductTriggerScope = { profileId: string; projectId: string }

function config() {
  const token = getAuthToken()
  return { baseURL: getApiBaseUrl(), headers: token ? { Authorization: `Bearer ${token}` } : {} }
}

export const productWebhooksApi = {
  list: (scope: ProductTriggerScope) => axios.get<{ triggers: ProductAPITrigger[]; run_destinations?: RunDestinationChoice[] }>('/api/product-webhooks', {
    ...config(), params: { profile_id: scope.profileId, project_id: scope.projectId },
  }).then(response => response.data),
  save: (scope: ProductTriggerScope, input: ProductAPITriggerSaveInput, id?: string) => {
    const payload = { ...input, profile_id: scope.profileId, project_id: scope.projectId }
    const req = id
      ? axios.put<ProductAPITrigger>(`/api/product-webhooks/${encodeURIComponent(id)}`, payload, config())
      : axios.post<ProductAPITrigger>('/api/product-webhooks', payload, config())
    return req.then(response => response.data)
  },
  delete: (scope: ProductTriggerScope, id: string) => axios.delete(`/api/product-webhooks/${encodeURIComponent(id)}`, {
    ...config(), params: { profile_id: scope.profileId, project_id: scope.projectId },
  }),
  runs: (scope: ProductTriggerScope, id: string, limit = 30) => axios.get<ListScheduledJobRunsResponse>(`/api/product-webhooks/${encodeURIComponent(id)}/runs`, {
    ...config(), params: { profile_id: scope.profileId, project_id: scope.projectId, limit },
  }).then(response => response.data),
  getPayload: (scope: ProductTriggerScope, id: string, runId: string) => axios.get<{ raw_payload: string }>(`/api/product-webhooks/${encodeURIComponent(id)}/runs/${encodeURIComponent(runId)}/payload`, {
    ...config(), params: { profile_id: scope.profileId, project_id: scope.projectId },
  }).then(response => response.data),
}
