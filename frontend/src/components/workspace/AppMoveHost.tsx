import { useEffect } from 'react'
import { useChatStore } from '../../stores/useChatStore'
import { ContinueDestinationDialog } from '../chat/ContinueDestinationDialog'
import { useAppMoveRequest } from '../../products/work/appOnlineMove'
import { sidebarCode, sidebarEvent } from './sidebarEvent'

/** Move online 24/7 for an app (#8041): once the agent's chat that takes the app is open, show the Continue online
 *  destination picker with the app. Lives in the project's Apps section, so it never depends on the chat header
 *  knowing the Mac project (first live try, 16 Dec: the click opened the chat and nothing else happened). */
export function AppMoveHost({ projectId }: { projectId: string }) {
  const request = useAppMoveRequest(state => state.request?.project === projectId ? state.request : null)
  const tabId = useChatStore(state => {
    if (!request) return undefined
    const tabs = Object.values(state.chatTabs)
    const tab = tabs.find(item => item.metadata?.agentProfileConversationKey === request.chatKey)
      ?? (request.chatKey === projectId ? tabs.find(item => item.metadata?.agentProfileProjectId === projectId && item.metadata?.agentProfileIsDefaultAgent) : undefined)
    return tab?.tabId
  })
  useEffect(() => {
    if (request && tabId) sidebarEvent('app_move_online=picker', projectId, undefined, sidebarCode(request.app.id))
  }, [request, tabId, projectId])
  if (!request || !tabId) return null
  return <ContinueDestinationDialog project={projectId} chatKey={request.chatKey} tabId={tabId} app={request.app} close={() => useAppMoveRequest.getState().clear()} />
}
