import { readChat, clearChatAccess } from './chatAccess'
import { randomUUID } from '../utils/randomUUID'
import type {
  AgentGroupEdit,
  AgentGroupsResponse,
  WorkspaceNavigationItem as WireWorkspaceNavigationItem,
} from '../generated/sidebar'
import { admissionWindowHeaders } from '../utils/chatDeliveryTelemetry'
import { isStandaloneWebApp } from '../utils/phoneShortCode'
console.log('Cache bust: 2026-02-08-150000');
import { folderConnection, remoteProjectConnection, remoteRequestConnection } from '../utils/remoteSessions'
import axios from 'axios'
import { assertChatIdentityCurrent, captureChatIdentity, onChatIdentityInvalidate } from '../utils/chatIdentity'
import { createRequestCoalescer } from './requestCoalescer'
import type { AxiosInstance, InternalAxiosRequestConfig } from 'axios'

declare module 'axios' {
  /** connection: send this request to one of this Mac's connections (a server project opened in place, #3383). */
  interface AxiosRequestConfig { chatIdentityGeneration?: number; skipSessionContext?: boolean; connection?: string }
}

export interface ChatRequestContext {
  submissionId?: string
  submittedAtClientTime?: string
  continuation?: boolean
  identity?: number
  queuedDelivery?: boolean
  dictated?: boolean
}

function chatRequestConfig(sessionId?: string, context: ChatRequestContext = {}) {
  const generation = context.identity ?? captureChatIdentity()
  assertChatIdentityCurrent(generation)
  return {
    chatIdentityGeneration: generation,
    headers: {
      ...(sessionId ? { 'X-Session-ID': sessionId } : {}),
      'X-Chat-Input': 'composer',
      'Idempotency-Key': context.submissionId || randomUUID(),
      ...(context.submittedAtClientTime ? { 'X-Client-Submitted-At': context.submittedAtClientTime } : {}),
      ...(context.continuation ? { 'X-Conversation-Continuation': 'true' } : {}),
      ...(context.queuedDelivery ? { 'X-Queued-Chat-Delivery': 'true' } : {}),
      ...(context.dictated ? { 'X-Chat-Dictated': 'true' } : {}),
    },
  }
}
import { useChatStore } from '../stores/useChatStore'
import { useModeStore } from '../stores/useModeStore'
import { getRawActiveWorkspaceId } from '../stores/useWorkspaceConnectionStore'
import { GATEWAY_LOGIN_HEADER, gatewayLoginTarget, redirectToGatewayLogin } from '../utils/gatewayAuth'
import { apiTimingPathFor, recordApiTiming, sanitizeApiBody } from '../utils/apiTiming'
import { retryUncertainChatSubmission } from './uncertainSubmissionRetry'
import { retryTurnRunningSubmission } from './turnRunningRetry'
import { configureChatDeliveryTelemetryTransport } from '../utils/chatDeliveryTelemetry'
import type { FileTreeVisibility, PresetLLMConfig, AgentQueryRequest, AgentQueryResponse, AgentProfileChatRequest, AgentProfileConversationRequest, AgentProfileConversationResponse, AgentProfileSideChat, AgentProfileChatModel, AgentProfileEffectiveChatModel, ChatAccessMode, ChatContextPartResponse, ChatContextResponse, ChatContextView, SharedProjectFileEntry, SharedProjectSummary, CodeAdminAuditEntry, GetEventsResponse, PollingEvent, TerminalEventsResponse, MCPServerConfig, ChatHistoryConversation, ChatHistorySession, ChatHistoryCleanupResult, WorkflowConstantsResponse, WorkflowSelectedOptions, GetActiveSessionsResponse, HeaderSummaryResponse, ReconnectSessionResponse, SessionStatusResponse, SessionBackgroundWorkResponse, HumanFeedbackResponse, RunFoldersResponse, RunMetadataModels, VariableGroupsResponse, SlackConfigRequest, SlackConfigResponse, SlackConnection, SlackConnectionRequest, SlackConnectionsResponse, SlackUsableBot, SlackUsableBotsResponse, SlackTargetSettings, SlackPlatformBotSettings, SlackBotChannelsResponse, ProjectSlackSelectionResponse, SlackTestResponse, SlackTestReplyResponse, GmailConnection, GmailConnectionRequest, GmailConnectionsResponse, GmailOAuthClient, GmailOAuthClientsResponse, GmailAuthStatus, GmailTestResponse, ExecutionLogsResponse, WorkflowCostsResponse, WorkspaceStateResponse, CapabilitiesResponse, ListWorkflowManifestsResponse, GetWorkflowManifestResponse, CreateWorkflowManifestRequest, UpdateWorkflowManifestRequest, DuplicateWorkflowManifestRequest, RunningWorkflowInfo, CostSummary, CostOverview, NotificationPreference, ListTerminalsResponse, TerminalSnapshot, StartRestoredTerminalRequest, StartRestoredTerminalResponse, WorkflowCapabilities, WhatsAppRoute, WhatsAppStatus, WorkFolderGrant, WorkFolderListResponse, WorkFolderAddRequest } from './api-types'

// Re-export types for other components to use
export type {
  AgentQueryRequest,
  AgentQueryResponse,
  AgentProfileChatRequest,
  AgentProfileConversationRequest,
  AgentProfileConversationResponse,
  AgentProfileSideChat,
  AgentProfileChatModel,
  AgentProfileEffectiveChatModel,
  GetEventsResponse,
  MCPServerConfig,
  ChatSession,
  ListChatSessionsResponse,
  GetSessionEventsResponse,
  CreateChatSessionRequest,
  UpdateChatSessionRequest,
  WorkflowConstantsResponse,
  GetActiveSessionsResponse,
  ReconnectSessionResponse,
  SessionStatusResponse,
  HumanFeedbackResponse,
  RunFoldersResponse,
  ExecutionLogsResponse,
  StepExecutionLogs,
  ValidationLog,
  ExecutionAttemptLog,
  FileTreeVisibility,
  WorkFolderGrant,
  WorkFolderListResponse,
  WorkFolderAddRequest,
} from './api-types'

type RuntimeConfig = {
  apiBaseUrl?: string
  workspaceApiBaseUrl?: string
  desktopAppOnly?: boolean | string
  cdpEnabled?: boolean | string
}

export interface CdpCheckResult {
  connected: boolean
  error?: string
  browser?: string
  endpoint?: string
  source?: 'workspace' | 'agent'
}

type AppWindow = Window & {
  __APP_RUNTIME_CONFIG__?: RuntimeConfig
  __logged_apiBaseUrl?: boolean
  __logged_workspaceApiBaseUrl?: boolean
  electronAPI?: {
    getApiBaseUrl?: () => string
    getWorkspaceApiBaseUrl?: () => string
  }
}

type RuntimeRetriableRequestConfig = InternalAxiosRequestConfig & {
  __runtimeConfigRetried?: boolean
}

type TimedRequestConfig = InternalAxiosRequestConfig & {
  __requestStartedAt?: number
}

function markRequestStart(config: TimedRequestConfig): TimedRequestConfig {
  config.__requestStartedAt = performance.now()
  return config
}

function recordResponseTiming(config: TimedRequestConfig | undefined, status: number | 'error', responseData?: unknown) {
  if (!config || config.__requestStartedAt === undefined) return
  recordApiTiming({
    method: (config.method || 'get').toUpperCase(),
    path: apiTimingPathFor(config.url, config.baseURL),
    status,
    durationMs: performance.now() - config.__requestStartedAt,
    timestamp: Date.now(),
    requestParams: sanitizeApiBody(config.params),
    requestBody: sanitizeApiBody(config.data),
    responseBody: sanitizeApiBody(responseData),
  })
}

// Resolve API base URL: use build-time env if set; otherwise fallback based on mode
function getRuntimeConfig(): RuntimeConfig {
  if (typeof window === 'undefined') return {}
  return (window as AppWindow).__APP_RUNTIME_CONFIG__ || {}
}

let runtimeConfigRefreshPromise: Promise<boolean> | null = null

async function refreshRuntimeConfigFromScript(): Promise<boolean> {
  if (typeof window === 'undefined') return false
  if (runtimeConfigRefreshPromise) return runtimeConfigRefreshPromise

  runtimeConfigRefreshPromise = (async () => {
    try {
      const response = await fetch(`/runtime-config.js?t=${Date.now()}`, { cache: 'no-store' })
      if (!response.ok) return false

      const text = await response.text()
      const apiBaseUrl = text.match(/apiBaseUrl:\s*["']([^"']+)["']/)?.[1]
      const workspaceApiBaseUrl = text.match(/workspaceApiBaseUrl:\s*["']([^"']+)["']/)?.[1]
      const desktopAppOnlyMatch = text.match(/desktopAppOnly:\s*(true|false|["'][^"']+["'])/)
      const desktopAppOnlyRaw = desktopAppOnlyMatch?.[1]
      const desktopAppOnly = desktopAppOnlyRaw
        ? desktopAppOnlyRaw.replace(/^["']|["']$/g, '')
        : undefined
      const cdpEnabledMatch = text.match(/cdpEnabled:\s*(true|false|["'][^"']+["'])/)
      const cdpEnabledRaw = cdpEnabledMatch?.[1]
      const cdpEnabled = cdpEnabledRaw
        ? cdpEnabledRaw.replace(/^["']|["']$/g, '')
        : undefined
      if (!apiBaseUrl && !workspaceApiBaseUrl && desktopAppOnly === undefined && cdpEnabled === undefined) return false

      const previous = getRuntimeConfig()
      const next: RuntimeConfig = {
        ...previous,
        ...(apiBaseUrl ? { apiBaseUrl } : {}),
        ...(workspaceApiBaseUrl ? { workspaceApiBaseUrl } : {}),
        ...(desktopAppOnly !== undefined ? { desktopAppOnly: desktopAppOnly === 'true' } : {}),
        ...(cdpEnabled !== undefined ? { cdpEnabled: cdpEnabled === 'true' } : {}),
      }
      const changed =
        next.apiBaseUrl !== previous.apiBaseUrl ||
        next.workspaceApiBaseUrl !== previous.workspaceApiBaseUrl ||
        next.desktopAppOnly !== previous.desktopAppOnly ||
        next.cdpEnabled !== previous.cdpEnabled

      ;(window as AppWindow).__APP_RUNTIME_CONFIG__ = next
      if (changed) {
        ;(window as AppWindow).__logged_apiBaseUrl = false
        ;(window as AppWindow).__logged_workspaceApiBaseUrl = false
        console.info('[api-config] runtime-config refreshed', { previous, next })
      }
      return changed
    } catch {
      return false
    } finally {
      runtimeConfigRefreshPromise = null
    }
  })()

  return runtimeConfigRefreshPromise
}

function isTruthyRuntimeFlag(value: boolean | string | undefined): boolean {
  if (typeof value === 'boolean') return value
  if (typeof value === 'string') return value.toLowerCase() === 'true'
  return false
}

export function isDesktopAppOnlyMode(): boolean {
  const runtime = getRuntimeConfig()
  if (runtime.desktopAppOnly !== undefined) {
    return isTruthyRuntimeFlag(runtime.desktopAppOnly)
  }
  return isTruthyRuntimeFlag(import.meta.env.VITE_DESKTOP_APP_ONLY_UI)
}

function logResolvedUrlOnce(key: string, payload: Record<string, unknown>) {
  if (typeof window === 'undefined') return
  const appWindow = window as AppWindow
  if (key === 'workspaceApiBaseUrl') {
    if (appWindow.__logged_workspaceApiBaseUrl) return
    appWindow.__logged_workspaceApiBaseUrl = true
  } else {
    if (appWindow.__logged_apiBaseUrl) return
    appWindow.__logged_apiBaseUrl = true
  }
  console.info(`[api-config] ${key}`, payload)
}

// Saved server credentials are available only through the desktop backend.
// Ordinary local calls keep their existing development proxy/runtime routing.
export function getDesktopApiBaseUrl(): string {
  return window.electronAPI?.getDesktopApiBaseUrl?.() || getLocalApiBaseUrl()
}

const desktopAppWindow = () => typeof window !== 'undefined' && Boolean(window.electronAPI)

export function getApiBaseUrl(): string {
  const id = getRawActiveWorkspaceId()
  return id === 'local' ? getLocalApiBaseUrl() : `${getDesktopApiBaseUrl()}/api/connections/${id}`
}

/** One of this Mac's connections: the local app itself, or a server through this Mac's saved sign-in. */
export function connectionApiBase(id: string): string {
  return id === 'local' ? getLocalApiBaseUrl() : `${getDesktopApiBaseUrl()}/api/connections/${encodeURIComponent(id)}`
}

export function getLocalApiBaseUrl(): string {
  const runtime = getRuntimeConfig()
  if (typeof runtime.apiBaseUrl === 'string') {
    logResolvedUrlOnce('apiBaseUrl', { source: 'runtime-config', resolved: runtime.apiBaseUrl, runtime })
    return runtime.apiBaseUrl
  }


  // Use Electron API if available
  if (typeof window !== 'undefined' && (window as AppWindow).electronAPI?.getApiBaseUrl) {
    const resolved = (window as AppWindow).electronAPI!.getApiBaseUrl!()
    logResolvedUrlOnce('apiBaseUrl', { source: 'electron', resolved, runtime })
    return resolved
  }


  const env = import.meta.env.VITE_API_BASE_URL
  if (env) {
    logResolvedUrlOnce('apiBaseUrl', { source: 'vite-env', resolved: env, runtime })
    return env
  }
  // Only fallback to localhost:8000 in DEV mode
  if (import.meta.env.DEV) {
    const resolved = 'http://localhost:8000'
    logResolvedUrlOnce('apiBaseUrl', { source: 'dev-fallback', resolved, runtime })
    return resolved
  }
  // In production (including preview/docker), use relative path (same origin)
  logResolvedUrlOnce('apiBaseUrl', { source: 'relative-origin', resolved: '', runtime })
  return ''
}

function getWorkspaceApiBaseUrl(): string {
  if (getRawActiveWorkspaceId() !== 'local') return `${getApiBaseUrl()}/api/wp`

  const runtime = getRuntimeConfig()
  if (runtime.workspaceApiBaseUrl) {
    logResolvedUrlOnce('workspaceApiBaseUrl', { source: 'runtime-config', resolved: runtime.workspaceApiBaseUrl, runtime })
    return runtime.workspaceApiBaseUrl
  }

  // Use Electron API if available
  if (typeof window !== 'undefined' && (window as AppWindow).electronAPI?.getWorkspaceApiBaseUrl) {
    const resolved = (window as AppWindow).electronAPI!.getWorkspaceApiBaseUrl!()
    logResolvedUrlOnce('workspaceApiBaseUrl', { source: 'electron', resolved, runtime })
    return resolved
  }

  const env = import.meta.env.VITE_WORKSPACE_API_URL
  if (env) {
    logResolvedUrlOnce('workspaceApiBaseUrl', { source: 'vite-env', resolved: env, runtime })
    return env
  }
  if (typeof window !== 'undefined' && window.location.hostname !== 'localhost') {
    const resolved = `${window.location.origin}/api/wp`
    logResolvedUrlOnce('workspaceApiBaseUrl', { source: 'origin-proxy', resolved, runtime })
    return resolved
  }
  // Through the agent server's /api/wp proxy: the workspace service itself
  // requires a token the browser never holds.
  const resolved = `${getApiBaseUrl().replace(/\/+$/, '')}/api/wp`
  logResolvedUrlOnce('workspaceApiBaseUrl', { source: 'dev-fallback', resolved, runtime })
  return resolved
}

const API_BASE_URL = getApiBaseUrl()
export { API_BASE_URL }

/** The other connection a request goes to when it names a project, chat or folder opened in place from there
 * (#3383), else undefined (this window's own server). */
function projectServer(config: { connection?: string; url?: string; params?: unknown; headers?: unknown; data?: unknown }): string | undefined {
  const remote = config.connection ?? remoteRequestConnection(config)
  return remote && remote !== getRawActiveWorkspaceId() ? remote : undefined
}

/** Every API client of this window's server follows the same rule (a Crew's files, functions, schedules, skills…), so
 * a server project's screens read and write its own server. It is registered when the client is made, before the
 * client's own interceptors: axios runs request interceptors last-registered first, so this one sees the base they set. */
function followProjectServer(instance: AxiosInstance) {
  // A test's stand-in client may have no interceptors.
  instance?.interceptors?.request?.use?.(config => {
    if (/^[a-z]+:\/\//i.test(config.url || '') || config.baseURL !== getApiBaseUrl()) return config
    const remote = projectServer(config)
    if (remote) { config.connection = remote; config.baseURL = connectionApiBase(remote) }
    return config
  })
}
// Clients that call axios directly with this server's base (src/api/*), and every client made with axios.create.
followProjectServer(axios)
if (typeof axios?.create === 'function') {
  const createClient = axios.create.bind(axios)
  axios.create = (config => { const instance = createClient(config); followProjectServer(instance); return instance }) as typeof axios.create
}

/** A full address on this window's server for a raw fetch, or on a server project's own server when the path is one of
 * its folders (#3383). */
export function apiUrlForPath(route: string, workspacePath?: string): string {
  const remote = workspacePath ? folderConnection(workspacePath) : undefined
  return `${remote && remote !== getRawActiveWorkspaceId() ? connectionApiBase(remote) : getApiBaseUrl()}${route}`
}
/** This window's server, or a server project's own server while it is open in place (#3383): for the streams a
 * project opens itself, such as its Terminal. */
export function projectApiBase(projectId?: string | null): string {
  const remote = remoteProjectConnection(projectId)
  return remote && remote !== getRawActiveWorkspaceId() ? connectionApiBase(remote) : getApiBaseUrl()
}
export const WORKSPACE_API_BASE_URL = getWorkspaceApiBaseUrl()

export type ToolChanges = { added: string[]; removed: string[]; reload_requested: boolean }

// A server without the tool-changes endpoint (an older laptop backend) can answer with something else; show nothing then.
function toolChanges(data: unknown): ToolChanges {
  const value = (data && typeof data === 'object' ? data : {}) as Partial<ToolChanges>
  return {
    added: Array.isArray(value.added) ? value.added : [],
    removed: Array.isArray(value.removed) ? value.removed : [],
    reload_requested: value.reload_requested === true,
  }
}

const api = axios.create({
  baseURL: API_BASE_URL,
  headers: {
    'Content-Type': 'application/json',
  },
})

// Uses the same authenticated transport as chat; opaque binding tokens stay in
// memory and are never placed in URLs, localStorage or presentation events.
export async function workflowUIControl(session: string, body: Record<string, unknown>): Promise<unknown> {
  const response = await api.post(`/api/sessions/${encodeURIComponent(session)}/ui-control`, body)
  return response.data
}

const DEDUPED_GET_REUSE_MS = 1000
const dedupedGetRequests = new Map<string, { promise: Promise<unknown>; expiresAt: number }>()

// First durable chat page on open; "Load earlier messages" pages backwards.
export const DURABLE_CHAT_FIRST_PAGE_LIMIT = 100

// Compact interactive-chat restore (view=messages): the latest turn complete,
// older turns as messages only. The limit counts messages, not events: the
// first load takes about two dozen exchanges beyond the whole latest turn,
// older pages about fifty messages, and neither ever splits a turn.
export const COMPACT_CHAT_FIRST_PAGE_MESSAGES = 40
export const COMPACT_CHAT_OLDER_PAGE_MESSAGES = 50

export function workflowManifestKey(workspacePath: string): string {
  return `workflow-manifest:${workspacePath}`
}

export function invalidateDedupedGet(key: string): void {
  const suffix = `\x00${key}`
  for (const existingKey of Array.from(dedupedGetRequests.keys())) {
    if (existingKey === key || existingKey.endsWith(suffix)) dedupedGetRequests.delete(existingKey)
  }
}

/** Drops every shared GET whose key starts with prefix (after a write). */
export function invalidateDedupedGetPrefix(prefix: string): void {
  for (const key of Array.from(dedupedGetRequests.keys())) {
    const sep = key.indexOf('\x00')
    const raw = sep >= 0 ? key.slice(sep + 1) : key
    if (raw.startsWith(prefix)) dedupedGetRequests.delete(key)
  }
}

/**
 * Shares one in-flight GET between callers asking for the same key at the
 * same time (and for DEDUPED_GET_REUSE_MS after it succeeds), so panels that
 * load together on page open do not each hit the server.
 */
export function dedupedGet<T>(key: string, request: () => Promise<T>): Promise<T> {
  const scopedKey = `${captureChatIdentity()}\x00${key}`
  const now = Date.now()
  const existing = dedupedGetRequests.get(scopedKey)
  if (existing && (existing.expiresAt === 0 || existing.expiresAt > now)) {
    return existing.promise as Promise<T>
  }

  let succeeded = false
  const promise = request()
    .then(result => {
      succeeded = true
      return result
    })
    .finally(() => {
      const current = dedupedGetRequests.get(scopedKey)
      if (!current || current.promise !== promise) return

      if (!succeeded) {
        dedupedGetRequests.delete(scopedKey)
        return
      }

      current.expiresAt = Date.now() + DEDUPED_GET_REUSE_MS
      window.setTimeout(() => {
        const latest = dedupedGetRequests.get(scopedKey)
        if (latest?.promise === promise && latest.expiresAt <= Date.now()) {
          dedupedGetRequests.delete(scopedKey)
        }
      }, DEDUPED_GET_REUSE_MS + 50)
    })

  dedupedGetRequests.set(scopedKey, { promise, expiresAt: 0 })
  return promise
}

export const workspaceApi = axios.create({
  baseURL: WORKSPACE_API_BASE_URL,
})

function shouldRefreshRuntimeConfig(error: unknown): boolean {
  if (!axios.isAxiosError(error)) return false
  if (error.response) return false
  return error.code === 'ERR_NETWORK' || error.code === 'ECONNABORTED' || error.request
}

async function retryWithFreshRuntimeConfig(
  instance: AxiosInstance,
  error: unknown,
  resolveBaseUrl: () => string
) {
  if (!shouldRefreshRuntimeConfig(error) || !axios.isAxiosError(error) || !error.config) {
    return Promise.reject(error)
  }

  const config = error.config as RuntimeRetriableRequestConfig
  if (config.__runtimeConfigRetried) {
    return Promise.reject(error)
  }

  const oldBaseUrl = String(config.baseURL || '')
  const changed = await refreshRuntimeConfigFromScript()
  const nextBaseUrl = resolveBaseUrl()
  if (!changed || !nextBaseUrl || nextBaseUrl === oldBaseUrl) {
    return Promise.reject(error)
  }

  config.__runtimeConfigRetried = true
  config.baseURL = nextBaseUrl
  return instance(config)
}

// --- Session ID Management ---
// Session IDs are now stored per-tab in useChatStore, not globally
// This function gets the session ID from the active tab
export function getSessionId(): string {
  const activeTab = useChatStore.getState().getActiveTab()

  if (activeTab?.sessionId) {
    return activeTab.sessionId
  }

  // If no active tab or tab has no session ID, generate a new one for the tab
  if (activeTab) {
    const newSessionId = randomUUID()
    useChatStore.getState().updateTabSessionId(activeTab.tabId, newSessionId)
    console.log(`[API] Generated new session ID for tab ${activeTab.tabId}: ${newSessionId}`)
    return newSessionId
  }

  // Fallback: generate a temporary session ID
  // In workflow mode, it's normal to not have an active tab until a phase is started
  // Only warn in multi-agent mode where tabs should always exist
  const selectedModeCategory = useModeStore.getState().selectedModeCategory
  if (selectedModeCategory === 'multi-agent') {
    console.warn('[API] No active tab - generating temporary session ID')
  }
  return randomUUID()
}

export function resetSessionId(): void {
  // Reset session ID for the active tab by setting it to empty string
  // Note: The tab's sessionId field is string | null, but updateTabSessionId may expect string
  // We'll clear it by setting to empty string or handle it differently
  const activeTab = useChatStore.getState().getActiveTab()
  if (activeTab) {
    // Generate a new session ID instead of null to avoid type issues
    const newSessionId = randomUUID()
    useChatStore.getState().updateTabSessionId(activeTab.tabId, newSessionId)
    console.log(`[API] Reset session ID for tab ${activeTab.tabId} - generated new: ${newSessionId}`)
  }
}

export function setSessionId(sessionId: string): void {
  // Set session ID for the active tab
  const activeTab = useChatStore.getState().getActiveTab()
  if (activeTab) {
    useChatStore.getState().updateTabSessionId(activeTab.tabId, sessionId)
    console.log(`[API] Set session ID for tab ${activeTab.tabId}: ${sessionId}`)
  } else {
    console.warn('[API] No active tab - cannot set session ID')
  }
}

// Observer ID management removed - no longer needed

// --- Auth token management ---
const AUTH_TOKEN_KEY = 'auth_token'
const authTokenListeners = new Set<(token: string | null) => void>()

export function onAuthTokenChange(cb: (token: string | null) => void): () => void {
  authTokenListeners.add(cb)
  return () => { authTokenListeners.delete(cb) }
}

function notifyAuthTokenChange(token: string | null): void {
  for (const cb of [...authTokenListeners]) {
    try { cb(token) } catch (error) { console.error('[auth] token listener failed:', error) }
  }
}

export function getAuthToken(): string | null {
  // Every desktop request authenticates the local owner. Only the backend
  // substitutes a saved remote session, after checking the app proof.
  return localStorage.getItem(AUTH_TOKEN_KEY)
}
export function setAuthToken(token: string): void {
  localStorage.setItem(AUTH_TOKEN_KEY, token)
  notifyAuthTokenChange(token)
}
export function clearAuthToken(): void {
  if (getRawActiveWorkspaceId() === 'local') {
    localStorage.removeItem(AUTH_TOKEN_KEY)
    notifyAuthTokenChange(null)
  }
}

// --- Axios request interceptor to inject session ID and auth token ---
// Only adds session ID if not already provided in headers
api.interceptors.request.use((config) => {
  if (config.chatIdentityGeneration !== undefined) assertChatIdentityCurrent(config.chatIdentityGeneration)
  config.baseURL = getApiBaseUrl()
  config.headers = config.headers || {}
  Object.assign(config.headers, admissionWindowHeaders())
  // A Team member's chat or a server project shown in the Mac app talks to its server (utils/remoteSessions.ts).
  // Those go through the Mac app's own address (getDesktopApiBaseUrl), which carries the app proof the connection proxy
  // requires; the local base refused them (owner, 10 Nov: a teammate's chat said "Could not load this conversation").
  const remote = projectServer(config)
  if (remote) {
    config.connection = remote
    config.baseURL = connectionApiBase(remote)
  }
  // The desktop app shows the person's own Mac theme on every server (owner, 20 Nov, #3400): reading and saving the
  // look stay on this Mac, so opening another server's project no longer switches to that server's theme.
  if (config.url?.startsWith('/api/appearance') && desktopAppWindow()) config.baseURL = getLocalApiBaseUrl()

  // Only add session ID if not already provided
  if (!config.skipSessionContext && config.headers['X-Session-ID'] !== false && !config.headers['X-Session-ID']) {
    config.headers['X-Session-ID'] = getSessionId()
  }

  // Add auth token if available
  const authToken = getAuthToken()
  if (authToken && !config.headers['Authorization']) {
    config.headers['Authorization'] = `Bearer ${authToken}`
  }

  if (isStandaloneWebApp() && !config.headers['X-AgentWorks-Display']) {
    config.headers['X-AgentWorks-Display'] = 'standalone'
  }

  return markRequestStart(config)
}, error => { throw error }, { synchronous: true })

// --- Axios response interceptor to handle 401 errors ---
// Only clear the auth token when the *token itself* is rejected as expired/invalid.
// Clearing on every 401 is a footgun: a single transient 401 from any endpoint (e.g.
// a race where a request fires before the token is attached) wipes localStorage, and
// every subsequent request goes out with no Authorization header → infinite 401 loop
// until the user hard-refreshes and re-logs in.
function is401DueToBadToken(error: unknown): boolean {
  if (!error || typeof error !== 'object') return false
  const e = error as { response?: { status?: number; data?: { error?: string } } }
  if (e.response?.status !== 401) return false
  const msg = (e.response.data?.error || '').toLowerCase()
  return msg.includes('expired') || msg.includes('invalid')
}

function redirectOnGatewayAuthenticationRequired(error: unknown): boolean {
  if (!error || typeof error !== 'object') return false
  const response = (error as { response?: { status?: number; headers?: Record<string, unknown> & { get?: (name: string) => unknown } } }).response
  const headers = response?.headers
  const headerValue = headers?.get?.(GATEWAY_LOGIN_HEADER) ?? headers?.[GATEWAY_LOGIN_HEADER.toLowerCase()]
  return redirectToGatewayLogin(gatewayLoginTarget(response?.status, headerValue))
}

api.interceptors.response.use(
  (response) => {
    recordResponseTiming(response.config as TimedRequestConfig, response.status, response.data)
    // The server renews a sign-in that is in use; keep the one it sends (never from a proxied remote server).
    const renewed = response.headers?.['x-renewed-token']
    if (typeof renewed === 'string' && renewed && !response.config.connection && response.config.headers?.Authorization === `Bearer ${getAuthToken()}`) {
      setAuthToken(renewed)
    }
    return response
  },
  async (error) => {
    if (axios.isAxiosError(error)) {
      recordResponseTiming(error.config as TimedRequestConfig, error.response?.status ?? 'error', error.response?.data)
    }
    if (error.config?.headers?.Authorization && error.config.headers.Authorization !== `Bearer ${getAuthToken()}`) return Promise.reject(error)
    if (redirectOnGatewayAuthenticationRequired(error)) return Promise.reject(error)
    // Another server refusing its saved sign-in never signs this window out (the menu offers "Sign in again").
    if (is401DueToBadToken(error) && !error.config?.connection && error.config?.headers?.Authorization === `Bearer ${getAuthToken()}`) {
      clearAuthToken()
    }
    try {
      return await retryUncertainChatSubmission(api, error)
    } catch {
      // Not an uncertain-submission retry (or retries exhausted): fall through.
    }
    try {
      return await retryTurnRunningSubmission(api, error)
    } catch {
      // Not a turn_running retry (or retries exhausted): fall through.
    }
    try {
      return await retryWithFreshRuntimeConfig(api, error, getApiBaseUrl)
    } catch {
      // Fall through to the original rejection so callers keep the real error.
    }
    return Promise.reject(error)
  }
)

configureChatDeliveryTelemetryTransport(async batch => {
  await api.post('/api/client-telemetry/chat-delivery', batch, {
    headers: { 'X-Session-ID': batch.events[0]?.session_id || '' },
    timeout: 5000,
  })
})

// Helper to extract user ID from JWT token
function getUserIdFromToken(token: string): string | null {
  try {
    // JWT format: header.payload.signature
    const parts = token.split('.')
    if (parts.length !== 3) return null

    // Decode payload (base64url)
    const payload = JSON.parse(atob(parts[1].replace(/-/g, '+').replace(/_/g, '/')))
    return payload.user_id || payload.sub || null
  } catch {
    return null
  }
}

// --- Workspace API interceptors for auth ---
workspaceApi.interceptors.request.use((config) => {
  config.baseURL = getWorkspaceApiBaseUrl()
  // A server project's files open in place, through this Mac's sign-in to its server (#3383).
  const remote = projectServer(config)
  if (remote) {
    config.connection = remote
    config.baseURL = `${connectionApiBase(remote).replace(/\/+$/, '')}/api/wp`
  }
  config.headers = config.headers || {}
  Object.assign(config.headers, admissionWindowHeaders())

  // Add auth token if available
  const authToken = getAuthToken()
  if (authToken && !config.headers['Authorization']) {
    config.headers['Authorization'] = `Bearer ${authToken}`

    // Extract user ID from JWT and add X-User-ID header for workspace API
    // Workspace API doesn't parse JWT - it needs X-User-ID header for per-user folder isolation
    const userId = getUserIdFromToken(authToken)
    if (userId && !config.headers['X-User-ID']) {
      config.headers['X-User-ID'] = userId
    }
  }

  if (isStandaloneWebApp() && !config.headers['X-AgentWorks-Display']) {
    config.headers['X-AgentWorks-Display'] = 'standalone'
  }

  return markRequestStart(config)
}, error => { throw error }, { synchronous: true })

workspaceApi.interceptors.response.use(
  (response) => {
    recordResponseTiming(response.config as TimedRequestConfig, response.status, response.data)
    return response
  },
  async (error) => {
    if (axios.isAxiosError(error)) {
      recordResponseTiming(error.config as TimedRequestConfig, error.response?.status ?? 'error', error.response?.data)
    }
    if (error.config?.headers?.Authorization && error.config.headers.Authorization !== `Bearer ${getAuthToken()}`) return Promise.reject(error)
    if (redirectOnGatewayAuthenticationRequired(error)) return Promise.reject(error)
    if (is401DueToBadToken(error) && !error.config?.connection && error.config?.headers?.Authorization === `Bearer ${getAuthToken()}`) {
      clearAuthToken()
    }
    try {
      return await retryWithFreshRuntimeConfig(workspaceApi, error, getWorkspaceApiBaseUrl)
    } catch {
      // Fall through to the original rejection so callers keep the real error.
    }
    return Promise.reject(error)
  }
)

const coalesceRuntimeRead = createRequestCoalescer()
const RUNTIME_READ_TIMEOUT_MS = 15_000
// /api/terminals is intentionally disabled outside developer runtime
// diagnostics. Remember that capability result so normal product surfaces do
// not keep polling a route that is unavailable by design.
let runtimeTerminalDiagnosticsUnavailable = false

// A browser upload's chunks: fixed size (the server checks each by its hash), at most about 4 MB per request.
const UPLOAD_CHUNK_BYTES = 256 * 1024
const UPLOAD_CHUNKS_PER_REQUEST = 15

// Chunks on the wire: each one's 32-byte sha256, a 4-byte big-endian length, the bytes.
function uploadFrames(pieces: { id: string; data: Uint8Array }[]): Uint8Array {
  const frames = new Uint8Array(pieces.reduce((total, piece) => total + 36 + piece.data.length, 0))
  let at = 0
  for (const piece of pieces) {
    piece.id.match(/../g)?.forEach((pair, index) => { frames[at + index] = parseInt(pair, 16) })
    new DataView(frames.buffer).setUint32(at + 32, piece.data.length)
    frames.set(piece.data, at + 36)
    at += 36 + piece.data.length
  }
  return frames
}

export interface ChatCompactionSummary {
  at: string
  provider: string
  kind: 'summary' | 'kept_messages'
  text?: string
  messages?: string[]
  tokens_before?: number
  tokens_after?: number
}

// One in-flight chat-context read per chat, shared by everyone asking while it is on its way.
const chatContextReads = new Map<string, Promise<ChatContextView>>()

onChatIdentityInvalidate(() => {
  dedupedGetRequests.clear()
  runtimeTerminalDiagnosticsUnavailable = false
  chatContextReads.clear()
})

export const agentApi = {
  // Observer APIs removed - no longer needed

  // Get events for a session
  // Supports both forward polling (sinceIndex) and backward pagination (limit/offset)
  getSessionEvents: async (
    sessionId: string,
    sinceIndex?: number,
    options?: {
      limit?: number
      offset?: number
      // The normal chat working set omits detailed child transcripts. The
      // terminal Conversation view needs the complete page, then scopes it
      // locally to the selected terminal before rendering.
      workingSet?: 'session' | 'all'
      durableChat?: boolean
      syncNativeTranscript?: boolean
      beforeSequence?: number
      // Opt in to the compact chat view (older turns as messages only).
      compactView?: boolean
      workspacePath?: string
    }
  ): Promise<GetEventsResponse> => {
    const params: Record<string, string | number> = {}
    if (options?.workingSet !== 'all') params.working_set = 'session'
    if (options?.durableChat) params.durable_chat = 1
    if (options?.syncNativeTranscript) params.sync_native_transcript = 1
    if (options?.beforeSequence !== undefined) params.before_sequence = options.beforeSequence
    if (options?.compactView) params.view = 'messages'
    if (options?.workspacePath) params.workspace_path = options.workspacePath

    // Forward polling mode: use sinceIndex
    if (sinceIndex !== undefined && sinceIndex >= -1) {
      params.since = options?.durableChat ? Math.max(0, sinceIndex) : sinceIndex
    }
    // Backward pagination mode: use limit/offset
    else if (options?.limit !== undefined || options?.offset !== undefined) {
      if (options.limit !== undefined) {
        params.limit = options.limit
      }
      if (options.offset !== undefined) {
        params.offset = options.offset
      }
    } else {
      throw new Error('Either sinceIndex (for polling) or limit (for pagination) must be provided')
    }

    const response = await readChat(sessionId, () => api.get(`/api/sessions/${sessionId}/events`, {
      params,
      // The visible chat must offer Retry if native-history sync stalls.
      ...(options?.syncNativeTranscript ? { timeout: RUNTIME_READ_TIMEOUT_MS } : {}),
    }))
    return response.data
  },

  // Initial restores use a bounded backward page. `since=0` looks similar but
  // is not equivalent: event index zero legitimately contains the opening
  // user message, so forward polling from zero can omit the very first message
  // while still returning later tools and the answer.
  getRecentSessionEvents: async (sessionId: string): Promise<GetEventsResponse> => {
    return agentApi.getSessionEvents(sessionId, undefined, {
      limit: 300,
      offset: 0,
    })
  },

  getRecentChatEvents: async (sessionId: string, workspacePath?: string, compact = false): Promise<GetEventsResponse> => {
    return agentApi.getSessionEvents(sessionId, undefined, {
      limit: compact ? COMPACT_CHAT_FIRST_PAGE_MESSAGES : DURABLE_CHAT_FIRST_PAGE_LIMIT,
      compactView: compact,
      durableChat: true,
      syncNativeTranscript: true,
      workspacePath,
    })
  },

  // Complete event behind a journal row that was summarized for size.
  getChatArtifact: async (sessionId: string, artifactId: string, workspacePath?: string): Promise<PollingEvent> => {
    const response = await api.get(`/api/sessions/${encodeURIComponent(sessionId)}/chat-artifacts/${encodeURIComponent(artifactId)}`, {
      params: workspacePath ? { workspace_path: workspacePath } : undefined,
    })
    return response.data
  },

  // Refresh needs runtime state and the SSE resume position, not the retained
  // raw event payloads. Durable chat history supplies the visible transcript.
  getSessionEventCursor: async (sessionId: string, workspacePath?: string): Promise<GetEventsResponse> => {
    const response = await readChat(sessionId, () => api.get(`/api/sessions/${sessionId}/events`, {
      params: { cursor_only: 1, durable_chat: 1, ...(workspacePath ? { workspace_path: workspacePath } : {}) },
    }))
    return response.data
  },

  getTerminalEvents: async (
    terminalId: string,
    options: { limit?: number; beforeSequence?: number; afterSequence?: number } = {},
  ): Promise<TerminalEventsResponse> => {
    const params: Record<string, number> = {}
    if (options.limit !== undefined) params.limit = options.limit
    if (options.beforeSequence !== undefined) params.before_sequence = options.beforeSequence
    if (options.afterSequence !== undefined) params.after_sequence = options.afterSequence
    const response = await api.get(`/api/terminals/${encodeURIComponent(terminalId)}/events`, { params })
    return response.data
  },

  listTerminals: async (
    sessionId?: string,
    content: 'none' | 'tail' | 'full' = 'tail',
    options?: { activeOnly?: boolean },
  ): Promise<ListTerminalsResponse> => {
    if (runtimeTerminalDiagnosticsUnavailable) {
      return { terminals: [], total: 0 }
    }
    const params: Record<string, string | number | boolean> = sessionId ? { session_id: sessionId, content } : { content }
    if (options?.activeOnly) params.active_only = 1
    const requestKey = `terminals:${sessionId || '*'}:${content}:${options?.activeOnly ? 'active' : 'all'}`
    return coalesceRuntimeRead(requestKey, async () => {
      try {
        const response = await api.get('/api/terminals', { params, timeout: RUNTIME_READ_TIMEOUT_MS })
        return response.data
      } catch (error) {
        if (axios.isAxiosError(error) && error.response?.status === 404) {
          runtimeTerminalDiagnosticsUnavailable = true
          return { terminals: [], total: 0 }
        }
        throw error
      }
    })
  },

  getTerminal: async (
    terminalId: string,
    options?: { content?: 'stored' | 'screen' | 'history' | 'tmux' | 'deep'; lines?: number; debug?: boolean; debugSource?: string },
  ): Promise<TerminalSnapshot> => {
    const params: Record<string, string | number> = {}
    if (options?.content && options.content !== 'stored') params.content = options.content
    if (options?.lines) params.lines = options.lines
    if (options?.debug) params.debug = 1
    if (options?.debugSource) params.debug_source = options.debugSource
    const response = await api.get(`/api/terminals/${encodeURIComponent(terminalId)}`, { params })
    if (options?.debug) {
      const headers = response.headers || {}
      const debugHeaders = {
        terminal_id: terminalId,
        source: options.debugSource,
        request_content: options.content || 'stored',
        request_lines: options.lines,
        debug_should_capture: headers['x-runloop-terminal-debug-should-capture'],
        debug_skip_reason: headers['x-runloop-terminal-debug-skip-reason'],
        debug_tmux_session: headers['x-runloop-terminal-debug-tmux-session'],
        debug_step_transport: headers['x-runloop-terminal-debug-step-transport'],
        debug_active: headers['x-runloop-terminal-debug-active'],
        debug_state: headers['x-runloop-terminal-debug-state'],
        debug_chunk_index: headers['x-runloop-terminal-debug-chunk-index'],
        debug_content_mode: headers['x-runloop-terminal-debug-content-mode'],
        debug_lines_param: headers['x-runloop-terminal-debug-lines-param'],
        debug_stored_lines: headers['x-runloop-terminal-debug-stored-lines'],
        debug_stored_bytes: headers['x-runloop-terminal-debug-stored-bytes'],
        content_source: headers['x-runloop-terminal-content-source'],
        requested_lines: headers['x-runloop-terminal-requested-lines'],
        capture_lines: headers['x-runloop-terminal-capture-lines'],
        raw_lines: headers['x-runloop-terminal-raw-lines'],
        raw_bytes: headers['x-runloop-terminal-raw-bytes'],
        collapsed_lines: headers['x-runloop-terminal-collapsed-lines'],
        collapsed_bytes: headers['x-runloop-terminal-collapsed-bytes'],
        pipe_lines: headers['x-runloop-terminal-pipe-lines'],
        pipe_bytes: headers['x-runloop-terminal-pipe-bytes'],
        preserve_scrollback: headers['x-runloop-terminal-preserve-scrollback'],
        tmux_history_limit: headers['x-runloop-terminal-tmux-history-limit'],
        tmux_history_size: headers['x-runloop-terminal-tmux-history-size'],
        tmux_alternate_on: headers['x-runloop-terminal-tmux-alternate-on'],
        tmux_pane_height: headers['x-runloop-terminal-tmux-pane-height'],
        tmux_pane_width: headers['x-runloop-terminal-tmux-pane-width'],
        tmux_pane_in_mode: headers['x-runloop-terminal-tmux-pane-in-mode'],
        tmux_scroll_position: headers['x-runloop-terminal-tmux-scroll-position'],
        response_tmux_session: response.data?.tmux_session,
        response_step_transport: response.data?.step_transport,
        response_active: response.data?.active,
        response_state: response.data?.state,
        response_content_source: response.data?.content_source,
        response_chunk_index: response.data?.chunk_index,
        response_content_lines: typeof response.data?.content === 'string' ? response.data.content.split(/\n/).length : undefined,
        response_content_bytes: typeof response.data?.content === 'string' ? response.data.content.length : undefined,
        response_rows: Array.isArray(response.data?.rows) ? response.data.rows.length : undefined,
      }
      if (Object.values(debugHeaders).some(value => value !== undefined && value !== '')) {
        console.info('[TERMINAL_DEBUG] response headers', debugHeaders)
      }
    }
    return response.data
  },

  // Product-facing raw view: the backend resolves only this chat's main
  // coding-agent pane. It never enables terminal-rail enumeration.
  getMainTerminal: async (
    sessionId: string,
    options?: { content?: 'none' | 'stored' | 'screen' | 'history'; lines?: number },
  ): Promise<TerminalSnapshot> => {
    const params: Record<string, string | number> = {}
    if (options?.content && options.content !== 'stored') params.content = options.content
    if (options?.lines) params.lines = options.lines
    const response = await api.get(`/api/sessions/${encodeURIComponent(sessionId)}/main-terminal`, {
      params,
      timeout: RUNTIME_READ_TIMEOUT_MS,
    })
    return response.data
  },

  dismissTerminal: async (terminalId: string): Promise<void> => {
    await api.delete(`/api/terminals/${encodeURIComponent(terminalId)}`)
  },

  completeTerminal: async (terminalId: string): Promise<TerminalSnapshot> => {
    const response = await api.post(`/api/terminals/${encodeURIComponent(terminalId)}/complete`)
    return response.data.terminal
  },

  failTerminal: async (terminalId: string): Promise<TerminalSnapshot> => {
    const response = await api.post(`/api/terminals/${encodeURIComponent(terminalId)}/fail`)
    return response.data.terminal
  },

  refreshTerminal: async (terminalId: string, options?: { lines?: number }): Promise<TerminalSnapshot> => {
    const params: Record<string, number> = {}
    if (options?.lines) params.lines = options.lines
    const response = await api.post(`/api/terminals/${encodeURIComponent(terminalId)}/refresh`, undefined, { params })
    return response.data.terminal
  },

  killTerminal: async (terminalId: string): Promise<TerminalSnapshot> => {
    const response = await api.post(`/api/terminals/${encodeURIComponent(terminalId)}/kill`)
    return response.data.terminal
  },

  sendTerminalInput: async (terminalId: string, text: string, submit: boolean = false): Promise<void> => {
    await api.post(`/api/terminals/${encodeURIComponent(terminalId)}/input`, { text, submit })
  },

  sendTerminalKey: async (terminalId: string, key: string): Promise<void> => {
    await api.post(`/api/terminals/${encodeURIComponent(terminalId)}/key`, { key })
  },

  reportTerminalSizeHint: async (cols: number, rows: number, sessionId?: string): Promise<void> => {
    await api.post('/api/terminals/size-hint', { cols, rows, session_id: sessionId })
  },

  // Observer APIs removed - no longer needed

  // Stop session/agent execution (preserves conversation history)
  stopSession: async (sessionId: string, cancelAgents: boolean = false, preserveConversation: boolean = false): Promise<void> => {
    // An empty ID would be filled in with the chat on screen, and stop that one instead.
    if (!sessionId) return
    const params = new URLSearchParams()
    if (cancelAgents) params.set('cancelAgents', 'true')
    if (preserveConversation) params.set('preserveConversation', 'true')
    await api.post(`/api/session/stop${params.size ? `?${params}` : ''}`, {}, {
      headers: { 'X-Session-ID': sessionId }
    })
  },

  // Cancel only the currently running LLM turn for a session.
  // force: close the agent's program for this chat when Stop did not end the turn (#3188).
  cancelCurrentTurn: async (sessionId: string, force = false): Promise<void> => {
    if (!sessionId) return
    await api.post(force ? '/api/session/cancel-turn?force=true' : '/api/session/cancel-turn', {}, {
      headers: { 'X-Session-ID': sessionId }
    })
  },

  // Dismiss session so it won't be auto-restored on page refresh
  dismissSession: async (sessionId: string): Promise<void> => {
    await api.post(`/api/sessions/${sessionId}/dismiss`)
  },

  // Clear session/conversation history (for new chat)
  clearSession: async (sessionId: string): Promise<void> => {
    await api.post('/api/session/clear', {}, {
      headers: { 'X-Session-ID': sessionId }
    })
  },

  // Active Session Management
  // Get all active sessions
  getActiveSessions: async (): Promise<GetActiveSessionsResponse> => {
    return coalesceRuntimeRead('active-sessions', async () => {
      const response = await api.get('/api/sessions/active', { timeout: RUNTIME_READ_TIMEOUT_MS })
      return response.data
    })
  },

  // Combined poll for the app header (ModePresetBar + GlobalActivityMonitor):
  // active sessions + workflow schedule counts in one round trip, replacing
  // what used to be two independently-timed requests.
  getHeaderSummary: async (): Promise<HeaderSummaryResponse> => {
    return coalesceRuntimeRead('header-summary', async () => {
      const response = await api.get('/api/header-summary', { timeout: RUNTIME_READ_TIMEOUT_MS })
      return response.data
    })
  },

  // previewMessages trims the response server-side to the last N messages and
  // drops ui_events / terminal_snapshots. A real builder session is 1.3 MB, of
  // which the preview needs a few kilobytes.
  getChatHistoryConversation: async (sessionId: string, workspacePath?: string, previewMessages?: number): Promise<ChatHistoryConversation> => {
    const params: Record<string, string> = {}
    if (workspacePath) params.workspace_path = workspacePath
    if (previewMessages && previewMessages > 0) params.preview_messages = String(previewMessages)
    const response = await readChat(sessionId, () => api.get(`/api/chat-history/sessions/${sessionId}`, { params }))
    return response.data
  },

  // Read a bounded, formatted history page for display. Despite the legacy
  // resume_turns query name, this GET never resumes a provider session and is
  // valid for both owners and permitted read-only viewers. Actual continuation
  // is authorized separately by the mutating restore/start endpoint.
  getChatHistoryResumeConversation: async (sessionId: string, workspacePath?: string, resumeTurns = 100, resumeOffset = 0, includeUiEvents = false, includePromptSizes = false): Promise<ChatHistoryConversation> => {
    const params: Record<string, string> = { resume_turns: String(resumeTurns) }
    if (resumeOffset > 0) params.resume_offset = String(resumeOffset)
    if (includeUiEvents) params.include_ui_events = '1'
    if (includePromptSizes) params.include_saved_prompt_sizes = '1'
    if (workspacePath) params.workspace_path = workspacePath
    const response = await readChat(sessionId, () => api.get(`/api/chat-history/sessions/${sessionId}`, { params }))
    return response.data
  },

  getUsageTurnMessages: async (sessionId: string, workspacePath: string, executionIds: string[]): Promise<{ messages: Record<string, string> }> => {
    const params = new URLSearchParams({ workspace_path: workspacePath })
    executionIds.forEach(id => params.append('execution_id', id))
    const response = await api.get(`/api/sessions/${encodeURIComponent(sessionId)}/usage-messages?${params}`)
    return response.data
  },

  listChatHistorySessions: async (limit = 80, offset = 0, workspacePath?: string, kind?: import('./api-types').ChatHistorySessionKind, connection?: string): Promise<{ sessions: ChatHistorySession[] }> => {
    const params: Record<string, string | number> = { limit, offset }
    if (workspacePath) params.workspace_path = workspacePath
    if (kind) params.kind = kind
    const response = await api.get('/api/chat-history/sessions', { params, ...(connection ? { connection, skipSessionContext: true } : {}) })
    return response.data
  },

  cleanupChatHistorySessions: async (olderThanDays = 14, workspacePath?: string): Promise<{ success: boolean; result: ChatHistoryCleanupResult }> => {
    const params: Record<string, string | number> = { older_than_days: olderThanDays }
    if (workspacePath) params.workspace_path = workspacePath
    const response = await api.delete('/api/chat-history/sessions/cleanup', { params })
    return response.data
  },

  deleteChatHistorySession: async (sessionId: string, workspacePath?: string): Promise<{ success: boolean; result: ChatHistoryCleanupResult }> => {
    const params: Record<string, string> = {}
    if (workspacePath) params.workspace_path = workspacePath
    const response = await api.delete(`/api/chat-history/sessions/${sessionId}`, { params })
    return response.data
  },

  renameChatHistorySession: async (sessionId: string, title: string, workspacePath?: string): Promise<{ success: boolean; title: string }> => {
    const response = await api.patch(`/api/chat-history/sessions/${sessionId}`, {
      title,
      ...(workspacePath ? { workspace_path: workspacePath } : {}),
    })
    return response.data
  },

  startRestoredTerminal: async (request: StartRestoredTerminalRequest): Promise<StartRestoredTerminalResponse> => {
    const response = await api.post('/api/chat-history/restored-terminal', request, { timeout: 95000 })
    return response.data
  },

  // Reconnect to an active session
  reconnectSession: async (sessionId: string): Promise<ReconnectSessionResponse> => {
    const response = await api.post(`/api/sessions/${sessionId}/reconnect`)
    return response.data
  },

  // Vault apps changed since this chat started (#3528); reload applies them on the next message.
  getToolChanges: async (sessionId: string): Promise<ToolChanges> => {
    const response = await readChat(sessionId, () => api.get(`/api/sessions/${sessionId}/tool-changes`))
    return toolChanges(response.data)
  },
  reloadTools: async (sessionId: string): Promise<ToolChanges> => {
    const response = await api.post(`/api/sessions/${sessionId}/tool-changes`)
    return toolChanges(response.data)
  },

  // Get session status (active, completed, or not found)
  getSessionStatus: async (sessionId: string): Promise<SessionStatusResponse> => {
    const response = await readChat(sessionId, () => api.get(`/api/sessions/${sessionId}/status`))
    return response.data
  },

  // Background work this chat started (steps, workflow runs, sub-agents, chat/Crew calls) and a Stop for one item (PLAT-705).
  inspectSessionExecution: async (target: import('./api-types').ExecutionInspectionTarget): Promise<import('./api-types').ExecutionInspectionResponse> => {
    const response = await api.get(`/api/sessions/${encodeURIComponent(target.session_id)}/background-work/${encodeURIComponent(target.execution_id)}/inspect`, {
      params: { workspace_path: target.workspace_path }, timeout: RUNTIME_READ_TIMEOUT_MS,
    })
    return response.data
  },

  /** A coding agent's subagent conversation as it is now (#3132); the chat's own user only. */
  getSessionSubagent: async (sessionId: string, toolCallId: string): Promise<{ running: boolean; stop_id?: string; transcript: import('./api-types').ExecutionInspectionResponse['transcript'] }> => {
    const response = await api.get(`/api/sessions/${encodeURIComponent(sessionId)}/subagents/${encodeURIComponent(toolCallId)}`, { timeout: RUNTIME_READ_TIMEOUT_MS })
    return response.data
  },

  /** The saved events about the chat's helper agents, the whole chat (#3245). */
  getSessionHelperEvents: async (sessionId: string): Promise<{ events: import('./api-types').PollingEvent[] }> => {
    const response = await api.get(`/api/sessions/${encodeURIComponent(sessionId)}/helper-events`, { timeout: RUNTIME_READ_TIMEOUT_MS })
    return { events: Array.isArray(response.data?.events) ? response.data.events : [] }
  },

  /** The tasks this chat handed to its owner's other tabs (#3245). */
  getSessionLinkedHelpers: async (sessionId: string): Promise<import('../utils/chatHelpers').ChatLinkedHelper[]> => {
    const response = await api.get(`/api/sessions/${encodeURIComponent(sessionId)}/linked-helpers`, { timeout: RUNTIME_READ_TIMEOUT_MS })
    return Array.isArray(response.data?.helpers) ? response.data.helpers : []
  },

  getSessionBackgroundWork: async (sessionId: string): Promise<SessionBackgroundWorkResponse> => {
    const response = await api.get(`/api/sessions/${encodeURIComponent(sessionId)}/background-work`, { timeout: RUNTIME_READ_TIMEOUT_MS })
    return response.data
  },

  stopSessionBackgroundWork: async (sessionId: string, itemId: string): Promise<void> => {
    await api.post(`/api/sessions/${encodeURIComponent(sessionId)}/background-work/${encodeURIComponent(itemId)}/stop`)
  },

  backgroundSessionCommand: async (sessionId: string, toolCallId: string): Promise<{ backgrounded: boolean; tool_call_id: string }> => {
    const response = await api.post(`/api/sessions/${encodeURIComponent(sessionId)}/background-work/${encodeURIComponent(toolCallId)}/background`)
    return response.data
  },

  getWorkspaceStepInspections: async (workspace: string, options: { sessionId?: string; excludeSessionIds?: string[]; cursor?: string } = {}): Promise<import('./api-types').WorkspaceStepInspectionsResponse> => {
    const params = new URLSearchParams({ workspace_path: workspace })
    if (options.sessionId) params.set('session_id', options.sessionId)
    if (options.cursor) params.set('cursor', options.cursor)
    for (const id of options.excludeSessionIds || []) params.append('exclude_session_id', id)
    return (await api.get('/api/workflow/step-inspections', { params })).data
  },

  // Start a new agent query
  getQueuedMessages: async (sessionId: string): Promise<import('../../shared/session/types').PendingQueuedMessage[]> => {
    return (await agentApi.getChatQueueState(sessionId)).messages
  },

  getChatQueueState: async (sessionId: string, options?: { fallbacks?: boolean; reason?: 'model_capacity' }): Promise<import('../../shared/session/types').ChatQueueState> => {
    const response = await api.get(`/api/sessions/${encodeURIComponent(sessionId)}/queued-messages`, {
      headers: { 'X-Session-ID': sessionId },
      params: options?.fallbacks ? { fallbacks: 1, ...(options.reason ? { reason: options.reason } : {}) } : undefined,
    })
    return response.data
  },

  removeQueuedMessage: async (sessionId: string, messageId: string) => {
    await api.delete(`/api/sessions/${encodeURIComponent(sessionId)}/queued-messages/${encodeURIComponent(messageId)}`, { headers: { 'X-Session-ID': sessionId } })
  },

  retryQueuedMessage: async (sessionId: string, messageId: string) => {
    await api.post(`/api/sessions/${encodeURIComponent(sessionId)}/queued-messages/${encodeURIComponent(messageId)}/retry`, {}, { headers: { 'X-Session-ID': sessionId } })
  },

  steerQueuedMessage: async (sessionId: string, messageId: string) => {
    try {
      await api.post(`/api/sessions/${encodeURIComponent(sessionId)}/queued-messages/${encodeURIComponent(messageId)}/steer`, {}, { headers: { 'X-Session-ID': sessionId } })
      return true
    } catch (error) {
      // The server can lose its live target between the queue poll and click.
      // It explicitly confirms that nothing was sent and the message remains
      // queued. Refresh that state; real failures still reach the error UI.
      if (axios.isAxiosError(error) && error.response?.status === 409 && error.response.headers['x-queued-steer-unavailable'] === 'true') return false
      throw error
    }
  },

  startQuery: async (request: AgentQueryRequest, sessionId?: string, context?: ChatRequestContext): Promise<AgentQueryResponse> => {
    const config = chatRequestConfig(sessionId, context)
    const response = await api.post('/api/query', request, config)
    assertChatIdentityCurrent(config.chatIdentityGeneration)
    return response.data
  },

  // Product-owned chats use a narrow server-authored profile contract instead
  // of sending the Workflow Builder / AgentWorks QueryRequest surface.
  startAgentProfileQuery: async (
    profileId: string,
    request: AgentProfileChatRequest,
    sessionId?: string,
    context?: ChatRequestContext,
  ): Promise<AgentQueryResponse> => {
    const config = chatRequestConfig(sessionId, context)
    const response = await api.post(
      `/api/agent-profiles/${encodeURIComponent(profileId)}/query`,
      request,
      config,
    )
    assertChatIdentityCurrent(config.chatIdentityGeneration)
    return { ...response.data, sync_notice: response.headers['x-agentworks-sync-notice'] }
  },

  // The product's declaration (product.yaml as served): commands, tools with
  // their presentation kinds, ui_panels. Surfaces read it to know what the
  // product offers rather than hardcoding it.
  getAgentProfile: async (profileId: string, version?: number, includeSkillCatalog = false): Promise<Record<string, unknown>> => {
    const response = await api.get(`/api/agent-profiles/${encodeURIComponent(profileId)}`, version || includeSkillCatalog ? { params: { ...(version ? { version } : {}), ...(includeSkillCatalog ? { include_skill_catalog: true } : {}) } } : undefined)
    return response.data
  },

  resolveAgentProfileConversation: async (
    profileId: string,
    request: AgentProfileConversationRequest,
    existingSessionId?: string | null,
  ): Promise<AgentProfileConversationResponse> => {
    // Opening a project resolves its canonical chat. An unrelated active tab's
    // session must not become a continuation candidate (shared Code returned 422).
    // Axios omits a false header; the interceptor preserves this opt-out.
    const identity = captureChatIdentity()
    const headers: Record<string, string | false> = { 'X-Session-ID': existingSessionId || false }
    const url = `/api/agent-profiles/${encodeURIComponent(profileId)}/conversation`
    const config = { headers, skipSessionContext: existingSessionId === null }
    const response = await api.post(url, request, config).catch((error: unknown) => {
      // Older connected machines reject trigger during JSON decoding, before any chat
      // exists. Only retry this refusal, never a send, timeout or uncertain result.
      if (!axios.isAxiosError(error) || !error.config?.connection || error.response?.status !== 400 ||
          error.response.data?.error !== 'invalid product conversation request: json: unknown field "trigger"' ||
          profileId !== 'work' || request.trigger !== 'new_target' || !request.conversation_key) throw error
      assertChatIdentityCurrent(identity)
      const connection = error.config.connection
      console.info('[CREW_PLACE]', { event: 'new_target_retry', reason: 'unsupported_trigger', connection, conversation: request.conversation_key })
      return api.post(url, { ...request, trigger: undefined }, { ...config, connection, chatIdentityGeneration: identity })
    })
    if (response.data.session_id) clearChatAccess(response.data.session_id, identity)
    return response.data
  },

  /** The open side tabs of a Code or Crew project as the server knows them (a tab another chat opened exists only there). */
  listAgentProfileSideChats: async (profileId: string, projectId: string, withDefault = false): Promise<AgentProfileSideChat[]> => {
    const response = await api.get(`/api/agent-profiles/${encodeURIComponent(profileId)}/side-chats`, { params: { project_id: projectId, ...(withDefault ? { with_default: 1 } : {}) } })
    return response.data
  },

  listAgentProfileChatModels: async (profileId: string, projectId: string): Promise<AgentProfileChatModel[]> => {
    const response = await api.get(`/api/agent-profiles/${encodeURIComponent(profileId)}/chat-models`, { params: { project_id: projectId } })
    if (!Array.isArray(response.data.chat_models)) throw new Error('Chat models are unavailable on this server.')
    return response.data.chat_models
  },

  getAgentProfileChatModelState: async (profileId: string, projectId: string, connection?: string): Promise<{ chat_models: AgentProfileChatModel[]; effective_chat_models: AgentProfileEffectiveChatModel[]; can_open_models: boolean; new_chat_model?: { display_label?: string; reasoning_effort?: string }; mac_models?: { options?: unknown[]; accounts?: unknown[]; provider_manifest?: unknown[] } }> => {
    const response = await api.get(`/api/agent-profiles/${encodeURIComponent(profileId)}/chat-models`, { params: { project_id: projectId }, ...(connection ? { connection } : {}) })
    if (!Array.isArray(response.data.chat_models)) throw new Error('Chat models are unavailable on this server.')
    if (!Array.isArray(response.data.effective_chat_models)) throw new Error('Effective chat models are unavailable on this server.')
    return response.data
  },

  setAgentProfileChatModel: async (profileId: string, projectId: string, choice: AgentProfileChatModel, connection?: string): Promise<AgentProfileChatModel[]> => {
    const response = await api.post(`/api/agent-profiles/${encodeURIComponent(profileId)}/chat-models`, { project_id: projectId, ...choice }, connection ? { connection } : undefined)
    if (!Array.isArray(response.data.chat_models)) throw new Error('Chat models are unavailable on this server.')
    return response.data.chat_models
  },

  /** This chat's context options as the server decides them (PLAT-872-71); only the chat's owner gets them. */
  getChatContext: (sessionId: string): Promise<ChatContextView> => {
    // Several parts of one chat (usage chip, model menu, terminal toggle, context menu) ask at the same moment;
    // they share the request already on its way instead of sending 5-6 identical ones (PLAT-746-840).
    const pending = chatContextReads.get(sessionId)
    if (pending) return pending
    const read = api.get<ChatContextResponse>('/api/chat-context', { params: { session_id: sessionId } })
      .then(response => response.data.context)
      .finally(() => chatContextReads.delete(sessionId))
    chatContextReads.set(sessionId, read)
    return read
  },

  /** What this chat kept when it was compacted nearest to `at` (the row's time), as the server reads it from the
   *  chat's own saved session (#3236); the chat's owner only. A 404 carries the plain reason in `error`. */
  getChatCompactionSummary: async (sessionId: string, at?: string): Promise<ChatCompactionSummary> => {
    const response = await api.get('/api/chat-context/summary', { params: { session_id: sessionId, ...(at ? { at } : {}) }, timeout: RUNTIME_READ_TIMEOUT_MS })
    return response.data.summary as ChatCompactionSummary
  },

  /** What one part of the caller's own Claude Code chat is made of, each item with its text, biggest first. */
  getChatContextPart: async (sessionId: string, key: string): Promise<ChatContextPartResponse> => {
    const response = await api.get<ChatContextPartResponse>('/api/chat-context/part', { params: { session_id: sessionId, key }, timeout: RUNTIME_READ_TIMEOUT_MS })
    return response.data
  },

  /** Changes this chat's context switches or runs compact/fresh; answers with the new view and a message to show. */
  setChatContext: async (body: { session_id: string; idle_compaction?: boolean; compact_early?: boolean; access_mode?: ChatAccessMode; action?: 'compact' | 'switch_after_reply' | 'cancel_switch' | 'switch_and_continue'; switch?: { project_id: string; engine: string; model_id?: string; reasoning_effort?: string; connection_id?: string; label?: string; compact?: boolean; reason?: 'model_capacity' } }): Promise<ChatContextResponse> => {
    const response = await api.post<ChatContextResponse>('/api/chat-context', body)
    return response.data
  },

  /** Saves the order the person dragged a project's side tabs into; answers with the tabs in that order. */
  orderAgentProfileSideChats: async (profileId: string, projectId: string, conversationKeys: string[], connection?: string): Promise<AgentProfileSideChat[]> => {
    const response = await api.post(`/api/agent-profiles/${encodeURIComponent(profileId)}/side-chats/order`, { project_id: projectId, conversation_keys: conversationKeys }, { connection })
    return response.data
  },

  /** The person's own left-menu groups of a Crew's agents (#3288): conversation key → group name. */
  agentGroups: async (projectId: string): Promise<AgentGroupsResponse['groups']> => {
    const response = await api.get<AgentGroupsResponse>('/api/agent-profiles/work/side-chats/groups', { params: { project_id: projectId } })
    return response.data?.groups || {}
  },

  /** One change to those groups (new, move, rename, ungroup); the server decides names and answers with all of them. */
  editAgentGroups: async (projectId: string, edit: AgentGroupEdit): Promise<AgentGroupsResponse['groups']> => {
    const response = await api.post<AgentGroupsResponse>('/api/agent-profiles/work/side-chats/groups', { project_id: projectId, ...edit })
    return response.data?.groups || {}
  },

  /** Moves every eligible own chat in a left-menu group under targetKey via setForkParent, dissolving the group if empty (#5784). */
  moveAgentGroupUnder: async (projectId: string, group: string, targetKey: string, makeWorker = false): Promise<AgentGroupsResponse> => {
    const response = await api.post<AgentGroupsResponse>('/api/agent-profiles/work/side-chats/groups', { project_id: projectId, op: 'move_under', group, key: targetKey, ...(makeWorker ? { make_worker: true } : {}) })
    return { groups: response.data?.groups || {}, moved: response.data?.moved || [], skipped: response.data?.skipped || [] }
  },

  /** Reads the caller's left-menu agent/group row order for one project (#6517). */
  sidebarAgentOrder: async (projectId: string): Promise<string[]> => {
    const response = await api.get<{ order?: string[] }>('/api/agent-profiles/work/side-chats/sidebar-order', { params: { project_id: projectId } })
    return Array.isArray(response.data?.order) ? response.data.order.filter((item): item is string => typeof item === 'string') : []
  },

  /** Saves the caller's left-menu agent/group row order for one project (#6517). */
  saveSidebarAgentOrder: async (projectId: string, order: string[]): Promise<string[]> => {
    const response = await api.post<{ order?: string[] }>('/api/agent-profiles/work/side-chats/sidebar-order', { project_id: projectId, order })
    return Array.isArray(response.data?.order) ? response.data.order.filter((item): item is string => typeof item === 'string') : order
  },

  /** Moves a fork out from under the agent it hangs under (forkedFrom ''), or puts it back under that agent (#3504, #5816);
   * the server decides and answers with the project's tabs. */
  setAgentForkParent: async (profileId: string, projectId: string, conversationKey: string, forkedFrom: string, makeWorker = false, connection?: string): Promise<AgentProfileSideChat[]> => {
    const response = await api.post(`/api/agent-profiles/${encodeURIComponent(profileId)}/side-chats/fork-parent`, { project_id: projectId, conversation_key: conversationKey, forked_from: forkedFrom, ...(forkedFrom && makeWorker ? { make_worker: true } : {}) }, { connection })
    return response.data
  },

  /** Saves whether a side tab stays on the strip; answers with the project's tabs. */
  pinAgentProfileSideChat: async (profileId: string, projectId: string, conversationKey: string, pinned: boolean): Promise<AgentProfileSideChat[]> => {
    const response = await api.post(`/api/agent-profiles/${encodeURIComponent(profileId)}/side-chats/pin`, { project_id: projectId, conversation_key: conversationKey, pinned })
    return response.data
  },

  /** Server-owned removal preview; nothing is deleted until its effects are confirmed. */
  // Both follow the removed chat's own session, not the open chat's: choosing a machine for a new agent sent the
  // close of this Mac's empty chat to that machine (#6849).
  previewAgentRemoval: async (profileId: string, conversationKey: string, sessionId?: string | null, archivedProject?: string) => {
    const response = await api.post<{ confirmation: string; dependencies: { id: string; kind: string; name: string; can_reassign: boolean; when_removed?: string[] }[]; destinations: { key: string; name: string }[]; effects: string[] }>(`/api/agent-profiles/${encodeURIComponent(profileId)}/conversation/close`, { ...(archivedProject ? { archived_project: archivedProject } : {}), conversation_key: conversationKey, preview_removal: true }, sessionId ? { headers: { 'X-Session-ID': sessionId } } : undefined)
    return response.data
  },
  closeAgentProfileSideChat: async (profileId: string, conversationKey: string, confirmation: string, choices: Record<string, string>, sessionId?: string | null, archivedProject?: string): Promise<void> => {
    await api.post(`/api/agent-profiles/${encodeURIComponent(profileId)}/conversation/close`, { ...(archivedProject ? { archived_project: archivedProject } : {}), conversation_key: conversationKey, removal_confirmation: confirmation, removal_choices: choices }, sessionId ? { headers: { 'X-Session-ID': sessionId } } : undefined)
  },

  startNewAgentProfileConversation: async (
    profileId: string,
    request: AgentProfileConversationRequest,
  ): Promise<AgentProfileConversationResponse> => {
    const response = await api.post(
      `/api/agent-profiles/${encodeURIComponent(profileId)}/conversation/new`,
      request,
    )
    return response.data
  },

  // Admin inspection of Code (read-only; every call is audited server-side).
  adminListCodeFiles: async (ownerId: string, projectId: string): Promise<{ files: SharedProjectFileEntry[]; truncated?: boolean }> => {
    const response = await api.get(`/api/admin/crew/workspaces/${encodeURIComponent(ownerId)}/${encodeURIComponent(projectId)}/files`)
    return response.data
  },

  adminGetCodeFile: async (ownerId: string, projectId: string, path: string): Promise<{ path: string; content: string; binary?: boolean; truncated?: boolean }> => {
    const response = await api.get(`/api/admin/crew/workspaces/${encodeURIComponent(ownerId)}/${encodeURIComponent(projectId)}/file`, { params: { path } })
    return response.data
  },

  adminListCodeMCP: async (ownerId: string, projectId: string): Promise<{ servers: Array<{ user_id: string; username?: string; name: string; url: string; transport: string; oauth: boolean; connected: boolean }> }> => {
    const response = await api.get(`/api/admin/crew/workspaces/${encodeURIComponent(ownerId)}/${encodeURIComponent(projectId)}/mcp`)
    return response.data
  },

  adminCodeAudit: async (month?: string): Promise<{ month: string; entries: CodeAdminAuditEntry[] }> => {
    const response = await api.get('/api/admin/crew/audit', { params: month ? { month } : undefined })
    return response.data
  },

  /** Minimal app navigation from the current canonical project inventory. */
  listWorkspaceNavigation: async (): Promise<{ workspaces: WireWorkspaceNavigationItem[] }> => {
    const response = await api.post('/api/workspaces', { action: 'list', detail: 'navigation' })
    const result = response.data
    if (!Array.isArray(result.workspaces) || result.workspaces.some((item: { workspace_id?: string; id?: string; profile_id?: string; workspace_path?: string }) =>
      !item.id || item.profile_id !== 'work' || !item.workspace_path || item.workspace_id !== `${item.profile_id}:${item.id}`)) {
      throw new Error('Project navigation is unavailable.')
    }
    return result
  },

  /** The Crews the signed-in user owns that live at the shared root (Crew/<folder>); older servers have none. */
  listOwnSharedProjects: async (profileId: string, connection?: string): Promise<{ projects: Array<{ id: string; title?: string; workspace_path: string; files_path: string; remote_route?: boolean }> }> => {
    const response = await api.get(
      `/api/agent-profiles/${encodeURIComponent(profileId)}/own-shared-projects`, { connection },
    )
    return response.data
  },

  /** The signed-in person's vaults: one operation endpoint shared with the agent tool (PLAT-507). */
  myVaultsOp: async (args: Record<string, unknown>): Promise<string> => {
    const response = await api.post('/api/my-vaults/op', args)
    return response.data?.result ?? ''
  },

  /** Types a secret's value into a vault the person owns; the value goes nowhere else. */


  /** Where a new project is created: the shared root when the server has that switch on (it registers the owner), else shared=false. */
  reserveProject: async (profileId: string, title: string): Promise<{ shared: boolean; id?: string; workspace_path?: string }> => {
    const response = await api.post(`/api/agent-profiles/${encodeURIComponent(profileId)}/projects/reserve`, { title })
    return response.data
  },

  createProductProject: async (profileId: string, spec: { name: string; purpose: string; root_path?: string; new_folder?: boolean; first_message?: string; who_works_here?: { teams: string[]; people: string[]; server?: string }; icon?: string; llm_config?: PresetLLMConfig; templates?: readonly { id: string; version: number }[]; selected_skills?: readonly string[]; files?: Readonly<Record<string, string>> }, connection?: string): Promise<{ id: string; workspace_path: string; files_path: string; folder?: string; product_manifest: Record<string, unknown>; runtime_manifest: Record<string, unknown>; warnings?: string[]; existing?: boolean }> => {
    const response = await api.post(`/api/agent-profiles/${encodeURIComponent(profileId)}/projects`, spec, { skipSessionContext: true, connection })
    return response.data
  },

  getProjectCreationLocation: async (profileId: string, name: string, connection?: string): Promise<{ folder: string; new_folder?: string; can_choose_folder: boolean }> => {
    const response = await api.get(`/api/agent-profiles/${encodeURIComponent(profileId)}/projects/location`, { params: { name }, skipSessionContext: true, connection })
    return response.data
  },

  listSharedProjects: async (profileId: string, connection?: string): Promise<{ projects: SharedProjectSummary[] }> => {
    const response = await api.get(
      `/api/agent-profiles/${encodeURIComponent(profileId)}/shared-projects`, { connection },
    )
    return response.data
  },

  listSharedProjectFiles: async (profileId: string, projectId: string): Promise<{ files: SharedProjectFileEntry[]; truncated?: boolean }> => {
    const response = await api.get(
      `/api/agent-profiles/${encodeURIComponent(profileId)}/shared-projects/${encodeURIComponent(projectId)}/files`,
    )
    return response.data
  },

  getSharedProjectFile: async (profileId: string, projectId: string, path: string): Promise<{ path: string; content: string; truncated?: boolean }> => {
    const response = await api.get(
      `/api/agent-profiles/${encodeURIComponent(profileId)}/shared-projects/${encodeURIComponent(projectId)}/file`,
      { params: { path } },
    )
    return response.data
  },

  /** Whether Crews are shared on this server, and the folders of the caller's own Crews they made private. */
  getProjectSharing: async (profileId: string): Promise<{ sharing: boolean; private_folders: string[] }> => {
    const response = await api.get(`/api/agent-profiles/${encodeURIComponent(profileId)}/project-sharing`)
    return response.data
  },

  /** The owner keeps one Crew to themselves (private) or shares it with everyone who has Crews again. */
  setProjectPrivate: async (profileId: string, projectId: string, isPrivate: boolean): Promise<{ private: boolean; folder: string }> => {
    const response = await api.put(
      `/api/agent-profiles/${encodeURIComponent(profileId)}/projects/${encodeURIComponent(projectId)}/sharing`,
      { private: isPrivate },
    )
    return response.data
  },

  getAgentProfileProjectDeleteInfo: async (
    profileId: string,
    projectId: string,
    connection?: string,
  ): Promise<{
    folder_backed: boolean
    folder_path?: string
    can_delete_folder: boolean
    trash_supported: boolean
    protected_reason?: string
    file_count?: number
    file_count_capped?: boolean
    is_git_repo?: boolean
    uncommitted_count?: number
    active_turn?: boolean
    blocking_workflows?: string[]
    workflow_check_failed?: boolean
  }> => {
    const response = await api.get(
      `/api/agent-profiles/${encodeURIComponent(profileId)}/projects/${encodeURIComponent(projectId)}/delete-info`,
      connection ? { connection } : undefined,
    )
    return response.data
  },

  deleteAgentProfileProject: async (
    profileId: string,
    projectId: string,
    options?: { deleteFolder?: boolean; connection?: string },
  ): Promise<{ success: boolean; folder_deleted?: boolean; folder_trashed?: boolean; folder_delete_error?: string }> => {
    const response = await api.delete(
      `/api/agent-profiles/${encodeURIComponent(profileId)}/projects/${encodeURIComponent(projectId)}`,
      {
        ...(options?.deleteFolder ? { params: { delete_folder: 'true' } } : {}),
        ...(options?.connection ? { connection: options.connection } : {}),
      },
    )
    return response.data
  },

  /** Makes an earlier conversation of the slot live again (the current one stays in history). */
  switchAgentProfileConversation: async (
    profileId: string,
    request: AgentProfileConversationRequest,
  ): Promise<AgentProfileConversationResponse> => {
    const response = await api.post(
      `/api/agent-profiles/${encodeURIComponent(profileId)}/conversation/switch`,
      request,
    )
    return response.data
  },

  // Get server health
  getHealth: async () => {
    const response = await api.get('/api/health')
    return response.data
  },

  // Get server capabilities
  getCapabilities: async (): Promise<CapabilitiesResponse> => {
    const response = await api.get('/api/capabilities')
    return response.data
  },

  // Build the ws(s):// URL for the live-attach terminal stream (Phase 2 of the
  // live-attach transport). The endpoint upgrades to a WebSocket that delivers a
  // capture-pane backfill then the live %output byte stream for the selected tmux
  // terminal. Auth is via the `token` query param (the WS handshake can't carry
  // the Authorization header the axios client normally injects). cols/rows seed
  // the initial geometry; the client also sends resize frames after FitAddon.
  // Only meaningful when capabilities.terminal_live_attach is true.
  getTerminalStreamUrl: (terminalId: string, cols?: number, rows?: number, tmuxSession?: string, sessionId?: string): string => {
    const httpBase = getApiBaseUrl() || (typeof window !== 'undefined' ? window.location.origin : '')
    // http -> ws, https -> wss.
    const wsBase = httpBase.replace(/^http/i, 'ws')
    const url = new URL(`/api/terminals/${encodeURIComponent(terminalId)}/stream`, wsBase)
    if (cols && cols > 0) url.searchParams.set('cols', String(Math.floor(cols)))
    if (rows && rows > 0) url.searchParams.set('rows', String(Math.floor(rows)))
    if (tmuxSession) url.searchParams.set('tmux_session', tmuxSession)
    if (sessionId) url.searchParams.set('session_id', sessionId)
    const token = getAuthToken()
    if (token) url.searchParams.set('token', token)
    return url.toString()
  },

  getMainTerminalStreamUrl: (sessionId: string, cols?: number, rows?: number, tmuxSession?: string): string => {
    const httpBase = getApiBaseUrl() || (typeof window !== 'undefined' ? window.location.origin : '')
    const wsBase = httpBase.replace(/^http/i, 'ws')
    const url = new URL(`/api/sessions/${encodeURIComponent(sessionId)}/main-terminal/stream`, wsBase)
    if (cols && cols > 0) url.searchParams.set('cols', String(Math.floor(cols)))
    if (rows && rows > 0) url.searchParams.set('rows', String(Math.floor(rows)))
    if (tmuxSession) url.searchParams.set('tmux_session', tmuxSession)
    url.searchParams.set('session_id', sessionId)
    const token = getAuthToken()
    if (token) url.searchParams.set('token', token)
    return url.toString()
  },

  getMultiAgentChatCapabilities: async (): Promise<{ capabilities: WorkflowCapabilities; updated_at?: string }> => {
    const response = await api.get('/api/multiagent/chat-capabilities')
    return response.data
  },

  saveMultiAgentChatCapabilities: async (capabilities: WorkflowCapabilities): Promise<{ success: boolean; user_id: string }> => {
    const response = await api.post('/api/multiagent/chat-capabilities', capabilities)
    return response.data
  },

  // CDP Port Check — checks from the workspace container (where agent-browser runs)
  // if Chrome's remote debugging port is reachable via host.docker.internal.
  // Falls back to agent server check (host localhost) if workspace is unavailable.
  checkCdpPort: async (port: number): Promise<CdpCheckResult> => {
    const normalize = (data: unknown, source: 'workspace' | 'agent'): CdpCheckResult => {
      const value = (data || {}) as Record<string, unknown>
      return {
        connected: value.connected === true,
        error: typeof value.error === 'string' ? value.error : undefined,
        browser: typeof value.browser === 'string' ? value.browser : undefined,
        endpoint: typeof value.endpoint === 'string' ? value.endpoint : undefined,
        source,
      }
    }

    try {
      // Primary: check from workspace container (matches actual agent-browser runtime)
      const response = await workspaceApi.get(`/api/cdp-check?port=${port}`, { timeout: 5000 })
      const workspaceResult = normalize(response.data, 'workspace')
      if (!workspaceResult.connected) {
        try {
          const hostResponse = await api.get(`/api/cdp-check?port=${port}`, { timeout: 5000 })
          const hostResult = normalize(hostResponse.data, 'agent')
          if (hostResult.connected) {
            return {
              ...workspaceResult,
              error: workspaceResult.error
                ? `${workspaceResult.error}. Chrome CDP is reachable from the app host, but not from the workspace where browser tools run.`
                : 'Chrome CDP is reachable from the app host, but not from the workspace where browser tools run.',
            }
          }
        } catch {
          // Keep the workspace failure, because the workspace is the runtime that matters.
        }
      }
      return workspaceResult
    } catch {
      // Fallback: check from agent server (host machine)
      const response = await api.get(`/api/cdp-check?port=${port}`, { timeout: 5000 })
      return normalize(response.data, 'agent')
    }
  },

  // Send a tmux control key (e.g. "Escape", "Enter", "Up", "Down") to a running coding-agent session.
  // Only valid when the provider transport supports live input (claude-code,
  // codex-cli, cursor-cli). Used to route ESC keystrokes to the
  // foreground CLI pane instead of cancelling the agent context.
  sendControlKey: async (sessionId: string, key: string): Promise<{
    success: boolean
    message?: string
    provider?: string
    key?: string
  }> => {
    const response = await api.post(`/api/sessions/${sessionId}/control`, { key }, {
      headers: { 'X-Session-ID': sessionId }
    })
    return response.data
  },

  submitCodingAgentQuestion: async (sessionId: string, provider: string, promptId: string, answers: Array<{ id: string; selectedLabels: string[]; otherText?: string }>, auto = false): Promise<import('./api-types').CodingAgentQuestionAnswerResponse> => {
    const payload: import('./api-types').CodingAgentQuestionAnswerRequest = {
      provider,
      prompt_id: promptId,
      auto,
      answers: answers.map((answer) => ({ id: answer.id, selected_labels: answer.selectedLabels, ...(answer.otherText ? { other_text: answer.otherText } : {}) })),
    }
    const response = await api.post<import('./api-types').CodingAgentQuestionAnswerResponse>(
      `/api/sessions/${sessionId}/coding-agent-question/answer`,
      payload,
      { headers: { 'X-Session-ID': sessionId } },
    )
    return response.data
  },

  /** A worker's question card or next-steps card: send to parent now, keep for the person, or dismiss (#6139, #7344). */
  forwardWorkerQuestion: async (sessionId: string, promptId: string, action: 'now' | 'keep' | 'dismiss'): Promise<void> => {
    await api.post(`/api/sessions/${sessionId}/coding-agent-question/forward`, { prompt_id: promptId, action }, { headers: { 'X-Session-ID': sessionId } })
  },

  // Human Feedback Management
  // Submit human feedback response
  submitHumanFeedback: async (uniqueId: string, response: string): Promise<HumanFeedbackResponse> => {
    const apiResponse = await api.post('/api/human-feedback/submit', {
      unique_id: uniqueId,
      response: response
    })
    return apiResponse.data
  },

  // Slack Feedback Configuration
  // Get Slack configuration
  getSlackFeedbackConfig: async (): Promise<SlackConfigResponse> => {
    const apiResponse = await api.get('/api/human-feedback/slack/config', { timeout: 10000 })
    return apiResponse.data
  },

  // Update Slack configuration
  updateSlackFeedbackConfig: async (config: SlackConfigRequest): Promise<SlackConfigResponse> => {
    const apiResponse = await api.post('/api/human-feedback/slack/config', config)
    return apiResponse.data
  },

  // Named Slack app connections (per-workflow Slack apps).
  listSlackConnections: async (): Promise<SlackConnectionsResponse> => {
    const apiResponse = await api.get('/api/human-feedback/slack/connections', { timeout: 10000 })
    return apiResponse.data
  },

  createSlackConnection: async (request: SlackConnectionRequest): Promise<SlackConnection> => {
    const apiResponse = await api.post('/api/human-feedback/slack/connections', request)
    return apiResponse.data
  },

  updateSlackConnection: async (id: string, request: SlackConnectionRequest): Promise<SlackConnection> => {
    const apiResponse = await api.patch(`/api/human-feedback/slack/connections/${id}`, request)
    return apiResponse.data
  },

  deleteSlackConnection: async (id: string): Promise<void> => {
    await api.delete(`/api/human-feedback/slack/connections/${id}`)
  },

  setDefaultSlackConnection: async (id: string): Promise<SlackConnection> => {
    const apiResponse = await api.post(`/api/human-feedback/slack/connections/${id}/default`)
    return apiResponse.data
  },

  testSlackConnectionEntry: async (id: string): Promise<SlackTestResponse> => {
    const apiResponse = await api.post(`/api/human-feedback/slack/connections/${id}/test`)
    return apiResponse.data
  },

  // Slack slugs (PLAT-668): a target's slug and "Use the AgentWorks bot".
  getSlackTargetSettings: async (destination: { workspace_path: string; profile_id?: string }): Promise<SlackTargetSettings> => {
    const apiResponse = await api.get('/api/human-feedback/slack/targets/settings', { params: destination, timeout: 15000 })
    return apiResponse.data
  },

  updateSlackTargetSettings: async (destination: { workspace_path: string; profile_id?: string }, changes: { platform_bot?: boolean; slug?: string; display_name?: string; description?: string }): Promise<SlackTargetSettings> => {
    const apiResponse = await api.put('/api/human-feedback/slack/targets/settings', { ...destination, ...changes })
    return apiResponse.data
  },

  addSlackTargetChannel: async (channelId: string, destination: { workspace_path: string; profile_id?: string }, makeDefault: boolean): Promise<SlackTargetSettings> => {
    const apiResponse = await api.post(`/api/human-feedback/slack/targets/channels/${encodeURIComponent(channelId)}`, { ...destination, make_default: makeDefault })
    return apiResponse.data
  },

  removeSlackTargetChannel: async (channelId: string, destination: { workspace_path: string; profile_id?: string }): Promise<SlackTargetSettings> => {
    const apiResponse = await api.delete(`/api/human-feedback/slack/targets/channels/${encodeURIComponent(channelId)}`, { params: destination })
    return apiResponse.data
  },

  getSlackPlatformBotSettings: async (): Promise<SlackPlatformBotSettings> => {
    const apiResponse = await api.get('/api/human-feedback/slack/targets/platform', { timeout: 10000 })
    return apiResponse.data
  },

  updateSlackPlatformBotSettings: async (products: string[]): Promise<SlackPlatformBotSettings> => {
    const apiResponse = await api.put('/api/human-feedback/slack/targets/platform', { products })
    return apiResponse.data
  },

  // The channels a bot is in, by name, and whether this target answers there.
  listSlackBotChannels: async (id: string, destination: { workspace_path: string; profile_id?: string }): Promise<SlackBotChannelsResponse> => {
    const apiResponse = await api.get(`/api/human-feedback/slack/connections/${id}/channels`, { params: destination, timeout: 20000 })
    return apiResponse.data
  },

  // Attach a target to one of my bots: it then answers wherever the bot is, by its slug (a Code: DMs only).
  attachSlackBotTarget: async (id: string, destination: { workspace_path: string; profile_id?: string }): Promise<SlackUsableBot> => {
    const apiResponse = await api.put(`/api/human-feedback/slack/connections/${id}/targets`, destination)
    return apiResponse.data
  },

  detachSlackBotTarget: async (id: string, destination: { workspace_path: string; profile_id?: string }): Promise<SlackUsableBot> => {
    const apiResponse = await api.delete(`/api/human-feedback/slack/connections/${id}/targets`, { params: destination })
    return apiResponse.data
  },

  // "One of my bots": workflow/crew bots the caller manages, and the channel
  // routes that share one with another workflow or crew they can write.
  listUsableSlackBots: async (): Promise<SlackUsableBotsResponse> => {
    const apiResponse = await api.get('/api/human-feedback/slack/connections/mine', { timeout: 10000 })
    return apiResponse.data
  },

  addSlackBotChannelRoute: async (id: string, channelId: string, destination: { workspace_path: string; profile_id?: string }): Promise<SlackUsableBot> => {
    const apiResponse = await api.put(`/api/human-feedback/slack/connections/${id}/channel-routes/${encodeURIComponent(channelId)}`, destination)
    return apiResponse.data
  },

  // With a destination only that target leaves the channel's list.
  removeSlackBotChannelRoute: async (id: string, channelId: string, destination?: { workspace_path: string; profile_id?: string }): Promise<SlackUsableBot> => {
    const apiResponse = await api.delete(`/api/human-feedback/slack/connections/${id}/channel-routes/${encodeURIComponent(channelId)}`, destination ? { params: destination } : undefined)
    return apiResponse.data
  },

  getProjectSlackSelection: async (profileId: string, workspacePath: string): Promise<ProjectSlackSelectionResponse> => {
    const apiResponse = await api.get('/api/human-feedback/slack/connections/project/selection', {
      params: { profile_id: profileId, workspace_path: workspacePath },
      timeout: 10000,
    })
    return apiResponse.data
  },

  setProjectSlackSelection: async (profileId: string, workspacePath: string, connectionId: string): Promise<ProjectSlackSelectionResponse> => {
    const apiResponse = await api.put('/api/human-feedback/slack/connections/project/selection', {
      slack_connection_id: connectionId,
    }, {
      params: { profile_id: profileId, workspace_path: workspacePath },
    })
    return apiResponse.data
  },

  // Per-user notification preferences (where workflow questions should land
  // when this user is the recipient). Falls back to the workspace default
  // when fields are blank.
  getNotificationPreferences: async (): Promise<NotificationPreference> => {
    const apiResponse = await api.get('/api/notification-preferences')
    return apiResponse.data
  },

  updateNotificationPreferences: async (pref: NotificationPreference): Promise<{ status: string }> => {
    const apiResponse = await api.post('/api/notification-preferences', pref)
    return apiResponse.data
  },

  // Test Slack connection. If config is provided, test that config without saving.
  // If called with no arg, the server tests the saved workspace config — in that
  // case we must send an empty body (not {}), otherwise the server parses {} as
  // a disabled config and refuses.
  testSlackConnection: async (config?: SlackConfigRequest): Promise<SlackTestResponse> => {
    const apiResponse = config
      ? await api.post('/api/human-feedback/slack/test', config)
      : await api.post('/api/human-feedback/slack/test')
    return apiResponse.data
  },

  // Get test connection reply (polling)
  getTestConnectionReply: async (testId: string): Promise<SlackTestReplyResponse | null> => {
    try {
      const apiResponse = await api.get(`/api/human-feedback/slack/test/reply?test_id=${testId}`)
      return apiResponse.data
    } catch (err: unknown) {
      // 204 No Content means no reply yet
      if (err && typeof err === 'object' && 'response' in err) {
        const axiosError = err as { response?: { status?: number } }
        if (axiosError.response?.status === 204) {
          return null
        }
      }
      throw err
    }
  },

  // --- Gmail notifications ---

  // Auto-detected connection status (runs `gws auth status` server-side)
  getGmailStatus: async (): Promise<GmailAuthStatus> => {
    const apiResponse = await api.get('/api/human-feedback/gmail/status')
    return apiResponse.data
  },

  // Additional Google Workspace services (Drive, Sheets, Docs, Slides,
  // Calendar...) a connection may request beyond Gmail. Fetched rather than
  // hardcoded so the UI's checkbox list stays in sync with the backend's
  // scope catalog. Keyed by service id (e.g. "drive") to display name.
  getGoogleServiceCatalog: async (): Promise<Record<string, string>> => {
    const apiResponse = await api.get('/api/human-feedback/gmail/service-catalog')
    return apiResponse.data
  },

  // --- Gmail connections (multi-account senders) ---

  /** With a Code workspace path: the connections of that Code only. */
  listGmailConnections: async (workspacePath?: string): Promise<GmailConnectionsResponse> => {
    const apiResponse = await api.get('/api/human-feedback/gmail/connections', { timeout: 15000, params: workspacePath ? { workspace_path: workspacePath } : undefined })
    return apiResponse.data
  },

  listSavedGoogleAccounts: async (): Promise<GmailConnectionsResponse> => {
    return (await api.get('/api/human-feedback/gmail/connections', { params: { personal: true } })).data
  },

  selectGoogleAccount: async (id: string, workspacePath: string, selected: boolean): Promise<void> => {
    await api.post(`/api/human-feedback/gmail/connections/${encodeURIComponent(id)}/selection`, { workspace_path: workspacePath, selected })
  },

  updateGmailConnection: async (id: string, req: GmailConnectionRequest): Promise<GmailConnection> => {
    const apiResponse = await api.patch(`/api/human-feedback/gmail/connections/${encodeURIComponent(id)}`, req)
    return apiResponse.data
  },

  deleteGmailConnection: async (id: string): Promise<void> => {
    await api.delete(`/api/human-feedback/gmail/connections/${encodeURIComponent(id)}`)
  },

  setDefaultGmailConnection: async (id: string): Promise<GmailConnection> => {
    const apiResponse = await api.post(`/api/human-feedback/gmail/connections/${encodeURIComponent(id)}/default`)
    return apiResponse.data
  },

  // Send a test through ONE specific account, so the user verifies the exact
  // connection they selected rather than the default.
  testGmailConnectionById: async (id: string, to?: string): Promise<GmailTestResponse> => {
    const apiResponse = await api.post(
      `/api/human-feedback/gmail/connections/${encodeURIComponent(id)}/test`,
      to ? { to } : {},
    )
    return apiResponse.data
  },

  // --- Gmail named OAuth clients (the Google Cloud OAuth app a connection
  // authorizes under). Named so a second upload can never silently replace
  // the credentials an existing connection depends on. ---

  listGmailOAuthClients: async (): Promise<GmailOAuthClientsResponse> => {
    const apiResponse = await api.get('/api/human-feedback/gmail/oauth-clients')
    return apiResponse.data
  },

  // clientSecretJson is the parsed contents of the downloaded Web-app
  // client_secret.json. replace must be explicit — the default is refuse,
  // which is the whole point of naming clients.
  createGmailOAuthClient: async (
    name: string,
    clientSecretJson: unknown,
    replace = false,
  ): Promise<GmailOAuthClient> => {
    const apiResponse = await api.post('/api/human-feedback/gmail/oauth-clients', {
      name,
      client_secret_json: clientSecretJson,
      replace,
    })
    return apiResponse.data
  },

  deleteGmailOAuthClient: async (name: string): Promise<void> => {
    await api.delete(`/api/human-feedback/gmail/oauth-clients/${encodeURIComponent(name)}`)
  },

  // --- Shared bot connector config ("_global": allowed_emails etc.) ---

  getBotConfig: async (): Promise<{ default_servers?: string[]; default_skills?: string[]; allowed_emails?: string[] }> => {
    const response = await api.get('/api/bot/config')
    return response.data
  },

  saveBotConfig: async (config: {
    allowed_emails?: string[];
  }): Promise<{ success: boolean }> => {
    const response = await api.post('/api/bot/config', config)
    return response.data
  },

  // ── WhatsApp bot connector ────────────────────────────────────────────────
  // Status: is the connector enabled, paired, connected? When a pairing flow
  // is active, returns the QR expiration timestamp so the UI can auto-refresh.
  getWhatsAppStatus: async (): Promise<WhatsAppStatus> => {
    const response = await api.get('/api/whatsapp/status')
    return response.data
  },

  // Returns the URL to the PNG QR. Kept for callers that need a direct URL.
  getWhatsAppPairURL: (size = 384, bust?: number): string => {
    const b = bust ?? Date.now()
    return `${API_BASE_URL}/api/whatsapp/pair?size=${size}&_=${b}`
  },

  // Fetches the QR PNG and preserves backend error text. This avoids the
  // <img>-tag failure mode where 409/503 responses only render as a broken image.
  getWhatsAppPairQR: async (size = 384, bust?: number): Promise<Blob> => {
    const token = getAuthToken()
    const response = await fetch(agentApi.getWhatsAppPairURL(size, bust), {
      method: 'GET',
      cache: 'no-store',
      headers: token ? { Authorization: `Bearer ${token}` } : {},
    })
    if (!response.ok) {
      const text = (await response.text()).trim()
      throw new Error(text || `WhatsApp pairing QR failed (${response.status})`)
    }
    return response.blob()
  },

  // Drops the paired account and restarts the connector with a fresh QR.
  unpairWhatsApp: async (opts?: { jid?: string }): Promise<{ ok: boolean }> => {
    const params: Record<string, string> = {}
    if (opts?.jid) params.jid = opts.jid
    const response = await api.delete('/api/whatsapp/session', { params })
    return response.data
  },

  // Slug → workflow routing for incoming WhatsApp messages. A message that
  // starts with "@<slug> " routes to the workflow mapped for that slug.
  getWhatsAppRouting: async (): Promise<{ routing: Record<string, WhatsAppRoute> }> => {
    const response = await api.get('/api/whatsapp/routing')
    return response.data
  },

  updateWhatsAppRouting: async (
    routing: Record<string, WhatsAppRoute>
  ): Promise<{ routing: Record<string, WhatsAppRoute> }> => {
    const response = await api.put('/api/whatsapp/routing', { routing })
    return response.data
  },

  // Get tool list and status
  getTools: async () => {
    const response = await api.get('/api/tools')
    return response.data
  },

  // Add a new server/tool
  addServer: async (name: string, server: MCPServerConfig) => {
    const response = await api.post('/api/tools/add', { name, server })
    return response.data
  },

  // Edit an existing server/tool
  editServer: async (name: string, server: MCPServerConfig) => {
    const response = await api.post('/api/tools/edit', { name, server })
    return response.data
  },

  // Remove a server/tool
  removeServer: async (name: string) => {
    const response = await api.post('/api/tools/remove', { name })
    return response.data
  },

  getToolDetail: async (serverName: string) => {
    const response = await api.get(`/api/tools/detail?server_name=${encodeURIComponent(serverName)}`)
    return response.data
  },

  // Planner API - File Management
  getPlannerFiles: async (folder?: string, limit: number = -1, maxDepth?: number, visibility?: FileTreeVisibility) => {
    const params: Record<string, string | number> = {}
    if (limit >= 0) params.limit = limit
    if (folder) params.folder = folder
    if (maxDepth !== undefined) params.max_depth = maxDepth
    if (visibility?.viewRoot) params.view_root = visibility.viewRoot
    if (visibility?.hiddenEntries?.length) params.hidden_entries = visibility.hiddenEntries.join(',')
    if (visibility?.hideDotfiles) params.hide_dotfiles = 1
    const response = await workspaceApi.get('/api/documents', { params })
    return response.data
  },

  getPlannerFileContent: async (filepath: string, timeoutMs?: number, connection?: string) => {
    // API handles path conversion internally
    const response = await workspaceApi.get(`/api/documents/${encodeURIComponent(filepath)}`, { ...(timeoutMs ? { timeout: timeoutMs } : {}), connection })
    return response.data
  },

  // Run a read-only SQL query against a workflow's db/db.sqlite. The workspace
  // service opens the existing WAL database mode=rw + query_only, so SQLite can
  // maintain sidecars while SQL mutations remain rejected.
  // Returns { success, data: { columns, rows } } — rows are objects keyed by column.
  queryWorkflowDB: async (dbPath: string, sql: string, params?: unknown[]) => {
    const response = await workspaceApi.post('/api/query', { db_path: dbPath, sql, params })
    return response.data as {
      success: boolean
      error?: string
      data?: { columns: string[]; rows: Record<string, unknown>[] }
    }
  },

  // List tables (schema + row count + sample) in a workflow's db/db.sqlite for
  // the read-only DatabaseView inspector.
  getWorkflowDBTables: async (dbPath: string) => {
    const response = await workspaceApi.get('/api/db/tables', { params: { db_path: dbPath } })
    return response.data as {
      success: boolean
      error?: string
      data?: {
        tables: Array<{
          name: string
          columns: Array<{ name: string; type: string; primary_key: boolean }>
          row_count: number
          sample: Record<string, unknown>[]
        }>
      }
    }
  },

  // Write one or more cells on one row in a workflow's db/db.sqlite for an HTML
  // report's window.report.updateField/updateFields. The backend validates
  // every column against the live schema and matches the row on that table's
  // own primary key, applying all fields in one transaction — no caller-
  // supplied SQL, so this is safe to call from report iframe JS.
  updateReportFields: async (
    dbPath: string,
    table: string,
    rowId: string | number,
    fields: Record<string, string | number | boolean | null>,
  ) => {
    const response = await workspaceApi.post('/api/report-field', {
      db_path: dbPath, table, row_id: rowId, fields,
    })
    return response.data as {
      success: boolean
      error?: string
      data?: { table: string; row_id: string | number; old_values: Record<string, unknown>; new_values: Record<string, unknown> }
    }
  },

  /** expectedSha256: the version the edit started from; the server refuses (409) when the file is no longer that version. */
  updatePlannerFile: async (filepath: string, content: string, commitMessage?: string, options?: { createOnly?: boolean; expectedSha256?: string }) => {
    const requestBody: { content: string; commit_message?: string; create_only?: boolean; expected_sha256?: string } = { content }
    if (options?.createOnly) requestBody.create_only = true
    if (options?.expectedSha256) requestBody.expected_sha256 = options.expectedSha256
    if (commitMessage) {
      requestBody.commit_message = commitMessage
    }
    // API handles path conversion internally
    const response = await workspaceApi.put(`/api/documents/${encodeURIComponent(filepath)}`, requestBody)
    return response.data
  },

  deletePlannerFile: async (filepath: string, commitMessage?: string) => {
    const params: Record<string, string> = { confirm: 'true' }
    if (commitMessage) {
      params.commit_message = commitMessage
    }
    // API handles path conversion internally
    const response = await workspaceApi.delete(`/api/documents/${encodeURIComponent(filepath)}`, { params })
    return response.data
  },

  deletePlannerFolder: async (folderPath: string, commitMessage?: string) => {
    const params: Record<string, string> = { confirm: 'true' }
    if (commitMessage) {
      params.commit_message = commitMessage
    }
    const response = await workspaceApi.delete(`/api/folders/${encodeURIComponent(folderPath)}`, { params })
    return response.data
  },

  deleteAllFilesInFolder: async (folderPath: string, commitMessage?: string) => {
    const params: Record<string, string> = { confirm: 'true' }
    if (commitMessage) {
      params.commit_message = commitMessage
    }
    const response = await workspaceApi.delete(`/api/folders/${encodeURIComponent(folderPath)}/files`, { params })
    return response.data
  },

  movePlannerFile: async (filepath: string, destinationPath: string, commitMessage?: string) => {
    const requestBody: { destination_path: string; commit_message?: string } = { destination_path: destinationPath }
    if (commitMessage) {
      requestBody.commit_message = commitMessage
    }
    // API handles path conversion internally
    const response = await workspaceApi.post(`/api/documents/${encodeURIComponent(filepath)}/move`, requestBody)
    return response.data
  },

  // One helper for every chat attachment: the file goes as chunks (plan, the chunks the server lacks, finish), so no
  // single request is big enough to hit the gateway's limit. The server decides what is allowed and where it goes.
  prepareCrewChatFile: async (file: File, projectId: string, scope?: { sessionId: string; conversationKey: string }, connection?: string): Promise<{ attachment: { hash: string; name: string }; upload: () => Promise<{ filepath: string }> }> => {
    const route = `/api/agent-profiles/work/projects/${encodeURIComponent(projectId)}/uploads`
    const hex = (digest: ArrayBuffer) => Array.from(new Uint8Array(digest), byte => byte.toString(16).padStart(2, '0')).join('')
    const serverMessage = (error: unknown) => {
      if (axios.isAxiosError(error)) {
        const message = error.response?.data?.error?.message || error.response?.data?.error || error.response?.data?.message
        if (typeof message === 'string') return new Error(message)
      }
      return error
    }
    const bytes = new Uint8Array(await file.arrayBuffer())
    const pieces: { id: string; data: Uint8Array }[] = []
    for (let at = 0; at < bytes.length; at += UPLOAD_CHUNK_BYTES) {
      const data = bytes.subarray(at, at + UPLOAD_CHUNK_BYTES)
      pieces.push({ id: hex(await crypto.subtle.digest('SHA-256', data)), data })
    }
    const version = { hash: hex(await crypto.subtle.digest('SHA-256', bytes)), size: bytes.length, chunks: pieces.map(piece => ({ id: piece.id, n: piece.data.length })) }
    const binding = scope ? { session_id: scope.sessionId, conversation_key: scope.conversationKey } : {}
    // The hash is all a message needs: it can be sent now, and the server waits for the plan and upload below.
    return {
      attachment: { hash: version.hash, name: file.name },
      upload: async () => {
        try {
          const plan = await api.post(`${route}/plan`, { file: version, ...binding }, { connection })
          const missing = new Set<string>(plan.data.missing)
          const send = pieces.filter(piece => missing.delete(piece.id))
          for (let at = 0; at < send.length; at += UPLOAD_CHUNKS_PER_REQUEST) {
            await api.put(`${route}/chunks`, uploadFrames(send.slice(at, at + UPLOAD_CHUNKS_PER_REQUEST)), { connection, headers: { 'Content-Type': 'application/octet-stream' } })
          }
          const response = await api.post(route, { name: file.name, file: version, ...binding }, { connection })
          return response.data
        } catch (error) {
          throw serverMessage(error)
        }
      },
    }
  },

  uploadCrewChatFile: async (file: File, projectId: string, connection?: string): Promise<{ filepath: string }> => {
    const prepared = await agentApi.prepareCrewChatFile(file, projectId, undefined, connection)
    return prepared.upload()
  },

  uploadPlannerFile: async (file: File, folderPath: string, commitMessage?: string) => {
    const formData = new FormData()
    formData.append('file', file)
    formData.append('folder_path', folderPath)
    if (commitMessage) {
      formData.append('commit_message', commitMessage)
    }

    const response = await workspaceApi.post('/api/upload', formData, {
      headers: {
        'Content-Type': 'multipart/form-data',
      },
    })
    return response.data
  },

  createPlannerFolder: async (folderPath: string, commitMessage?: string) => {
    const response = await workspaceApi.post('/api/folders', {
      folder_path: folderPath,
      commit_message: commitMessage
    })
    return response.data
  },

  copyFolder: async (sourcePath: string, destinationPath: string, commitMessage?: string) => {
    const response = await workspaceApi.post('/api/folders/copy', {
      source_path: sourcePath,
      destination_path: destinationPath,
      commit_message: commitMessage
    })
    return response.data
  },

  searchDocuments: async (params: { query: string; search_type?: 'filename' | 'content'; folder?: string; limit?: number; match_case?: boolean; whole_word?: boolean; regex?: boolean }, visibility?: FileTreeVisibility, signal?: AbortSignal) => {
    const response = await workspaceApi.get('/api/search', { signal, params: { ...params, view_root: visibility?.viewRoot, hidden_entries: visibility?.hiddenEntries?.join(','), hide_dotfiles: visibility?.hideDotfiles ? 1 : undefined } })
    return response.data
  },

  // Workflow running-session API (decoupled from chat session storage).
  getRunningWorkflow: async (sessionId: string): Promise<RunningWorkflowInfo> => {
    const response = await api.get(`/api/workflow/running/${sessionId}`)
    return response.data
  },

  // Global cost ledger summary (date + model aggregation).
  getCostSummary: async (from?: string, to?: string, signal?: AbortSignal): Promise<CostSummary> => {
    const params: Record<string, string> = {}
    if (from) params.from = from
    if (to) params.to = to
    const response = await api.get('/api/cost/summary', { params, signal })
    return response.data
  },

  // Spend across every workflow and Crew the caller can open.
  getCostOverview: async (from?: string, to?: string, signal?: AbortSignal): Promise<CostOverview> => {
    const params: Record<string, string> = {}
    if (from) params.from = from
    if (to) params.to = to
    const response = await api.get('/api/cost/overview', { params, signal })
    return response.data
  },

  // Workflow API
  updateWorkflow: async (presetQueryId: string, workflowStatus?: string, selectedOptions?: WorkflowSelectedOptions | null, stepId?: string) => {
    const body: { preset_query_id: string; workflow_status?: string; selected_options?: WorkflowSelectedOptions | null; step_id?: string } = {
      preset_query_id: presetQueryId
    }

    if (workflowStatus !== undefined) {
      body.workflow_status = workflowStatus
    }

    if (selectedOptions !== undefined) {
      body.selected_options = selectedOptions
    }

    if (stepId !== undefined) {
      body.step_id = stepId
    }

    const response = await api.post('/api/workflow/update', body)
    return response.data
  },

  getWorkflowConstants: async (): Promise<WorkflowConstantsResponse> => {
    const response = await api.get('/api/workflow/constants')
    return response.data
  },

  // Get available run folders for a workspace
  getRunFolders: async (workspacePath: string): Promise<RunFoldersResponse> => {
    return dedupedGet(`workflow-run-folders:${workspacePath}`, async () => {
      const response = await api.get('/api/workflow/run-folders', {
        params: { workspace_path: workspacePath }
      })
      return response.data
    })
  },

  // Get active workflow executions (from backend in-memory registry)
  getActiveExecutions: async (workspacePath?: string): Promise<{ executions: import('./api-types').ActiveWorkflowExecution[] }> => {
    const params: Record<string, string> = {}
    if (workspacePath) params.workspace_path = workspacePath
    const response = await api.get('/api/workflow/active-executions', { params })
    return response.data
  },

  // Get variable groups from variables.json
  getVariableGroups: async (workspacePath: string): Promise<VariableGroupsResponse> => {
    const response = await api.get('/api/workflow/variable-groups', {
      params: { workspace_path: workspacePath }
    })
    return response.data
  },

  // Get execution logs for a workflow run (steps, validations, etc.)
  getExecutionLogs: async (workspacePath: string, runFolder: string): Promise<ExecutionLogsResponse> => {
    const response = await api.get('/api/workflow/logs', {
      params: { workspace_path: workspacePath, run_folder: runFolder }
    })
    return response.data
  },

  // Get workspace-scoped cost data. Cost Analysis uses the bounded summary
  // view; legacy callers can omit options to retain the full artifact reader.
  getCosts: async (
    workspacePath: string,
    options?: { view?: 'summary'; days?: number; before?: string }
  ): Promise<WorkflowCostsResponse> => {
    const key = `workflow-costs:${workspacePath}:${options?.view || 'full'}:${options?.days || ''}:${options?.before || ''}`
    return dedupedGet(key, async () => {
      const response = await api.get('/api/workflow/costs', {
        params: {
          workspace_path: workspacePath,
          view: options?.view,
          days: options?.days,
          before: options?.before,
        }
      })
      return response.data
    })
  },

  // Each run's total spend, added up by the server (the runs list's one cost read).
  getRunCostTotals: async (workspacePath: string): Promise<{ runs: Array<{ run_folder: string; total_cost_usd: number }> }> => {
    return dedupedGet(`workflow-run-costs:${workspacePath}`, async () => {
      const response = await api.get('/api/workflow/costs', { params: { workspace_path: workspacePath, view: 'runs' } })
      return response.data
    })
  },

  // *** NEW CONSOLIDATED API ***
  // Load all workspace state in a single API call (run folders, variables, phases, progress)
  // This replaces multiple individual API calls (getRunFolders, getVariableGroups, constants, progress)
  // Reduces network overhead, eliminates race conditions, and ensures consistent state
  loadWorkspaceState: async (workspacePath: string, selectedFolder?: string | null): Promise<WorkspaceStateResponse> => {
    const params: Record<string, string> = { workspace_path: workspacePath }
    if (selectedFolder && selectedFolder !== 'new') {
      params.selected_folder = selectedFolder
    }
    const response = await api.get('/api/workspace/state', { params })
    return response.data
  },

  // --- Workflow Manifest API (file-backed workflow definitions) ---

  listWorkflowManifests: async (): Promise<ListWorkflowManifestsResponse> => {
    return dedupedGet('workflow-manifests', async () => {
      const response = await api.get('/api/workflows/manifests')
      return response.data
    })
  },

  getWorkflowManifest: async (workspacePath: string): Promise<GetWorkflowManifestResponse> => {
    // Several panels read the same manifest when a workflow opens; share one request.
    return dedupedGet(workflowManifestKey(workspacePath), async () => {
      const response = await api.get('/api/workflows/manifest', {
        params: { workspace_path: workspacePath }
      })
      return response.data
    })
  },

  createWorkflowManifest: async (request: CreateWorkflowManifestRequest) => {
    invalidateDedupedGet(workflowManifestKey(request.workspace_path))
    invalidateDedupedGet('workflow-manifests')
    const response = await api.post('/api/workflows/manifest', request)
    return response.data
  },

  updateWorkflowManifest: async (request: UpdateWorkflowManifestRequest) => {
    invalidateDedupedGet(workflowManifestKey(request.workspace_path))
    invalidateDedupedGet('workflow-manifests')
    const response = await api.put('/api/workflows/manifest', request)
    return response.data
  },

  deleteWorkflowManifest: async (workspacePath: string) => {
    invalidateDedupedGet(workflowManifestKey(workspacePath))
    invalidateDedupedGet('workflow-manifests')
    const response = await api.delete('/api/workflows/manifest', {
      params: { workspace_path: workspacePath }
    })
    return response.data
  },

  deleteWorkflowFolder: async (workspacePath: string) => {
    invalidateDedupedGet('workflow-manifests')
    const response = await api.delete('/api/workflows/folder', {
      params: { workspace_path: workspacePath }
    })
    return response.data
  },

  duplicateWorkflowManifest: async (request: DuplicateWorkflowManifestRequest) => {
    invalidateDedupedGet('workflow-manifests')
    const response = await api.post('/api/workflows/manifest/duplicate', request)
    return response.data
  },

}

// --- Auth API ---
export interface AuthUser {
  avatar_url?: string
  avatar_icon?: string
  avatar_color?: string
  id: string
  username: string
  email?: string
  provider?: string
  is_bot_manager?: boolean
  /** Account role. */
  role?: 'admin' | 'member'
  /** Account UI profile: basic (simpler workspace) or expert (full workspace; default) (#6607). */
  experience_mode?: '' | 'basic' | 'expert' | 'standard' | 'developer'
  workflow_access?: 'read' | 'write' | 'owner'
  can_run_workflows?: boolean
  can_write_workflows?: boolean
  can_manage_workflow_access?: boolean
  workflow_permissions_enabled?: boolean
  brain_available?: boolean
  // null/undefined means unrestricted -- the deployment's own enabledProductSurfaces
  // (and every workflow) applies. An array narrows to exactly those products,
  // per-user; an EMPTY array means none.
  allowed_products?: string[] | null
  allowed_workflow_ids?: string[] | null
  // Account level (docs/design/user_accounts_and_workflow_sharing.md):
  // one role per account (admin or member).
  is_admin?: boolean
  /** Reviews every Code workspace's cost, chats and files (read-only, audited). */
  is_crew_reviewer?: boolean
  /** Reads Vault (setup, access, audit, SQL queries) without being an admin; changes nothing. */
  is_vault_reader?: boolean
  can_create?: boolean
  /** Per product, whether this account may create there (PLAT-767). */
  can_create_in?: Record<string, boolean>
  can_edit?: boolean
  /** Effective access per visible workflow id. Gate workflow actions on this, never on the global flags alone. */
  workflows?: Record<string, 'owner' | 'write' | 'read'>
}

/** One account as the admin page sees it (never the password hash). */
export interface AdminUser {
  avatar_url?: string
  avatar_icon?: string
  avatar_color?: string
  id: string
  username: string
  email?: string
  provider: string
  has_password: boolean
  role: 'admin' | 'member'
  products: string[]
  /** Products this account may create in; null means every product it may open. */
  create_products?: string[] | null
  /** A permission on top of the role: reviews every Code, read-only and audited. */
  crew_reviewer?: boolean
  /** A permission on top of the role: reads Vault, changes nothing. */
  vault_reader?: boolean
  disabled: boolean
  /** Account UI profile: basic (simpler workspace) or expert (full workspace; default) (#6607). */
  experience_mode?: '' | 'basic' | 'expert' | 'standard' | 'developer'
  /** Added by email, no password, and not signed in with SSO yet. */
  invited?: boolean
  /** Tokens per UTC day / Monday-start week on the shared server accounts; absent = unlimited. */
  token_limits?: TokenLimits
  /** Per shared account (provider, e.g. "codex-cli"): this person's override of the account's default limits. */
  account_token_limits?: Record<string, TokenLimits>
  /** Per shared account (provider): this person's model override; ["*"] = every model. Absent = the account's list. */
  account_allowed_models?: Record<string, string[]>
  token_usage?: SharedAccountTokenUsage
  created_at?: string
  updated_at?: string
}

/** Tokens per day/week; 0 or absent is unlimited. In an account override, -1 is unlimited even when the account has a default and 0 falls back to it. */
export interface TokenLimits {
  daily?: number
  weekly?: number
}

/** A person's tokens on the shared server accounts against their limits (GET /api/me/token-usage). */
export interface SharedAccountTokenUsage {
  timezone: string
  counting_note?: string
  daily_used: number
  weekly_used: number
  daily_cache_read_tokens?: number
  weekly_cache_read_tokens?: number
  daily_limit?: number
  weekly_limit?: number
  day_resets_at: string
  week_resets_at: string
  state: 'ok' | 'warning' | 'over'
  /** Per shared account (provider): its own use and effective limits (PLAT-693). */
  accounts?: Record<string, SharedAccountUsage>
}

/** One shared account's use and limits for a person: the account default, their override, and the effective limits. */
export interface SharedAccountUsage {
  label: string
  daily_used: number
  weekly_used: number
  daily_cache_read_tokens?: number
  weekly_cache_read_tokens?: number
  daily_limit?: number
  weekly_limit?: number
  default_limits?: TokenLimits
  override?: TokenLimits
  state: 'ok' | 'warning' | 'over'
}

export interface AdminUserWrite {
  username?: string
  email?: string
  password?: string
  role?: 'admin' | 'member'
  products?: string[]
  /** Sets the products this account may create in (PLAT-767). */
  create_products?: string[]
  /** Returns create permissions to the role's default. */
  clear_create_products?: boolean
  crew_reviewer?: boolean
  vault_reader?: boolean
  disabled?: boolean
  /** Account UI profile: basic (simpler workspace) or expert (full workspace) (#6607). */
  experience_mode?: '' | 'basic' | 'expert'
  /** Replaces both limits; 0 is unlimited. */
  token_limits?: TokenLimits
  /** Sets the override of each named shared account (both fields); no limit removes it. */
  account_token_limits?: Record<string, TokenLimits>
  /** Sets the model override of each named shared account: a list, ["*"] for every model, null to use the account's list. */
  account_allowed_models?: Record<string, string[] | null>
}

export interface AuthResponse {
  return_to?: string
  token: string
  user: AuthUser
}

export interface AuthUsersResponse {
  users: AuthUser[]
  total: number
}

export interface AuthProvider {
  name: string
  type: 'credentials' | 'oauth'
  auth_url?: string
  /** Button text for a provider the sign-in page has no entry for (company OIDC sign-in). */
  label?: string
}

export interface AuthModeResponse {
  multi_user_mode: boolean
  qr_only_mode?: boolean
  registration_enabled?: boolean
  messaging_only?: boolean
  providers: AuthProvider[]
}

export interface OAuthStartResponse {
  auth_url: string
  state: string
}

export interface DesktopConnectResponse {
  connect_url: string
  server_url: string
  expires_at: string
}

export interface PhoneLoginCodeResponse {
  code_id: string
  login_url: string
  short_code?: string
  return_to: string
  expires_at: string
  ttl_seconds: number
  username?: string
}

export interface PhoneLoginStatusResponse {
  code_id: string
  status: 'pending' | 'redeemed' | 'revoked' | 'expired'
}

export type DirectRemoteMethod = 'instant' | 'tailscale' | 'domain'

export type DirectRemoteState =
  | 'off'
  | 'installing'
  | 'starting'
  | 'on'
  | 'needs_helper'
  | 'error'
  | 'refused'

export interface DirectRemoteDevice {
  id: string
  name: string
  method: string
  signed_in_at: string
  seen_at: string
  pwa?: boolean
}

export type DirectRemoteScope = 'selected' | 'all'

export interface DirectRemotePlace {
  id: string
  name: string
  kind: 'local' | 'ssh'
  online: boolean
  project_count: number
  relayed_count?: number
  server_signed_in?: boolean
}

export interface DirectRemoteStatusResponse {
  status: DirectRemoteState
  method: DirectRemoteMethod
  url?: string
  host?: string
  mac_name: string
  helper_installed: boolean
  tailscale_available: boolean
  domain_url?: string
  has_domain_token: boolean
  error?: string
  refusal_reason?: string
  devices: DirectRemoteDevice[]
  allowed_projects?: string[]
  scope?: DirectRemoteScope
  server_relay_enabled?: boolean
  server_connection_id?: string
  server_relay_syncing?: boolean
  server_relay_error?: string
  places?: DirectRemotePlace[]
}

export interface DirectRemoteServerRelayInput {
  enabled: boolean
  connection_id?: string
}

export interface DirectRemoteStartInput {
  method?: DirectRemoteMethod
  domain_url?: string
  domain_token?: string
  auto_install?: boolean
  project_id?: string
  scope?: DirectRemoteScope
}

export interface DirectRemoteProjectsInput {
  allowed_projects?: string[]
  add_project_id?: string
  remove_project_id?: string
  scope?: DirectRemoteScope
}

export const directRemoteApi = {
  getStatus: async (connection?: string, opts?: { refresh?: boolean }): Promise<DirectRemoteStatusResponse> => {
    const path = opts?.refresh ? '/api/direct-remote/status?refresh=true' : '/api/direct-remote/status'
    const response = await api.get(path, {
      skipSessionContext: true,
      ...(connection ? { connection } : {}),
    })
    return response.data
  },
  setServerRelay: async (input: DirectRemoteServerRelayInput): Promise<DirectRemoteStatusResponse> => {
    const response = await api.post('/api/direct-remote/server-relay', input, {
      skipSessionContext: true,
      timeout: 60000,
    })
    return response.data
  },
  start: async (input: DirectRemoteStartInput = {}, connection?: string): Promise<DirectRemoteStatusResponse> => {
    const response = await api.post('/api/direct-remote/start', input, {
      skipSessionContext: true,
      timeout: 120000,
      ...(connection ? { connection } : {}),
    })
    return response.data
  },
  stop: async (connection?: string, clearProjects?: boolean): Promise<DirectRemoteStatusResponse> => {
    const response = await api.post(
      '/api/direct-remote/stop',
      clearProjects ? { clear_projects: true } : undefined,
      {
        skipSessionContext: true,
        ...(connection ? { connection } : {}),
      },
    )
    return response.data
  },
  setProjects: async (input: DirectRemoteProjectsInput, connection?: string): Promise<DirectRemoteStatusResponse> => {
    const response = await api.put('/api/direct-remote/projects', input, {
      skipSessionContext: true,
      ...(connection ? { connection } : {}),
    })
    return response.data
  },
  createQRCode: async (returnTo?: string, connection?: string): Promise<PhoneLoginCodeResponse> => {
    const response = await api.post(
      '/api/direct-remote/qr',
      returnTo ? { return_to: returnTo } : {},
      { skipSessionContext: true, ...(connection ? { connection } : {}) },
    )
    return response.data
  },
  getQRCodeStatus: async (codeId: string, connection?: string): Promise<PhoneLoginStatusResponse> => {
    const response = await api.get(`/api/direct-remote/qr/${encodeURIComponent(codeId)}`, {
      skipSessionContext: true,
      ...(connection ? { connection } : {}),
    })
    return response.data
  },
  revokeQRCode: async (codeId: string, connection?: string): Promise<void> => {
    await api.delete(`/api/direct-remote/qr/${encodeURIComponent(codeId)}`, {
      skipSessionContext: true,
      ...(connection ? { connection } : {}),
    })
  },
  revokeDevice: async (sessionId: string, connection?: string): Promise<DirectRemoteStatusResponse> => {
    const response = await api.delete(`/api/direct-remote/devices/${encodeURIComponent(sessionId)}`, {
      skipSessionContext: true,
      ...(connection ? { connection } : {}),
    })
    return response.data
  },
  revokeAllDevices: async (connection?: string): Promise<DirectRemoteStatusResponse> => {
    const response = await api.delete('/api/direct-remote/devices', {
      skipSessionContext: true,
      ...(connection ? { connection } : {}),
    })
    return response.data
  },
}

export interface PersonalAccessToken {
  non_expiring?: boolean
  id: string
  name: string
  scopes: string[]
  workflow_ids: string[] | null
  all_workflows: boolean
  created_at: string
  expires_at: string
  last_used_at: string | null
  revoked_at: string | null
  knowledgebase_folders?: Array<{ folder_path: string; role: 'reader' | 'editor' }> | null
  knowledgebase_identity_id?: string
}
export interface CreateAccessTokenInput {
  local_full_access?: boolean
  crew_ids?: string[]
  all_crews?: boolean
  name: string
  scopes: string[]
  workflow_ids: string[]
  all_workflows: boolean
  expires_in_days?: number
  knowledgebase_folders?: Array<{ folder_path: string; role: 'reader' | 'editor' }> | null
  knowledgebase_identity_id?: string
}

export const externalSkillApi = {
  fetchSkillMD: async (): Promise<string> => {
    return (await api.get('/api/external/v1/skill.md', { responseType: 'text' })).data
  },
  downloadSkillZIP: async (): Promise<Blob> => {
    return (await api.get('/api/external/v1/skill.zip', { responseType: 'blob' })).data
  },
  downloadCoworkPlugin: async (): Promise<Blob> => {
    return (await api.get('/api/external/v1/agentworks.plugin', { responseType: 'blob' })).data
  },
}

export const authApi = {
  listAccessTokens: async (): Promise<{ tokens: PersonalAccessToken[] }> => {
    return (await api.get('/api/auth/access-tokens')).data
  },
  createAccessToken: async (input: CreateAccessTokenInput): Promise<{ token: string; access_token: PersonalAccessToken }> => {
    return (await api.post('/api/auth/access-tokens', input)).data
  },
  revokeAccessToken: async (id: string): Promise<void> => {
    await api.delete(`/api/auth/access-tokens/${encodeURIComponent(id)}`)
  },
  // Get authentication mode and available providers
  getAuthMode: async (): Promise<AuthModeResponse> => {
    const response = await api.get('/api/auth/mode')
    return response.data
  },

  // Register a new user (only available in multi-user mode)
  register: async (username: string, password: string): Promise<{ status: string }> => {
    const response = await api.post('/api/auth/register', { username, password })
    return response.data
  },

  // Login with credentials (for "simple" and "supabase" providers)
  login: async (username: string, password: string, provider?: string): Promise<AuthResponse> => {
    const response = await api.post('/api/auth/login', { username, password, provider })
    return response.data
  },

  // Start OAuth flow for a provider (for "cognito" and "supabase" OAuth)
  startOAuth: async (provider: string, redirectUri: string, returnTo?: string | null): Promise<OAuthStartResponse> => {
    const response = await api.post('/api/auth/start', { provider, redirect_uri: redirectUri, ...(returnTo ? { return_to: returnTo } : {}) })
    return response.data
  },

  // Handle OAuth callback - exchange code for app JWT
  handleOAuthCallback: async (code: string, state: string): Promise<AuthResponse> => {
    const response = await api.get('/api/auth/callback', {
      params: { code, state }
    })
    return response.data
  },

  createDesktopConnect: async (challenge: string): Promise<DesktopConnectResponse> => {
    const response = await api.post('/api/auth/desktop/connect', { challenge })
    return response.data
  },

  createPhoneLoginCode: async (returnTo?: string): Promise<PhoneLoginCodeResponse> => {
    const response = await api.post('/api/auth/phone/code', returnTo ? { return_to: returnTo } : {})
    return response.data
  },

  getPhoneLoginCodeStatus: async (codeId: string): Promise<PhoneLoginStatusResponse> => {
    const response = await api.get(`/api/auth/phone/code/${encodeURIComponent(codeId)}`)
    return response.data
  },

  revokePhoneLoginCode: async (codeId: string): Promise<void> => {
    await api.delete(`/api/auth/phone/code/${encodeURIComponent(codeId)}`)
  },

  exchangePhoneLoginCode: async (code: string): Promise<AuthResponse> => {
    const response = await api.post('/api/auth/phone/exchange', { code })
    return response.data
  },

  // Logout
  logout: async (): Promise<void> => {
    const token = getAuthToken()
    await api.post('/api/auth/logout', undefined, { headers: { Authorization: token ? `Bearer ${token}` : '' } })
  },

  // Get current user info
  getCurrentUser: async (): Promise<AuthUser> => {
    const response = await api.get('/api/auth/me')
    return response.data
  },

  getAccountProfile: async (): Promise<{ experience_mode: '' | 'basic' | 'expert' | 'standard' | 'developer' }> => {
    const response = await api.get('/api/account/profile', { skipSessionContext: true })
    return response.data
  },

  updateAccountProfile: async (experience_mode: 'basic' | 'expert'): Promise<{ experience_mode: '' | 'basic' | 'expert' }> => {
    const response = await api.put('/api/account/profile', { experience_mode }, { skipSessionContext: true })
    return response.data
  },

  listUsers: async (): Promise<AuthUsersResponse> => {
    const response = await api.get('/api/auth/users')
    return response.data
  },

  listWorkflowUserPermissions: async (): Promise<WorkflowUserPermissionsResponse> => {
    const response = await api.get('/api/workflow/user-permissions')
    return response.data
  },

  upsertWorkflowUserPermission: async (
    userKey: string,
    workflowAccess: 'read' | 'write' | 'owner'
  ): Promise<WorkflowUserPermission> => {
    const response = await api.put('/api/workflow/user-permissions', {
      user_key: userKey,
      workflow_access: workflowAccess,
    })
    return response.data
  },

  deleteWorkflowUserPermission: async (userKey: string): Promise<void> => {
    await api.delete(`/api/workflow/user-permissions?user_key=${encodeURIComponent(userKey)}`)
  },

  // --- account management (config/users.json; admins only) ---
  listAdminUsers: async (): Promise<{ users: AdminUser[]; products: string[]; shared_products: string[] }> => {
    // A load that never answers must end in an error with a Retry, not an endless spinner.
    const response = await api.get('/api/admin/users', { timeout: 15000 })
    return response.data
  },
  updateAdminUser: async (id: string, patch: AdminUserWrite): Promise<AdminUser> => {
    const response = await api.put(`/api/admin/users/${encodeURIComponent(id)}`, patch)
    return response.data
  },
  deleteAdminUser: async (id: string): Promise<void> => {
    await api.delete(`/api/admin/users/${encodeURIComponent(id)}`)
  },
  getMyTokenUsage: async (): Promise<SharedAccountTokenUsage> => {
    const response = await api.get('/api/me/token-usage')
    return response.data
  },
  changeOwnPassword: async (currentPassword: string, newPassword: string): Promise<void> => {
    await api.post('/api/auth/password', { current_password: currentPassword, new_password: newPassword })
  },

  // --- per-workflow sharing (workflow_access.go) ---
  listUserDirectory: async (): Promise<{ users: WorkflowAccessUser[] }> => {
    const response = await api.get('/api/users/directory')
    return response.data
  },
}

export interface WorkflowAccessUser {
  id: string
  username: string
  email?: string
}


export interface WorkflowUserPermission {
  user_key: string
  workflow_access: 'read' | 'write' | 'owner'
}

export interface WorkflowUserPermissionsResponse {
  permissions: WorkflowUserPermission[]
  total: number
}

// --- Workflow manifest API ---
export const workflowManifestApi = {
  listWorkflowManifests: async (): Promise<ListWorkflowManifestsResponse> => {
    // Same key as agentApi.listWorkflowManifests: one request on page open.
    return dedupedGet('workflow-manifests', async () => {
      const response = await api.get('/api/workflows/manifests')
      return response.data
    })
  },

  getWorkflowManifest: async (workspacePath: string): Promise<GetWorkflowManifestResponse> => {
    // Several panels read the same manifest when a workflow opens; share one request.
    return dedupedGet(workflowManifestKey(workspacePath), async () => {
      const response = await api.get('/api/workflows/manifest', {
        params: { workspace_path: workspacePath }
      })
      return response.data
    })
  },

  createWorkflowManifest: async (request: CreateWorkflowManifestRequest) => {
    invalidateDedupedGet(workflowManifestKey(request.workspace_path))
    invalidateDedupedGet('workflow-manifests')
    const response = await api.post('/api/workflows/manifest', request)
    return response.data
  },

  updateWorkflowManifest: async (request: UpdateWorkflowManifestRequest) => {
    invalidateDedupedGet(workflowManifestKey(request.workspace_path))
    invalidateDedupedGet('workflow-manifests')
    const response = await api.put('/api/workflows/manifest', request)
    return response.data
  },

  deleteWorkflowManifest: async (workspacePath: string) => {
    invalidateDedupedGet(workflowManifestKey(workspacePath))
    invalidateDedupedGet('workflow-manifests')
    const response = await api.delete('/api/workflows/manifest', {
      params: { workspace_path: workspacePath }
    })
    return response.data
  },

  deleteWorkflowFolder: async (workspacePath: string) => {
    invalidateDedupedGet('workflow-manifests')
    const response = await api.delete('/api/workflows/folder', {
      params: { workspace_path: workspacePath }
    })
    return response.data
  },

  duplicateWorkflowManifest: async (request: DuplicateWorkflowManifestRequest) => {
    invalidateDedupedGet('workflow-manifests')
    const response = await api.post('/api/workflows/manifest/duplicate', request)
    return response.data
  },
}

export const workFolderApi = {
  listWorkFolders: async (): Promise<WorkFolderListResponse> => {
    const response = await api.get('/api/work/folders')
    return response.data
  },

  addWorkFolder: async (request: WorkFolderAddRequest): Promise<{ folder: WorkFolderGrant }> => {
    const response = await api.post('/api/work/folders', request)
    return response.data
  },

  deleteWorkFolder: async (id: string): Promise<{ success: boolean }> => {
    const response = await api.delete(`/api/work/folders/${encodeURIComponent(id)}`)
    return response.data
  },
}

export default api

export interface WorkflowTeamMember {
  notify: boolean
  approval_ids?: string[]
  user_id: string
  run: boolean
  manage_schedules: boolean
  approve: boolean
  publish: boolean
}
export interface WorkflowTeamPolicy {
  leader_id: string
  revision: number
  contributors: WorkflowTeamMember[]
  routes: Array<{ step_id: string; route_id: string; contributor_id: string }>
  read_only_step_ids?: string[]
}
export interface WorkflowTeamInfo {
  can_manage: boolean
  team: WorkflowTeamPolicy | null
  routes: Array<{ step_id: string; route_id: string; name: string }>
  my_user_id: string
  plan_revision: string
}
export const workflowTeamApi = {
  get: async (workspacePath: string): Promise<WorkflowTeamInfo> =>
    (await api.get('/api/workflow/team', { params: { workspace_path: workspacePath } })).data,
  save: async (workspacePath: string, team: WorkflowTeamPolicy, expectedRevision: number): Promise<WorkflowTeamInfo> =>
    (await api.put('/api/workflow/team', { workspace_path: workspacePath, team, expected_revision: expectedRevision })).data,
}
