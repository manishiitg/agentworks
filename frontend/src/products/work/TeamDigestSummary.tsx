import { useCallback, useEffect, useMemo, useState } from 'react'
import { ChevronDown, ChevronRight, FileText, Loader2, Settings } from 'lucide-react'
import { MarkdownRenderer } from '../../components/ui/MarkdownRenderer'
import { openCrewAccess } from './MacSharedAgents'
import { teamRequest, type TeamDigestView, type TeamTarget } from './teamApi'

type DigestSource = { label: string; url?: string }
type DigestRow = {
  kind?: 'done' | 'in_progress' | 'blocked' | 'decided'
  text: string
  source?: DigestSource
}
type DigestPerson = {
  name: string
  summariesOnly: boolean
  rows: DigestRow[]
}
type ParsedDigest = {
  structured: boolean
  needsAttention: DigestRow[]
  highlights: DigestRow[]
  people: DigestPerson[]
  addedToday: DigestRow[]
}

const SOURCE_LINK_RE = /\s*\[([^\]]+)\]\((https?:\/\/[^\s)]+)\)\s*$/
const SOURCE_CODE_RE = /\s*`([^`]{2,48})`\s*$/
const KIND_PREFIX_RE = /^\*\*(Done|In progress|Blocked|Decided):?\*\*:?\s*(.*)$/i

function extractSource(raw: string): { text: string; source?: DigestSource } {
  const linkMatch = raw.match(SOURCE_LINK_RE)
  if (linkMatch) {
    return {
      text: raw.slice(0, linkMatch.index).trim(),
      source: { label: linkMatch[1], url: linkMatch[2] },
    }
  }
  const codeMatch = raw.match(SOURCE_CODE_RE)
  if (codeMatch) {
    return {
      text: raw.slice(0, codeMatch.index).trim(),
      source: { label: codeMatch[1] },
    }
  }
  return { text: raw.trim() }
}

function parseDigestMarkdown(markdown: string): ParsedDigest {
  const lines = markdown.split(/\r?\n/)
  const needsAttention: DigestRow[] = []
  const highlights: DigestRow[] = []
  const people: DigestPerson[] = []
  const addedToday: DigestRow[] = []

  let mode: 'none' | 'needs' | 'highlights' | 'person' | 'added' = 'none'
  let currentPerson: DigestPerson | null = null
  let foundSections = 0

  for (const rawLine of lines) {
    const line = rawLine.trim()
    if (!line || /^#\s+/.test(line)) continue
    const headingMatch = line.match(/^#{2,3}\s+(.+)$/)
    if (headingMatch) {
      foundSections++
      const title = headingMatch[1].trim()
      if (/^needs\s+(attention|you)\b/i.test(title)) {
        mode = 'needs'
        currentPerson = null
      } else if (/^highlights\b/i.test(title)) {
        mode = 'highlights'
        currentPerson = null
      } else if (/^added\s+today\b/i.test(title)) {
        mode = 'added'
        currentPerson = null
      } else {
        mode = 'person'
        const summariesOnly = /\(summaries\s+only\)/i.test(title)
        const cleanName = title.replace(/\s*\(summaries\s+only\)\s*/i, '').trim()
        currentPerson = { name: cleanName, summariesOnly, rows: [] }
        people.push(currentPerson)
      }
      continue
    }

    const bulletMatch = line.match(/^[-*]\s+(.+)$/)
    if (!bulletMatch) continue
    const body = bulletMatch[1].trim()

    if (mode === 'needs') {
      const { text, source } = extractSource(body)
      needsAttention.push({ text, source })
    } else if (mode === 'highlights') {
      const { text, source } = extractSource(body)
      highlights.push({ text, source })
    } else if (mode === 'added') {
      const { text, source } = extractSource(body)
      addedToday.push({ text, source })
    } else if (mode === 'person' && currentPerson) {
      const kindMatch = body.match(KIND_PREFIX_RE)
      if (kindMatch) {
        const rawKind = kindMatch[1].toLowerCase()
        const kind: DigestRow['kind'] =
          rawKind === 'done' ? 'done'
            : rawKind === 'in progress' ? 'in_progress'
              : rawKind === 'blocked' ? 'blocked'
                : 'decided'
        const { text, source } = extractSource(kindMatch[2])
        currentPerson.rows.push({ kind, text, source })
      } else {
        const { text, source } = extractSource(body)
        currentPerson.rows.push({ text, source })
      }
    }
  }

  return {
    structured: foundSections > 0 && (needsAttention.length > 0 || highlights.length > 0 || people.some(p => p.rows.length > 0)),
    needsAttention,
    highlights,
    people,
    addedToday,
  }
}

function formatDigestDate(isoDate?: string): string {
  if (!isoDate) return ''
  const parsed = new Date(`${isoDate}T12:00:00Z`)
  if (Number.isNaN(parsed.getTime())) return isoDate
  return parsed.toLocaleDateString(undefined, { weekday: 'short', day: 'numeric', month: 'short', timeZone: 'UTC' })
}

const KIND_STYLE: Record<NonNullable<DigestRow['kind']>, { label: string; cls: string }> = {
  done: { label: 'Done', cls: 'text-emerald-600 dark:text-emerald-400' },
  in_progress: { label: 'In progress', cls: 'text-primary' },
  blocked: { label: 'Blocked', cls: 'text-destructive' },
  decided: { label: 'Decided', cls: 'text-purple-600 dark:text-purple-400' },
}

function DigestSourcePill({ source }: { source?: DigestSource }) {
  if (!source) return null
  if (source.url) {
    return (
      <a
        href={source.url}
        target="_blank"
        rel="noopener noreferrer"
        className="ml-auto shrink-0 whitespace-nowrap rounded border border-primary/30 bg-primary/5 px-1.5 py-px text-[10px] font-medium text-primary hover:bg-primary/15"
      >
        {source.label}
      </a>
    )
  }
  return (
    <span className="ml-auto shrink-0 whitespace-nowrap rounded border border-border bg-muted px-1.5 py-px text-[10px] text-muted-foreground">
      {source.label}
    </span>
  )
}

/**
 * Compact collapsible "Today's team summary" at the top of the Team panel (#5143).
 * Reads committed `team/digests/<YYYY-MM-DD>.md` from the server and lets teammates switch
 * between recent days or jump to Team › Decisions and Team › Kit › Daily digest.
 */
export function TeamDigestSummary({
  target,
  projectId,
}: {
  target: TeamTarget
  projectId: string
}) {
  const [view, setView] = useState<TeamDigestView | null>(null)
  const [selectedDate, setSelectedDate] = useState<string>('')
  const [loading, setLoading] = useState(true)
  const [expanded, setExpanded] = useState(false)

  const load = useCallback(async (date?: string) => {
    try {
      const path = date ? `/digest?date=${encodeURIComponent(date)}` : '/digest'
      const data = await teamRequest<TeamDigestView>(target, path)
      setView(data)
      if (!date && data.selected_date) {
        setSelectedDate(data.selected_date)
      }
    } catch {
      // Quietly omit the summary card when the server does not yet serve /digest or is offline.
    } finally {
      setLoading(false)
    }
  }, [target.project, target.connection]) // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    setLoading(true)
    setSelectedDate('')
    void load()
    const onUpdate = () => void load(selectedDate || undefined)
    window.addEventListener('agentworks:team-updated', onUpdate)
    return () => window.removeEventListener('agentworks:team-updated', onUpdate)
  }, [load]) // eslint-disable-line react-hooks/exhaustive-deps

  const parsed = useMemo(
    () => (view?.digest_content ? parseDigestMarkdown(view.digest_content) : null),
    [view?.digest_content],
  )

  if (loading && !view) return null
  if (!view) return null

  const available = view.available_dates || []
  const hasDigest = available.length > 0 && Boolean(view.digest_content?.trim())

  if (!hasDigest) {
    return (
      <div className="flex items-center gap-1.5 rounded-lg border border-border/70 bg-muted/20 px-2 py-1.5 text-[11px] text-muted-foreground">
        <FileText aria-hidden="true" className="h-3 w-3 shrink-0" />
        <span className="min-w-0 flex-1 truncate">
          {view.config.enabled ? `Daily team summary · next at ${view.config.time}` : 'Daily team summary · not set up'}
        </span>
        <button
          type="button"
          onClick={() => openCrewAccess(projectId, '', 'team', 'setups')}
          className="shrink-0 font-medium text-primary hover:underline"
        >
          {view.config.enabled ? 'Settings' : 'Set up'}
        </button>
      </div>
    )
  }

  const activeDate = view.selected_date || available[0]?.date || ''
  const earlierDates = available.filter(d => d.date !== activeDate).slice(0, 4)
  const isLatest = activeDate === available[0]?.date
  const turnsNote = isLatest && (view.config.last_run_turns || 0) > 0
    ? `${view.config.last_run_turns} turns`
    : undefined

  return (
    <section
      aria-label="Team summary"
      className="rounded-lg border border-border bg-card/80 text-[11.5px]"
    >
      <div className="flex items-center gap-1.5 px-2 py-1.5">
        <button
          type="button"
          onClick={() => setExpanded(v => !v)}
          aria-expanded={expanded}
          className="flex min-w-0 flex-1 items-center gap-1.5 text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          {expanded
            ? <ChevronDown aria-hidden="true" className="h-3 w-3 shrink-0 text-muted-foreground" />
            : <ChevronRight aria-hidden="true" className="h-3 w-3 shrink-0 text-muted-foreground" />}
          <span className="truncate font-semibold text-foreground">
            Team summary · {formatDigestDate(activeDate)}
          </span>
          {turnsNote && (
            <span className="shrink-0 text-[10.5px] text-muted-foreground">· {turnsNote}</span>
          )}
        </button>
        {parsed && parsed.needsAttention.length > 0 && !expanded && (
          <span className="shrink-0 rounded-full border border-amber-500/40 bg-amber-500/10 px-1.5 py-px text-[10px] font-semibold text-amber-700 dark:text-amber-300">
            {parsed.needsAttention.length} attention
          </span>
        )}
        <button
          type="button"
          title="Daily digest settings"
          aria-label="Daily digest settings"
          onClick={() => openCrewAccess(projectId, '', 'team', 'setups')}
          className="rounded p-0.5 text-muted-foreground hover:bg-muted hover:text-foreground"
        >
          <Settings className="h-3 w-3" />
        </button>
      </div>

      {expanded && (
        <div className="space-y-2 border-t border-border/70 px-2.5 py-2">
          {loading ? (
            <div className="flex items-center gap-1.5 py-1 text-muted-foreground">
              <Loader2 className="h-3 w-3 animate-spin" />
              <span>Loading summary…</span>
            </div>
          ) : parsed?.structured ? (
            <>
              {parsed.needsAttention.length > 0 && (
                <div className="rounded-md border border-amber-500/35 bg-amber-500/10 p-2">
                  <div className="mb-1 text-[10px] font-bold uppercase tracking-wider text-amber-700 dark:text-amber-300">
                    Needs attention · {parsed.needsAttention.length}
                  </div>
                  <div className="space-y-1">
                    {parsed.needsAttention.map((item, i) => (
                      <div key={i} className="flex items-baseline gap-1.5">
                        <span className="min-w-0 flex-1 text-foreground">{item.text}</span>
                        <DigestSourcePill source={item.source} />
                      </div>
                    ))}
                  </div>
                </div>
              )}

              {parsed.highlights.length > 0 && (
                <div>
                  <div className="mb-1 text-[10px] font-bold uppercase tracking-wider text-muted-foreground">
                    Highlights
                  </div>
                  <div className="space-y-1">
                    {parsed.highlights.map((item, i) => (
                      <div key={i} className="flex items-baseline gap-1.5">
                        <span className="min-w-0 flex-1 text-foreground">{item.text}</span>
                        <DigestSourcePill source={item.source} />
                      </div>
                    ))}
                  </div>
                </div>
              )}

              {parsed.people.map((p, idx) => (
                <div key={idx} className="border-t border-border/60 pt-1.5">
                  <div className="mb-0.5 flex items-center gap-1.5">
                    <span className="font-semibold text-foreground">{p.name}</span>
                    {p.summariesOnly && (
                      <span className="rounded-full border border-border bg-muted px-1.5 py-px text-[9.5px] text-muted-foreground">
                        Summaries only
                      </span>
                    )}
                  </div>
                  <div className="space-y-0.5">
                    {p.rows.map((row, rIdx) => {
                      const style = row.kind ? KIND_STYLE[row.kind] : undefined
                      return (
                        <div key={rIdx} className="flex items-baseline gap-1.5">
                          {style && (
                            <span className={`w-[62px] shrink-0 text-[10px] font-bold ${style.cls}`}>
                              {style.label}
                            </span>
                          )}
                          <span className="min-w-0 flex-1 text-foreground">{row.text}</span>
                          <DigestSourcePill source={row.source} />
                        </div>
                      )
                    })}
                  </div>
                </div>
              ))}

              <div className="space-y-0.5 border-t border-border/60 pt-1.5">
                <div className="text-[10px] font-bold uppercase tracking-wider text-muted-foreground">
                  Added today
                </div>
                <div className="flex items-center gap-1.5">
                  <span className="w-[62px] shrink-0 text-[10px] font-bold text-purple-600 dark:text-purple-400">
                    {isLatest && view.config.last_decisions_added ? `${view.config.last_decisions_added} decisions` : 'Decisions'}
                  </span>
                  <span className="min-w-0 flex-1 truncate text-muted-foreground">team/DECISIONS.md</span>
                  <button
                    type="button"
                    onClick={() => openCrewAccess(projectId, '', 'team', 'decisions')}
                    className="shrink-0 rounded border border-primary/30 bg-primary/5 px-1.5 py-px text-[10px] font-medium text-primary hover:bg-primary/15"
                  >
                    open
                  </button>
                </div>
                <div className="flex items-center gap-1.5">
                  <span className="w-[62px] shrink-0 text-[10px] font-bold text-purple-600 dark:text-purple-400">
                    {isLatest && view.config.last_facts_added ? `${view.config.last_facts_added} facts` : 'Knowledge'}
                  </span>
                  <span className="min-w-0 flex-1 truncate text-muted-foreground">team/MEMORY.md</span>
                  <button
                    type="button"
                    onClick={() => openCrewAccess(projectId, '', 'team', 'decisions')}
                    className="shrink-0 rounded border border-primary/30 bg-primary/5 px-1.5 py-px text-[10px] font-medium text-primary hover:bg-primary/15"
                  >
                    open
                  </button>
                </div>
              </div>
            </>
          ) : (
            <div className="text-xs">
              <MarkdownRenderer content={view.digest_content || ''} />
            </div>
          )}

          {earlierDates.length > 0 && (
            <div className="flex flex-wrap items-center gap-1 border-t border-border/60 pt-1.5 text-[10.5px] text-muted-foreground">
              <span>Earlier:</span>
              {earlierDates.map(d => (
                <button
                  key={d.date}
                  type="button"
                  onClick={() => {
                    setSelectedDate(d.date)
                    setLoading(true)
                    void load(d.date)
                  }}
                  className="rounded px-1 py-0.5 text-primary hover:bg-muted hover:underline"
                >
                  {formatDigestDate(d.date)}
                </button>
              ))}
              {!isLatest && available[0] && (
                <button
                  type="button"
                  onClick={() => {
                    setSelectedDate(available[0].date)
                    setLoading(true)
                    void load(available[0].date)
                  }}
                  className="ml-auto rounded px-1 py-0.5 font-medium text-primary hover:bg-muted hover:underline"
                >
                  Latest
                </button>
              )}
            </div>
          )}
        </div>
      )}
    </section>
  )
}
