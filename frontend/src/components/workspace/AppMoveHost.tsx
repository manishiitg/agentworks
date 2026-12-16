import { useEffect } from 'react'
import { useChatStore } from '../../stores/useChatStore'
import { ContinueDestinationDialog } from '../chat/ContinueDestinationDialog'
import { useAppMoveRequest } from '../../products/work/appOnlineMove'
import { sidebarCode, sidebarEvent } from './sidebarEvent'

type Request = NonNullable<ReturnType<typeof useAppMoveRequest.getState>['request']>

/** The open chat of the agent that takes the app: the linked agent's key, or the project's main agent, whose
 *  conversation key may be the project id or `<project>:chat:<id>`. */
function findChat(request: Request): { tabId: string; chatKey: string } | undefined {
  const tabs = Object.values(useChatStore.getState().chatTabs)
  const key = (tab: typeof tabs[number]) => tab.metadata?.agentProfileConversationKey || ''
  const ofProject = tabs.filter(tab => tab.metadata?.agentProfileProjectId === request.project && !tab.metadata?.agentProfileBuilder)
  const tab = tabs.find(item => key(item) === request.chatKey)
    ?? (request.chatKey === request.project
      ? ofProject.find(item => item.metadata?.agentProfileIsDefaultAgent) ?? ofProject.find(item => key(item) === request.project)
      : undefined)
  return tab ? { tabId: tab.tabId, chatKey: key(tab) || request.project } : undefined
}

/** Move to cloud for an app (#8041): show the Continue online destination picker with the app straight away. The
 *  agent's chat that takes the app opens alongside; the picker finds it when Move is pressed (live, 16 Dec: waiting
 *  for that chat before showing the picker left the click doing nothing). Mounted once in the app shell, so the
 *  left menu re-rendering while the project opens can't take the picker away. */
export function AppMoveHost() {
  const request = useAppMoveRequest(state => state.request)
  const projectId = request?.project || ''
  useEffect(() => {
    if (request) sidebarEvent('app_move=picker', projectId, undefined, sidebarCode(request.app.id))
  }, [request, projectId])
  if (!request) return null
  const resolveChat = async () => {
    sidebarEvent(`app_move=find_chat,tabs=${Object.keys(useChatStore.getState().chatTabs).length}`, projectId, undefined, sidebarCode(request.app.id))
    for (let waited = 0; ; waited += 250) {
      const chat = findChat(request)
      if (chat || waited >= 10000) {
        sidebarEvent(chat ? 'app_move=chat_found' : 'app_move=no_chat', projectId, undefined, sidebarCode(request.app.id))
        return chat
      }
      await new Promise(resolve => setTimeout(resolve, 250))
    }
  }
  return <ContinueDestinationDialog project={projectId} chatKey={request.chatKey} tabId="" resolveChat={resolveChat} onStep={step => sidebarEvent(`app_move=${step}`, projectId, undefined, sidebarCode(request.app.id))} app={request.app} close={() => useAppMoveRequest.getState().clear()} />
}
