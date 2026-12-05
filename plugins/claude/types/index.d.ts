// The value the AgentWorks mod keeps with each conversation (hooks/fork.js): the session ID of the
// chat that wrote it, so a fork, which copies the conversation, can tell it is a copy.
export type AgentworksChat = { session: string };

declare module 'claude-code' {
  interface PluginState {
    agentworks: { chat: AgentworksChat };
  }
}
