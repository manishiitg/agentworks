import { Fragment, useMemo, useState } from 'react'
import { AlertTriangle, Check, ChevronRight, ExternalLink, Sparkles } from 'lucide-react'
import { Avatar } from '../../components/ui/Avatar'
import { MarkdownRenderer } from '../../components/ui/MarkdownRenderer'
import type { TeamDigestConfig, TeamTabPerson } from './teamApi'

export interface DigestLinkChip {
  label: string
  url: string
}

export interface DigestAttentionItem {
  text: string
  badge: string
  codeRef?: string
  links: DigestLinkChip[]
  agentTag?: string
  raw: string
}

export interface DigestHighlightItem {
  title: string
  detail?: string
  links: DigestLinkChip[]
  agentTag?: string
  raw: string
}

export type DigestPersonItemStatus = 'done' | 'in_progress' | 'blocked' | 'note'

export interface DigestPersonItem {
  status: DigestPersonItemStatus
  text: string
  links: DigestLinkChip[]
  agentTag?: string
  raw: string
}

export interface DigestPersonSection {
  name: string
  items: DigestPersonItem[]
  doneCount: number
  inProgressCount: number
  blockedCount: number
}

export interface ParsedTeamDigestBriefing {
  title: string
  needsAttention: DigestAttentionItem[]
  highlights: DigestHighlightItem[]
  people: DigestPersonSection[]
  addedToday: string[]
  decisionsAdded?: number
  factsAdded?: number
  otherSections: { heading: string; markdown: string }[]
  structured: boolean
}

const SAFE_LINK_RE = /^https?:\/\//i

function extractLinksAndTags(rawBullet: string): {
  cleanText: string
  links: DigestLinkChip[]
  agentTag?: string
  firstCode?: string
} {
  const links: DigestLinkChip[] = []
  let text = rawBullet.trim()

  // Extract markdown links [label](https://...)
  text = text.replace(/\[([^\]]+)\]\(([^)\s]+)\)/g, (_, label: string, url: string) => {
    const cleanLabel = label.trim()
    const cleanUrl = url.trim()
    if (SAFE_LINK_RE.test(cleanUrl) && cleanLabel) {
      if (!links.some(l => l.url === cleanUrl && l.label === cleanLabel)) {
        links.push({ label: cleanLabel, url: cleanUrl })
      }
      return ''
    }
    return cleanLabel
  })

  // Clean dangling separators left behind after stripping trailing links (e.g. ", .", "  .")
  text = text.replace(/(?:,\s*){2,}/g, ', ').replace(/\s+([.,;:])/g, '$1').replace(/[,\s]+$/, '').trim()

  // Extract trailing parenthetical tag such as "(release agent)" or "(overlap)"
  let agentTag: string | undefined
  const tagMatch = text.match(/\s+\(([^()]{2,40})\)\.?$/)
  if (tagMatch) {
    const candidate = tagMatch[1].trim()
    // Keep meaningful short tags; avoid stripping normal parenthetical clauses with long prose
    if (candidate.split(/\s+/).length <= 5 && !/\d{4}-\d{2}-\d{2}/.test(candidate)) {
      agentTag = candidate
      text = text.slice(0, tagMatch.index).trim()
    }
  }

  // Strip surrounding markdown bold/italic markers that wrap only prefixes
  const firstCodeMatch = text.match(/`([^`]+)`/)
  const firstCode = firstCodeMatch ? firstCodeMatch[1].trim() : undefined

  text = text.replace(/\*\*([^*]+)\*\*/g, '$1').replace(/\s{2,}/g, ' ').trim()
  return { cleanText: text, links, agentTag, firstCode }
}

function classifyAttentionBadge(text: string, agentTag?: string): string {
  const lower = `${text} ${agentTag || ''}`.toLowerCase()
  if (lower.includes('overlap') || lower.includes('conflict')) return 'Overlap'
  if (lower.includes('deploy') || lower.includes('ci') || lower.includes('build')) return 'CI / Deploy'
  if (lower.includes('block') || lower.includes('fail') || lower.includes('outage')) return 'Blocked'
  return 'Attention'
}

function splitHighlight(text: string): { title: string; detail?: string } {
  // Split "Lead outcome: supporting detail" when the lead is concise
  const colonIdx = text.indexOf(':')
  if (colonIdx > 8 && colonIdx <= 85 && colonIdx < text.length - 12) {
    const left = text.slice(0, colonIdx).trim()
    const right = text.slice(colonIdx + 1).trim()
    if (left && right && !left.includes('http')) {
      return { title: left, detail: right }
    }
  }
  return { title: text }
}

function parsePersonBullet(raw: string): DigestPersonItem {
  let working = raw.trim()
  let status: DigestPersonItemStatus = 'note'

  const statusMatch = working.match(/^(?:\*\*)?(Done|Shipped|Fixed|Completed|In progress|Working|Pending|Blocked|Needs attention|Waiting)(?:\*\*)?:\s*(?:\*\*)?(.*)$/i)
  if (statusMatch) {
    const label = statusMatch[1].toLowerCase()
    working = statusMatch[2].trim()
    if (label === 'done' || label === 'shipped' || label === 'fixed' || label === 'completed') {
      status = 'done'
    } else if (label === 'in progress' || label === 'working' || label === 'pending' || label === 'waiting') {
      status = 'in_progress'
    } else if (label === 'blocked' || label === 'needs attention') {
      status = 'blocked'
    }
  }

  const { cleanText, links, agentTag } = extractLinksAndTags(working)
  return { status, text: cleanText, links, agentTag, raw }
}

/**
 * Parses standard Team digest markdown (`team/digests/YYYY-MM-DD.md`) into structured
 * sections for the Team Hub Briefing view (#5700). Never drops unrecognized sections,
 * and sets `structured=false` so non-standard custom layouts fall back to raw markdown.
 */
export function parseTeamDigestBriefing(markdown: string): ParsedTeamDigestBriefing {
  const result: ParsedTeamDigestBriefing = {
    title: '',
    needsAttention: [],
    highlights: [],
    people: [],
    addedToday: [],
    otherSections: [],
    structured: false,
  }
  if (!markdown || !markdown.trim()) return result

  const lines = markdown.split(/\r?\n/)
  const sections: { heading: string; lines: string[] }[] = []
  let current: { heading: string; lines: string[] } | null = null

  for (const rawLine of lines) {
    const trimmed = rawLine.trim()
    const h1 = trimmed.match(/^#\s+(.+)$/)
    if (h1 && !result.title && sections.length === 0) {
      result.title = h1[1].trim()
      continue
    }
    const h2 = trimmed.match(/^##\s+(.+)$/)
    if (h2) {
      if (current) sections.push(current)
      current = { heading: h2[1].trim(), lines: [] }
      continue
    }
    if (current) {
      current.lines.push(rawLine)
    }
  }
  if (current) sections.push(current)

  for (const sec of sections) {
    const headingLower = sec.heading.toLowerCase()
    const bullets = sec.lines
      .map(l => l.trim())
      .filter(l => /^[-*]\s+/.test(l))
      .map(l => l.replace(/^[-*]\s+/, '').trim())
      .filter(Boolean)

    if (headingLower === 'needs attention' || headingLower === 'blockers' || headingLower === 'risks' || headingLower === 'attention') {
      for (const b of bullets) {
        const { cleanText, links, agentTag, firstCode } = extractLinksAndTags(b)
        result.needsAttention.push({
          text: cleanText,
          badge: classifyAttentionBadge(cleanText, agentTag),
          codeRef: firstCode,
          links,
          agentTag,
          raw: b,
        })
      }
      continue
    }

    if (headingLower === 'highlights' || headingLower === 'key highlights' || headingLower === 'shipped' || headingLower === 'summary') {
      for (const b of bullets) {
        const { cleanText, links, agentTag } = extractLinksAndTags(b)
        const { title, detail } = splitHighlight(cleanText)
        result.highlights.push({ title, detail, links, agentTag, raw: b })
      }
      continue
    }

    if (headingLower === 'added today' || headingLower === 'captured' || headingLower === 'captured today') {
      for (const b of bullets) {
        const clean = b.replace(/\*\*([^*]+)\*\*/g, '$1').trim()
        result.addedToday.push(clean)
        const decMatch = clean.match(/(\d+)\s+decision/i)
        if (decMatch) result.decisionsAdded = Number(decMatch[1])
        const factMatch = clean.match(/(\d+)\s+(?:fact|note|entr)/i)
        if (factMatch) result.factsAdded = Number(factMatch[1])
      }
      continue
    }

    // Person sections typically contain status-prefixed bullets or sit alongside Highlights/Needs attention
    const looksLikePerson =
      bullets.length > 0 &&
      (bullets.some(b => /^(?:\*\*)?(Done|Shipped|Fixed|Completed|In progress|Working|Blocked|Pending|Waiting)(?:\*\*)?:/i.test(b)) ||
        (sec.heading.length <= 42 && !headingLower.includes('notes') && !headingLower.includes('metrics') && !headingLower.includes('links')))

    if (looksLikePerson) {
      const items = bullets.map(parsePersonBullet)
      result.people.push({
        name: sec.heading,
        items,
        doneCount: items.filter(i => i.status === 'done').length,
        inProgressCount: items.filter(i => i.status === 'in_progress').length,
        blockedCount: items.filter(i => i.status === 'blocked').length,
      })
      continue
    }

    const body = sec.lines.join('\n').trim()
    if (body) {
      result.otherSections.push({ heading: sec.heading, markdown: body })
    }
  }

  result.structured =
    result.needsAttention.length > 0 || result.highlights.length > 0 || result.people.length > 0
  return result
}

/** Render inline backtick spans cleanly as subtle code chips without HTML injection. */
function InlineFormattedText({ text }: { text: string }) {
  const parts = text.split(/(`[^`]+`)/g)
  return (
    <>
      {parts.map((part, idx) => {
        if (part.startsWith('`') && part.endsWith('`') && part.length > 2) {
          return (
            <code
              key={idx}
              className="rounded border border-border/80 bg-muted/70 px-1 py-0.5 font-mono text-[11px] text-foreground"
            >
              {part.slice(1, -1)}
            </code>
          )
        }
        return <Fragment key={idx}>{part}</Fragment>
      })}
    </>
  )
}

function matchPersonAvatar(sectionName: string, people: TeamTabPerson[]): TeamTabPerson | undefined {
  const norm = sectionName.trim().toLowerCase().replace(/\.$/, '')
  if (!norm) return undefined
  return (
    people.find(p => p.name.trim().toLowerCase() === norm) ||
    people.find(p => {
      const first = p.name.trim().toLowerCase().split(/\s+/)[0]
      return first && norm.startsWith(first)
    })
  )
}

function StatusPill({ status }: { status: DigestPersonItemStatus }) {
  if (status === 'done') {
    return (
      <span className="shrink-0 rounded bg-emerald-500/15 px-1.5 py-0.5 text-[10px] font-semibold text-emerald-700 dark:text-emerald-400">
        Done
      </span>
    )
  }
  if (status === 'in_progress') {
    return (
      <span className="shrink-0 rounded bg-primary/15 px-1.5 py-0.5 text-[10px] font-semibold text-primary">
        In progress
      </span>
    )
  }
  if (status === 'blocked') {
    return (
      <span className="shrink-0 rounded bg-rose-500/15 px-1.5 py-0.5 text-[10px] font-semibold text-rose-700 dark:text-rose-400">
        Blocked
      </span>
    )
  }
  return (
    <span className="shrink-0 rounded bg-muted px-1.5 py-0.5 text-[10px] font-medium text-muted-foreground">
      Update
    </span>
  )
}

export function TeamDigestBriefing({
  content,
  config,
  people,
  connection,
  activeAgentsFallback,
  onAsk,
}: {
  content: string
  config?: TeamDigestConfig
  people: TeamTabPerson[]
  connection?: string
  activeAgentsFallback: number
  onAsk: (prompt: string) => void
}) {
  const parsed = useMemo(() => parseTeamDigestBriefing(content), [content])
  const [expandedPeople, setExpandedPeople] = useState<Record<string, boolean>>({})

  if (!parsed.structured) {
    return (
      <div className="team-hub-prose prose-sm max-w-none text-xs text-foreground">
        <MarkdownRenderer content={content} />
      </div>
    )
  }

  const agentsCount = config?.last_run_agents || activeAgentsFallback
  const turnsCount = config?.last_run_turns || 0
  const decisionsCount = parsed.decisionsAdded ?? config?.last_decisions_added ?? 0
  const factsCount = parsed.factsAdded ?? config?.last_facts_added ?? 0
  const capturedTotal = decisionsCount + factsCount

  const isPersonOpen = (p: DigestPersonSection, idx: number) => {
    if (p.name in expandedPeople) return expandedPeople[p.name]
    // Keep Briefing calm at a glance: only auto-open the first person if they have <= 5 concise items
    return idx === 0 && p.items.length <= 5
  }

  return (
    <div className="space-y-4">
      {/* 4-Tile KPI Pulse Strip */}
      <div className="grid grid-cols-2 gap-2.5 sm:grid-cols-4" aria-label="Team summary highlights">
        <div
          className={`rounded-xl border px-3 py-2.5 ${
            parsed.needsAttention.length > 0
              ? 'border-amber-500/35 bg-amber-500/10'
              : 'border-border bg-muted/25'
          }`}
        >
          <div className="text-[10px] font-semibold uppercase tracking-wide text-muted-foreground">
            Needs attention
          </div>
          <div
            className={`mt-0.5 text-lg font-bold leading-tight ${
              parsed.needsAttention.length > 0 ? 'text-amber-700 dark:text-amber-300' : 'text-foreground'
            }`}
          >
            {parsed.needsAttention.length}
          </div>
          <div className="mt-0.5 truncate text-[10.5px] text-muted-foreground">
            {parsed.needsAttention.length > 0 ? 'Blockers & overlaps' : 'All clear'}
          </div>
        </div>

        <div
          className={`rounded-xl border px-3 py-2.5 ${
            parsed.highlights.length > 0
              ? 'border-emerald-500/30 bg-emerald-500/10'
              : 'border-border bg-muted/25'
          }`}
        >
          <div className="text-[10px] font-semibold uppercase tracking-wide text-muted-foreground">
            Highlights
          </div>
          <div
            className={`mt-0.5 text-lg font-bold leading-tight ${
              parsed.highlights.length > 0 ? 'text-emerald-700 dark:text-emerald-400' : 'text-foreground'
            }`}
          >
            {parsed.highlights.length}
          </div>
          <div className="mt-0.5 truncate text-[10.5px] text-muted-foreground">
            Shipped &amp; key outcomes
          </div>
        </div>

        <div className="rounded-xl border border-border bg-muted/25 px-3 py-2.5">
          <div className="text-[10px] font-semibold uppercase tracking-wide text-muted-foreground">
            Active agents
          </div>
          <div className="mt-0.5 text-lg font-bold leading-tight text-foreground">
            {agentsCount}
          </div>
          <div className="mt-0.5 truncate text-[10.5px] text-muted-foreground">
            {turnsCount > 0 ? `${turnsCount} turns` : `${parsed.people.length || people.length} teammates`}
          </div>
        </div>

        <div className="rounded-xl border border-border bg-muted/25 px-3 py-2.5">
          <div className="text-[10px] font-semibold uppercase tracking-wide text-muted-foreground">
            Captured
          </div>
          <div className="mt-0.5 text-lg font-bold leading-tight text-foreground">
            {capturedTotal > 0 ? `+${capturedTotal}` : '0'}
          </div>
          <div className="mt-0.5 truncate text-[10.5px] text-muted-foreground">
            {decisionsCount} {decisionsCount === 1 ? 'decision' : 'decisions'} · {factsCount} {factsCount === 1 ? 'fact' : 'facts'}
          </div>
        </div>
      </div>

      {/* Needs Attention Actionable Callout Cards */}
      {parsed.needsAttention.length > 0 && (
        <div className="space-y-2">
          <div className="flex items-center justify-between gap-2">
            <h4 className="inline-flex items-center gap-1.5 text-[11px] font-semibold uppercase tracking-wide text-muted-foreground">
              <AlertTriangle className="h-3.5 w-3.5 text-amber-500" aria-hidden="true" />
              Needs attention
              <span className="rounded-full border border-amber-500/35 bg-amber-500/15 px-1.5 py-0.5 text-[10px] font-semibold text-amber-700 dark:text-amber-300">
                {parsed.needsAttention.length}
              </span>
            </h4>
            <span className="text-[10.5px] text-muted-foreground">Click Ask agent to act right in chat</span>
          </div>
          <div className="space-y-2">
            {parsed.needsAttention.map((item, idx) => (
              <div
                key={idx}
                className="flex flex-wrap items-center gap-2.5 rounded-xl border border-amber-500/35 border-l-4 border-l-amber-500 bg-amber-500/10 px-3 py-2.5"
              >
                <div className="min-w-[200px] flex-1 space-y-1">
                  <div className="flex flex-wrap items-center gap-1.5">
                    <span className="rounded bg-amber-500/20 px-1.5 py-0.5 text-[10px] font-semibold text-amber-800 dark:text-amber-200">
                      {item.badge}
                    </span>
                    {item.agentTag && item.agentTag.toLowerCase() !== 'overlap' && (
                      <span className="rounded-full border border-border bg-background/70 px-2 py-0.5 text-[10px] text-muted-foreground">
                        {item.agentTag}
                      </span>
                    )}
                    {item.links.map((link, lIdx) => (
                      <a
                        key={lIdx}
                        href={link.url}
                        target="_blank"
                        rel="noopener noreferrer"
                        className="inline-flex items-center gap-0.5 rounded-full bg-primary/15 px-2 py-0.5 text-[10.5px] font-medium text-primary hover:underline"
                      >
                        {link.label}
                        <ExternalLink className="h-2.5 w-2.5" aria-hidden="true" />
                      </a>
                    ))}
                  </div>
                  <p className="text-xs leading-relaxed text-foreground">
                    <InlineFormattedText text={item.text} />
                  </p>
                </div>
                <button
                  type="button"
                  onClick={() =>
                    onAsk(
                      `Help me check or resolve this item from today's Team summary: "${item.text}". Inspect the latest status and tell me the fastest next step.`,
                    )
                  }
                  className="inline-flex shrink-0 items-center gap-1 rounded-lg border border-amber-500/40 bg-background/85 px-2.5 py-1 text-[11px] font-medium text-foreground hover:bg-background"
                >
                  <Sparkles className="h-3 w-3 text-amber-500" aria-hidden="true" />
                  Ask agent
                </button>
              </div>
            ))}
          </div>
        </div>
      )}

      {/* Highlights Scannable Cards */}
      {parsed.highlights.length > 0 && (
        <div className="space-y-2">
          <h4 className="inline-flex items-center gap-1.5 text-[11px] font-semibold uppercase tracking-wide text-muted-foreground">
            Highlights
            <span className="rounded-full bg-muted px-1.5 py-0.5 text-[10px] font-semibold text-foreground">
              {parsed.highlights.length}
            </span>
          </h4>
          <div className="space-y-2">
            {parsed.highlights.map((hl, idx) => (
              <div
                key={idx}
                className="group flex items-start gap-2.5 rounded-xl border border-border bg-muted/20 px-3 py-2.5 transition-colors hover:bg-muted/35"
              >
                <span
                  aria-hidden="true"
                  className="mt-0.5 grid h-5 w-5 shrink-0 place-items-center rounded-md bg-emerald-500/15 text-emerald-700 dark:text-emerald-400"
                >
                  <Check className="h-3 w-3" />
                </span>
                <div className="min-w-0 flex-1 space-y-1">
                  <p className="text-xs font-medium leading-snug text-foreground">
                    <InlineFormattedText text={hl.title} />
                  </p>
                  {hl.detail && (
                    <p className="text-[11.5px] leading-relaxed text-muted-foreground">
                      <InlineFormattedText text={hl.detail} />
                    </p>
                  )}
                  {(hl.links.length > 0 || hl.agentTag) && (
                    <div className="flex flex-wrap items-center gap-1.5 pt-0.5">
                      {hl.links.map((link, lIdx) => (
                        <a
                          key={lIdx}
                          href={link.url}
                          target="_blank"
                          rel="noopener noreferrer"
                          className="inline-flex items-center gap-0.5 rounded-full bg-primary/15 px-2 py-0.5 text-[10.5px] font-medium text-primary hover:underline"
                        >
                          {link.label}
                          <ExternalLink className="h-2.5 w-2.5" aria-hidden="true" />
                        </a>
                      ))}
                      {hl.agentTag && (
                        <span className="rounded-full border border-border bg-background px-2 py-0.5 text-[10px] text-muted-foreground">
                          {hl.agentTag}
                        </span>
                      )}
                    </div>
                  )}
                </div>
                <button
                  type="button"
                  onClick={() =>
                    onAsk(
                      `Give me more details on this highlight from today's Team summary: "${hl.title}${hl.detail ? ': ' + hl.detail : ''}".`,
                    )
                  }
                  className="inline-flex shrink-0 items-center gap-1 rounded-md border border-transparent px-2 py-1 text-[11px] text-muted-foreground opacity-80 transition-opacity hover:border-border hover:bg-background hover:text-foreground group-hover:opacity-100"
                >
                  <Sparkles className="h-2.5 w-2.5 text-primary" aria-hidden="true" />
                  Ask
                </button>
              </div>
            ))}
          </div>
        </div>
      )}

      {/* Collapsible Per-Person Updates */}
      {parsed.people.length > 0 && (
        <div className="space-y-2">
          <div className="flex items-center justify-between gap-2">
            <h4 className="inline-flex items-center gap-1.5 text-[11px] font-semibold uppercase tracking-wide text-muted-foreground">
              Updates by person
              <span className="rounded-full bg-muted px-1.5 py-0.5 text-[10px] font-semibold text-foreground">
                {parsed.people.length}
              </span>
            </h4>
            <span className="text-[10.5px] text-muted-foreground">Click a person to expand</span>
          </div>
          <div className="space-y-2">
            {parsed.people.map((person, idx) => {
              const open = isPersonOpen(person, idx)
              const matched = matchPersonAvatar(person.name, people)
              return (
                <div
                  key={person.name}
                  className="overflow-hidden rounded-xl border border-border bg-muted/20"
                >
                  <button
                    type="button"
                    aria-expanded={open}
                    onClick={() =>
                      setExpandedPeople(prev => ({ ...prev, [person.name]: !open }))
                    }
                    className="flex w-full flex-wrap items-center gap-2.5 px-3 py-2.5 text-left hover:bg-muted/35"
                  >
                    <Avatar
                      {...(matched || {})}
                      name={matched?.name || person.name}
                      connection={connection}
                      className="h-6 w-6 shrink-0 text-[10px]"
                    />
                    <span className="min-w-0 flex-1 truncate text-xs font-semibold text-foreground">
                      {person.name}
                    </span>
                    <span className="flex flex-wrap items-center gap-1">
                      {person.doneCount > 0 && (
                        <span className="rounded bg-emerald-500/15 px-1.5 py-0.5 text-[10px] font-semibold text-emerald-700 dark:text-emerald-400">
                          {person.doneCount} Done
                        </span>
                      )}
                      {person.inProgressCount > 0 && (
                        <span className="rounded bg-primary/15 px-1.5 py-0.5 text-[10px] font-semibold text-primary">
                          {person.inProgressCount} In progress
                        </span>
                      )}
                      {person.blockedCount > 0 && (
                        <span className="rounded bg-rose-500/15 px-1.5 py-0.5 text-[10px] font-semibold text-rose-700 dark:text-rose-400">
                          {person.blockedCount} Blocked
                        </span>
                      )}
                      {person.doneCount === 0 && person.inProgressCount === 0 && person.blockedCount === 0 && (
                        <span className="rounded bg-muted px-1.5 py-0.5 text-[10px] text-muted-foreground">
                          {person.items.length} {person.items.length === 1 ? 'update' : 'updates'}
                        </span>
                      )}
                    </span>
                    <ChevronRight
                      aria-hidden="true"
                      className={`h-3.5 w-3.5 shrink-0 text-muted-foreground transition-transform ${
                        open ? 'rotate-90' : ''
                      }`}
                    />
                  </button>

                  {open && (
                    <div className="space-y-2 border-t border-border bg-background/50 px-3 py-2.5">
                      {person.items.map((item, itemIdx) => (
                        <div key={itemIdx} className="flex items-start gap-2 text-xs">
                          <StatusPill status={item.status} />
                          <div className="min-w-0 flex-1 space-y-1">
                            <p className="leading-relaxed text-foreground">
                              <InlineFormattedText text={item.text} />
                            </p>
                            {(item.links.length > 0 || item.agentTag) && (
                              <div className="flex flex-wrap items-center gap-1.5">
                                {item.links.map((link, lIdx) => (
                                  <a
                                    key={lIdx}
                                    href={link.url}
                                    target="_blank"
                                    rel="noopener noreferrer"
                                    className="inline-flex items-center gap-0.5 rounded-full bg-primary/15 px-2 py-0.5 text-[10px] font-medium text-primary hover:underline"
                                  >
                                    {link.label}
                                    <ExternalLink className="h-2.5 w-2.5" aria-hidden="true" />
                                  </a>
                                ))}
                                {item.agentTag && (
                                  <span className="rounded-full border border-border bg-card px-1.5 py-0.5 text-[10px] text-muted-foreground">
                                    {item.agentTag}
                                  </span>
                                )}
                              </div>
                            )}
                          </div>
                        </div>
                      ))}
                    </div>
                  )}
                </div>
              )
            })}
          </div>
        </div>
      )}

      {/* Any extra custom DIGEST.md sections stay visible */}
      {parsed.otherSections.map((sec, idx) => (
        <div key={idx} className="space-y-1.5 rounded-xl border border-border bg-muted/15 p-3">
          <h4 className="text-[11px] font-semibold uppercase tracking-wide text-muted-foreground">
            {sec.heading}
          </h4>
          <div className="team-hub-prose prose-sm max-w-none text-xs text-foreground">
            <MarkdownRenderer content={sec.markdown} />
          </div>
        </div>
      ))}
    </div>
  )
}
