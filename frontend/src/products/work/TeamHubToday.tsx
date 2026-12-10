import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Sparkles, X } from 'lucide-react'
import { openAgentTab } from '../../utils/openAgentTab'
import { sendToOpenChat } from '../../utils/agentPurposeDraft'
import { useChatStore } from '../../stores/useChatStore'
import { type CrewTeamSection } from './MacSharedAgents'
import { openChatTeamAgent, teamAgentChatTab } from './AgentSharingRow'
import { TeamCatchUpModal, formatLocalCatchUpTime } from './TeamCatchUp'
import { TeamHubSearchBar } from './TeamHubSearchBar'
import { TeamHubSummaryCard } from './TeamHubSummaryCard'
import { formatDigestDateLabel } from './teamDigestDates'
import { openTeamSummarySchedule, teamSummaryWhen } from './teamSummarySchedule'
import './TeamHubToday.css'
import {
  teamCatchUpGet,
  teamFailure,
  teamRequest,
  type TeamCatchUpView,
  type TeamDigestView,
  type TeamTabState,
  type TeamTabView,
  type TeamTarget,
} from './teamApi'

/**
 * Team › Catch up (was Today; #5666, #5703, #6041; owner 8 Dec, `team-tabs-naming-mockup` v2; owner 9 Dec,
 * `team-catchup-live-mockup`): nothing prefilled. A hero asks "What has the Team been doing?" with the server's count of
 * teammate agents that worked since the viewer's last catch-up, one Catch me up button that runs the server's live
 * catch-up in the page, and the Team search with its quick questions. Stored daily summaries sit behind a quiet
 * "Past summaries" line; their schedule is under Always-on agents (owner, 10 Dec). Always-on agents have their own tab (TeamAlwaysOnAgents).
 */
export function TeamHubToday({
  target,
  projectId,
  teamState,
  view,
  showSummary = false,
  onSelectTab,
}: {
  target: TeamTarget
  projectId: string
  teamState: TeamTabState
  view: TeamTabView
  showSummary?: boolean
  onSelectTab: (tab: CrewTeamSection) => void
}) {
  const [digest, setDigest] = useState<TeamDigestView | null>(null)
  const [digestLoading, setDigestLoading] = useState(true)
  const [digestError, setDigestError] = useState('')
  const [selectedDate, setSelectedDate] = useState('')
  const [catchUpOpen, setCatchUpOpen] = useState(false)
  const [catchUpAuto, setCatchUpAuto] = useState(false)
  const [pastOpen, setPastOpen] = useState(showSummary)
  const [since, setSince] = useState<TeamCatchUpView | null>(null)
  const [refusalNote, setRefusalNote] = useState('')

  // What is new since the viewer's last catch-up (a read; it starts nothing and marks nothing seen). A run already in
  // progress shows in the page at once.
  useEffect(() => {
    setSince(null)
    setCatchUpOpen(false)
    setPastOpen(showSummary)
    const abort = new AbortController()
    void teamCatchUpGet(target, false, abort.signal)
      .then(view => {
        if (abort.signal.aborted) return
        setSince(view)
        if (view.run?.status === 'reading' || view.run?.status === 'writing') { setCatchUpAuto(false); setCatchUpOpen(true) }
      })
      .catch(() => { /* the hero still offers Catch me up */ })
    return () => abort.abort()
  }, [target.project, target.connection]) // eslint-disable-line react-hooks/exhaustive-deps

  const digestSeqRef = useRef(0)
  const digestInFlightRef = useRef(false)
  const digestAbortRef = useRef<AbortController | null>(null)

  useEffect(() => {
    setDigest(null)
    setDigestLoading(true)
    setDigestError('')
  }, [target.project, target.connection])

  const loadDigest = useCallback(async (dateOverride?: string) => {
    digestAbortRef.current?.abort()
    const abort = new AbortController()
    digestAbortRef.current = abort
    const seq = ++digestSeqRef.current
    digestInFlightRef.current = true
    setDigestError('')
    try {
      const date = dateOverride !== undefined ? dateOverride : selectedDate
      const path = date ? `/digest?date=${encodeURIComponent(date)}` : '/digest'
      const data = await teamRequest<TeamDigestView>(target, path, 'GET', undefined, false, abort.signal)
      if (abort.signal.aborted || digestSeqRef.current !== seq) return
      setDigest(data)
    } catch (e) {
      if (abort.signal.aborted || digestSeqRef.current !== seq) return
      setDigestError(teamFailure(e).message || 'Could not load Team summary.')
    } finally {
      if (digestSeqRef.current === seq) {
        digestInFlightRef.current = false
        setDigestLoading(false)
      }
    }
  }, [target.project, target.connection, selectedDate]) // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    void loadDigest()
    const onUpdate = () => { void loadDigest() }
    window.addEventListener('agentworks:team-updated', onUpdate)
    return () => {
      window.removeEventListener('agentworks:team-updated', onUpdate)
      digestAbortRef.current?.abort()
    }
  }, [loadDigest])

  const runStatus = digest?.config?.last_run_status
  useEffect(() => {
    if (runStatus !== 'running') return
    const timer = window.setInterval(() => {
      if (!document.hidden && !digestInFlightRef.current) void loadDigest()
    }, 2500)
    return () => window.clearInterval(timer)
  }, [loadDigest, runStatus])

  const askInProjectChat = useCallback((prompt: string) => {
    if (!sendToOpenChat(projectId, prompt)) {
      useChatStore.getState().addToast('Open one of your own agent chats in this project, then try again.', 'info')
    }
  }, [projectId])

  const catchUpMembers = useMemo(
    () => view.people.filter(p => p.note !== 'invited').map(p => ({ user_id: p.user_id, name: p.name, you: p.you })),
    [view.people],
  )

  return (
    <section aria-label="Catch up" className="team-hub-today space-y-4">
      {refusalNote && (
        <div role="status" className="flex items-start justify-between gap-2 rounded-xl border border-amber-500/35 bg-amber-500/10 px-3 py-2 text-xs text-foreground">
          <span>{refusalNote}</span>
          <button type="button" aria-label="Dismiss notice" onClick={() => setRefusalNote('')} className="shrink-0 text-muted-foreground hover:text-foreground">
            <X className="h-3.5 w-3.5" />
          </button>
        </div>
      )}

      <section aria-label="What has the Team been doing?" className="space-y-3 rounded-xl border border-border bg-card p-5">
        <div className="space-y-1 text-center">
          <h3 className="text-base font-semibold text-foreground">What has the Team been doing?</h3>
          <p className="text-xs text-muted-foreground">{sinceLine(since)}</p>
        </div>
        <div className="flex justify-center">
          <button
            type="button"
            disabled={catchUpOpen}
            onClick={() => { setCatchUpAuto(true); setCatchUpOpen(true) }}
            className="inline-flex items-center gap-1.5 rounded-lg bg-primary px-4 py-2 text-sm font-semibold text-primary-foreground hover:opacity-90 disabled:opacity-60"
          >
            <Sparkles className="h-4 w-4" aria-hidden="true" />
            Catch me up
          </button>
        </div>
        <TeamHubSearchBar target={target} onAskInChat={askInProjectChat} bare />
      </section>

      {catchUpOpen && (
        <TeamCatchUpModal
          inline
          autoRun={catchUpAuto}
          target={target}
          currentWriter={openChatTeamAgent(teamState, projectId)?.address}
          teamName={view.team.name || view.shared_in}
          members={catchUpMembers}
          onClose={() => setCatchUpOpen(false)}
          onOpenAgents={() => { setCatchUpOpen(false); onSelectTab('agents') }}
          onOpenWriterChat={(writerId, writerTab) => {
            const own = view.agents.find(a => a.mine && ((writerId && (a.id === writerId || a.key === writerId)) || (writerTab && a.tab === writerTab)))
            const tab = own && teamAgentChatTab(teamState, projectId, own.key)
            if (tab) openAgentTab(tab.tabId)
          }}
        />
      )}

      {/* Past summaries: the scheduled daily summary keeps running; it is just not shown first (owner, 9 Dec). */}
      <p className="flex flex-wrap items-center gap-x-2 gap-y-1 px-1 text-xs text-muted-foreground">
        <span>Past summaries:</span>
        {(digest?.available_dates || []).slice(0, 3).map(entry => (
          <button key={entry.date} type="button" onClick={() => { setSelectedDate(entry.date); setPastOpen(true) }}
            className={`hover:underline ${pastOpen && (selectedDate || digest?.selected_date) === entry.date ? 'font-medium text-foreground' : 'text-primary'}`}>
            {formatDigestDateLabel(entry.date)}
          </button>
        ))}
        {!digestLoading && !digest?.available_dates?.length && <span>none yet</span>}
        <span aria-hidden="true">·</span>
        {digest && <button type="button" title="Change when it runs" onClick={() => openTeamSummarySchedule(projectId)} className="text-primary hover:underline">{digest.config.enabled ? teamSummaryWhen(digest.config) : digest.config.updated_at ? 'Paused' : 'Set up'}</button>}
        {pastOpen && <button type="button" onClick={() => setPastOpen(false)} className="text-primary hover:underline">Hide</button>}
      </p>

      {pastOpen && (
        <div className="min-w-0">
          <TeamHubSummaryCard
            target={target}
            projectId={projectId}
            people={view.people}
            activeAgentsFallback={(view.reachable || []).length}
            digest={digest}
            loading={digestLoading}
            error={digestError}
            selectedDate={selectedDate}
            onSelectDate={date => { setSelectedDate(date) }}
            onAskInChat={askInProjectChat}
          />
        </div>
      )}

    </section>
  )
}

/** The hero's one line: the server's count of teammate agents that worked since the viewer's last catch-up. */
function sinceLine(view: TeamCatchUpView | null): string {
  if (!view) return "Reads everyone's shared chats and PRs right now."
  const last = formatLocalCatchUpTime(view.last_catch_up_at) || view.last_catch_up_label || ''
  const n = view.new_agents_count || 0
  if (!last) return n > 0 ? `${n} teammate ${n === 1 ? 'agent has' : 'agents have'} worked recently. Reads their shared chats right now.` : "Reads everyone's shared chats and PRs right now."
  if (n === 0) return `Nothing new from teammates since your last catch-up (${last}).`
  return `Since your last catch-up (${last}): ${n} teammate ${n === 1 ? 'agent' : 'agents'} worked.`
}
