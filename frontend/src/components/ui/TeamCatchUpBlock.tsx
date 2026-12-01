import { Sparkles } from 'lucide-react'

/** A Catch me up brief as the writer returns it: one ```team-catchup JSON block (owner, 1 Dec). Display only. */
export type TeamCatchUpKind = 'done' | 'in_progress' | 'blocked' | 'decided'
export type TeamCatchUpSource = { label: string; url?: string }
export type TeamCatchUpItem = { kind?: TeamCatchUpKind; text: string; source?: TeamCatchUpSource }
export type TeamCatchUpBrief = {
  needsYou: TeamCatchUpItem[]
  people: { name: string; items: TeamCatchUpItem[] }[]
  quiet: string[]
}

const BLOCK_RE = /```team-catchup\s*\n([\s\S]*?)```/
const KINDS: TeamCatchUpKind[] = ['done', 'in_progress', 'blocked', 'decided']

function str(v: unknown): string {
  return typeof v === 'string' ? v.trim() : ''
}

function source(v: unknown): TeamCatchUpSource | undefined {
  if (!v || typeof v !== 'object') return undefined
  const label = str((v as { label?: unknown }).label)
  const url = str((v as { url?: unknown }).url)
  if (!label) return undefined
  return /^https?:\/\//.test(url) ? { label, url } : { label }
}

function item(v: unknown): TeamCatchUpItem | null {
  if (!v || typeof v !== 'object') return null
  const raw = v as { kind?: unknown; text?: unknown; source?: unknown }
  const text = str(raw.text)
  if (!text) return null
  const kind = KINDS.find(k => k === str(raw.kind).toLowerCase().replace(/\s+/g, '_'))
  return { kind, text, source: source(raw.source) }
}

function list<T>(v: unknown, map: (x: unknown) => T | null): T[] {
  return Array.isArray(v) ? v.map(map).filter((x): x is T => x !== null) : []
}

/** Finds and reads the team-catchup block anywhere in the text (a forwarded reply has a header line before it). */
export function parseTeamCatchUpBlock(text: string): TeamCatchUpBrief | null {
  const match = text.match(BLOCK_RE) || (text.trim().startsWith('{') ? [text, text] : null)
  if (!match) return null
  try {
    const data = JSON.parse(match[1]) as { needs_you?: unknown; people?: unknown; quiet?: unknown }
    const people = list(data.people, p => {
      if (!p || typeof p !== 'object') return null
      const name = str((p as { name?: unknown }).name)
      const items = list((p as { items?: unknown }).items, item)
      return name && items.length ? { name, items } : null
    })
    const needsYou = list(data.needs_you, item)
    const quiet = list(data.quiet, q => str(q) || null)
    if (!people.length && !needsYou.length && !quiet.length) return null
    return { needsYou, people, quiet }
  } catch {
    return null
  }
}

const KIND_LABEL: Record<TeamCatchUpKind, string> = { done: 'Done', in_progress: 'In progress', blocked: 'Blocked', decided: 'Decided' }

/** Plain Markdown for Copy, so a pasted brief reads well anywhere. */
export function teamCatchUpMarkdown(brief: TeamCatchUpBrief): string {
  const src = (s?: TeamCatchUpSource) => (s ? (s.url ? ` [${s.label}](${s.url})` : ` \`${s.label}\``) : '')
  const out: string[] = []
  if (brief.needsYou.length) {
    out.push('## Needs you', ...brief.needsYou.map(i => `- ${i.text}${src(i.source)}`), '')
  }
  for (const p of brief.people) {
    out.push(`## ${p.name}`, ...p.items.map(i => `- ${i.kind ? `**${KIND_LABEL[i.kind]}:** ` : ''}${i.text}${src(i.source)}`), '')
  }
  if (brief.quiet.length) out.push(`Quiet: ${brief.quiet.join(', ')}`)
  return out.join('\n').trim()
}

/** In the writer's own chat the brief is one line: the full card lives in Team › Catch me up. */
export function TeamCatchUpLine({ json }: { json: string }) {
  const brief = parseTeamCatchUpBlock('```team-catchup\n' + json + '\n```')
  const items = brief ? brief.people.reduce((n, p) => n + p.items.length, 0) + brief.needsYou.length : 0
  const people = brief?.people.length ?? 0
  return (
    <div className="not-prose my-1 inline-flex items-center gap-1.5 rounded-md border border-border bg-muted/40 px-2 py-1 text-xs text-muted-foreground">
      <Sparkles aria-hidden="true" className="h-3 w-3 text-primary" />
      <span>
        Catch me up written
        {brief ? ` · ${people} ${people === 1 ? 'person' : 'people'} · ${items} ${items === 1 ? 'item' : 'items'}` : ''}
        {' · shown in Team › Catch me up'}
      </span>
    </div>
  )
}
