import { Eye, Gauge, Laptop, MessageSquare, SlidersHorizontal } from 'lucide-react'
import { useChatContextView } from '../../products/work/useChatContextView'
import { useChatMachinePlace } from '../../products/work/chatMachinePlace'
import { useChatStore } from '../../stores/useChatStore'
import { isManageableSlackWait, slackWaitShortLabel } from '../../utils/slackWaits'
import { openChatContextPanelEvent } from '../workspace/ChatContextSection'
import { openSlackWatchesEvent, useOpenAgentStore } from './AgentCard'
import { chatModeLabel, openChatModeMenuEvent } from './ChatModeMenu'
import { useSessionSlackWaits } from './ReplySlackWaits'

/** The phone's + menu rows for what has its own button on a computer (#6909): mode, Slack, usage and where it runs. */
export function PhoneComposerOptions({ tabId, sessionId, mode, hasModes, rowClass, run }: {
  tabId: string
  sessionId: string
  /** Plan or Goal when it is on for the next message; otherwise the chat's own mode. */
  mode?: 'plan' | 'goal'
  hasModes: boolean
  rowClass: string
  /** Closes the menu, then does this. */
  run: (action: () => void) => void
}) {
  const view = useChatContextView(sessionId)
  const meta = useChatStore(state => state.chatTabs[tabId]?.metadata)
  const { sshMachineName } = useChatMachinePlace(meta)
  const agent = useOpenAgentStore()
  const info = agent.tabId === tabId ? agent.info : null
  const { waits } = useSessionSlackWaits(info?.slackWatchSession?.sessionId || '')
  const slackWatches = waits.filter(wait => isManageableSlackWait(wait))
  const activeSlack = slackWatches.filter(wait => wait.enabled)
  const watchAction = info?.onWatchUpdates ?? info?.onWatchSlack
  const onMac = meta?.agentProfileChatLocation === 'mac'
  const runsOn = sshMachineName || (meta?.agentProfileOnlineProject ? 'Online' : onMac ? 'Your Mac' : '')
  const used = view?.used_tokens ?? 0
  const windowTokens = view?.window_tokens ?? 0
  const percent = used > 0 && windowTokens > 0 ? Math.min(100, Math.round((used / windowTokens) * 100)) : 0
  const icon = 'h-4 w-4 shrink-0 text-muted-foreground'
  const value = 'max-w-[55%] truncate text-xs text-muted-foreground'
  return <>
    {(hasModes || view?.access) && <button type="button" data-testid="phone-composer-mode" className={rowClass}
      onClick={() => run(() => window.dispatchEvent(new CustomEvent(openChatModeMenuEvent, { detail: { sessionId } })))}>
      <SlidersHorizontal className={icon} aria-hidden="true" /><span className="flex-1">Mode</span>
      <span className={value}>{chatModeLabel(mode ?? view?.access?.mode)}</span>
    </button>}
    {info?.slackWatchSession && (slackWatches.length > 0 || watchAction) && <button type="button" data-testid="phone-composer-slack" className={rowClass}
      onClick={() => run(slackWatches.length > 0 ? () => window.dispatchEvent(new Event(openSlackWatchesEvent)) : watchAction!)}>
      {slackWatches.length > 0
        ? <MessageSquare className={icon} aria-hidden="true" />
        : <Eye className={icon} aria-hidden="true" />}
      <span className="flex-1">{slackWatches.length > 0 ? (activeSlack.length > 0 ? 'Watching Slack' : 'Slack watches') : 'Watch updates…'}</span>
      {slackWatches.length > 0 && <span className={value}>{activeSlack.length === 0 ? 'Paused' : activeSlack.length === 1 ? slackWaitShortLabel(activeSlack[0]) : `${activeSlack.length} conversations`}</span>}
    </button>}
    {percent > 0 && (onMac
      ? <div className={rowClass}><Gauge className={icon} aria-hidden="true" /><span className="flex-1">Usage</span><span className={value}>{percent}% full</span></div>
      : <button type="button" className={rowClass} onClick={() => run(() => window.dispatchEvent(new CustomEvent(openChatContextPanelEvent, { detail: { sessionId } })))}>
        <Gauge className={icon} aria-hidden="true" /><span className="flex-1">Usage</span><span className={value}>{percent}% full</span>
      </button>)}
    {runsOn && <div className={rowClass}><Laptop className={icon} aria-hidden="true" /><span className="flex-1">Runs on</span><span className={value}>{runsOn}</span></div>}
  </>
}
