import { useChatStore } from '../../stores/useChatStore'
import { fillOpenChatDraft, fillOwnAgentDraft } from '../../utils/agentPurposeDraft'

// Catch up is a message to the person's own agent (owner, 12 Dec, #7405): it lands in the chat box, the person edits the
// Teams, people or time and sends it, and the agent answers with a report from the Team's search. Nothing is sent for them.
export function catchUpPrompt(scope: string) {
  return `Catch me up on ${scope} today: what needs my attention, what changed and what's next. ` +
    "Use the Team's shared work (team_sync search), give each point its source and time, and say what you couldn't check."
}

/** Drafts Catch up in the person's open agent here (else the one they used last); false when none is open. */
export function draftCatchUp(scope: string, opts: { projectId?: string; sharedChat?: boolean } = {}) {
  const prompt = catchUpPrompt(scope)
  const ok = opts.projectId ? fillOpenChatDraft(opts.projectId, prompt) : fillOwnAgentDraft(prompt)
  console.info('[TEAM_CATCH_UP] event=draft', { project: opts.projectId || 'all', placed: ok, shared_chat: !!opts.sharedChat })
  const toast = useChatStore.getState().addToast
  if (!ok) toast('Open one of your agents first, then Catch up.', 'error')
  else if (opts.sharedChat) toast('Catch up is in your chat. This chat is shared with the Team, so teammates may see the report.', 'warning')
  else toast('Catch up is in your chat. Change the Teams or time, then send.', 'info')
  return ok
}
