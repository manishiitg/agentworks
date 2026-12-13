import { create } from 'zustand'
import { captureChatIdentity, isChatIdentityCurrent } from '../../utils/chatIdentity'
import { getRawActiveWorkspaceId } from '../../utils/desktopConnection'
import { currentProductRoute } from '../../utils/productRoutes'

export type SidebarProjectAction = 'new' | 'chat' | 'skills' | 'settings' | 'delete' | 'new-workflow' | 'new-app' | 'draft'

export const NEW_WORKFLOW_DRAFT_PROMPT = 'I want to create a new workflow. Ask me what it should do, then build it.'
export const NEW_APP_DRAFT_PROMPT = 'I want to create a new app. Ask me what it should do, then build it.'
type Request = {
  projectId: string
  action: SidebarProjectAction
  identity: number
  connection: string
  /** Optional draft prompt and target agent conversation_key for action === 'draft' (#7684). */
  draft?: string
  agentKey?: string
}

export const useSidebarProjectAction = create<{ request: Request | null }>(() => ({ request: null }))
let stopWatching: (() => void) | undefined

function stillOpening(request: Request): boolean {
  const route = currentProductRoute()
  return isChatIdentityCurrent(request.identity) && getRawActiveWorkspaceId() === request.connection &&
    route?.surface === 'work' && route.id === request.projectId
}

/** One in-memory navigation handoff, not a saved action or a permission grant. */
export function requestSidebarProjectAction(
  projectId: string,
  action: SidebarProjectAction,
  open: () => void,
  payload?: { draft?: string; agentKey?: string },
) {
  const previous = useSidebarProjectAction.getState().request
  if (previous) takeSidebarProjectAction(previous)
  const request: Request = {
    projectId,
    action,
    identity: captureChatIdentity(),
    connection: getRawActiveWorkspaceId(),
    ...(payload?.draft ? { draft: payload.draft } : {}),
    ...(payload?.agentKey ? { agentKey: payload.agentKey } : {}),
  }
  open()
  if (!stillOpening(request)) return
  const movedAway = () => { if (!stillOpening(request)) takeSidebarProjectAction(request) }
  window.addEventListener('popstate', movedAway)
  window.addEventListener('product-navigation-changed', movedAway)
  stopWatching = () => {
    window.removeEventListener('popstate', movedAway)
    window.removeEventListener('product-navigation-changed', movedAway)
  }
  useSidebarProjectAction.setState({ request })
}

export function takeSidebarProjectAction(request: Request): boolean {
  if (useSidebarProjectAction.getState().request !== request) return false
  stopWatching?.()
  stopWatching = undefined
  useSidebarProjectAction.setState({ request: null })
  return stillOpening(request)
}
