import api, { getAuthToken, getDesktopApiBaseUrl } from '../../services/api'
import type { AvatarFields } from '../ui/Avatar'

/** The caller's own picture on this app's server, or, with `connection`, on the server that hosts a Team (its
 * account is the one teammates see). Same route either way, through the saved-connection proxy. */
export async function avatarRequest(
  connection: string | undefined,
  method: 'GET' | 'PUT',
  body?: unknown,
  slack = false,
): Promise<AvatarFields & { preview?: string }> {
  const path = slack ? '/api/account/avatar?suggest=slack' : '/api/account/avatar'
  if (!connection)
    return (
      method === 'GET'
        ? await api.get<AvatarFields>(path, { skipSessionContext: true })
        : await api.put<AvatarFields>('/api/account/avatar', body, { skipSessionContext: true })
    ).data
  const response = await fetch(`${getDesktopApiBaseUrl()}/api/connections/${encodeURIComponent(connection)}${path}`, {
    method,
    headers: { Authorization: `Bearer ${getAuthToken() || ''}`, 'Content-Type': 'application/json' },
    ...(body === undefined ? {} : { body: JSON.stringify(body) }),
  })
  if (!response.ok)
    throw Object.assign(new Error('save failed'), { response: { data: await response.text().catch(() => '') } })
  return (await response.json()) as AvatarFields
}
