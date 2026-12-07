/** A new agent's empty chat asks the header's agent tabs for one of its start options (#6198). */
export const AGENT_START_OPTION_EVENT = 'crew-agent-start-option'
export type AgentStartOption = { projectId: string; tabId: string; option: 'name' | 'fork' | 'chat' }
