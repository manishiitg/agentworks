/** Helpers for Company › Sign-in apps (#6306). */

export function errorText(cause: unknown, fallback: string): string {
  const data = (cause as { response?: { data?: unknown } })?.response?.data
  if (typeof data === 'string' && data.trim()) return data.trim()
  if (data && typeof data === 'object' && typeof (data as { error?: unknown }).error === 'string') return (data as { error: string }).error
  return cause instanceof Error && cause.message ? cause.message : fallback
}

/** Reads Google's downloaded client file ({"web": {...}} or {"installed": {...}}). The secret stays in memory only. */
export function parseGoogleClientFile(text: string): { client_id: string; client_secret: string; project_id?: string } {
  let parsed: unknown
  try { parsed = JSON.parse(text) } catch { throw new Error('This file is not the client file Google gives you. Download it again from Google Cloud › Clients.') }
  const root = parsed as Record<string, unknown>
  const client = (root?.web ?? root?.installed ?? root) as Record<string, unknown> | undefined
  const id = typeof client?.client_id === 'string' ? client.client_id.trim() : ''
  const secret = typeof client?.client_secret === 'string' ? client.client_secret.trim() : ''
  if (!id || !secret) throw new Error('This file has no client ID and secret. Download the client file again from Google Cloud › Clients.')
  const project = typeof client?.project_id === 'string' ? client.project_id.trim() : ''
  return { client_id: id, client_secret: secret, ...(project ? { project_id: project } : {}) }
}
