import { useEffect, useState } from 'react'
import { ChevronRight, GitPullRequest, Link2, Plus, RefreshCw } from 'lucide-react'
import { useTeamTab } from './teamApi'
import {
  FIND_SOURCES_PROMPT,
  TeamSourceRow,
  askTeamLinkPrompt,
  matchesTeamLink,
  normalizeBrainRepo,
  saveDecisionPrompt,
  savedTeamLinks,
  sendTeamBrainPrompt,
  setTeamRepoPrompt,
  useTeamContextCatalog,
} from './TeamContext'

export type TeamBrainActionsProps = {
  projectId: string
  repo?: string
  query?: string
  onAsk?: (message: string) => void
  disabled?: boolean
}

const textAction = 'inline-flex items-center gap-1 rounded px-1 py-0.5 text-xs font-medium text-primary hover:underline disabled:pointer-events-none disabled:opacity-50'

/**
 * Team links and Team decision actions for the unified project Brain panel (#9031).
 * Reuses TeamContext + active Team target without rendering a second Brain repo list.
 *
 * Three modes:
 * - `repo` set: accessible Team source detail (exact match against active Team's `team_brain_repo` only).
 * - `query` set (no `repo`): live search matches across saved Team links only.
 * - Neither set: compact Brain home entry under Team (supports saved links even without a Team repo).
 */
export function TeamBrainActions({
  projectId,
  repo,
  query,
  onAsk,
  disabled = false,
}: TeamBrainActionsProps) {
  const state = useTeamTab(projectId || undefined, undefined, 'sidebar')
  const activeTeam = Boolean(
    projectId &&
    !state.unbound &&
    state.target &&
    state.view &&
    (state.view.team.on || state.view.panel_kind === 'online_team'),
  )
  const target = activeTeam ? state.target : undefined
  const { catalog, loading, busy, failure, refused, setFailure, reload, removeSource } = useTeamContextCatalog(target, activeTeam)
  const [asked, setAsked] = useState(false)

  useEffect(() => {
    setAsked(false)
  }, [target?.project, target?.connection, target?.sshConnection])

  if (!activeTeam || refused) return null

  const teamName = state.view?.team.name?.trim() || ''
  const savedLinks = savedTeamLinks(catalog)
  const teamRepo = catalog?.team_brain_repo?.trim() || ''
  const normalizedTeamRepo = normalizeBrainRepo(teamRepo)
  const canEdit = Boolean(catalog?.can_edit)
  const repoTrim = (repo || '').trim()
  const queryTrim = (query || '').trim()

  const send = (prompt: string) => {
    if (disabled) return false
    setFailure('')
    if (!sendTeamBrainPrompt(projectId, prompt, onAsk)) {
      setFailure('Open your own chat in this project first.')
      return false
    }
    return true
  }

  const error = failure ? <p role="alert" className="text-xs text-destructive">{failure}</p> : null

  // Mode 1: Accessible Team source detail — exact match against active Team's designated repo only.
  if (repoTrim) {
    if (!catalog || !normalizedTeamRepo || normalizeBrainRepo(repoTrim) !== normalizedTeamRepo) return null
    const matchingBrainRepo = (catalog.brain_repos ?? []).find(
      item => normalizeBrainRepo(item.repo) === normalizedTeamRepo,
    )
    if (matchingBrainRepo && !matchingBrainRepo.access.pull) return null

    return (
      <section aria-label="Team links and decisions" data-team-brain-mode="detail" className="min-w-0 space-y-2.5 text-xs">
        {error}

        <div className="space-y-1.5">
          <div className="flex items-center justify-between gap-2">
            <h4 className="flex items-center gap-1.5 font-medium text-foreground">
              <Link2 aria-hidden="true" className="size-3.5 shrink-0 text-muted-foreground" />
              <span>Team links</span>
              {savedLinks.length > 0 && (
                <span className="text-[11px] tabular-nums text-muted-foreground">({savedLinks.length})</span>
              )}
            </h4>
            <button
              type="button"
              aria-label="Refresh Team links"
              disabled={busy}
              onClick={() => { setAsked(false); reload() }}
              className="rounded p-1 text-muted-foreground hover:bg-muted disabled:opacity-50"
            >
              <RefreshCw aria-hidden="true" className="size-3.5" />
            </button>
          </div>

          {savedLinks.length > 0 ? (
            <div className="divide-y divide-border rounded-lg border border-border bg-card px-2">
              {savedLinks.map(source => (
                <TeamSourceRow
                  key={source.kind + ':' + source.id}
                  item={source}
                  saved
                  compact
                  busy={busy}
                  disabled={disabled}
                  ask={() => void send(askTeamLinkPrompt(source))}
                  remove={canEdit && !disabled ? () => void removeSource(source) : undefined}
                />
              ))}
            </div>
          ) : (
            <p className="text-[11px] text-muted-foreground">No shared Team links yet.</p>
          )}

          {canEdit && !disabled && (
            <div className="space-y-1">
              <button
                type="button"
                disabled={busy || asked}
                onClick={() => setAsked(send(FIND_SOURCES_PROMPT))}
                className="inline-flex items-center gap-1.5 rounded-md border border-border px-2.5 py-1 text-xs font-medium hover:bg-muted disabled:opacity-50"
              >
                <Plus aria-hidden="true" className="size-3.5" />
                Add shared links
              </button>
              {asked && (
                <p role="status" className="text-[11px] text-muted-foreground">
                  Check your chat for what your agent found, then refresh.
                </p>
              )}
            </div>
          )}
        </div>

        <div aria-label="Team Brain actions" className="space-y-1.5 border-t border-border pt-2.5">
          <div className="flex flex-wrap items-center gap-2">
            <button
              type="button"
              disabled={disabled || busy}
              onClick={() => void send(saveDecisionPrompt(teamRepo, teamName))}
              className="inline-flex items-center gap-1.5 rounded-md border border-border bg-background px-2.5 py-1.5 text-xs font-medium text-foreground hover:bg-muted disabled:opacity-50"
            >
              <GitPullRequest aria-hidden="true" className="size-3.5 text-primary" />
              Save a Team decision
            </button>
            {canEdit && !disabled && (
              <button
                type="button"
                disabled={busy}
                onClick={() => void send(setTeamRepoPrompt(teamRepo, teamName))}
                className={textAction}
              >
                Manage Team Brain with AI
              </button>
            )}
          </div>
          <p className="text-[11px] text-muted-foreground [overflow-wrap:anywhere]">
            Proposes a pull request to <span className="font-mono text-foreground">{teamRepo}</span>
            {teamName ? ` (${teamName})` : ''} for review. Private chats stay private.
          </p>
        </div>
      </section>
    )
  }

  // Mode 2: Live search — match saved Team links only; never emit empty-state noise.
  if (queryTrim) {
    if (!catalog) return null
    const matchedLinks = savedLinks.filter(source => matchesTeamLink(source, queryTrim, teamName))
    if (matchedLinks.length === 0) return null

    return (
      <section aria-label="Team links" data-team-brain-mode="search" className="min-w-0 space-y-1 text-xs">
        <div className="flex items-center justify-between gap-2 px-1">
          <h4 className="flex items-center gap-1.5 font-medium text-muted-foreground">
            <Link2 aria-hidden="true" className="size-3.5 shrink-0" />
            <span>Team links</span>
            <span className="tabular-nums">({matchedLinks.length})</span>
          </h4>
          {teamName && <span className="truncate text-[11px] text-muted-foreground">{teamName}</span>}
        </div>
        {error}
        <div className="divide-y divide-border rounded-lg border border-border bg-card px-2">
          {matchedLinks.map(source => (
            <TeamSourceRow
              key={source.kind + ':' + source.id}
              item={source}
              saved
              compact
              subtitle={`Team link${teamName ? ' · ' + teamName : ''}${source.purpose ? ' · ' + source.purpose : ''}`}
              busy={busy}
              disabled={disabled}
              ask={() => void send(askTeamLinkPrompt(source))}
              remove={canEdit && !disabled ? () => void removeSource(source) : undefined}
            />
          ))}
        </div>
      </section>
    )
  }

  // Mode 3: Brain home — compact links/decisions entry under Team (no second repo list).
  if (loading && !catalog) return null
  if (!catalog) {
    if (!failure) return null
    return (
      <div data-team-brain-mode="home" className="min-w-0 space-y-1 rounded-lg border border-border px-2.5 py-2 text-xs">
        {error}
        <button type="button" className={textAction} onClick={reload}>Try again</button>
      </div>
    )
  }

  const hasLinks = savedLinks.length > 0
  const hasTeamRepo = Boolean(normalizedTeamRepo)
  if (!hasLinks && !hasTeamRepo && !canEdit) return null

  return (
    <section
      aria-label="Team links and decisions"
      data-team-brain-mode="home"
      className="min-w-0 space-y-2 rounded-lg border border-border bg-card/50 p-2.5 text-xs"
    >
      {error}

      {hasLinks && (
        <details open={!hasTeamRepo || savedLinks.length <= 3} className="group/team-links">
          <summary className="flex cursor-pointer list-none items-center gap-1.5 py-0.5 font-medium text-foreground [&::-webkit-details-marker]:hidden">
            <Link2 aria-hidden="true" className="size-3.5 shrink-0 text-muted-foreground" />
            <span className="truncate">Team links</span>
            <span className="text-[11px] tabular-nums text-muted-foreground">{savedLinks.length}</span>
            {teamName && <span className="truncate text-[11px] font-normal text-muted-foreground">· {teamName}</span>}
            <ChevronRight aria-hidden="true" className="ml-auto size-3.5 shrink-0 text-muted-foreground transition-transform group-open/team-links:rotate-90" />
          </summary>
          <div className="mt-1.5 divide-y divide-border border-t border-border pt-1">
            {savedLinks.map(source => (
              <TeamSourceRow
                key={source.kind + ':' + source.id}
                item={source}
                saved
                compact
                busy={busy}
                disabled={disabled}
                ask={() => void send(askTeamLinkPrompt(source))}
                remove={canEdit && !disabled ? () => void removeSource(source) : undefined}
              />
            ))}
          </div>
          {canEdit && !disabled && (
            <div className="mt-1.5 flex items-center justify-between gap-2">
              <button
                type="button"
                disabled={busy || asked}
                onClick={() => setAsked(send(FIND_SOURCES_PROMPT))}
                className={textAction}
              >
                <Plus aria-hidden="true" className="size-3" />
                Add shared links
              </button>
              <button
                type="button"
                aria-label="Refresh Team links"
                disabled={busy}
                onClick={() => { setAsked(false); reload() }}
                className="rounded p-1 text-muted-foreground hover:bg-muted disabled:opacity-50"
              >
                <RefreshCw aria-hidden="true" className="size-3" />
              </button>
            </div>
          )}
        </details>
      )}

      <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
        <button
          type="button"
          disabled={disabled || busy}
          onClick={() => void send(saveDecisionPrompt(teamRepo || undefined, teamName))}
          className={textAction}
        >
          <GitPullRequest aria-hidden="true" className="size-3.5" />
          Save a Team decision
        </button>
        {!hasLinks && canEdit && !disabled && (
          <button
            type="button"
            disabled={busy || asked}
            onClick={() => setAsked(send(FIND_SOURCES_PROMPT))}
            className={textAction}
          >
            <Plus aria-hidden="true" className="size-3" />
            Add shared links
          </button>
        )}
        {canEdit && !disabled && (
          <button
            type="button"
            disabled={busy}
            onClick={() => void send(setTeamRepoPrompt(teamRepo || undefined, teamName))}
            className={textAction}
          >
            {hasTeamRepo ? 'Manage Team Brain' : 'Set up Team Brain'}
          </button>
        )}
      </div>

      <p className="text-[11px] text-muted-foreground [overflow-wrap:anywhere]">
        {hasTeamRepo ? (
          <>
            Decisions propose a pull request to <span className="font-mono text-foreground">{teamRepo}</span> for review.
          </>
        ) : (
          'No Team repository configured yet — decisions won’t fall back to Organization.'
        )}
      </p>

      {asked && (
        <p role="status" className="text-[11px] text-muted-foreground">
          Check your chat for what your agent found, then refresh.
        </p>
      )}
    </section>
  )
}
