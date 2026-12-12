import { Palette, Gauge, GitFork, Layers, ListChecks, MessageCircleQuestion, MessagesSquare, Sparkles } from 'lucide-react'
import { isOwnAppearanceChat } from '../utils/agentPurposeDraft'
import { forkChatTab } from '../utils/forkChatTab'
import { askBtw, btwUnavailableReason, openBtwCompose } from '../utils/btwSideQuestion'
import { openLimitsPanel } from '../utils/chatLimitsPanel'
import { openReviewPicker, reviewUnavailableReason } from '../utils/secondOpinionReview'
import { discussUnavailableReason, openDiscussSetup } from '../utils/chatDiscuss'
import { useChatStore } from '../stores/useChatStore'
import type { CommandDefinition } from './types'
import { changeChatContext } from '../products/work/ChatContextItems'

/** Direct chat actions, not prompts sent to the agent. The server decides availability. */
export const sessionCommands: CommandDefinition[] = [{
  command: 'limits',
  description: 'Check AI account limits and switch this chat’s account',
  icon: <Gauge className="h-4 w-4" />,
  source: 'builtin',
  execute: ctx => { openLimitsPanel(ctx.activeTabId) },
}, {
  command: 'compact',
  description: 'Compact the current conversation',
  icon: <Layers className="h-4 w-4" />,
  source: 'builtin',
  validate: ctx => ctx.tabSessionId ? null : 'Send a message first to start this chat.',
  execute: ctx => { if (ctx.tabSessionId) void changeChatContext(ctx.tabSessionId, { action: 'compact' }) },
}, {
  command: 'fork',
  description: 'Copy this conversation into an independent chat tab',
  icon: <GitFork className="h-4 w-4" />,
  modes: ['multi-agent'],
  source: 'builtin',
  validate: ctx => {
    const tab = useChatStore.getState().chatTabs[ctx.activeTabId]
    return tab?.metadata?.agentProfileId === 'work' && tab.metadata.agentProfileTabCanWrite !== false ? null : 'Open one of your own project chats to fork it.'
  },
  execute: ctx => { void forkChatTab(ctx.activeTabId) },
}, {
  // A side question answered on a hidden copy of this chat; the chat keeps working (btwSideQuestion.ts).
  command: 'btw',
  description: 'Ask on the side: the chat keeps working, nothing is added to it',
  icon: <MessageCircleQuestion className="h-4 w-4" />,
  modes: ['multi-agent'],
  source: 'builtin',
  validate: ctx => ctx.tabSessionId ? btwUnavailableReason(ctx.activeTabId) : 'Send a message first to start this chat.',
  execute: ctx => {
    const question = ctx.beforeSlash.trim()
    if (question) {
      void askBtw(ctx.activeTabId, question)
      return
    }
    // /btw alone opens the quick side-question input (with earlier side questions below if any).
    openBtwCompose(ctx.activeTabId)
  },
}, {
  command: 'theme',
  description: 'Create a personal theme with guided questions and your own ideas',
  icon: <Palette className="h-4 w-4" />,
  modes: ['multi-agent'],
  source: 'builtin',
  validate: ctx => {
    if (ctx.openTheme && isOwnAppearanceChat(ctx.activeTabId)) return null
    console.info('[APPEARANCE] event=guide_refused reason=unavailable_chat', { tab: ctx.activeTabId })
    return 'Open one of your own project chats to create a theme.'
  },
  execute: ctx => ctx.openTheme?.(ctx.beforeSlash.trim()),
}, {
  // Plan first (#5584): listed only where the chat's program has plan mode. "/plan <task>" never reaches here; it is
  // sent as a plan turn by the composer. "/plan" alone turns Plan on for the next message, like the Mode menu.
  command: 'plan',
  description: 'Plan first: the agent plans and changes nothing until you approve',
  icon: <ListChecks className="h-4 w-4" />,
  modes: ['multi-agent'],
  source: 'builtin',
  execute: ctx => {
    ctx.setTabConfig(ctx.activeTabId, { planMode: true, planAwaitingStart: false, goalMode: false })
    ctx.addToast('Plan is on: describe what to plan. Nothing changes until you approve.', 'info')
  },
}, {
  // Independent second-model review on a fresh hidden copy of this chat (secondOpinionReview.ts).
  command: 'review',
  description: "Ask another connected model to review this chat's work (its changes) or plan",
  icon: <Sparkles className="h-4 w-4" />,
  modes: ['multi-agent'],
  source: 'builtin',
  validate: ctx => ctx.tabSessionId ? reviewUnavailableReason(ctx.activeTabId) : 'Send a message first to start this chat.',
  execute: ctx => {
    const focus = ctx.beforeSlash.trim()
    openReviewPicker(ctx.activeTabId, { target: 'reply', initialFocus: focus || undefined })
  },
}, {
  // Multi-model inline discussion across 2-4 connected providers (chatDiscuss.ts, #7219).
  command: 'discuss',
  description: 'Review, debate, or solve a problem across multiple models',
  icon: <MessagesSquare className="h-4 w-4" />,
  modes: ['multi-agent'],
  source: 'builtin',
  validate: ctx => discussUnavailableReason(ctx.activeTabId),
  execute: ctx => {
    const raw = ctx.beforeSlash.trim()
    if (/^review\b/i.test(raw)) {
      openDiscussSetup(ctx.activeTabId, raw.replace(/^review\b/i, '').trim() || undefined, 'review')
      return
    }
    openDiscussSetup(ctx.activeTabId, raw || undefined)
  },
}]
