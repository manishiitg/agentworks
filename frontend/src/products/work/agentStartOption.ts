import type { OnlineProjectRef } from '../../services/api-types'
import type { ImportedLocalChat } from './LocalChatPicker'

/** A new agent's empty chat asks the header's agent tabs for one of its start options (#6198). */
export const AGENT_START_OPTION_EVENT = 'crew-agent-start-option'
export type AgentStartOption = { projectId: string; tabId: string; option: 'name' | 'fork' | 'mac'
  /** Mac (#6841): called once the chat on this Mac has opened, or could not. */
  done?: () => void }

/** A chat brought in by the Bring in a folder sheet (#7241); the project's agent strip opens it. A chat on a machine
 * or online (#6764) names that place. */
export const FOLDER_CHAT_IMPORTED_EVENT = 'crew-folder-chat-imported'
export type ImportedFolderChat = { projectId: string; place?: OnlineProjectRef; chat: ImportedLocalChat }
