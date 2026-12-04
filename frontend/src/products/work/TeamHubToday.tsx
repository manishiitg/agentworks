import { useCallback, useEffect, useMemo, useState } from 'react'
import { CalendarClock, Check, Copy, Folder, Globe, Loader2, MessageSquareLock, Pencil, Play, Plus, Search, Sparkles, Square, X } from 'lucide-react'
import { Avatar } from '../../components/ui/Avatar'
import { CodingCliIcon } from '../../components/chat/CodingCliIcon'
import { AgentPlaceMark } from '../../components/chat/AgentIcon'
import { MarkdownRenderer } from '../../components/ui/MarkdownRenderer'
import { openCrewFilesFolder, type CrewTeamSection } from './MacSharedAgents'
import { openTeammateAgent } from './openTeammateAgent'
import { openTerminalConversation } from './terminalConversationSelection'
import { openProjectInPlace } from '../../utils/openProjectInPlace'
import { openAgentTab } from '../../utils/openAgentTab'
import { formatRelativeIso } from '../../utils/relativeTime'
import { WorkContextChip } from './WorkContextChip'
import { OverlapChip } from './OverlapChip'
import { TeamCatchUpModal } from './TeamCatchUp'
import { TeamDigestScheduleEditor, formatDigestCadenceLabel } from './TeamDigestKit'
import { TeamDigestBriefing } from './TeamDigestBriefing'
import { openChatTeamAgent, teamAgentChatTab } from './AgentSharingRow'
import { sendToOpenChat } from '../../utils/agentPurposeDraft'
import { copyToClipboard } from '../../utils/textUtils'
import { useChatStore } from '../../stores/useChatStore'
import './TeamHubToday.css'
import {
  teamFailure,
  teamRequest,
  teamSearch,
  type TeamDigestView,
  type TeamSearchResult,
  type TeamTabState,
  type TeamTabView,
  type TeamTarget,
} from './teamApi'

const KNOWLEDGE_PATH = 'team/KNOWLEDGE.md'
const KNOWLEDGE_STARTER = `# Team Knowledge\n\nDurable team-wide facts, conventions, and gotchas.\n`
const DIGEST_INSTRUCTIONS_PATH = 'team/DIGEST.md'
const DIGEST_INSTRUCTIONS_STARTER = `# Team Digest Instructions\n\n## Focus\n- Highlight customer-facing blockers, deploys, and PRs waiting on review.\n\n## Decisions and team knowledge\n- Record decisions that change how the team builds, ships, or operates.\n`
const TEAM_SEARCHES_PATH = 'team/searches.json'

type TeamQuickSearchChip = {
  label: string
  query?: string
  person?: string
  since?: string
  all_teams?: boolean
}

const DEFAULT_QUICK_SEARCHES: TeamQuickSearchChip[] = [
  { label: 'What shipped today?', since: '24h' },
  { label: 'Blockers & PRs', query: 'blocked|blocker|PR', since: '7d' },
  { label: 'All my Teams', all_teams: true, since: '24h' },
]

function parseTeamQuickSearches(raw: string): TeamQuickSearchChip[] | null {
  try {
    const parsed: unknown = JSON.parse(raw)
    const list = Array.isArray(parsed)
      ? parsed
      : parsed && typeof parsed === 'object' && Array.isArray((parsed as { searches?: unknown }).searches)
        ? (parsed as { searches: unknown[] }).searches
        : null
    if (!list) return null
    const clean: TeamQuickSearchChip[] = []
    for (const item of list) {
      if (!item || typeof item !== 'object') continue
      const row = item as Record<string, unknown>
      const label = typeof row.label === 'string' ? row.label.trim() : ''
      if (!label) continue
      clean.push({
        label: label.slice(0, 48),
        query: typeof row.query === 'string' && row.query.trim() ? row.query.trim() : undefined,
        person: typeof row.person === 'string' && row.person.trim() ? row.person.trim() : undefined,
        since: typeof row.since === 'string' && row.since.trim() ? row.since.trim() : undefined,
        all_teams: row.all_teams === true,
      })
      if (clean.length >= 12) break
    }
    return clean.length > 0 ? clean : null
  } catch {
    return null
  }
}

type DecisionPreview = { title: string; detail: string }

function parseRecentDecisions(markdown: string, limit = 4): DecisionPreview[] {
  const out: DecisionPreview[] = []
  let current: DecisionPreview | null = null
  for (const raw of markdown.split(/\r?\n/)) {
    const line = raw.trim()
    const h = line.match(/^##\s+(.+)$/)
    if (h) {
      if (current) out.push(current)
      current = { title: h[1].trim(), detail: '' }
      if (out.length >= limit) break
      continue
    }
    if (current && !current.detail && line.startsWith('-')) {
      current.detail = line.replace(/^-\s*/, '').replace(/\*\*/g, '')
    }
  }
  if (current && out.length < limit) out.push(current)
  return out
}

function formatDateButton(isoDate: string): string {
  const now = new Date()
  const today = now.toISOString().slice(0, 10)
  const yesterday = new Date(now.getTime() - 86400000).toISOString().slice(0, 10)
  if (isoDate === today) return 'Today'
  if (isoDate === yesterday) return 'Yesterday'
  return isoDate
}

/**
 * Expanded Team Hub › Today (#5666, approved team-hub-mockup):
 * Default daily landing tab for a Team — inline Ask/Search bar (single Team + All my Teams),
 * full-width Team summary with date picker and inline Mac/Online digest schedule controls,
 * Live team board, Recent decisions, inline-editable Team knowledge, and Shared Team files.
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
  const [selectedDate, setSelectedDate] = useState<string>('')
  const [scheduleOpen, setScheduleOpen] = useState(false)
  const [digestNotice, setDigestNotice] = useState('')
  const [runningDigest, setRunningDigest] = useState(false)
  const [digestViewMode, setDigestViewMode] = useState<'briefing' | 'markdown'>('briefing')
  const [copiedBriefing, setCopiedBriefing] = useState(false)

  // Inline DIGEST.md editor
  const [editingInstructions, setEditingInstructions] = useState(false)
  const [instructionsDraft, setInstructionsDraft] = useState('')
  const [savingInstructions, setSavingInstructions] = useState(false)

  // Inline KNOWLEDGE.md editor
  const [editingKnowledge, setEditingKnowledge] = useState(false)
  const [knowledgeDraft, setKnowledgeDraft] = useState('')
  const [savingKnowledge, setSavingKnowledge] = useState(false)
  const [knowledgeNotice, setKnowledgeNotice] = useState('')

  // Fast Ask / Search bar (single Team or All my Teams)
  const [searchInput, setSearchInput] = useState('')
  const [searching, setSearching] = useState(false)
  const [searchError, setSearchError] = useState('')
  const [searchResult, setSearchResult] = useState<TeamSearchResult | null>(null)
  const [searchLabel, setSearchLabel] = useState('')
  const [quickSearches, setQuickSearches] = useState<TeamQuickSearchChip[]>(DEFAULT_QUICK_SEARCHES)

  // Catch me up modal & refusal banner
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

  const loadQuickSearches = useCallback(async () => {
    try {
      const raw = await teamRequest<string>(target, `/file?path=${encodeURIComponent(TEAM_SEARCHES_PATH)}`, 'GET', undefined, true)
      const parsed = raw ? parseTeamQuickSearches(raw) : null
      setQuickSearches(parsed || DEFAULT_QUICK_SEARCHES)
    } catch {
      setQuickSearches(DEFAULT_QUICK_SEARCHES)
    }
  }, [target.project, target.connection]) // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    void loadDigest()
    void loadQuickSearches()
    const onUpdate = () => {
      void loadDigest()
      void loadQuickSearches()
    }
    window.addEventListener('agentworks:team-updated', onUpdate)
    return () => window.removeEventListener('agentworks:team-updated', onUpdate)
  }, [loadDigest, loadQuickSearches])

  const runStatus = digest?.config?.last_run_status
  useEffect(() => {
    if (runStatus !== 'running') return
    const timer = window.setInterval(() => {
      if (!document.hidden) void loadDigest()
    }, 2500)
    return () => window.clearInterval(timer)
  }, [loadDigest, runStatus])

  const runSearch = async (opts: { query?: string; person?: string; since?: string; allTeams?: boolean; label: string }) => {
    setSearching(true)
    setSearchError('')
    setSearchLabel(opts.label)
    try {
      const res = await teamSearch(target, {
        project: opts.allTeams ? 'all' : undefined,
        query: opts.query?.trim() || undefined,
        person: opts.person?.trim() || undefined,
        since: opts.since || (opts.query?.trim() ? '7d' : '24h'),
      })
      setSearchResult(res)
    } catch (e) {
      setSearchError(teamFailure(e).message || 'Could not search Team work right now.')
      setSearchResult(null)
    } finally {
      setSearching(false)
    }
  }

  const askInProjectChat = useCallback((prompt: string) => {
    if (!sendToOpenChat(projectId, prompt)) {
      useChatStore.getState().addToast('Open one of your own agent chats in this project, then try again.', 'info')
    }
  }, [projectId])

  const openAddMoreSearchesInChat = () => {
    const currentList = quickSearches.map(c => c.label).join(', ')
    const prompt = `Help me add or customize the quick-search pills in Team › Today (stored in ${TEAM_SEARCHES_PATH} in the shared Team folder). Current pills: ${currentList}. Suggest 2–3 tailored pills for this Team and ask what I want to add, rename, or remove before saving. Format is a JSON array of {"label": "...", "query": "optional keywords or regex", "person": "optional name", "since": "24h|7d|30d", "all_teams": false}.`
    askInProjectChat(prompt)
  }

  const triggerDigestRun = async () => {
    setRunningDigest(true)
    setDigestError('')
    setDigestNotice('')
    try {
      const data = await teamRequest<TeamDigestView>(target, '/digest/run', 'POST', { action: 'run' })
      setDigest(data)
      if (data.config.last_run_status === 'nothing_new') {
        setDigestNotice('Nothing new since the last digest — no agent turn was used.')
      }
    } catch (e) {
      setDigestError(teamFailure(e).message || 'Could not start Daily digest.')
    } finally {
      setRunningDigest(false)
    }
  }

  const cancelDigestRun = async () => {
    setRunningDigest(true)
    setDigestError('')
    try {
      const data = await teamRequest<TeamDigestView>(target, '/digest/run', 'POST', { action: 'cancel' })
      setDigest(data)
    } catch (e) {
      setDigestError(teamFailure(e).message || 'Could not cancel Daily digest.')
    } finally {
      setRunningDigest(false)
    }
  }

  const saveInstructions = async () => {
    setSavingInstructions(true)
    setDigestError('')
    setDigestNotice('')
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
      setDigestNotice(instructionsDraft.trim() ? 'Saved team/DIGEST.md for the whole Team.' : 'Cleared team/DIGEST.md.')
      window.dispatchEvent(new Event('agentworks:team-updated'))
      await loadDigest()
    } catch (e) {
      setDigestError(teamFailure(e).message || 'Could not save team/DIGEST.md.')
    } finally {
      setSavingInstructions(false)
    }
  }

  const saveKnowledge = async () => {
    setSavingKnowledge(true)
    setKnowledgeNotice('')
    try {
      const base = digest?.knowledge?.hash || ''
      const transfer = typeof crypto !== 'undefined' && crypto.randomUUID ? crypto.randomUUID() : String(Date.now())
      await teamRequest(
        target,
        `/file?path=${encodeURIComponent(KNOWLEDGE_PATH)}&base=${encodeURIComponent(base)}&transfer=${encodeURIComponent(transfer)}`,
        'PUT',
        knowledgeDraft,
        true,
      )
      setEditingKnowledge(false)
      setKnowledgeNotice('Saved team/KNOWLEDGE.md for the whole Team.')
      window.dispatchEvent(new Event('agentworks:team-updated'))
      await loadDigest()
    } catch (e) {
      setKnowledgeNotice(teamFailure(e).message || 'Could not save team/KNOWLEDGE.md.')
    } finally {
      setSavingKnowledge(false)
    }
  }

  const liveRows = useMemo(() => {
    return (view.reachable || []).map(row => {
      const match = view.agents.find(a => a.id === row.agent_id)
      return {
        ...row,
        id: row.agent_id,
        person: row.person || 'Team',
        cli: row.cli || match?.cli,
        engine: row.engine || match?.engine,
        chat_share: row.chat_share || match?.chat_share,
        can_pair_write: Boolean(match?.can_pair_write),
        work_context: row.work_context || match?.work_context,
        overlaps: row.overlaps || match?.overlaps,
        match,
      }
    })
  }, [view.reachable, view.agents])

  const workingRows = useMemo(
    () => liveRows.filter(r => r.activity === 'running' || r.activity === 'waiting'),
    [liveRows],
  )
  const idleRows = useMemo(
    () =>
      liveRows
        .filter(r => r.activity !== 'running' && r.activity !== 'waiting')
        .sort((a, b) => Number(b.online) - Number(a.online) || (b.last_message_at || '').localeCompare(a.last_message_at || ''))
        .slice(0, 8),
    [liveRows],
  )

  const openLiveAgent = (row: (typeof liveRows)[number], preferAsk = false) => {
    setRefusalNote('')
    const isSummaries = row.chat_share === 'summaries'
    const isPrivate = row.chat_share === 'agent' || Boolean(row.match?.chat_private_line)
    if (!preferAsk && !row.can_pair_write && (isSummaries || isPrivate)) {
      setRefusalNote(
        isSummaries
          ? `${row.person} shares "${row.name}" as Summaries only. Full chat reading is off — ask ${row.name} directly or read its high-level updates in Today’s Team summary.`
          : `${row.person} keeps "${row.name}"’s chat private (no server copy). You can still ask ${row.name} directly or request a live Pair session.`,
      )
      if (row.address) {
        openTerminalConversation(projectId, target, { id: row.id, name: row.name, address: row.address }, false, 'app')
      }
      return
    }
    if (row.match?.kind === 'terminal' && row.id) {
      openTerminalConversation(projectId, target, { id: row.id, name: row.name }, false)
      return
    }
    if (preferAsk && row.address) {
      openTerminalConversation(projectId, target, { id: row.id, name: row.name, address: row.address }, false, 'app')
      return
    }
    if (row.match) {
      openTeammateAgent(projectId, row.match.watch_key || row.match.key, row.match.owner_id)
    }
  }

  const recentDecisions = useMemo(
    () => parseRecentDecisions(digest?.decisions_content || '', 4),
    [digest?.decisions_content],
  )
  const sharedFolder = view.team.folder.folders?.find(item => !item.file)?.path
  const catchUpMembers = useMemo(
    () => view.people.filter(p => p.note !== 'invited').map(p => ({ user_id: p.user_id, name: p.name, you: p.you })),
    [view.people],
  )
  const hasOwnAgent = view.agents.some(a => a.mine && Boolean(a.address))
  const cfg = digest?.config
  const placement = digest?.placement
  const scheduleBadge = cfg?.enabled
    ? `${formatDigestCadenceLabel(cfg.cadence, cfg.time)}${
        cfg.schedule_mode === 'mac' && (cfg.runner_person || placement?.runner_person)
          ? ` · ${cfg.runner_person || placement?.runner_person}’s Mac`
          : placement?.online_project_name
            ? ` · ${placement.online_project_name}`
            : ''
      }`
    : 'Schedule digest'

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

      {/* Top Ask / Search bar + Catch me up */}
      <div className="space-y-2 rounded-xl border border-border bg-muted/20 p-3">
        <form
          className="flex flex-wrap items-center gap-2"
          onSubmit={e => {
            e.preventDefault()
            const q = searchInput.trim()
            if (!q) return
            void runSearch({ query: q, label: `Results for "${q}"` })
          }}
        >
          <div className="flex min-w-[200px] flex-1 items-center gap-2 rounded-lg border border-border bg-background px-2.5 py-1.5">
            <Search className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
            <input
              type="text"
              aria-label="Search Team digests, decisions, knowledge, and chats"
              placeholder="Search digests, decisions, knowledge, and synced chats…"
              value={searchInput}
              onChange={e => setSearchInput(e.target.value)}
              className="w-full bg-transparent text-xs text-foreground outline-none placeholder:text-muted-foreground"
            />
          </div>
          <button
            type="submit"
            disabled={searching || !searchInput.trim()}
            className="inline-flex items-center gap-1 rounded-lg bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
          >
            {searching ? <Loader2 className="h-3 w-3 animate-spin" /> : null}
            Search
          </button>
          <button
            type="button"
            onClick={() => setCatchUpOpen(true)}
            className="inline-flex items-center gap-1 rounded-lg border border-border bg-background px-3 py-1.5 text-xs font-medium text-foreground hover:bg-muted"
          >
            <Sparkles className="h-3.5 w-3.5 text-primary" aria-hidden="true" />
            Catch me up
          </button>
        </form>
        <div className="flex flex-wrap items-center gap-1.5">
          {quickSearches.map((chip, idx) => (
            <button
              key={`${chip.label}-${idx}`}
              type="button"
              disabled={searching}
              onClick={() => void runSearch({
                query: chip.query,
                person: chip.person,
                since: chip.since,
                allTeams: chip.all_teams,
                label: chip.since ? `${chip.label} (${chip.since})` : chip.label,
              })}
              className="rounded-full border border-border bg-card px-2.5 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground"
            >
              {chip.label}
            </button>
          ))}
          <button
            type="button"
            onClick={openAddMoreSearchesInChat}
            title="Ask your agent to add or customize Team quick-search pills"
            className="inline-flex items-center gap-1 rounded-full border border-dashed border-border bg-transparent px-2.5 py-0.5 text-[11px] text-muted-foreground hover:border-foreground/40 hover:bg-muted hover:text-foreground"
          >
            <Plus className="h-3 w-3" aria-hidden="true" />
            Add more
          </button>
        </div>

        {searchError && (
          <p role="alert" className="text-xs text-destructive">
            {searchError}
          </p>
        )}

        {searchResult && (
          <div className="space-y-2 rounded-lg border border-border bg-card p-3 text-xs">
            <div className="flex flex-wrap items-center gap-2">
              <strong className="flex-1 text-foreground">{searchLabel || 'Search results'}</strong>
              {searchResult.privacy_notice && (
                <span className="rounded-full border border-border bg-muted/60 px-2 py-0.5 text-[10px] text-muted-foreground">
                  Includes high-level summaries only
                </span>
              )}
              <button
                type="button"
                onClick={() => { setSearchResult(null); setSearchInput('') }}
                className="rounded border border-border px-2 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground"
              >
                Clear
              </button>
            </div>
            {searchResult.active_teams ? (
              <div className="space-y-2">
                {searchResult.active_teams.length === 0 ? (
                  <p className="text-muted-foreground">No active Teams matched in this window.</p>
                ) : (
                  searchResult.active_teams.map(t => (
                    <div key={t.project_id} className="space-y-1 border-t border-border pt-2 first:border-t-0 first:pt-0">
                      <div className="flex items-center gap-2 font-medium text-foreground">
                        <span>{t.team_name}</span>
                        <span className="text-[11px] font-normal text-muted-foreground">
                          {(t.live || []).length} agents · {(t.chats || []).length + (t.digests || []).length} hits
                        </span>
                      </div>
                      {(t.digests || []).slice(0, 2).map((d, idx) => (
                        <p key={`d-${idx}`} className="truncate text-muted-foreground">
                          <span className="font-medium text-foreground">{d.date}:</span> {d.line || d.text}
                        </p>
                      ))}
                      {(t.chats || []).slice(0, 2).map((c, idx) => (
                        <p key={`c-${idx}`} className="truncate text-muted-foreground">
                          <span className="font-medium text-foreground">{c.person} · {c.agent_name}:</span> {c.snippet || c.reply || c.asked}
                        </p>
                      ))}
                    </div>
                  ))
                )}
                {!!searchResult.quiet_teams?.length && (
                  <p className="text-[11px] text-muted-foreground">
                    Quiet Teams: {searchResult.quiet_teams.join(', ')}
                  </p>
                )}
              </div>
            ) : (
              <div className="space-y-1.5">
                {(searchResult.digests || []).slice(0, 4).map((d, idx) => (
                  <p key={`sd-${idx}`} className="text-muted-foreground">
                    <span className="font-medium text-foreground">{d.date || 'Digest'}:</span> {d.line || d.text}
                  </p>
                ))}
                {(searchResult.knowledge || []).slice(0, 3).map((k, idx) => (
                  <p key={`sk-${idx}`} className="text-muted-foreground">
                    <span className="font-medium text-foreground">{k.source || k.path || 'Knowledge'}:</span> {k.line || k.text}
                  </p>
                ))}
                {(searchResult.chats || []).slice(0, 4).map((c, idx) => (
                  <p key={`sc-${idx}`} className="text-muted-foreground">
                    <span className="font-medium text-foreground">{c.person} · {c.agent_name}:</span> {c.snippet || c.reply || c.asked}
                  </p>
                ))}
                {!searchResult.digests?.length && !searchResult.knowledge?.length && !searchResult.chats?.length && (
                  <p className="text-muted-foreground">No matching updates found in this window.</p>
                )}
                {!!searchResult.visibility?.warming_agents && (
                  <p className="text-[11px] text-muted-foreground">
                    Still warming {searchResult.visibility.warming_agents} older {searchResult.visibility.warming_agents === 1 ? 'chat' : 'chats'} in the background — search again in a few seconds for fuller results.
                  </p>
                )}
              </div>
            )}
          </div>
        )}
      </div>

      {/* Main 2-column Team Hub grid (container-responsive at 720px pane width) */}
      <div className="team-hub-grid">
        {/* Left column: Team Summary + Live Team Board */}
        <div className="min-w-0 space-y-4">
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
                        onClick={() => { setSelectedDate(entry.date); void loadDigest(entry.date) }}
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
              {digest?.digest_content && (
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
                  askInProjectChat(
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

            {digestError && <p role="alert" className="text-xs text-destructive">{digestError}</p>}
            {digestNotice && <p role="status" className="text-xs text-muted-foreground">{digestNotice}</p>}

            {scheduleOpen && digest && cfg && placement && (
              <TeamDigestScheduleEditor
                target={target}
                projectId={projectId}
                teamName={digest.team_name || view.team.name}
                config={cfg}
                placement={placement}
                counts={digest.counts}
                onCancel={() => setScheduleOpen(false)}
                onSaved={(saved, msg) => {
                  setDigest(prev => (prev ? { ...prev, config: saved } : prev))
                  setScheduleOpen(false)
                  setDigestNotice(msg)
                  void loadDigest()
                }}
              />
            )}

            {digestLoading ? (
              <p role="status" className="flex items-center gap-2 py-4 text-xs text-muted-foreground">
                <Loader2 className="h-3.5 w-3.5 animate-spin" /> Loading Team summary…
              </p>
            ) : digest?.digest_content ? (
              digestViewMode === 'briefing' ? (
                <TeamDigestBriefing
                  content={digest.digest_content}
                  config={cfg}
                  people={view.people}
                  connection={target.connection}
                  activeAgentsFallback={liveRows.length}
                  onAsk={askInProjectChat}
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

          {/* Live Team Board */}
          <section aria-label="Live team board" className="space-y-2.5 rounded-xl border border-border bg-card p-4">
            <div className="flex flex-wrap items-center gap-2">
              <h3 className="flex-1 text-sm font-semibold text-foreground">Live team board</h3>
              {workingRows.length > 0 && (
                <span className="rounded-full border border-emerald-500/35 bg-emerald-500/10 px-2 py-0.5 text-[11px] font-medium text-emerald-700 dark:text-emerald-400">
                  {workingRows.length} working
                </span>
              )}
              <button
                type="button"
                onClick={() => onSelectTab('agents')}
                className="rounded-md border border-border px-2 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground"
              >
                All agents
              </button>
            </div>

            {workingRows.length === 0 && idleRows.length === 0 ? (
              <div className="space-y-2 rounded-lg border border-dashed border-border p-3 text-xs text-muted-foreground">
                <p>No teammate agents are shared yet. Invite teammates from <strong>People</strong> or share one of your agents from <strong>Agents</strong>.</p>
                <button
                  type="button"
                  onClick={() => onSelectTab('people')}
                  className="rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground hover:opacity-90"
                >
                  Open People
                </button>
              </div>
            ) : (
              <div className="space-y-2">
                {workingRows.map(row => (
                  <div key={row.id} className="flex items-start gap-2.5 rounded-lg border border-border bg-muted/20 p-2.5">
                    {row.online_project ? (
                      <span className="mt-0.5 inline-flex h-6 w-6 shrink-0 items-center justify-center rounded-full bg-emerald-500/15 text-emerald-700 dark:text-emerald-300">
                        <Globe className="h-3.5 w-3.5" aria-hidden="true" />
                      </span>
                    ) : (
                      <Avatar {...row} name={row.person} connection={target.connection} className="mt-0.5 h-6 w-6 shrink-0 text-[10px]" />
                    )}
                    <div className="min-w-0 flex-1 space-y-1">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <span className="h-1.5 w-1.5 shrink-0 rounded-full bg-emerald-500" />
                        <span className="truncate text-xs font-semibold text-foreground">{row.person} · {row.name}</span>
                        {row.can_pair_write && (
                          <span className="rounded-full border border-emerald-500/35 bg-emerald-500/10 px-1.5 py-0.5 text-[10px] font-medium leading-none text-emerald-700 dark:text-emerald-400">
                            Pairing
                          </span>
                        )}
                        {!row.can_pair_write && row.chat_share === 'summaries' && (
                          <span className="rounded-full bg-muted px-1.5 py-0.5 text-[10px] text-muted-foreground">Summaries only</span>
                        )}
                        {!row.can_pair_write && row.chat_share === 'agent' && (
                          <span className="inline-flex items-center gap-0.5 rounded-full bg-muted px-1.5 py-0.5 text-[10px] text-muted-foreground">
                            <MessageSquareLock className="h-2.5 w-2.5" aria-hidden="true" /> Private chat
                          </span>
                        )}
                        <CodingCliIcon provider={row.cli || row.engine || 'terminal'} className="inline-flex h-3.5 w-3.5 shrink-0 opacity-80" />
                        <AgentPlaceMark place={row.place === 'server' ? 'server' : 'mac'} />
                      </div>
                      {(row.work_context || !!row.overlaps?.length) && (
                        <div className="flex flex-wrap items-center gap-1">
                          {row.work_context && <WorkContextChip workContext={row.work_context} interactive />}
                          {!!row.overlaps?.length && (
                            <OverlapChip
                              overlaps={row.overlaps}
                              interactive
                              target={target}
                              team={teamState}
                              projectId={projectId}
                              myBranch={row.work_context?.branch}
                              hasOwnAgent={hasOwnAgent}
                            />
                          )}
                        </div>
                      )}
                      {row.last_message && <p className="truncate text-[11px] text-muted-foreground">{row.last_message}</p>}
                    </div>
                    <div className="flex shrink-0 items-center gap-1">
                      {row.online_project && (
                        <button
                          type="button"
                          onClick={() => {
                            const pid = row.online_project!.replace(/^project:/, '')
                            if (target.connection) openProjectInPlace(target.connection, { surface: 'work', id: pid })
                            else window.open(`/projects/${encodeURIComponent(pid)}`, '_blank', 'noopener')
                          }}
                          className="rounded-md border border-border bg-background px-2 py-1 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground"
                        >
                          Project
                        </button>
                      )}
                      <button
                        type="button"
                        onClick={() => openLiveAgent(row)}
                        className="rounded-md bg-primary px-2.5 py-1 text-[11px] font-medium text-primary-foreground hover:opacity-90"
                      >
                        {row.can_pair_write ? 'Join pair' : row.chat_share === 'summaries' || row.chat_share === 'agent' ? 'Ask' : 'Open'}
                      </button>
                    </div>
                  </div>
                ))}

                {idleRows.length > 0 && (
                  <div className="space-y-1.5 pt-1">
                    <p className="text-[11px] font-medium text-muted-foreground">Recently active</p>
                    {idleRows.map(row => (
                      <div key={row.id} className="flex items-center gap-2 rounded-lg border border-border/70 px-2.5 py-1.5 text-xs">
                        <Avatar {...row} name={row.person} connection={target.connection} className="h-5 w-5 shrink-0 text-[9px]" />
                        <div className="min-w-0 flex-1">
                          <div className="flex flex-wrap items-center gap-1.5">
                            <span className="truncate font-medium text-foreground">{row.person} · {row.name}</span>
                            {row.chat_share === 'summaries' && (
                              <span className="rounded-full bg-muted px-1.5 py-0.5 text-[10px] text-muted-foreground">Summaries only</span>
                            )}
                            {row.chat_share === 'agent' && (
                              <span className="rounded-full bg-muted px-1.5 py-0.5 text-[10px] text-muted-foreground">Private chat</span>
                            )}
                            {row.last_message_at && (
                              <span className="text-[10.5px] text-muted-foreground">{formatRelativeIso(row.last_message_at)}</span>
                            )}
                          </div>
                          {row.work_context && <div className="mt-0.5"><WorkContextChip workContext={row.work_context} compact /></div>}
                        </div>
                        <button
                          type="button"
                          onClick={() => openLiveAgent(row)}
                          className="shrink-0 rounded-md border border-border bg-background px-2 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground"
                        >
                          {row.chat_share === 'summaries' || row.chat_share === 'agent' ? 'Ask' : 'Read'}
                        </button>
                      </div>
                    ))}
                  </div>
                )}
              </div>
            )}
          </section>
        </div>

        {/* Right column: Decisions + Team Knowledge + Team Files */}
        <div className="min-w-0 space-y-4">
          <section aria-label="Recent decisions" className="space-y-2.5 rounded-xl border border-border bg-card p-4">
            <div className="flex items-center gap-2">
              <h3 className="flex-1 text-sm font-semibold text-foreground">Recent decisions</h3>
              <button
                type="button"
                onClick={() => onSelectTab('decisions')}
                className="rounded-md border border-border px-2 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground"
              >
                See all
              </button>
            </div>
            {recentDecisions.length === 0 ? (
              <p className="text-xs text-muted-foreground">No decisions recorded in <code>team/DECISIONS.md</code> yet.</p>
            ) : (
              <div className="divide-y divide-border">
                {recentDecisions.map((d, idx) => (
                  <div key={idx} className="py-2 first:pt-0 last:pb-0">
                    <p className="text-xs font-medium text-foreground">{d.title}</p>
                    {d.detail && <p className="mt-0.5 truncate text-[11px] text-muted-foreground">{d.detail}</p>}
                  </div>
                ))}
              </div>
            )}
          </section>

          <section aria-label="Team knowledge" className="space-y-2.5 rounded-xl border border-border bg-card p-4">
            <div className="flex items-center gap-2">
              <h3 className="flex-1 text-sm font-semibold text-foreground">Team knowledge</h3>
              <button
                type="button"
                onClick={() => {
                  if (!editingKnowledge) {
                    setKnowledgeDraft(digest?.knowledge?.content || KNOWLEDGE_STARTER)
                  }
                  setEditingKnowledge(v => !v)
                }}
                className="rounded-md border border-border px-2 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground"
              >
                {editingKnowledge ? 'Cancel' : 'Edit'}
              </button>
            </div>
            <p className="text-[11px] text-muted-foreground">
              Shared facts and gotchas in <code>{KNOWLEDGE_PATH}</code> (read on demand by agents).
            </p>
            {knowledgeNotice && <p role="status" className="text-[11px] text-muted-foreground">{knowledgeNotice}</p>}
            {editingKnowledge ? (
              <div className="space-y-2">
                <textarea
                  aria-label="Team knowledge editor"
                  rows={7}
                  value={knowledgeDraft}
                  onChange={e => setKnowledgeDraft(e.target.value)}
                  className="w-full rounded-lg border border-border bg-background p-2 font-mono text-[11.5px] text-foreground focus:outline-none focus:ring-2 focus:ring-ring"
                />
                <div className="flex justify-end">
                  <button
                    type="button"
                    disabled={savingKnowledge}
                    onClick={() => void saveKnowledge()}
                    className="rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
                  >
                    {savingKnowledge ? 'Saving…' : 'Save'}
                  </button>
                </div>
              </div>
            ) : digest?.knowledge?.content ? (
              <div className="team-hub-prose max-h-60 overflow-y-auto text-xs text-foreground">
                <MarkdownRenderer content={digest.knowledge.content} />
              </div>
            ) : (
              <p className="text-xs text-muted-foreground">No shared knowledge notes yet.</p>
            )}
          </section>

          <section aria-label="Shared Team files" className="space-y-2 rounded-xl border border-border bg-card p-4">
            <div className="flex items-center gap-2">
              <h3 className="flex-1 text-sm font-semibold text-foreground">Shared Team files</h3>
              <button
                type="button"
                onClick={() => openCrewFilesFolder(projectId, sharedFolder || 'team')}
                className="inline-flex items-center gap-1 rounded-md border border-border bg-background px-2.5 py-1 text-[11px] text-foreground hover:bg-muted"
              >
                <Folder className="h-3 w-3 text-amber-500" aria-hidden="true" />
                Open in Files
              </button>
            </div>
            <p className="text-[11px] text-muted-foreground">
              <code>{sharedFolder || 'team/'}</code>
              {view.sync?.line ? ` · ${view.sync.line}` : ''}
            </p>
          </section>
        </div>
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
