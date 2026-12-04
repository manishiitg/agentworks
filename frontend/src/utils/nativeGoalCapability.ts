// The server owns program support; unknown or not-yet-loaded means unavailable.
export function supportsNativeGoal(capabilities: Record<string, boolean> | undefined, provider: string | null | undefined): boolean {
  return Boolean(provider && capabilities?.[provider] === true)
}
/** /goal and /plan are listed only where the server says the chat's program has them (#5584 for /plan). */
export function visibleNativeGoalCommands<T extends { command: string }>(commands: T[], supported: boolean, planSupported = false): T[] {
  return commands.filter(command => (command.command !== 'goal' || supported) && (command.command !== 'plan' || planSupported))
}
