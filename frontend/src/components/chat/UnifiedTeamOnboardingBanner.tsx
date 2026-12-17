import { useCallback, useEffect, useRef, useState } from 'react'
import { AlertTriangle, Check, Lock, Sparkles, X } from 'lucide-react'
import {
  teamOnboardingApi,
  type TeamOnboardingApplyOp,
  type TeamOnboardingItem,
  type TeamOnboardingStateResponse,
} from '../../api/teamOnboarding'
import { openCompanyAppSetup } from '../integrations/CompanyAppsChatNotice'
import { teamUpdateMatchesProject } from '../../products/work/teamApi'

const KIND_LABELS: Record<TeamOnboardingItem['kind'], string> = {
  plugin: 'Plugin',
  skill: 'Skill',
  command: 'Slash command',
  schedule: 'Chat schedule',
  secret: 'Vault key',
  app: 'Vault app',
  vault_mcp: 'Vault MCP',
  connect_app: 'Org app',
  mcp: 'MCP setup',
  step: 'Setup step',
}

function provenanceLabel(p?: TeamOnboardingItem['provenance']): string {
  if (p === 'org') return 'Org'
  if (p === 'org_team') return 'Org · Team'
  if (p === 'team') return 'Team'
  return ''
}

function summarizePending(items: TeamOnboardingItem[]): string {
  const counts = new Map<string, number>()
  let conflicts = 0
  let removals = 0
  for (const it of items) {
    if (it.state === 'conflict') {
      conflicts++
    } else if (it.state === 'removed') {
      removals++
    } else if (it.state === 'new' || it.state === 'update') {
      const label = (KIND_LABELS[it.kind] || it.kind).toLowerCase()
      counts.set(label, (counts.get(label) ?? 0) + 1)
    }
  }
  const parts: string[] = []
  for (const [label, count] of counts) {
    parts.push(`${count} ${label}${count > 1 ? 's' : ''}`)
  }
  if (conflicts > 0) parts.push(`${conflicts} edited locally`)
  if (removals > 0) parts.push(`${removals} removed`)
  return parts.join(' · ')
}

export function UnifiedTeamOnboardingBanner({
  workspacePath,
  project,
  onSendPrompt,
  onChanged,
  children,
}: {
  workspacePath: string
  project?: string
  onSendPrompt?: (prompt: string) => void
  onChanged?: (message: string) => void
  children?: React.ReactNode
}) {
  const [state, setState] = useState<TeamOnboardingStateResponse | null>(null)
  const [expanded, setExpanded] = useState(false)
  const [query, setQuery] = useState('')
  const [busyKey, setBusyKey] = useState<string | null>(null)
  const [error, setError] = useState('')
  const [statusLine, setStatusLine] = useState('')
  const gen = useRef(0)

  const refresh = useCallback(async () => {
    if (!workspacePath || !project) return
    const seq = ++gen.current
    try {
      const next = await teamOnboardingApi.state(workspacePath, project)
      if (gen.current !== seq) return
      setState(next)
      setError('')
    } catch {
      if (gen.current !== seq) return
      setState(null)
    }
  }, [workspacePath, project])

  // Event-driven only (#7919, #8688): load once per (workspace, project) and recheck on matching team-updated events.
  useEffect(() => {
    setStatusLine('')
    void refresh()
    const onTeamUpdated = (event: Event) => {
      if (!teamUpdateMatchesProject(event, project)) return
      void refresh()
    }
    window.addEventListener('agentworks:team-updated', onTeamUpdated)
    return () => {
      gen.current++
      window.removeEventListener('agentworks:team-updated', onTeamUpdated)
    }
  }, [workspacePath, project, refresh])

  const runOp = async (op: TeamOnboardingApplyOp, itemId?: string) => {
    const key = itemId ? `${op}:${itemId}` : op
    setBusyKey(key)
    setError('')
    try {
      const res = await teamOnboardingApi.apply(workspacePath, project, op, itemId)
      setState(res.state)
      const summaryParts: string[] = []
      if (res.applied_direct > 0) {
        summaryParts.push(`Synced ${res.applied_direct} item${res.applied_direct > 1 ? 's' : ''} directly`)
      }
      if (res.batched_prompt) {
        if (onSendPrompt) {
          onSendPrompt(res.batched_prompt)
          summaryParts.push('sent remaining setup to chat')
        } else {
          summaryParts.push('open your own chat to finish interactive steps')
        }
      }
      if (res.skipped_edited > 0) {
        summaryParts.push(`${res.skipped_edited} local edit${res.skipped_edited > 1 ? 's' : ''} protected`)
      }
      if (res.errors?.length) {
        setError(res.errors.join(' · '))
      }
      const line = summaryParts.join(' · ')
      if (line) {
        setStatusLine(line)
        onChanged?.(line)
      }
      if (op !== 'dismiss_banner') {
        window.dispatchEvent(new CustomEvent('agentworks:team-updated', { detail: { project } }))
      }
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not update Team Onboarding.')
    } finally {
      setBusyKey(null)
    }
  }

  // While disabled on this server/ring or before enabled resolves, keep the legacy notice chain intact.
  if (!project || !state || !state.enabled) {
    return <>{children ?? null}</>
  }

  // Project Users (setup=false) receive only Team welcome & useful agents, never builder setup banners (#8766).
  if (state.setup_allowed === false) {
    return null
  }

  const pending = (state.items || []).filter(
    it => it.state === 'new' || it.state === 'update' || it.state === 'conflict' || it.state === 'removed',
  )

  if (pending.length === 0 || state.banner_dismissed) {
    if (!statusLine) return null
    return (
      <div
        role="status"
        className="mx-3 mb-1.5 flex items-center justify-between gap-2 rounded-lg border border-border bg-muted/50 px-3 py-1.5 text-xs text-foreground"
      >
        <span className="flex items-center gap-1.5">
          <Check className="h-3.5 w-3.5 shrink-0 text-primary" aria-hidden="true" />
          {statusLine}
        </span>
        <button
          type="button"
          className="text-[11px] text-muted-foreground hover:text-foreground"
          onClick={() => setStatusLine('')}
        >
          Dismiss
        </button>
      </div>
    )
  }

  const actionable = pending.filter(it => (it.state === 'new' || it.state === 'update') && it.mode !== 'connect')
  const isUpgrade = (state.items || []).some(
    it => it.state === 'update' || it.state === 'conflict' || it.state === 'removed' || it.state === 'done',
  )
  const hasWarn = state.conflict_count > 0 || state.removed_count > 0
  const needle = query.trim().toLowerCase()
  const filtered = expanded
    ? pending.filter(
        it =>
          !needle ||
          `${it.name} ${KIND_LABELS[it.kind] || it.kind} ${it.description || ''}`
            .toLowerCase()
            .includes(needle),
      )
    : []

  return (
    <div
      role="region"
      aria-label="Team Onboarding"
      className={`mx-3 mb-1.5 flex flex-col gap-2 rounded-lg border bg-card px-3 py-2 text-xs ${
        hasWarn ? 'border-amber-500/45' : 'border-border'
      }`}
    >
      <div className="flex flex-wrap items-center gap-2">
        {hasWarn ? (
          <AlertTriangle className="h-3.5 w-3.5 shrink-0 text-amber-500" aria-hidden="true" />
        ) : (
          <Sparkles className="h-3.5 w-3.5 shrink-0 text-primary" aria-hidden="true" />
        )}
        <div className="min-w-[min(100%,150px)] flex-1 [overflow-wrap:anywhere]">
          <span className="font-semibold text-foreground">
            {isUpgrade ? `Team Onboarding updated (rev ${state.revision})` : 'Team Onboarding ready'}
          </span>
          <p className="text-[11px] text-muted-foreground">{summarizePending(pending)}</p>
        </div>
        <div className="flex shrink-0 flex-wrap items-center gap-1.5">
          {actionable.length > 0 && (
            <button
              type="button"
              disabled={busyKey !== null}
              onClick={() => void runOp('apply_all')}
              className="rounded-md bg-primary px-2.5 py-1 text-[11px] font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
            >
              {busyKey === 'apply_all'
                ? 'Applying…'
                : `${isUpgrade ? 'Update all' : 'Apply all'} (${actionable.length})`}
            </button>
          )}
          <button
            type="button"
            aria-expanded={expanded}
            onClick={() => {
              setExpanded(v => !v)
              setQuery('')
            }}
            className="rounded-md border border-border px-2.5 py-1 text-[11px] font-medium text-foreground hover:bg-muted"
          >
            {expanded ? 'Hide review' : 'Review'}
          </button>
          <button
            type="button"
            disabled={busyKey !== null}
            aria-label="Dismiss onboarding banner"
            onClick={() => void runOp('dismiss_banner')}
            className="rounded-md p-1 text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"
          >
            <X className="h-3.5 w-3.5" aria-hidden="true" />
          </button>
        </div>
      </div>

      {error && (
        <p role="alert" className="text-[11px] text-destructive">
          {error}
        </p>
      )}

      {expanded && (
        <div className="space-y-1.5 border-t border-border pt-2">
          {pending.length > 4 && (
            <input
              type="search"
              aria-label="Filter onboarding items"
              placeholder={`Filter ${pending.length} items…`}
              value={query}
              onChange={e => setQuery(e.target.value)}
              onKeyDown={e => {
                e.stopPropagation()
                if (e.key === 'Escape') setExpanded(false)
              }}
              className="w-full rounded-md border border-input bg-background px-2 py-1 text-xs"
            />
          )}
          <div className="max-h-56 space-y-1.5 overflow-y-auto pr-0.5">
            {filtered.map(it => (
              <div
                key={it.id}
                className={`rounded-lg border bg-background px-2.5 py-2 ${
                  it.state === 'conflict'
                    ? 'border-amber-500/45'
                    : it.state === 'removed'
                      ? 'border-destructive/45'
                      : 'border-border'
                }`}
              >
                <div className="flex flex-wrap items-start justify-between gap-2">
                  <div className="min-w-0 flex-1 [overflow-wrap:anywhere]">
                    <span className="font-medium text-foreground">{it.name}</span>{' '}
                    <span className="text-muted-foreground">· {KIND_LABELS[it.kind] || it.kind}</span>
                    {it.description && (
                      <p className="text-[11px] text-muted-foreground">{it.description}</p>
                    )}
                    <div className="mt-1 flex flex-wrap items-center gap-1 text-[10px]">
                      {provenanceLabel(it.provenance) && (
                        <span className="rounded-full border border-primary/30 bg-primary/10 px-1.5 py-px font-medium text-primary">
                          {provenanceLabel(it.provenance)}
                        </span>
                      )}
                      <span className="rounded-full border border-border px-1.5 py-px text-muted-foreground">
                        {it.mode === 'vault' ? (
                          <span className="inline-flex items-center gap-0.5">
                            <Lock className="h-2.5 w-2.5" aria-hidden="true" /> Vault
                          </span>
                        ) : it.mode === 'connect' ? (
                          'Sign in'
                        ) : it.mode === 'chat' ? (
                          'In chat'
                        ) : (
                          'Direct'
                        )}
                      </span>
                      {it.audience_label && (
                        <span className="rounded-full border border-border px-1.5 py-px text-muted-foreground">
                          {it.audience_label}
                        </span>
                      )}
                      {it.state === 'conflict' && (
                        <span className="rounded-full border border-amber-500/50 px-1.5 py-px text-amber-600 dark:text-amber-400">
                          Edited locally
                        </span>
                      )}
                      {it.state === 'removed' && (
                        <span className="rounded-full border border-destructive/50 px-1.5 py-px text-destructive">
                          Removed by Team
                        </span>
                      )}
                    </div>
                  </div>
                  <div className="flex shrink-0 flex-wrap items-center gap-1">
                    {(it.state === 'new' || it.state === 'update') && (
                      <>
                        {it.mode === 'connect' ? (
                          <button
                            type="button"
                            disabled={busyKey !== null}
                            onClick={() => openCompanyAppSetup(it.connect_screen || 'integrations')}
                            className="rounded-md bg-primary px-2 py-0.5 text-[11px] font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
                          >
                            Connect
                          </button>
                        ) : (
                          <button
                            type="button"
                            disabled={busyKey !== null}
                            onClick={() => void runOp('apply_item', it.id)}
                            className="rounded-md bg-primary px-2 py-0.5 text-[11px] font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
                          >
                            {it.state === 'update' ? 'Update' : 'Apply'}
                          </button>
                        )}
                        <button
                          type="button"
                          disabled={busyKey !== null}
                          onClick={() => void runOp('skip', it.id)}
                          className="rounded-md border border-border px-2 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"
                        >
                          Skip
                        </button>
                      </>
                    )}
                    {it.state === 'conflict' && (
                      <>
                        <button
                          type="button"
                          disabled={busyKey !== null}
                          onClick={() => void runOp('keep_mine', it.id)}
                          className="rounded-md border border-border px-2 py-0.5 text-[11px] hover:bg-muted disabled:opacity-50"
                        >
                          Keep mine
                        </button>
                        <button
                          type="button"
                          disabled={busyKey !== null}
                          onClick={() => void runOp('take_team', it.id)}
                          className="rounded-md bg-primary px-2 py-0.5 text-[11px] font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
                        >
                          Take Team
                        </button>
                      </>
                    )}
                    {it.state === 'removed' && (
                      <>
                        <button
                          type="button"
                          disabled={busyKey !== null}
                          onClick={() => void runOp('remove_local', it.id)}
                          className="rounded-md bg-destructive px-2 py-0.5 text-[11px] font-medium text-destructive-foreground hover:opacity-90 disabled:opacity-50"
                        >
                          Remove
                        </button>
                        <button
                          type="button"
                          disabled={busyKey !== null}
                          onClick={() => void runOp('keep_local', it.id)}
                          className="rounded-md border border-border px-2 py-0.5 text-[11px] hover:bg-muted disabled:opacity-50"
                        >
                          Keep local copy
                        </button>
                      </>
                    )}
                  </div>
                </div>
              </div>
            ))}
            {filtered.length === 0 && (
              <p className="py-2 text-center text-muted-foreground">No matching items.</p>
            )}
          </div>
        </div>
      )}
    </div>
  )
}
