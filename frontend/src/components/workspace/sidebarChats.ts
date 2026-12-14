import { listProjectSideChats } from '../../products/work/sideChatListCache'
import { getAuthToken, getDesktopApiBaseUrl, getLocalApiBaseUrl } from '../../services/api'
import type { AgentProfileSideChat } from '../../services/api-types'
import { getRawActiveWorkspaceId } from '../../utils/desktopConnection'

// Threads and Projects must ask the same server, even if a second server has
// a project with the same id. Never fall back to the current workspace on error.
export async function sidebarChats(project: string, connection = getRawActiveWorkspaceId(), force = false): Promise<AgentProfileSideChat[]> {
  if (connection === getRawActiveWorkspaceId()) return listProjectSideChats('work', project, true, force)
  const base = connection === 'local' ? getLocalApiBaseUrl() : `${getDesktopApiBaseUrl()}/api/connections/${encodeURIComponent(connection)}`
  const response = await fetch(`${base}/api/agent-profiles/work/side-chats?project_id=${encodeURIComponent(project)}&with_default=1`, {
    headers: { Authorization: `Bearer ${getAuthToken() || ''}` }, signal: AbortSignal.timeout(15000),
  })
  if (!response.ok) throw Object.assign(new Error('Chats unavailable'), { status: response.status })
  const rows = await response.json()
  if (!Array.isArray(rows)) throw new Error('Invalid chat list')
  return rows
}
