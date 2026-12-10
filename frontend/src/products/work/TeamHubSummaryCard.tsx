import { useState } from 'react'
import { Check, Copy, Loader2, Sparkles } from 'lucide-react'
import { MarkdownRenderer } from '../../components/ui/MarkdownRenderer'
import { copyToClipboard } from '../../utils/textUtils'
import { openCrewFilesFolder } from './MacSharedAgents'
import { TeamDigestBriefing, hasStructuredBriefing } from './TeamDigestBriefing'
import { formatDigestDateLabel } from './teamDigestDates'
import { type TeamDigestView, type TeamTabPerson, type TeamTarget } from './teamApi'
import { openTeamSummarySchedule } from './teamSummarySchedule'

export function TeamHubSummaryCard({
  target,
  projectId,
  people,
  activeAgentsFallback,
  digest,
  loading,
  error,
  selectedDate,
  onSelectDate,
  onAskInChat,
}: {
  target: TeamTarget
  projectId: string
  people: TeamTabPerson[]
  activeAgentsFallback: number
  digest: TeamDigestView | null
  loading: boolean
  error: string
  selectedDate: string
  onSelectDate: (date: string) => void
  onAskInChat: (prompt: string) => void
}) {
  const [digestViewMode, setDigestViewMode] = useState<'briefing' | 'markdown'>('briefing')
  const [copiedBriefing, setCopiedBriefing] = useState(false)

  const cfg = digest?.config
  const structuredAvailable = hasStructuredBriefing(digest?.digest_briefing)

  return (
    <section aria-label="Team summary" className="space-y-3 rounded-xl border border-border bg-card p-4">
      <div className="flex flex-wrap items-center gap-2">
        <h3 className="flex-1 whitespace-nowrap text-sm font-semibold text-foreground">Team summary</h3>
        {!!digest?.available_dates?.length && (
          <div className="inline-flex overflow-hidden rounded-lg border border-border bg-muted/30">
            {digest.available_dates.slice(0, 3).map(entry => {
              const active = (selectedDate || digest.selected_date) === entry.date
              return (
                <button
                  key={entry.date}
                  type="button"
                  onClick={() => onSelectDate(entry.date)}
                  className={`px-2 py-1 text-[11px] ${active ? 'bg-primary font-medium text-primary-foreground' : 'text-muted-foreground hover:text-foreground'}`}
                >
                  {formatDigestDateLabel(entry.date)}
                </button>
              )
            })}
          </div>
        )}
        {structuredAvailable && (
          <div className="inline-flex overflow-hidden rounded-lg border border-border bg-muted/30" role="group" aria-label="Team summary view">
            <button
              type="button"
              aria-pressed={digestViewMode === 'briefing'}
              onClick={() => setDigestViewMode('briefing')}
              className={`px-2 py-1 text-[11px] ${digestViewMode === 'briefing' ? 'bg-background font-medium text-foreground' : 'text-muted-foreground hover:text-foreground'}`}
            >
              Briefing
            </button>
            <button
              type="button"
              aria-pressed={digestViewMode === 'markdown'}
              onClick={() => setDigestViewMode('markdown')}
              className={`px-2 py-1 text-[11px] ${digestViewMode === 'markdown' ? 'bg-background font-medium text-foreground' : 'text-muted-foreground hover:text-foreground'}`}
            >
              Markdown
            </button>
          </div>
        )}
        <button
          type="button"
          onClick={() =>
            onAskInChat(
              `Review today's Team summary (${digest?.selected_date || 'latest'}) and tell me the top action items that need my attention right now.`,
            )
          }
          className="inline-flex items-center gap-1 rounded-lg border border-border bg-background px-2.5 py-1 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground"
        >
          <Sparkles className="h-3 w-3 text-primary" aria-hidden="true" />
          Ask about today
        </button>
      </div>

      {error && <p role="alert" className="text-xs text-destructive">{error}</p>}

      {loading ? (
        <p role="status" className="flex items-center gap-2 py-4 text-xs text-muted-foreground">
          <Loader2 className="h-3.5 w-3.5 animate-spin" /> Loading Team summary…
        </p>
      ) : digest?.digest_content ? (
        structuredAvailable && digestViewMode === 'briefing' ? (
          <TeamDigestBriefing
            briefing={digest.digest_briefing}
            content={digest.digest_content}
            config={cfg}
            people={people}
            connection={target.connection}
            activeAgentsFallback={activeAgentsFallback}
            onAsk={onAskInChat}
          />
        ) : (
          <div className="team-hub-prose prose-sm max-w-none text-xs text-foreground">
            <MarkdownRenderer content={digest.digest_content} />
          </div>
        )
      ) : (
        <div className="space-y-2 rounded-lg border border-dashed border-border p-3 text-xs text-muted-foreground">
          <p>No Team summary yet. <button type="button" onClick={() => openTeamSummarySchedule(projectId)} className="text-primary hover:underline">Set it up in Always-on agents</button></p>
        </div>
      )}

      <div className="flex flex-wrap items-center gap-2 border-t border-border pt-2.5">
        <button
          type="button"
          onClick={() => openCrewFilesFolder(projectId, 'team/digests')}
          className="rounded-md border border-border px-2 py-1 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground"
        >
          All past digests
        </button>
        {digest?.digest_content && (
          <button
            type="button"
            onClick={() => {
              void copyToClipboard(digest.digest_content || '').then(() => {
                setCopiedBriefing(true)
                window.setTimeout(() => setCopiedBriefing(false), 1800)
              })
            }}
            className="inline-flex items-center gap-1 rounded-md border border-border px-2 py-1 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground"
          >
            {copiedBriefing ? <Check className="h-2.5 w-2.5 text-emerald-500" /> : <Copy className="h-2.5 w-2.5" />}
            {copiedBriefing ? 'Copied' : 'Copy briefing'}
          </button>
        )}
      </div>
    </section>
  )
}
