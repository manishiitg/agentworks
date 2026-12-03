import axios from 'axios'
import { connectionApiBase, getApiBaseUrl, getAuthToken } from './api'
import type {
  LLMDefaultsResponse,
  APIKeyValidationRequest,
  APIKeyValidationResponse,
  SavedLLM,
  LLMDiscoveryResponse,
  ProductDefault,
  ProviderAccountCosts,
} from './api-types'

import type {
  AccountLimitSnapshot,
  AccountLimitWindow,
  AccountLimitsView,
  AccountSignIn,
  AccountSpend,
  ByokCheck,
  ByokModel,
  DynamicModelEntry,
  DynamicModelsResponse,
  IntegrationKindInfo,
  MacAppLending,
  ModelProxySignIn,
  PromoteServerLoginResult,
  ProviderAccountKind,
  ProviderAccountRelation,
  ProviderAccountSharing,
  ProviderAccountSharingMode,
  ProviderAccountStatus,
  ProviderAccountView,
  ProviderAvailableTo,
  ProviderCodingAgentInfo,
  ProviderConnection as ProviderConnectionRecord,
  ProviderSetupAction,
  ProviderSetupSession,
  ProviderShareTarget,
  ProviderShareTargets,
  ServerAccountAvailability,
  ServerLoginState,
  SignOutAccountResult,
  UserTokenLimits,
} from '../generated/provider-accounts'

export type {
  AccountLimitSnapshot,
  AccountLimitWindow,
  AccountLimitsView,
  AccountSignIn,
  AccountSpend,
  ByokCheck,
  ByokModel,
  DynamicModelEntry,
  DynamicModelsResponse,
  IntegrationKindInfo,
  MacAppLending,
  ModelProxySignIn,
  PromoteServerLoginResult,
  ProviderAccountKind,
  ProviderAccountRelation,
  ProviderAccountSharing,
  ProviderAccountSharingMode,
  ProviderAccountStatus,
  ProviderAccountView,
  ProviderAvailableTo,
  ProviderCodingAgentInfo,
  ProviderConnectionRecord,
  ProviderSetupAction,
  ProviderSetupSession,
  ProviderShareTarget,
  ProviderShareTargets,
  ServerAccountAvailability,
  ServerLoginState,
  SignOutAccountResult,
  UserTokenLimits,
}

/**
 * Base provider account record (POST /api/provider-connections) plus optional
 * enriched view fields (GET /api/provider-connections -> ProviderAccountView).
 */
export type ProviderConnection = ProviderConnectionRecord & Partial<ProviderAccountView>

export type ProductDefaultChange = { provider: string; model: string } | null

/** Server validation errors come back as plain text; show them as they are. */
export function providerApiErrorText(error: unknown, fallback: string): string {
  const data = (error as { response?: { data?: unknown } })?.response?.data
  if (typeof data === 'string' && data.trim() && !data.trim().startsWith('<')) return data.trim()
  if (data && typeof data === 'object' && typeof (data as { error?: unknown }).error === 'string') return (data as { error: string }).error
  return fallback
}

export interface ModelMetadata {
  model_id: string
  model_name: string
  context_window: number
  input_cost_per_1m: number
  output_cost_per_1m: number
  reasoning_cost_per_1m?: number
  cached_input_cost_per_1m?: number
  cached_input_cost_write_per_1m?: number
  provider: string
  /** The catalog prices the model at zero (OpenRouter free models, NVIDIA's free tier). */
  is_free?: boolean
  supports_reasoning_effort?: boolean
  reasoning_effort_levels?: string[]
  supports_thinking_level?: boolean
  thinking_levels?: string[]
  supports_thinking_budget?: boolean
  model_selection_mode?: 'fixed_tier' | 'dynamic'
}

// --- Provider Manifest types (API-driven provider discovery) ---

export interface ProviderManifestEntry {
  id: string
  display_name: string
  description: string
  kind: 'local_cli' | 'api'
  integration_kind: 'coding_agent' | 'api_model' | 'audio_provider'
  model_selection_mode: 'fixed_tier' | 'dynamic'
  auth_description: string
  runtime_command?: string
  runtime_available?: boolean
  install_command?: string
  install_available?: boolean
  installed_version?: string
  min_supported_version?: string
  update_status?: 'supported' | 'unsupported' | 'unknown'
  auth_configured: boolean
  auth_source?: string
  usable: boolean
  setup_hint?: string
  deprecated?: boolean
  deprecation_reason?: string
  replacement_provider?: string
  requires_api_key: boolean
  supports_dynamic_models: boolean
  default_model_id: string
  default_tier_models?: ProviderDefaultTierModels
  models: ModelMetadata[]
  capabilities: string[]
  coding_agent?: ProviderCodingAgentInfo
  api_key_env?: string
  api_key_url?: string
}

export interface ProviderTierModelRef {
  provider: string
  model_id: string
  options?: Record<string, unknown>
}

/** A provider's defaults: `main` is the model a chat starts with; high, medium
 * and low are the workflow tiers (background work uses high). */
export interface ProviderDefaultTierModels {
  main: ProviderTierModelRef
  high: ProviderTierModelRef
  medium: ProviderTierModelRef
  low: ProviderTierModelRef
}

export interface ProviderManifestResponse {
  providers: ProviderManifestEntry[]
  integration_kinds: Record<string, IntegrationKindInfo>
  provider_order: string[]
}

/** A bring-your-own-key request: an account, or a service + key being set up. */
export interface ByokRequest {
  connection_id?: string
  service?: string
  credential?: string
  base_url?: string
  workspace_path?: string | null
}

export interface GetModelMetadataResponse {
  models: ModelMetadata[]
}

// Create axios instance for LLM configuration API (use Vite env so deploy URL works)
// The base URL is read per request, not when this module loads: api.ts imports stores that import this
// module, so a load-time call hits api.ts before it has finished initializing (a circular import that
// broke any test importing useLLMStore first), and a per-request read also follows a workspace switch.
const llmConfigApi = axios.create({
  timeout: 30000,
  headers: {
    'Content-Type': 'application/json',
  },
})

// Add auth token interceptor
llmConfigApi.interceptors.request.use((config) => {
  if (!config.baseURL) config.baseURL = getApiBaseUrl()
  const authToken = getAuthToken()
  if (authToken && config.headers) {
    config.headers['Authorization'] = `Bearer ${authToken}`
  }
  return config
})

/** The Projects page's last filter (all, mine or shared) and location, kept on the server per person. */
export type MenuFilter = { filter?: string; network?: string }

// LLM Configuration API service
export const llmConfigService = {
  getAccountLimits: async (): Promise<AccountLimitsView[]> => {
    return (await llmConfigApi.get('/api/provider-accounts/limits')).data.accounts
  },
  // Count only, for the header badge; the server starts no usage checks for it.
  getSignInNeeded: async (): Promise<number> => {
    return (await llmConfigApi.get('/api/provider-accounts/sign-in-needed')).data.sign_in_needed ?? 0
  },
  getMenuFilter: async (): Promise<MenuFilter> => {
    return (await llmConfigApi.get('/api/menu-filter')).data
  },
  setMenuFilter: async (filter: MenuFilter): Promise<MenuFilter> => {
    return (await llmConfigApi.put('/api/menu-filter', filter)).data
  },
  // Get LLM configuration defaults from backend
  getLLMDefaults: async (): Promise<LLMDefaultsResponse> => {
    const response = await llmConfigApi.get('/api/llm-config/defaults')
    return response.data
  },

  // Discover local CLI providers and server/workspace auth without making model calls
  discoverLLMSetup: async (): Promise<LLMDiscoveryResponse> => {
    const response = await llmConfigApi.get('/api/llm-config/discovery')
    return response.data
  },

  // Validate API key with backend
  validateAPIKey: async (request: APIKeyValidationRequest): Promise<APIKeyValidationResponse> => {
    const response = await llmConfigApi.post('/api/llm-config/validate-key', request, { timeout: 120000 })
    return response.data
  },

  // Get metadata for all available models
  getModelMetadata: async (): Promise<GetModelMetadataResponse> => {
    const response = await llmConfigApi.get('/api/llm-config/models/metadata')
    return response.data
  },

  // Get deployed models from Azure (requires endpoint and API key)
  getAzureDeployedModels: async (endpoint: string, apiKey: string): Promise<GetModelMetadataResponse & { error?: string }> => {
    const response = await llmConfigApi.post('/api/llm-config/azure/deployments', {
      endpoint,
      api_key: apiKey
    })
    return response.data
  },

  // Get comprehensive provider manifest (replaces hardcoded provider info)
  // Accounts the caller can see. With a workspace path (workflow, Crew or
  // Code) or product, `usable` says whether the caller may select it there.
  getProviderConnections: async (scope?: { workspacePath?: string | null; product?: string; refresh?: boolean; connection?: string }): Promise<ProviderConnection[]> => {
    const params: Record<string, string> = {}
    if (scope?.workspacePath) params.workspace_path = scope.workspacePath
    if (scope?.product) params.product = scope.product
    if (scope?.refresh) params.refresh = 'true'
    const baseURL = scope?.connection ? connectionApiBase(scope.connection) : undefined
    const response = await llmConfigApi.get('/api/provider-connections', { ...(Object.keys(params).length ? { params } : {}), ...(baseURL ? { baseURL } : {}) })
    return response.data.connections
  },
  addProviderConnection: async (connection: { provider: string; display_name: string; credential?: string; auth_method?: string; underlying_provider?: string; base_url?: string; allowed_models?: string[]; sharing?: ProviderAccountSharing; accent_color?: string }): Promise<ProviderConnection> => {
    const response = await llmConfigApi.post('/api/provider-connections', connection)
    return response.data
  },

  updateProviderConnection: async (id: string, changes: { display_name?: string; credential?: string; sharing?: ProviderAccountSharing; allowed_models?: string[]; accent_color?: string; paused?: boolean }): Promise<void> => { await llmConfigApi.patch(`/api/provider-connections/${encodeURIComponent(id)}`, changes) },

  updateServerAccount: async (provider: string, changes: { accent_color?: string; paused?: boolean }): Promise<void> => {
    await llmConfigApi.patch(`/api/provider-connections/${encodeURIComponent(`global:${provider}`)}`, changes)
  },

  // Which models may run on an account: [] = every model. Admins for the
  // admin-managed account (global:<provider>), the owner for a personal one.
  setAccountAllowedModels: async (id: string, models: string[]): Promise<void> => { await llmConfigApi.patch(`/api/provider-connections/${encodeURIComponent(id)}`, { allowed_models: models }) },

  // Admin: a server account's default per-person token limits; zeros clear them.
  setServerAccountTokenLimits: async (provider: string, limits: { daily: number; weekly: number }): Promise<void> => {
    await llmConfigApi.patch(`/api/provider-connections/${encodeURIComponent(`global:${provider}`)}`, { token_limits: limits })
  },

  // Admin: who may use a server account. null returns to the installation policy.
  setServerAccountAvailability: async (provider: string, availableTo: ProviderAvailableTo | null): Promise<void> => {
    await llmConfigApi.patch(`/api/provider-connections/${encodeURIComponent(`global:${provider}`)}`, { available_to: availableTo })
  },

  deleteProviderConnection: async (id: string): Promise<void> => { await llmConfigApi.delete(`/api/provider-connections/${encodeURIComponent(id)}`) },

  getProviderShareTargets: async (): Promise<ProviderShareTargets> => {
    const response = await llmConfigApi.get('/api/provider-connections/share-targets')
    return { workflows: response.data?.workflows || [], crews: response.data?.crews || [], users: response.data?.users || [] }
  },

  getProductDefaults: async (): Promise<Record<string, ProductDefault>> => {
    const response = await llmConfigApi.get('/api/provider-accounts/product-defaults')
    return response.data?.product_defaults || {}
  },

  setProductDefaults: async (changes: Record<string, ProductDefaultChange>): Promise<void> => {
    await llmConfigApi.put('/api/provider-accounts/product-defaults', { product_defaults: changes })
  },

  getProviderAccountCosts: async (from: string, to: string, signal?: AbortSignal): Promise<ProviderAccountCosts> => {
    const response = await llmConfigApi.get('/api/provider-accounts/costs', { params: { from, to }, signal })
    return { ...response.data, providers: response.data?.providers || [] }
  },

  getProviderManifest: async (connection?: string): Promise<ProviderManifestResponse> => {
    const response = await llmConfigApi.get('/api/llm-config/providers', connection ? { baseURL: connectionApiBase(connection) } : undefined)
    return response.data
  },

  // Get dynamic model list for a provider (cursor-cli, pi-cli, etc.)
  getProviderModels: async (provider: string, full?: boolean, availableOnly?: boolean, account?: { connection_id: string; workspace_path: string; product: string; connection?: string }): Promise<DynamicModelsResponse> => {
    const query = new URLSearchParams()
    if (full) query.set('full', 'true')
    if (availableOnly) query.set('available_only', 'true')
    const baseURL = account?.connection ? connectionApiBase(account.connection) : undefined
    if (account) {
      query.set('latest', 'true')
      if (account.connection_id) query.set('connection_id', account.connection_id)
      if (account.workspace_path) query.set('workspace_path', account.workspace_path)
      if (account.product) query.set('product', account.product)
    }
    const suffix = query.size > 0 ? `?${query.toString()}` : ''
    const url = `/api/llm-config/providers/${provider}/models${suffix}`
    const response = await llmConfigApi.get(url, baseURL ? { baseURL } : undefined)
    return response.data
  },

  // Start an owner-only, allowlisted interactive setup command on the server.
  startProviderSetup: async (
    provider: string,
    action: ProviderSetupAction,
    cols?: number,
    rows?: number,
    workspacePath?: string,
    replaceRunning?: boolean,
    connectionId?: string,
  ): Promise<ProviderSetupSession> => {
    const response = await llmConfigApi.post('/api/provider-setup/sessions', {
      provider,
      action,
      connection_id: connectionId,
      cols,
      rows,
      workspace_path: workspacePath,
      replace_running: replaceRunning || undefined,
    })
    return response.data.session
  },

  /** Status of one account; verify adds the real login check (Claude Code). */
  // "Bring your own model key" (PLAT-717). Either an account (connection_id, its stored key) or a key being set up.
  // Test key and Try it call the service itself; the server waits up to 50 s (byok.go), and free models (NVIDIA NIM)
  // often take over 30 s, which the shared 30 s limit reported as a failed check (PLAT-720).
  byokTestKey: async (request: ByokRequest): Promise<ByokCheck> => (await llmConfigApi.post('/api/byok/test-key', request, { timeout: 60000 })).data,
  byokModels: async (request: ByokRequest, connection?: string): Promise<{ models: ByokModel[]; default_model?: string }> => (await llmConfigApi.post('/api/byok/models', request, connection ? { baseURL: connectionApiBase(connection) } : undefined)).data,
  byokTryModel: async (request: ByokRequest & { model: string }): Promise<ByokCheck> => (await llmConfigApi.post('/api/byok/try-model', request, { timeout: 60000 })).data,

  getProviderAccountStatus: async (connectionId: string, verify = false, workspacePath?: string | null): Promise<ProviderAccountStatus> => {
    const query = new URLSearchParams()
    if (verify) query.set('verify', '1')
    if (workspacePath) query.set('workspace_path', workspacePath)
    const suffix = query.size > 0 ? `?${query.toString()}` : ''
    const response = await llmConfigApi.get(`/api/provider-connections/${encodeURIComponent(connectionId)}/status${suffix}`)
    return response.data
  },

  /** "Use from the Mac app" for a program's admin-managed account (admins): the server's model proxy login. */
  getMacAppLending: async (provider: string): Promise<MacAppLending> => {
    const response = await llmConfigApi.get(`/api/model-proxy/${encodeURIComponent(provider)}/mac-app`)
    return response.data
  },
  setMacAppLending: async (provider: string, action: 'sign_in' | 'sign_out' | 'finish', callbackUrl?: string): Promise<MacAppLending> => {
    const response = await llmConfigApi.post(`/api/model-proxy/${encodeURIComponent(provider)}/mac-app`, { action, ...(callbackUrl ? { callback_url: callbackUrl } : {}) })
    return response.data
  },

  /** "Sign in once on this server" for one of your own accounts: GET reads it, sign_in starts the link-and-code sign-in. */
  getServerLogin: async (connectionId: string): Promise<ServerLoginState> => {
    const response = await llmConfigApi.get(`/api/provider-connections/${encodeURIComponent(connectionId)}/server-login`)
    return response.data
  },
  startServerLogin: async (connectionId: string): Promise<ServerLoginState> => {
    const response = await llmConfigApi.post(`/api/provider-connections/${encodeURIComponent(connectionId)}/server-login`, { action: 'sign_in' })
    return response.data
  },

  /** On the Mac: moves this account's Codex login to a connected server (one copy, used by the Mac and online agents). */
  moveLoginToServer: async (connectionId: string, server: string): Promise<{ signed_in_as?: string; server?: string }> => {
    const response = await llmConfigApi.post(`/api/provider-connections/${encodeURIComponent(connectionId)}/move-to-server`, { server })
    return response.data
  },

  /** Admin + owner: promotes a personal server_login account into the server's company account and enables Mac app sharing. */
  promoteProviderConnectionToCompany: async (connectionId: string): Promise<PromoteServerLoginResult> => {
    const response = await llmConfigApi.post(`/api/provider-connections/${encodeURIComponent(connectionId)}/promote-to-company`)
    return response.data
  },

  /** Runs the CLI's own logout in the account's HOME. For company accounts, can also stop Mac app sharing and clear admin-saved keys. */
  signOutProviderAccount: async (
    connectionId: string,
    opts?: { include_mac_app?: boolean; clear_saved_key?: boolean },
  ): Promise<SignOutAccountResult> => {
    const response = await llmConfigApi.post(`/api/provider-connections/${encodeURIComponent(connectionId)}/sign-out`, opts ?? {})
    return response.data ?? { signed_out: true }
  },

  getProviderSetup: async (sessionId: string): Promise<ProviderSetupSession> => {
    const response = await llmConfigApi.get(`/api/provider-setup/sessions/${encodeURIComponent(sessionId)}`)
    return response.data.session
  },

  cancelProviderSetup: async (sessionId: string): Promise<void> => {
    await llmConfigApi.delete(`/api/provider-setup/sessions/${encodeURIComponent(sessionId)}`)
  },

  getProviderSetupStreamUrl: (sessionId: string): string => {
    const httpBase = getApiBaseUrl() || (typeof window !== 'undefined' ? window.location.origin : '')
    const url = new URL(`/api/provider-setup/sessions/${encodeURIComponent(sessionId)}/stream`, httpBase.replace(/^http/i, 'ws'))
    const token = getAuthToken()
    if (token) url.searchParams.set('token', token)
    return url.toString()
  },

  // Load published LLMs from the workspace config folder
  getPublishedLLMs: async (): Promise<SavedLLM[]> => {
    const response = await llmConfigApi.get('/api/published-llms')
    return response.data
  },

  // Save published LLMs to the workspace config folder
  savePublishedLLMs: async (llms: SavedLLM[]): Promise<{ status: string }> => {
    const response = await llmConfigApi.put('/api/published-llms', llms)
    return response.data
  },
}

export default llmConfigService
