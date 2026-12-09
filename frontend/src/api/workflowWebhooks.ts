import axios from 'axios'
import { getApiBaseUrl, getAuthToken } from '../services/api'
import type {
  APITriggerOptions,
  APITriggerRequest,
  WebhookInputMapping,
  WebhookPayloadMappings,
  WebhookRouteOption,
  WebhookStepOption,
  WebhookValueMapping,
  WorkflowAPITrigger,
  WorkflowFunctionInputProperty,
  WorkflowFunctionInputSchema,
  WorkflowFunctionSpec,
  WorkflowTriggerCaller,
  WorkflowWebhookAuthMode,
  WorkflowWebhookChatChoice,
  WorkflowWebhookInputDef,
  WorkflowWebhookKind,
  WorkflowWebhookPayloadResponse,
} from '../generated/workflow-webhooks'

export type {
  APITriggerOptions,
  APITriggerRequest,
  WebhookInputMapping,
  WebhookPayloadMappings,
  WebhookRouteOption,
  WebhookStepOption,
  WebhookValueMapping,
  WorkflowAPITrigger,
  WorkflowFunctionInputProperty,
  WorkflowFunctionInputSchema,
  WorkflowFunctionSpec,
  WorkflowTriggerCaller,
  WorkflowWebhookAuthMode,
  WorkflowWebhookChatChoice,
  WorkflowWebhookInputDef,
  WorkflowWebhookKind,
  WorkflowWebhookPayloadResponse,
}

function config() {
  const token = getAuthToken()
  return { baseURL: getApiBaseUrl(), headers: token ? { Authorization: `Bearer ${token}` } : {} }
}

export const workflowWebhooksApi = {
  list: (workspacePath: string) => axios.get<APITriggerOptions>('/api/workflow-webhooks', {
    ...config(), params: { workspace_path: workspacePath },
  }).then(r => r.data),
  save: (request: APITriggerRequest, id?: string) => axios.request<WorkflowAPITrigger>({
    ...config(), method: id ? 'PUT' : 'POST', url: `/api/workflow-webhooks${id ? `/${encodeURIComponent(id)}` : ''}`, data: request,
  }).then(r => r.data),
  delete: (workspacePath: string, id: string) => axios.delete(`/api/workflow-webhooks/${encodeURIComponent(id)}`, {
    ...config(), params: { workspace_path: workspacePath },
  }),
  getPayload: (id: string, runId: string) => axios.get<WorkflowWebhookPayloadResponse>(
    `/api/workflow-webhooks/${encodeURIComponent(id)}/runs/${encodeURIComponent(runId)}/payload`,
    config(),
  ).then(r => r.data),
}

export function apiTriggerURL(path: string): string {
  return new URL(path, getApiBaseUrl() || window.location.origin).href
}
