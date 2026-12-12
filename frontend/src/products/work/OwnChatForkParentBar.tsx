import { GitFork } from 'lucide-react'
import { CHAT_INSERT_QUOTE_EVENT, withInsert, type InsertQuoteDetail } from '../../components/chat/ReplyQuote'
import { useChatStore } from '../../stores/useChatStore'
import { CHAT_FOCUS_COMPOSER_EVENT } from '../../utils/workspacePaneChat'
import { teamAgentForTab, useTeamTab } from './teamApi'

function insertParentAsk(tabId: string, parentName: string) {
  const text = `#${parentName} `
  const detail: InsertQuoteDetail = { tabId, text, plain: true }
  window.dispatchEvent(new CustomEvent<InsertQuoteDetail>(CHAT_INSERT_QUOTE_EVENT, { detail }))
  if (detail.handled) return
  const store = useChatStore.getState()
  store.setTabConfig(tabId, { inputText: withInsert(store.getTabConfig(tabId)?.inputText || '', detail) })
  window.setTimeout(() => window.dispatchEvent(new CustomEvent(CHAT_FOCUS_COMPOSER_EVENT)), 30)
}

/**
 * Slim 1-line parent-origin strip for a chat forked from a teammate (#7525).
 * Reads directly from the cached useTeamTab projection (zero extra polling).
 * No auto-reporting: the owner works normally here and can ask the parent agent if stuck.
 */
export function OwnChatForkParentBar({
  projectId,
  tabId,
  chatKey,
  isDefault,
}: {
  projectId: string
  tabId: string
  chatKey?: string
  isDefault?: boolean
}) {
  const team = useTeamTab(projectId)
  const agent = teamAgentForTab(team, chatKey, Boolean(isDefault), true)
  if (!agent?.forked_from_agent_id) return null
  const owner = agent.forked_from_owner_name || 'a teammate'
  const parentName = agent.forked_from_name || 'parent chat'
  const paired = Boolean(agent.can_pair_write)
  return (
    <div
      role="status"
      aria-label="Forked chat origin"
      className="mx-3 mb-1.5 flex min-w-0 items-center gap-2 rounded-lg border border-border bg-muted/40 px-2.5 py-1.5 text-xs text-muted-foreground"
    >
      <GitFork aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-primary" />
      <span className="min-w-0 flex-1 truncate">
        Forked from <span className="font-medium text-foreground">{owner}&apos;s {parentName}</span>
        {paired && <span> · Paired with {owner}</span>}
      </span>
      <button
        type="button"
        onClick={() => insertParentAsk(tabId, parentName)}
        className="shrink-0 rounded border border-border bg-background px-2 py-0.5 text-[11px] font-medium text-foreground hover:bg-muted"
      >
        Ask parent agent
      </button>
    </div>
  )
}
