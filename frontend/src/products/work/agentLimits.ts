/** An agent's limits (when_others_ask) are one text the agent follows. Its "Can: …" and "Won't: …" lines also show on its
 * card as two short lists (#9057); any other line stays as written. */
export type AgentLimits = { can: string[]; cannot: string[]; other: string }

export function parseAgentLimits(text = ''): AgentLimits {
  const out: AgentLimits = { can: [], cannot: [], other: '' }
  const other: string[] = []
  for (const line of text.split('\n')) {
    const can = /^\s*can:\s*(.+)$/i.exec(line)
    const cannot = /^\s*(?:won['’]t|cannot|can['’]t):\s*(.+)$/i.exec(line)
    if (cannot) out.cannot.push(cannot[1].trim())
    else if (can) out.can.push(can[1].trim())
    else if (line.trim()) other.push(line.trim())
  }
  out.other = other.join('\n')
  return out
}

export function formatAgentLimits({ can, cannot, other }: AgentLimits): string {
  const line = (label: string) => (text: string) => `${label}: ${text.trim()}`
  return [
    ...can.filter(text => text.trim()).map(line('Can')),
    ...cannot.filter(text => text.trim()).map(line("Won't")),
    other.trim(),
  ].filter(Boolean).join('\n')
}
