import { useCallback, useEffect, useRef, useState } from 'react'
import { sendToOpenChat } from '../../utils/agentPurposeDraft'
import { useChatStore } from '../../stores/useChatStore'
import { CatchUpSheet } from './CatchUpSheet'
import { teamCanReadChat } from './catchUpDraft'
import { TeamHubSearchBar } from './TeamHubSearchBar'
import { TeamHubSummaryCard } from './TeamHubSummaryCard'
import { formatDigestDateLabel } from './teamDigestDates'
import { openTeamSummarySchedule, teamSummaryWhen } from './teamSummarySchedule'
import './TeamHubToday.css'
import {
  teamFailure,
  teamRequest,
  type TeamDigestView,
  type TeamTabState,
  type TeamTabView,
  type TeamTarget,
} from './teamApi'

/** Team Catch up stays in the tab. The overview can still open the same form as a dialog. */
export function TeamHubToday({
  target,
  projectId,
  teamState,
  view,
  initialPeople,
  onTeamSent,
  showSummary = false,
}: {
  target: TeamTarget
  projectId: string
  teamState: TeamTabState
  view: TeamTabView
  onTeamSent?: () => void
  initialPeople?: string[]
  showSummary?: boolean
}) {
  const [digest, setDigest] = useState<TeamDigestView | null>(null)
  const [digestLoading, setDigestLoading] = useState(true)
  const [digestError, setDigestError] = useState('')
  const [selectedDate, setSelectedDate] = useState('')
  const [pastOpen, setPastOpen] = useState(showSummary)

  useEffect(() => {
    setPastOpen(showSummary)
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

  const teamName = view.team.name || view.shared_in || 'This Team'

  return (
    <section aria-label="Catch up" className="team-hub-today space-y-4">
      <CatchUpSheet onTeamSent={onTeamSent} inline key={projectId}
          projectId={projectId}
          here={teamName}
          initialPeople={initialPeople}
          initialKind={initialPeople?.length ? "others" : "me"}
          teams={[{ name: teamName, people: view.people.filter(p => p.note !== 'invited') }]}
          isShared={tab => teamCanReadChat(teamState, tab)}
          sharedWith={view.team.name}
        />

      {/* Past summaries: the scheduled daily summary keeps running; it is just not shown first (owner, 9 Dec). */}
      <details open={pastOpen} className="border-t border-border pt-2 text-xs">
        <summary className="cursor-pointer font-medium">Past summaries</summary>
      <p className="mt-2 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-muted-foreground">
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

      </details>
      <details className="border-t border-border pt-2 text-xs">
        <summary className="mb-2 cursor-pointer font-medium">Search shared work</summary>
        <TeamHubSearchBar target={target} onAskInChat={askInProjectChat} bare />
      </details>
    </section>
  )
}
