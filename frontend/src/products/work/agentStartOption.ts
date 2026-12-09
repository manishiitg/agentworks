import type { OnlineProjectRef } from '../../services/api-types'

/** A new agent's empty chat asks the header's agent tabs for one of its start options (#6198). */
export const AGENT_START_OPTION_EVENT = 'crew-agent-start-option'
export type AgentStartOption = { projectId: string; tabId: string; option: 'name' | 'fork' | 'chat'
  /** Import a chat for a chat on a machine (#6764): that place, and whether its folder has no chats of its own. */
  place?: OnlineProjectRef; otherOnly?: boolean }
