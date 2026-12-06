import { useCallback, useEffect, useState } from 'react'
import { Loader2, Plus, Search, Sparkles } from 'lucide-react'
import { teamFailure, teamRequest, teamSearch, type TeamSearchResult, type TeamTarget } from './teamApi'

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

export function TeamHubSearchBar({
  target,
  onOpenCatchUp,
  onAskInChat,
}: {
  target: TeamTarget
  onOpenCatchUp: () => void
  onAskInChat: (prompt: string) => void
}) {
  const [searchInput, setSearchInput] = useState('')
  const [searching, setSearching] = useState(false)
  const [searchError, setSearchError] = useState('')
  const [searchResult, setSearchResult] = useState<TeamSearchResult | null>(null)
  const [searchLabel, setSearchLabel] = useState('')
  const [quickSearches, setQuickSearches] = useState<TeamQuickSearchChip[]>(DEFAULT_QUICK_SEARCHES)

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
    void loadQuickSearches()
    const onUpdate = () => { void loadQuickSearches() }
    window.addEventListener('agentworks:team-updated', onUpdate)
    return () => window.removeEventListener('agentworks:team-updated', onUpdate)
  }, [loadQuickSearches])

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

  const openAddMoreSearchesInChat = () => {
    const currentList = quickSearches.map(c => c.label).join(', ')
    onAskInChat(
      `Help me add or customize the quick-search pills in Team › Today (stored in ${TEAM_SEARCHES_PATH} in the shared Team folder). Current pills: ${currentList}. Suggest 2–3 tailored pills for this Team and ask what I want to add, rename, or remove before saving. Format is a JSON array of {"label": "...", "query": "optional keywords or regex", "person": "optional name", "since": "24h|7d|30d", "all_teams": false}.`,
    )
  }

  return (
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
          onClick={onOpenCatchUp}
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
          {'teams_checked' in searchResult ? (
            <div className="space-y-2">
              {!searchResult.active_teams?.length ? (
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
                        <span className="font-medium text-foreground">{d.date || 'Digest'}:</span> {d.text}
                      </p>
                    ))}
                    {(t.chats || []).slice(0, 2).map((c, idx) => (
                      <p key={`c-${idx}`} className="truncate text-muted-foreground">
                        <span className="font-medium text-foreground">{c.person} · {c.agent_name}:</span> {c.snippet || c.reply || c.asked || (c.chat_share === 'summaries_only' ? 'Shared as summaries only. Ask your agent for a summary.' : '')}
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
                  <span className="font-medium text-foreground">{d.date || 'Digest'}:</span> {d.text}
                </p>
              ))}
              {(searchResult.knowledge || []).slice(0, 3).map((k, idx) => (
                <p key={`sk-${idx}`} className="text-muted-foreground">
                  <span className="font-medium text-foreground">{k.source || 'Knowledge'}:</span> {k.text}
                </p>
              ))}
              {(searchResult.chats || []).slice(0, 4).map((c, idx) => (
                <p key={`sc-${idx}`} className="text-muted-foreground">
                  <span className="font-medium text-foreground">{c.person} · {c.agent_name}:</span> {c.snippet || c.reply || c.asked || (c.chat_share === 'summaries_only' ? 'Shared as summaries only. Ask your agent for a summary.' : '')}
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
  )
}
