import { useState } from 'react'
import { AlertTriangle, Check, ChevronRight, ExternalLink, Sparkles } from 'lucide-react'
import { Avatar } from '../../components/ui/Avatar'
import { MarkdownRenderer } from '../../components/ui/MarkdownRenderer'
import type {
  TeamDigestBriefing as TeamDigestBriefingData,
  TeamDigestConfig,
  TeamDigestLink,
  TeamDigestPersonItem,
  TeamDigestPersonSection,
  TeamTabPerson,
} from './teamApi'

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

function StatusPill({ status }: { status?: TeamDigestPersonItem['status'] }) {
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

function LinkChips({ links, compact = false }: { links?: TeamDigestLink[]; compact?: boolean }) {
  if (!links?.length) return null
  return (
    <>
      {links.map((link, idx) => (
        <a
          key={idx}
          href={link.url}
          target="_blank"
          rel="noopener noreferrer"
          className={`inline-flex items-center gap-0.5 rounded-full bg-primary/15 px-2 py-0.5 font-medium text-primary hover:underline ${
            compact ? 'text-[10px]' : 'text-[10.5px]'
          }`}
        >
          {link.label}
          <ExternalLink className="h-2.5 w-2.5" aria-hidden="true" />
        </a>
      ))}
    </>
  )
}

export function hasStructuredBriefing(briefing?: TeamDigestBriefingData): briefing is TeamDigestBriefingData {
  return Boolean(
    briefing &&
      ((briefing.needs_attention?.length ?? 0) > 0 ||
        (briefing.highlights?.length ?? 0) > 0 ||
        (briefing.people?.length ?? 0) > 0),
  )
}

/**
 * Renders the Team summary Briefing cards from backend-supplied structured JSON (`digest_briefing`),
 * falling back cleanly to plain Markdown whenever no structured briefing file exists (#5703).
 */
export function TeamDigestBriefing({
  briefing,
  content,
  config,
  people,
  connection,
  activeAgentsFallback,
  onAsk,
}: {
  briefing?: TeamDigestBriefingData
  content: string
  config?: TeamDigestConfig
  people: TeamTabPerson[]
  connection?: string
  activeAgentsFallback: number
  onAsk: (prompt: string) => void
}) {
  const [expandedPeople, setExpandedPeople] = useState<Record<string, boolean>>({})

  if (!hasStructuredBriefing(briefing)) {
    return (
      <div className="team-hub-prose prose-sm max-w-none text-xs text-foreground">
        <MarkdownRenderer content={content} />
      </div>
    )
  }

  const needsAttention = briefing.needs_attention ?? []
  const highlights = briefing.highlights ?? []
  const personSections = briefing.people ?? []

  const agentsCount = config?.last_run_agents || activeAgentsFallback
  const turnsCount = config?.last_run_turns || 0
  const decisionsCount = briefing.decisions_added ?? config?.last_decisions_added ?? 0
  const factsCount = briefing.facts_added ?? config?.last_facts_added ?? 0
  const capturedTotal = decisionsCount + factsCount

  const isPersonOpen = (p: TeamDigestPersonSection, idx: number) => {
    if (p.name in expandedPeople) return expandedPeople[p.name]
    return idx === 0 && p.items.length <= 5
  }

  return (
    <div className="space-y-4">
      {/* 4-Tile KPI Pulse Strip */}
      <div className="grid grid-cols-2 gap-2.5 sm:grid-cols-4" aria-label="Team summary highlights">
        <div
          className={`rounded-xl border px-3 py-2.5 ${
            needsAttention.length > 0
              ? 'border-amber-500/35 bg-amber-500/10'
              : 'border-border bg-muted/25'
          }`}
        >
          <div className="text-[10px] font-semibold uppercase tracking-wide text-muted-foreground">
            Needs attention
          </div>
          <div
            className={`mt-0.5 text-lg font-bold leading-tight ${
              needsAttention.length > 0 ? 'text-amber-700 dark:text-amber-300' : 'text-foreground'
            }`}
          >
            {needsAttention.length}
          </div>
          <div className="mt-0.5 truncate text-[10.5px] text-muted-foreground">
            {needsAttention.length > 0 ? 'Blockers & overlaps' : 'All clear'}
          </div>
        </div>

        <div
          className={`rounded-xl border px-3 py-2.5 ${
            highlights.length > 0
              ? 'border-emerald-500/30 bg-emerald-500/10'
              : 'border-border bg-muted/25'
          }`}
        >
          <div className="text-[10px] font-semibold uppercase tracking-wide text-muted-foreground">
            Highlights
          </div>
          <div
            className={`mt-0.5 text-lg font-bold leading-tight ${
              highlights.length > 0 ? 'text-emerald-700 dark:text-emerald-400' : 'text-foreground'
            }`}
          >
            {highlights.length}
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
            {turnsCount > 0 ? `${turnsCount} turns` : `${personSections.length || people.length} teammates`}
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
      {needsAttention.length > 0 && (
        <div className="space-y-2">
          <div className="flex items-center justify-between gap-2">
            <h4 className="inline-flex items-center gap-1.5 text-[11px] font-semibold uppercase tracking-wide text-muted-foreground">
              <AlertTriangle className="h-3.5 w-3.5 text-amber-500" aria-hidden="true" />
              Needs attention
              <span className="rounded-full border border-amber-500/35 bg-amber-500/15 px-1.5 py-0.5 text-[10px] font-semibold text-amber-700 dark:text-amber-300">
                {needsAttention.length}
              </span>
            </h4>
            <span className="text-[10.5px] text-muted-foreground">Click Ask agent to act right in chat</span>
          </div>
          <div className="space-y-2">
            {needsAttention.map((item, idx) => (
              <div
                key={idx}
                className="flex flex-wrap items-center gap-2.5 rounded-xl border border-amber-500/35 border-l-4 border-l-amber-500 bg-amber-500/10 px-3 py-2.5"
              >
                <div className="min-w-[200px] flex-1 space-y-1">
                  <div className="flex flex-wrap items-center gap-1.5">
                    <span className="rounded bg-amber-500/20 px-1.5 py-0.5 text-[10px] font-semibold text-amber-800 dark:text-amber-200">
                      {item.badge || 'Attention'}
                    </span>
                    {item.agent && (
                      <span className="rounded-full border border-border bg-background/70 px-2 py-0.5 text-[10px] text-muted-foreground">
                        {item.agent}
                      </span>
                    )}
                    <LinkChips links={item.links} />
                  </div>
                  <p className="text-xs leading-relaxed text-foreground">{item.text}</p>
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
      {highlights.length > 0 && (
        <div className="space-y-2">
          <h4 className="inline-flex items-center gap-1.5 text-[11px] font-semibold uppercase tracking-wide text-muted-foreground">
            Highlights
            <span className="rounded-full bg-muted px-1.5 py-0.5 text-[10px] font-semibold text-foreground">
              {highlights.length}
            </span>
          </h4>
          <div className="space-y-2">
            {highlights.map((hl, idx) => (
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
                  <p className="text-xs font-medium leading-snug text-foreground">{hl.title}</p>
                  {hl.detail && <p className="text-[11.5px] leading-relaxed text-muted-foreground">{hl.detail}</p>}
                  {(hl.links?.length || hl.agent) && (
                    <div className="flex flex-wrap items-center gap-1.5 pt-0.5">
                      <LinkChips links={hl.links} />
                      {hl.agent && (
                        <span className="rounded-full border border-border bg-background px-2 py-0.5 text-[10px] text-muted-foreground">
                          {hl.agent}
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
      {personSections.length > 0 && (
        <div className="space-y-2">
          <div className="flex items-center justify-between gap-2">
            <h4 className="inline-flex items-center gap-1.5 text-[11px] font-semibold uppercase tracking-wide text-muted-foreground">
              Updates by person
              <span className="rounded-full bg-muted px-1.5 py-0.5 text-[10px] font-semibold text-foreground">
                {personSections.length}
              </span>
            </h4>
            <span className="text-[10.5px] text-muted-foreground">Click a person to expand</span>
          </div>
          <div className="space-y-2">
            {personSections.map((person, idx) => {
              const open = isPersonOpen(person, idx)
              const matched = matchPersonAvatar(person.name, people)
              const doneCount = person.items.filter(i => i.status === 'done').length
              const inProgressCount = person.items.filter(i => i.status === 'in_progress').length
              const blockedCount = person.items.filter(i => i.status === 'blocked').length
              return (
                <div key={person.name} className="overflow-hidden rounded-xl border border-border bg-muted/20">
                  <button
                    type="button"
                    aria-expanded={open}
                    onClick={() => setExpandedPeople(prev => ({ ...prev, [person.name]: !open }))}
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
                      {doneCount > 0 && (
                        <span className="rounded bg-emerald-500/15 px-1.5 py-0.5 text-[10px] font-semibold text-emerald-700 dark:text-emerald-400">
                          {doneCount} Done
                        </span>
                      )}
                      {inProgressCount > 0 && (
                        <span className="rounded bg-primary/15 px-1.5 py-0.5 text-[10px] font-semibold text-primary">
                          {inProgressCount} In progress
                        </span>
                      )}
                      {blockedCount > 0 && (
                        <span className="rounded bg-rose-500/15 px-1.5 py-0.5 text-[10px] font-semibold text-rose-700 dark:text-rose-400">
                          {blockedCount} Blocked
                        </span>
                      )}
                      {doneCount === 0 && inProgressCount === 0 && blockedCount === 0 && (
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
                            <p className="leading-relaxed text-foreground">{item.text}</p>
                            {(item.links?.length || item.agent) && (
                              <div className="flex flex-wrap items-center gap-1.5">
                                <LinkChips links={item.links} compact />
                                {item.agent && (
                                  <span className="rounded-full border border-border bg-card px-1.5 py-0.5 text-[10px] text-muted-foreground">
                                    {item.agent}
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
    </div>
  )
}
