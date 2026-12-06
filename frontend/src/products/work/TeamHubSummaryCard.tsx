import { useState } from 'react'
import { CalendarClock, Check, Copy, Loader2, Pencil, Play, Sparkles, Square } from 'lucide-react'
import { MarkdownRenderer } from '../../components/ui/MarkdownRenderer'
import { copyToClipboard } from '../../utils/textUtils'
import { openCrewFilesFolder } from './MacSharedAgents'
import { TeamDigestScheduleEditor, formatDigestCadenceLabel } from './TeamDigestKit'
import { TeamDigestBriefing, hasStructuredBriefing } from './TeamDigestBriefing'
import { teamFailure, teamRequest, type TeamDigestView, type TeamTabPerson, type TeamTarget } from './teamApi'

const DIGEST_INSTRUCTIONS_PATH = 'team/DIGEST.md'
const DIGEST_INSTRUCTIONS_STARTER = `# Team Digest Instructions\n\n## Focus\n- Highlight customer-facing blockers, deploys, and PRs waiting on review.\n\n## Decisions and team knowledge\n- Record decisions that change how the team builds, ships, or operates.\n`

function formatDateButton(isoDate: string): string {
  const now = new Date()
  const today = now.toISOString().slice(0, 10)
  const yesterday = new Date(now.getTime() - 86400000).toISOString().slice(0, 10)
  if (isoDate === today) return 'Today'
  if (isoDate === yesterday) return 'Yesterday'
  return isoDate
}

export function TeamHubSummaryCard({
  target,
  projectId,
  teamName,
  people,
  activeAgentsFallback,
  digest,
  loading,
  error,
  selectedDate,
  onSelectDate,
  onDigestChange,
  onReload,
  onAskInChat,
}: {
  target: TeamTarget
  projectId: string
  teamName: string
  people: TeamTabPerson[]
  activeAgentsFallback: number
  digest: TeamDigestView | null
  loading: boolean
  error: string
  selectedDate: string
  onSelectDate: (date: string) => void
  onDigestChange: (next: TeamDigestView) => void
  onReload: (dateOverride?: string) => Promise<void>
  onAskInChat: (prompt: string) => void
}) {
  const [scheduleOpen, setScheduleOpen] = useState(false)
  const [actionError, setActionError] = useState('')
  const [notice, setNotice] = useState('')
  const [runningDigest, setRunningDigest] = useState(false)
  const [digestViewMode, setDigestViewMode] = useState<'briefing' | 'markdown'>('briefing')
  const [copiedBriefing, setCopiedBriefing] = useState(false)

  const [editingInstructions, setEditingInstructions] = useState(false)
  const [instructionsDraft, setInstructionsDraft] = useState('')
  const [savingInstructions, setSavingInstructions] = useState(false)

  const cfg = digest?.config
  const placement = digest?.placement
  const runStatus = cfg?.last_run_status
  const structuredAvailable = hasStructuredBriefing(digest?.digest_briefing)

  const scheduleBadge = cfg?.enabled
    ? `${formatDigestCadenceLabel(cfg.cadence, cfg.time)}${
        cfg.schedule_mode === 'mac' && (cfg.runner_person || placement?.runner_person)
          ? ` · ${cfg.runner_person || placement?.runner_person}’s Mac`
          : placement?.online_project_name
            ? ` · ${placement.online_project_name}`
            : ''
      }`
    : 'Schedule digest'

  const triggerDigestRun = async () => {
    setRunningDigest(true)
    setActionError('')
    setNotice('')
    try {
      const data = await teamRequest<TeamDigestView>(target, '/digest/run', 'POST', { action: 'run' })
      onDigestChange(data)
      if (data.config.last_run_status === 'nothing_new') {
        setNotice('Nothing new since the last digest — no agent turn was used.')
      }
    } catch (e) {
      setActionError(teamFailure(e).message || 'Could not start Daily digest.')
    } finally {
      setRunningDigest(false)
    }
  }

  const cancelDigestRun = async () => {
    setRunningDigest(true)
    setActionError('')
    try {
      const data = await teamRequest<TeamDigestView>(target, '/digest/run', 'POST', { action: 'cancel' })
      onDigestChange(data)
    } catch (e) {
      setActionError(teamFailure(e).message || 'Could not cancel Daily digest.')
    } finally {
      setRunningDigest(false)
    }
  }

  const saveInstructions = async () => {
    setSavingInstructions(true)
    setActionError('')
    setNotice('')
    try {
      const base = digest?.instructions?.hash || ''
      const transfer = typeof crypto !== 'undefined' && crypto.randomUUID ? crypto.randomUUID() : String(Date.now())
      await teamRequest(
        target,
        `/file?path=${encodeURIComponent(DIGEST_INSTRUCTIONS_PATH)}&base=${encodeURIComponent(base)}&transfer=${encodeURIComponent(transfer)}`,
        'PUT',
        instructionsDraft,
        true,
      )
      setEditingInstructions(false)
      setNotice(instructionsDraft.trim() ? 'Saved team/DIGEST.md for the whole Team.' : 'Cleared team/DIGEST.md.')
      window.dispatchEvent(new CustomEvent('agentworks:team-updated', { detail: { project: target.localProject || target.project } }))
      await onReload()
    } catch (e) {
      setActionError(teamFailure(e).message || 'Could not save team/DIGEST.md.')
    } finally {
      setSavingInstructions(false)
    }
  }

  const displayError = actionError || error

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
                  {formatDateButton(entry.date)}
                </button>
              )
            })}
          </div>
        )}
        <button
          type="button"
          onClick={() => setScheduleOpen(v => !v)}
          className="inline-flex items-center gap-1 rounded-lg border border-border bg-background px-2.5 py-1 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground"
        >
          <CalendarClock className="h-3 w-3" aria-hidden="true" />
          <span className="max-w-[200px] truncate">{scheduleBadge}</span>
        </button>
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
        {runStatus === 'running' ? (
          <button
            type="button"
            disabled={runningDigest}
            onClick={() => void cancelDigestRun()}
            className="inline-flex items-center gap-1 rounded-lg border border-border bg-background px-2.5 py-1 text-[11px] font-medium text-foreground hover:bg-muted disabled:opacity-50"
          >
            <Square className="h-2.5 w-2.5 fill-current" /> Stop
          </button>
        ) : (
          <button
            type="button"
            disabled={runningDigest}
            onClick={() => void triggerDigestRun()}
            className="inline-flex items-center gap-1 rounded-lg border border-border bg-background px-2.5 py-1 text-[11px] font-medium text-foreground hover:bg-muted disabled:opacity-50"
          >
            {runningDigest ? <Loader2 className="h-3 w-3 animate-spin" /> : <Play className="h-3 w-3" />}
            Run now
          </button>
        )}
      </div>

      {placement && (
        <p className="text-[11px] text-muted-foreground">
          {placement.where_line}
          {cfg?.last_run_status === 'done' && cfg.last_run_turns
            ? ` · Last run: ${cfg.last_run_turns} turns, ${cfg.last_decisions_added || 0} decisions`
            : ''}
        </p>
      )}

      {displayError && <p role="alert" className="text-xs text-destructive">{displayError}</p>}
      {notice && <p role="status" className="text-xs text-muted-foreground">{notice}</p>}

      {scheduleOpen && digest && cfg && placement && (
        <TeamDigestScheduleEditor
          target={target}
          projectId={projectId}
          teamName={digest.team_name || teamName}
          config={cfg}
          placement={placement}
          counts={digest.counts}
          onCancel={() => setScheduleOpen(false)}
          onSaved={(saved, msg) => {
            onDigestChange({ ...digest, config: saved })
            setScheduleOpen(false)
            setNotice(msg)
            void onReload()
          }}
        />
      )}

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
          <p>No Team summary yet. Click <strong>Run now</strong> to build today’s summary, or schedule it on this Mac or an online project.</p>
        </div>
      )}

      <div className="flex flex-wrap items-center gap-2 border-t border-border pt-2.5">
        <button
          type="button"
          onClick={() => {
            if (!editingInstructions) {
              setInstructionsDraft(digest?.instructions?.exists && digest.instructions.content ? digest.instructions.content : DIGEST_INSTRUCTIONS_STARTER)
            }
            setEditingInstructions(v => !v)
          }}
          className="inline-flex items-center gap-1 rounded-md border border-border px-2 py-1 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground"
        >
          <Pencil className="h-2.5 w-2.5" />
          {editingInstructions ? 'Close instructions' : 'Edit digest instructions'}
        </button>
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
        {cfg && ((cfg.last_decisions_added || 0) > 0 || (cfg.last_facts_added || 0) > 0) && (
          <span className="ml-auto rounded-full border border-border bg-muted/40 px-2.5 py-0.5 text-[10.5px] text-muted-foreground">
            Auto-saved: +{cfg.last_decisions_added || 0} decisions · +{cfg.last_facts_added || 0} facts
          </span>
        )}
      </div>

      {editingInstructions && (
        <div className="space-y-2 pt-1">
          <textarea
            aria-label="Team digest instructions"
            rows={6}
            value={instructionsDraft}
            onChange={e => setInstructionsDraft(e.target.value)}
            className="w-full rounded-lg border border-border bg-background p-2 font-mono text-[11.5px] text-foreground focus:outline-none focus:ring-2 focus:ring-ring"
          />
          <div className="flex justify-end gap-2">
            <button type="button" onClick={() => setEditingInstructions(false)} className="rounded border border-border px-2.5 py-1 text-xs text-muted-foreground hover:bg-muted">
              Cancel
            </button>
            <button
              type="button"
              disabled={savingInstructions}
              onClick={() => void saveInstructions()}
              className="rounded bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
            >
              {savingInstructions ? 'Saving…' : 'Save instructions'}
            </button>
          </div>
        </div>
      )}
    </section>
  )
}
