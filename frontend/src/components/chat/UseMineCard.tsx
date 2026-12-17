import { memo, useEffect } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { UseMineButton, fetchAiPlaces } from '../providers/UseMineButton'
import { agentApi } from '../../services/api'
import { useChatStore, type ChatTab } from '../../stores/useChatStore'
import { useChatRuntimeActivity } from '../../hooks/useChatRuntimeActivity'
import { useChatMachinePlace } from '../../products/work/chatMachinePlace'
import { workChatModelsQueryKey } from '../../products/work/useWorkChatModels'
import { getRawActiveWorkspaceId } from '../../utils/desktopConnection'
import { desktopLabels } from '../../utils/desktopPlatform'
import { remoteProjectConnection } from '../../utils/remoteSessions'
import { TID } from '../../testids'

const card = 'mb-2 flex w-full flex-wrap items-center gap-x-3 gap-y-2 px-3 text-sm'

/**
 * Above the message box when this chat's tool has no account of the person's where the chat runs (#6842; owner, 10 Dec:
 * "move personal accounts there easily"). The server decides the state and how the account gets there. While the
 * company's account is in use it is offered only in an empty chat, so a working chat is never interrupted.
 */
export const UseMineCard = memo(function UseMineCard({ tab, empty }: { tab: ChatTab; empty: boolean }) {
  const meta = tab.metadata
  const queryClient = useQueryClient()
  const { projectId, sourceConnection } = useChatMachinePlace(meta)
  const inApp = Boolean(window.electronAPI?.getDesktopConnection)
  const place = sourceConnection || remoteProjectConnection(projectId) || (inApp && getRawActiveWorkspaceId() === 'local' ? 'mac' : 'server')
  const provider = meta?.agentProfileEngine || meta?.agentProfileChatProvider
  // A Mac chat opened on the phone or another computer: that Mac's accounts are set up on that Mac.
  const here = meta?.agentProfileChatLocation !== 'mac' || Boolean(sourceConnection)
  // Hide while a turn is active on the backend too (e.g. post-restart "Almost there..."
  // before tab.isStreaming catches up with activeSessionsCache).
  const runtimeActivity = useChatRuntimeActivity(tab.tabId)
  const busy = Boolean(tab.isStreaming || tab.hasRunningBgAgents || runtimeActivity.state !== 'ready')
  const enabled = Boolean(provider && here && !busy)
  const queryKey = ['ai-place', place]
  const { data } = useQuery({ queryKey, queryFn: () => fetchAiPlaces(place), enabled, staleTime: 60_000, retry: false })
  useEffect(() => {
    const changed = () => { void queryClient.invalidateQueries({ queryKey: ['ai-place'] }) }
    window.addEventListener('provider-connections-changed', changed)
    return () => window.removeEventListener('provider-connections-changed', changed)
  }, [queryClient])

  const at = data?.find(item => item.id === place) ?? data?.[0]
  const tool = at?.reachable ? at.tools.find(item => item.provider === provider) : undefined
  if (!enabled || !at || !tool?.method) return null
  if (tool.state !== 'missing' && tool.state !== 'expired' && !(tool.state === 'company' && empty)) return null

  const where = at.kind === 'mac' ? desktopLabels().thisComputer : at.name
  const done = async (accountId?: string) => {
    // Closing the sign-in window also ends here, so the server says whether the account works now.
    const places = await queryClient.fetchQuery({ queryKey, queryFn: () => fetchAiPlaces(place), staleTime: 0 }).catch(() => undefined)
    const now = (places?.find(item => item.id === place) ?? places?.[0])?.tools.find(item => item.provider === tool.provider)
    if (now?.state !== 'yours') return
    try {
      // A chat that names another account (the company's) moves to this one; any other chat already uses it.
      const account = accountId || now.account_id
      const key = meta?.agentProfileConversationKey
      if (key && projectId && account && meta?.agentProfileConnectionID && meta.agentProfileConnectionID !== account && meta.agentProfileEngine === tool.provider) {
        await agentApi.setAgentProfileChatModel(meta.agentProfileId || 'work', projectId, { conversation_key: key, engine: tool.provider, model_id: meta.agentProfileModelID || '', reasoning_effort: meta.agentProfileReasoningEffort, connection_id: account }, sourceConnection)
      }
      useChatStore.getState().addToast(`Your ${tool.label} works on ${where}.`, 'success')
    } catch {
      useChatStore.getState().addToast(`Your ${tool.label} works on ${where}, but this chat still uses the other account. Pick yours in the model menu.`, 'warning')
    }
    void queryClient.invalidateQueries({ queryKey: workChatModelsQueryKey(meta?.agentProfileId || 'work', projectId) })
  }

  if (tool.state === 'company') {
    return <div className={card} data-testid={TID.USE_MINE_CARD} data-state={tool.state}>
      <span className="text-xs text-muted-foreground">Using the organization’s {tool.label}</span>
      <UseMineButton place={place} provider={tool.provider} variant="link" label="Use mine instead" onDone={id => void done(id)} />
    </div>
  }
  const expired = tool.state === 'expired'
  return <div className={card} data-testid={TID.USE_MINE_CARD} data-state={tool.state}>
    <div className="flex w-full flex-wrap items-center gap-3 rounded-lg border border-border bg-card px-3 py-2.5">
      <div className="min-w-0 flex-1">
        <p className="font-medium">{expired ? tool.reason : `Your ${tool.label} isn’t on ${where} yet`}</p>
        {tool.note && <p className="text-xs text-muted-foreground">{tool.note}</p>}
      </div>
      <UseMineButton place={place} provider={tool.provider} label={expired ? 'Sign in again' : `Use my ${tool.label} here`} onDone={id => void done(id)} />
    </div>
  </div>
})
