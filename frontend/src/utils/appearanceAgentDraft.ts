import { useChatStore } from '../stores/useChatStore'
import { fillOwnAgentDraft } from './agentPurposeDraft'
import { openProductWorkspace } from './productWorkspaceNavigation'

export const APPEARANCE_PROMPT = `Change how my AgentWorks app looks. First read my personal appearance and its offered guide using settings action=appearance, and read the appearance skill (panel-settings -> references/appearance/SKILL.md). Use the appearance tool, not application source files.

Design a cohesive, high-craft look with a clear surface elevation ladder, strong text contrast, distinct 8px left-menu status dots (working, waiting, done, failed), full-width chat (omit reading_width_px unless I ask), unboxed sidebar rows, quiet borderless inline code, a single clean focus state on the outer composer card, and one memorable signature touch instead of noisy decoration. Preview on /appearance/preview in both Light and Dark, fix any returned warnings or dropped CSS, save as a named personal theme, apply it, and visually verify the real app before saying it works (if you cannot see it, ask me to look).

The style I want: `

/** Only drafts the request in an existing own agent. Sending is still the person's choice. */
export function askAppearanceAgent(): void {
  if (fillOwnAgentDraft(APPEARANCE_PROMPT)) openProductWorkspace('work')
  else useChatStore.getState().addToast('Open one of your agent chats, then choose Ask an agent again. Nothing was sent.', 'info')
}
