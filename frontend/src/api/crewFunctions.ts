import axios from 'axios'
import { getApiBaseUrl, getAuthToken } from '../services/api'
import type { ProductTriggerScope } from './productWebhooks'
import type { CrewFunction as WireCrewFunction, CrewFunctionsResponse } from '../generated/crew-functions'

export type CrewFunctionSchema = {
  type?: string
  description?: string
  enum?: unknown[]
  required?: string[]
  properties?: Record<string, CrewFunctionSchema>
  items?: CrewFunctionSchema
}

// The list reply comes from the generated wire contract (agent_go/pkg/apicontract/crew_functions.go). The server sends
// input and result schemas as open JSON Schema objects; the Functions tab reads them through CrewFunctionSchema.
export type { CrewFunctionCall, CrewFunctionFile, CrewFunctionProgress } from '../generated/crew-functions'

export type CrewFunction = Omit<WireCrewFunction, 'input_schema' | 'result_schema'> & {
  input_schema?: CrewFunctionSchema
  result_schema?: CrewFunctionSchema
}

export type CrewFunctionsList = Omit<CrewFunctionsResponse, 'functions'> & { functions: CrewFunction[] }

function config() {
  const token = getAuthToken()
  return { baseURL: getApiBaseUrl(), headers: token ? { Authorization: `Bearer ${token}` } : {} }
}

export const crewFunctionsApi = {
  list: (scope: ProductTriggerScope) => axios.get<CrewFunctionsList>('/api/crew-functions', {
    ...config(), params: { profile_id: scope.profileId, project_id: scope.projectId },
  }).then(response => response.data),
  update: (scope: ProductTriggerScope, name: string, patch: { require_approval?: boolean }) => axios.patch<CrewFunction>(`/api/crew-functions/${encodeURIComponent(name)}`, patch, {
    ...config(), params: { profile_id: scope.profileId, project_id: scope.projectId },
  }).then(response => response.data),
  delete: (scope: ProductTriggerScope, name: string) => axios.delete(`/api/crew-functions/${encodeURIComponent(name)}`, {
    ...config(), params: { profile_id: scope.profileId, project_id: scope.projectId },
  }),
}
