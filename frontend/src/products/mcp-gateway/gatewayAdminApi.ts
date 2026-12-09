import { getApiBaseUrl, getAuthToken } from '../../services/api'
import type {
  GatewayAPIKey,
  GatewayAccessCondition,
  GatewayAccessConditionOp,
  GatewayAccessPackage,
  GatewayAccessPackageStatus,
  GatewayAccessToolRule,
  GatewayAuditEvent,
  GatewayAuditProvider,
  GatewayAuditSettings,
  GatewayAuditWriteMode,
  GatewayConnector,
  GatewayGroup,
  GatewayGroupPermission,
  GatewayGroupPermissionSource,
  GatewayNullableBytes,
  GatewayProvider,
  GatewayTool,
  GatewayUsageBucket,
  GatewayUsageSummary,
  GatewayUser,
} from '../../generated/mcp-gateway-admin'

export type {
  GatewayAPIKey,
  GatewayAccessCondition,
  GatewayAccessConditionOp,
  GatewayAccessPackage,
  GatewayAccessPackageStatus,
  GatewayAccessToolRule,
  GatewayAuditEvent,
  GatewayAuditProvider,
  GatewayAuditSettings,
  GatewayAuditWriteMode,
  GatewayConnector,
  GatewayGroup,
  GatewayGroupPermission,
  GatewayGroupPermissionSource,
  GatewayNullableBytes,
  GatewayProvider,
  GatewayTool,
  GatewayUsageBucket,
  GatewayUsageSummary,
  GatewayUser,
}

/**
 * Typed client for the MCP Gateway admin API (`/api/admin/*`).
 *
 * Wire DTOs are generated from `agent_go/pkg/apicontract/mcp_gateway_admin.go`.
 */
export function getAuditSettings(base: string): Promise<GatewayAuditSettings> {
  return request(base, '/api/admin/audit/settings')
}

// Go's nil slices and older saved policies can encode empty rules/conditions
// as null. Normalize at the API boundary for every permission-review consumer.
type GatewayAccessPackageResponse = Omit<GatewayAccessPackage, 'rules'> & {
  rules?: (Omit<GatewayAccessPackage['rules'][number], 'conditions'> & {
    conditions?: GatewayAccessCondition[] | null
  })[] | null
}

function normalizeAccessPackage(policy: GatewayAccessPackageResponse): GatewayAccessPackage {
  return { ...policy, rules: (policy.rules ?? []).map(rule => ({ ...rule, conditions: rule.conditions ?? [] })) }
}

export class GatewayApiError extends Error {
  status: number

  constructor(status: number, message: string) {
    super(message)
    this.name = 'GatewayApiError'
    this.status = status
  }
}

export const GATEWAY_AUTH_REQUIRED_EVENT = 'caplayer-admin-auth-required'

async function request<T>(base: string, path: string, init?: RequestInit): Promise<T> {
  let resp: Response
  try {
    const token = getAuthToken()
    resp = await fetch(`${getApiBaseUrl()}/api/caplayer${path}`, {
      ...init,
      headers: { Accept: 'application/json', ...(init?.headers ?? {}), ...(token ? { Authorization: `Bearer ${token}` } : {}) },
    })
  } catch {
    throw new GatewayApiError(0, 'Gateway is unreachable. Start the backend with the gateway enabled and retry.')
  }
  if (resp.status === 204) return undefined as T
  let data: unknown = null
  try {
    data = await resp.json()
  } catch {
    // Non-JSON body; fall through to the status check below.
  }
  if (!resp.ok) {
    if (resp.status === 401 && typeof window !== 'undefined') {
      window.dispatchEvent(new CustomEvent(GATEWAY_AUTH_REQUIRED_EVENT, { detail: base }))
    }
    const detail =
      typeof data === 'object' && data !== null && 'error' in data && typeof (data as { error: unknown }).error === 'string'
        ? (data as { error: string }).error
        : `Request failed (${resp.status})`
    throw new GatewayApiError(resp.status, detail)
  }
  return data as T
}

function post<T>(base: string, path: string, body: unknown): Promise<T> {
  return request<T>(base, path, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  })
}

export function listUsers(base: string): Promise<{ users: GatewayUser[] }> {
  return request(base, '/api/admin/users')
}

export function listGroups(base: string): Promise<{ groups: GatewayGroup[] }> {
  return request(base, '/api/admin/groups')
}

export function createGroup(base: string, id: string, name: string, description = ''): Promise<{ id: string }> {
  return post(base, '/api/admin/groups', { ID: id, Name: name, ...(description ? { Description: description } : {}) })
}

export function renameGroup(base: string, id: string, name: string, description?: string): Promise<{ status: string }> {
  return post(base, `/api/admin/groups/${encodeURIComponent(id)}`, { Name: name, ...(description !== undefined ? { Description: description } : {}) })
}

export function listGroupKeys(base: string, groupId: string): Promise<{ keys: GatewayAPIKey[] }> {
  return request(base, `/api/admin/groups/${encodeURIComponent(groupId)}/keys`)
}

export function createGroupKey(base: string, groupId: string, label: string): Promise<GatewayAPIKey> {
  return post(base, `/api/admin/groups/${encodeURIComponent(groupId)}/keys`, { Label: label })
}

export function revokeGroupKey(base: string, groupId: string, keyId: string): Promise<void> {
  return request(base, `/api/admin/groups/${encodeURIComponent(groupId)}/keys/${encodeURIComponent(keyId)}`, {
    method: 'DELETE',
  })
}

export function listMembers(base: string, groupId: string): Promise<{ members: string[] }> {
  return request(base, `/api/admin/groups/${encodeURIComponent(groupId)}/members`)
}

export function addMember(base: string, groupId: string, userId: string): Promise<{ status: string }> {
  return post(base, `/api/admin/groups/${encodeURIComponent(groupId)}/members`, { user_id: userId })
}

export function removeMember(base: string, groupId: string, userId: string): Promise<void> {
  return request(base, `/api/admin/groups/${encodeURIComponent(groupId)}/members/${encodeURIComponent(userId)}`, {
    method: 'DELETE',
  })
}

export function listGroupServers(base: string, groupId: string): Promise<{ servers: string[]; read_only?: string[] }> {
  return request(base, `/api/admin/groups/${encodeURIComponent(groupId)}/servers`)
}

/** readOnly: only the server's read tools; omitted keeps the current level. */
export function attachGroupServer(base: string, groupId: string, connectorId: string, readOnly?: boolean): Promise<{ status: string; level?: string }> {
  return post(base, `/api/admin/groups/${encodeURIComponent(groupId)}/servers`, { connector_id: connectorId, ...(readOnly === undefined ? {} : { read_only: readOnly }) })
}

export function detachGroupServer(base: string, groupId: string, connectorId: string): Promise<void> {
  return request(base, `/api/admin/groups/${encodeURIComponent(groupId)}/servers/${encodeURIComponent(connectorId)}`, {
    method: 'DELETE',
  })
}

export function removeGroupServerAccess(base: string, groupId: string, connectorId: string): Promise<void> {
  return request(base, `/api/admin/groups/${encodeURIComponent(groupId)}/servers/${encodeURIComponent(connectorId)}/access`, { method: 'DELETE' })
}

export function listConnectors(base: string): Promise<{ connectors: GatewayConnector[] }> {
  return request(base, '/api/admin/connectors')
}

export function createConnector(base: string, input: { Provider: string; Label: string; Slug: string; URL: string; BearerToken?: string }): Promise<GatewayConnector> {
  return post(base, '/api/admin/connectors', input)
}

export function syncConnector(base: string, id: string): Promise<{ status: string }> {
  return post(base, `/api/admin/connectors/${encodeURIComponent(id)}/sync`, {})
}

export function setConnectorBearer(base: string, id: string, bearerToken: string): Promise<{ status: string }> {
  return post(base, `/api/admin/connectors/${encodeURIComponent(id)}/credential`, { BearerToken: bearerToken })
}

export function deleteConnector(base: string, id: string): Promise<void> {
  return request(base, `/api/admin/connectors/${encodeURIComponent(id)}`, { method: 'DELETE' })
}

/** access: each tool's effective read/write; label is the admin's own, if any. */
export function listTools(base: string): Promise<{ tools: GatewayTool[]; access?: { public_name: string; access: 'read' | 'write'; label?: 'read' | 'write' }[] }> {
  return request(base, '/api/admin/tools')
}

export function listToolVersions(base: string, publicName: string): Promise<{ versions: GatewayTool[] }> {
  return request(base, `/api/admin/tools/${encodeURIComponent(publicName)}/versions`)
}

/** An admin's read/write label for read-only server grants; '' returns to the server's hint. */
export function setToolAccess(base: string, publicName: string, access: 'read' | 'write' | ''): Promise<{ access: 'read' | 'write' }> {
  return post(base, `/api/admin/tools/${encodeURIComponent(publicName)}/access`, { access })
}

export function approveTool(base: string, tool: GatewayTool): Promise<GatewayTool> {
  return post(base, `/api/admin/tools/${encodeURIComponent(tool.PublicName)}/approve`, {
    fingerprint: tool.Fingerprint,
    version: tool.Version,
  })
}

export function getGrants(base: string, subject: { user: string } | { group: string }): Promise<string[]> {
  const query = 'user' in subject ? `user=${encodeURIComponent(subject.user)}` : `group=${encodeURIComponent(subject.group)}`
  return request<{ user_grants?: string[]; group_grants?: string[] }>(base, `/api/admin/grants?${query}`).then(
    (data) => ('user' in subject ? (data.user_grants ?? []) : (data.group_grants ?? [])),
  )
}

export function setGrant(
  base: string,
  subject: { user: string } | { group: string },
  tool: string,
  grant: boolean,
): Promise<{ status: string }> {
  return post(base, '/api/admin/grants', {
    ...('user' in subject ? { user_id: subject.user } : { group_id: subject.group }),
    tool,
    grant,
  })
}

export interface GatewayAuditFilter {
  user?: string
  group?: string
  client?: string
  connector?: string
  tool?: string
  decision?: string
  outcome?: string
  after?: string
  before?: string
}

export function auditPath(filter: GatewayAuditFilter, limit?: number, format?: 'csv' | 'json'): string {
  const params = new URLSearchParams()
  for (const [key, value] of Object.entries(filter)) if (value) params.set(key, value)
  if (limit) params.set('limit', String(limit))
  if (format) params.set('format', format)
  return `/api/admin/audit?${params.toString()}`
}

export function listAudit(base: string, limit: number, filter: GatewayAuditFilter = {}): Promise<{ events: GatewayAuditEvent[] }> {
  return request(base, auditPath(filter, limit))
}

export function getUsage(base: string, filter: GatewayAuditFilter = {}): Promise<GatewayUsageSummary> {
  const params = new URLSearchParams()
  for (const [key, value] of Object.entries(filter)) if (value) params.set(key, value)
  return request(base, `/api/admin/usage?${params.toString()}`)
}

export function listCatalog(base: string): Promise<{ providers: GatewayProvider[] }> {
  return request(base, '/api/admin/catalog')
}

export async function listAccessPackages(base: string): Promise<{ packages: GatewayAccessPackage[] }> {
  const result = await request<{ packages?: GatewayAccessPackageResponse[] | null }>(base, '/api/admin/access/packages')
  return { packages: (result.packages ?? []).map(normalizeAccessPackage) }
}

export function listGroupPermissions(base: string, groupId: string): Promise<{ permissions: GatewayGroupPermission[] }> {
  return request(base, `/api/admin/groups/${encodeURIComponent(groupId)}/permissions`)
}

