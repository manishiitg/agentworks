import axios from 'axios'
import type {
  ProductAPITrigger,
  ProductTriggerCaller,
  ProductWebhookAuthMode,
  ProductWebhookDeliveryResponse,
  ProductWebhookListResponse,
  ProductWebhookPayloadResponse,
  ProductWebhookRequest,
  ProductWebhookRunDestination,
  RunDestinationChoice,
} from '../generated/product-webhooks'
import { getApiBaseUrl, getAuthToken } from '../services/api'
import type { ListScheduledJobRunsResponse } from '../services/api-types'

export type {
  ProductAPITrigger,
  ProductTriggerCaller,
  ProductWebhookAuthMode,
  ProductWebhookDeliveryResponse,
  ProductWebhookListResponse,
  ProductWebhookPayloadResponse,
  ProductWebhookRequest,
  ProductWebhookRunDestination,
  RunDestinationChoice,
}

export type ProductAPITriggerSaveInput = Omit<ProductWebhookRequest, 'profile_id' | 'project_id'>

export type ProductTriggerScope = { profileId: string; projectId: string }

function config() {
  const token = getAuthToken()
  return { baseURL: getApiBaseUrl(), headers: token ? { Authorization: `Bearer ${token}` } : {} }
}

export const productWebhooksApi = {
  list: (scope: ProductTriggerScope) => axios.get<ProductWebhookListResponse>('/api/product-webhooks', {
    ...config(), params: { profile_id: scope.profileId, project_id: scope.projectId },
  }).then(response => response.data),
  save: (scope: ProductTriggerScope, input: ProductAPITriggerSaveInput, id?: string) => {
    const payload: ProductWebhookRequest = { ...input, profile_id: scope.profileId, project_id: scope.projectId }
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
  getPayload: (scope: ProductTriggerScope, id: string, runId: string) => axios.get<ProductWebhookPayloadResponse>(`/api/product-webhooks/${encodeURIComponent(id)}/runs/${encodeURIComponent(runId)}/payload`, {
    ...config(), params: { profile_id: scope.profileId, project_id: scope.projectId },
  }).then(response => response.data),
}
