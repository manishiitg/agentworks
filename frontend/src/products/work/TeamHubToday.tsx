import { useCallback, useEffect, useMemo, useState } from 'react'
import { X } from 'lucide-react'
import { openAgentTab } from '../../utils/openAgentTab'
import { sendToOpenChat } from '../../utils/agentPurposeDraft'
import { useChatStore } from '../../stores/useChatStore'
import { type CrewTeamSection } from './MacSharedAgents'
import { openChatTeamAgent, teamAgentChatTab } from './AgentSharingRow'
import { TeamCatchUpModal } from './TeamCatchUp'
import { TeamHubSearchBar } from './TeamHubSearchBar'
import { TeamHubSummaryCard } from './TeamHubSummaryCard'
import { TeamHubLiveBoard } from './TeamHubLiveBoard'
import { TeamHubSidebar } from './TeamHubSidebar'
import './TeamHubToday.css'
import {
  teamFailure,
  teamRequest,
  type TeamDigestView,
  type TeamTabState,
  type TeamTabView,
  type TeamTarget,
} from './teamApi'

/**
 * Expanded Team Hub › Today (#5666, #5703):
 * Coordinates Team search, Daily digest summary, Live team board, Recent decisions,
 * Team knowledge, Shared Team files, and Catch me up via focused subcomponents.
 */
export function TeamHubToday({
  target,
  projectId,
  teamState,
  view,
  onSelectTab,
}: {
  target: TeamTarget
  projectId: string
  teamState: TeamTabState
  view: TeamTabView
  onSelectTab: (tab: CrewTeamSection) => void
}) {
  const [digest, setDigest] = useState<TeamDigestView | null>(null)
  const [digestLoading, setDigestLoading] = useState(true)
  const [digestError, setDigestError] = useState('')
  const [selectedDate, setSelectedDate] = useState('')
  const [catchUpOpen, setCatchUpOpen] = useState(false)
  const [refusalNote, setRefusalNote] = useState('')

  const loadDigest = useCallback(async (dateOverride?: string) => {
    setDigestError('')
    try {
      const date = dateOverride !== undefined ? dateOverride : selectedDate
      const path = date ? `/digest?date=${encodeURIComponent(date)}` : '/digest'
      const data = await teamRequest<TeamDigestView>(target, path)
      setDigest(data)
    } catch (e) {
      setDigestError(teamFailure(e).message || 'Could not load Team summary.')
    } finally {
      setDigestLoading(false)
    }
  }, [target.project, target.connection, selectedDate]) // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    void loadDigest()
    const onUpdate = () => { void loadDigest() }
    window.addEventListener('agentworks:team-updated', onUpdate)
    return () => window.removeEventListener('agentworks:team-updated', onUpdate)
  }, [loadDigest])

  const runStatus = digest?.config?.last_run_status
  useEffect(() => {
    if (runStatus !== 'running') return
    const timer = window.setInterval(() => {
      if (!document.hidden) void loadDigest()
    }, 2500)
    return () => window.clearInterval(timer)
  }, [loadDigest, runStatus])

  const askInProjectChat = useCallback((prompt: string) => {
    if (!sendToOpenChat(projectId, prompt)) {
      useChatStore.getState().addToast('Open one of your own agent chats in this project, then try again.', 'info')
    }
  }, [projectId])

  const sharedFolder = view.team.folder.folders?.find(item => !item.file)?.path
  const catchUpMembers = useMemo(
    () => view.people.filter(p => p.note !== 'invited').map(p => ({ user_id: p.user_id, name: p.name, you: p.you })),
    [view.people],
  )

  return (
    <section aria-label="Team Today" className="team-hub-today space-y-4">
      {refusalNote && (
        <div role="status" className="flex items-start justify-between gap-2 rounded-xl border border-amber-500/35 bg-amber-500/10 px-3 py-2 text-xs text-foreground">
          <span>{refusalNote}</span>
          <button type="button" aria-label="Dismiss notice" onClick={() => setRefusalNote('')} className="shrink-0 text-muted-foreground hover:text-foreground">
            <X className="h-3.5 w-3.5" />
          </button>
        </div>
      )}

      <TeamHubSearchBar
        target={target}
        onOpenCatchUp={() => setCatchUpOpen(true)}
        onAskInChat={askInProjectChat}
      />

      <div className="team-hub-grid">
        <div className="min-w-0 space-y-4">
          <TeamHubSummaryCard
            target={target}
            projectId={projectId}
            teamName={view.team.name}
            people={view.people}
            activeAgentsFallback={(view.reachable || []).length}
            digest={digest}
            loading={digestLoading}
            error={digestError}
            selectedDate={selectedDate}
            onSelectDate={date => { setSelectedDate(date); void loadDigest(date) }}
            onDigestChange={setDigest}
            onReload={loadDigest}
            onAskInChat={askInProjectChat}
          />
          <TeamHubLiveBoard
            target={target}
            projectId={projectId}
            teamState={teamState}
            view={view}
            onSelectTab={onSelectTab}
            onRefusalNote={setRefusalNote}
          />
        </div>

        <TeamHubSidebar
          target={target}
          projectId={projectId}
          digest={digest}
          sharedFolder={sharedFolder}
          syncLine={view.sync?.line}
          onSelectTab={onSelectTab}
          onReloadDigest={() => loadDigest()}
        />
      </div>

      {catchUpOpen && (
        <TeamCatchUpModal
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
    </section>
  )
}
