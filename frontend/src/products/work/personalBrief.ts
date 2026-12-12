import type { TeamSearchReply, TeamTarget } from './teamApi'

export type BriefTeam = { key: string; name: string; target: TeamTarget; network: string }
export type Period = 'last' | 'today' | 'week'
export type Evidence = { team: BriefTeam; source: string; at: string; text: string }
export type Check = {
  team: BriefTeam
  since: number
  checked?: number
  notes: string[]
  evidence: Evidence[]
}

export function windowStart(period: Period, now: number, cursor: number) {
  if (period === 'last' && cursor > 0 && cursor <= now) return cursor
  if (period === 'week') return now - 7 * 86400000
  return new Date(now).setHours(0, 0, 0, 0)
}

function day(at: number) {
  const date = new Date(at)
  return [date.getFullYear(), String(date.getMonth() + 1).padStart(2, '0'), String(date.getDate()).padStart(2, '0')].join(
    '-',
  )
}

// Use dated shared records only. A status heartbeat is not evidence that work was done.
export function readBrief(team: BriefTeam, result: TeamSearchReply, since: number, end: number): Check {
  const checked = Date.parse(result.generated_at)
  if (!Number.isFinite(checked) || result.project_id !== team.target.project) throw Error('Unexpected Team response')
  const evidence: Evidence[] = []
  const notes: string[] = []
  const visibility = result.visibility
  if (visibility.unsynced_agents || visibility.warming_agents) notes.push('Some updates haven’t synced')
  if (result.truncated) notes.push('Results limited')
  if (result.live?.some((row) => !row.online)) notes.push('Some agents offline')
  for (const hit of result.chats || []) {
    if (hit.chat_share !== 'whole_chat' || !hit.at || !hit.reply?.trim()) continue
    const at = Date.parse(hit.at)
    if (at >= since && at <= Math.min(end, checked)) {
      evidence.push({
        team,
        at: hit.at,
        source: [hit.person, hit.agent_name].filter(Boolean).join(' · '),
        text: hit.reply.trim(),
      })
    }
  }
  // A daily digest cannot establish a time within the day. Never invent a midnight timestamp.
  for (const doc of result.digests || []) {
    if (!doc.date || !doc.text.trim() || doc.date < day(since) || doc.date > day(end)) continue
    if (doc.date === day(since) && since !== new Date(since).setHours(0, 0, 0, 0)) continue
    evidence.push({ team, at: doc.date, source: doc.section || doc.source, text: doc.text.trim() })
  }
  return { team, checked, since, notes, evidence }
}

export function stories(checks: Check[]) {
  const groups = new Map<string, Evidence[]>()
  for (const item of checks
    .flatMap((check) => check.evidence)
    .sort((a, b) =>
      b.at.length === 10 || a.at.length === 10
        ? b.at.slice(0, 10).localeCompare(a.at.slice(0, 10))
        : Date.parse(b.at) - Date.parse(a.at),
    )) {
    // Bare issue numbers collide across repositories. Only combine explicit, unambiguous references.
    const refs = new Set(item.text.match(/https?:\/\/[^\s/]+\/[^\s/]+\/[^\s/]+\/(?:pull|issues)\/\d+\b/gi))
    const key = refs.size === 1 ? [...refs][0] : JSON.stringify([item.team.key, item.source])
    const group = groups.get(key)
    if (group) group.push(item)
    else groups.set(key, [item])
  }
  return [...groups.values()].sort((a, b) => priority(b) - priority(a))
}

// Preserve the source's wording; a question about a release isn't a release announcement.
export function highlight(text: string) {
  const lines = text
    .split(/\n+/)
    .map((line) => line.replace(/^\s*(?:[-#*>]+\s+)?/, '').trim())
    .filter(Boolean)
  const clean = (line: string) => line.replace(/\[([^\]]+)\]\(https?:\/\/[^)]+\)/g, '$1').replaceAll('**', '')
  const action = lines.find((line) =>
    /^(?:blocked|blocker|decision|needs? approval|action required|next step|waiting for)\b/i.test(line),
  )
  return { line: clean(action || lines[0] || text), action: !!action }
}

function priority(group: Evidence[]) {
  return Number(new Set(group.map((item) => item.team.key)).size > 1) + (highlight(group[0].text).action ? 2 : 0)
}
