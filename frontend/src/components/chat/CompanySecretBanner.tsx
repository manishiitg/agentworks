import { useEffect, useRef, useState, type ReactNode } from 'react'
import { AlertTriangle, KeyRound, X } from 'lucide-react'
import { secretsApi, type CompanyKeyNotice } from '../../api/secrets'
import { teamUpdateMatchesProject } from '../../products/work/teamApi'

/**
 * Single-slot composer banner for Organization Vault secrets (#8697):
 * Mirrors NewCompanySkillBanner / CompanyAppsChatNotice:
 *   - Event-driven ONLY: loads once per (workspacePath, project) and refreshes on
 *     `agentworks:team-updated` (no polling timers).
 *   - Never stacks above other composer banners: renders `{children}` when empty or dismissed.
 *   - Displays names & scope only (never secret values).
 */
export function CompanySecretBanner({
  workspacePath,
  project,
  onChanged,
  children,
}: {
  workspacePath?: string
  project?: string
  onChanged?: (message: string) => void
  children?: ReactNode
}) {
  const [notices, setNotices] = useState<CompanyKeyNotice[]>([])
  const [expanded, setExpanded] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const inflightRef = useRef(false)
  const genRef = useRef(0)

  useEffect(() => {
    if (!workspacePath) {
      setNotices([])
      return
    }
    const refresh = (force = false) => {
      if (!force && (document.hidden || inflightRef.current)) return
      const seq = ++genRef.current
      inflightRef.current = true
      void secretsApi
        .companyKeyNotices({ workspace_path: workspacePath, project })
        .then(resp => {
          if (genRef.current === seq) {
            setNotices(resp.notices || [])
            setError('')
          }
        })
        .catch(() => {
          if (genRef.current === seq) setNotices([])
        })
        .finally(() => {
          if (genRef.current === seq) inflightRef.current = false
        })
    }

    refresh(true)
    const onTeamUpdated = (event: Event) => {
      const detail = (event as CustomEvent<{ project?: string }>).detail
      // Refresh on org-wide broadcast (empty project) or matching project update.
      if (detail?.project && project && !teamUpdateMatchesProject(event, project)) return
      refresh()
    }
    window.addEventListener('agentworks:team-updated', onTeamUpdated)
    return () => {
      ++genRef.current
      inflightRef.current = false
      window.removeEventListener('agentworks:team-updated', onTeamUpdated)
    }
  }, [workspacePath, project])

  const act = async (payload: { dismiss?: string; apply?: string; apply_all?: boolean }, toast?: string) => {
    if (!workspacePath || busy) return
    setBusy(true)
    setError('')
    try {
      const resp = await secretsApi.companyKeyNotices({
        workspace_path: workspacePath,
        project,
        ...payload,
      })
      setNotices(resp.notices || [])
      if ((resp.notices || []).length <= 1) setExpanded(false)
      if (toast) onChanged?.(toast)
    } catch {
      setError('Could not update key notice. Try again.')
    } finally {
      setBusy(false)
    }
  }

  const active = notices[0]
  if (!active && !error) return <>{children}</>

  if (active?.kind === 'removed') {
    return (
      <div
        role="region"
        aria-label="Organization key removed"
        data-testid="company-secret-banner-removed"
        className="mx-3 mb-1.5 flex flex-wrap items-center gap-2 rounded-lg border border-amber-500/30 bg-card px-3 py-2 text-xs"
      >
        <AlertTriangle aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-amber-600 dark:text-amber-400" />
        <div className="min-w-0 flex-1">
          <span className="font-medium text-foreground">
            {active.name} was removed from Organization Vault
          </span>
          {notices.length > 1 && <span className="text-muted-foreground"> (+{notices.length - 1} more)</span>}
          <p className="truncate text-[11px] text-muted-foreground">
            This project stops receiving <code className="font-mono">$SECRET_{active.name}</code> on the next message.
          </p>
          {error && <p className="mt-0.5 text-[11px] text-destructive">{error}</p>}
        </div>
        <button
          type="button"
          disabled={busy}
          onClick={() => void act({ dismiss: active.notice_id })}
          className="rounded-md border border-border px-2.5 py-1 text-[11px] font-medium text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"
        >
          Dismiss
        </button>
      </div>
    )
  }

  const available = notices.filter(n => n.kind === 'available')
  const extraCount = available.length - 1

  return (
    <div
      role="region"
      aria-label="New organization key"
      data-testid="company-secret-banner"
      className="mx-3 mb-1.5 flex flex-wrap items-center gap-2 rounded-lg border border-border bg-card px-3 py-2 text-xs"
    >
      {active && (
        <>
          <KeyRound aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-primary" />
          <div className="min-w-[min(100%,140px)] flex-1 [overflow-wrap:anywhere]">
            <span className="font-mono font-semibold text-foreground">{active.name}</span>
            <span className="text-muted-foreground">
              {' '}· {active.audience}
              {active.updated_by ? ` · by ${active.updated_by}` : ''}
            </span>
            <p className="truncate text-[11px] text-muted-foreground">
              Ready as <code className="font-mono">$SECRET_{active.name}</code> — values stay in Vault.
              {extraCount > 0 && (
                <>
                  {' · '}
                  <button
                    type="button"
                    disabled={busy}
                    aria-expanded={expanded}
                    className="font-medium text-primary hover:underline"
                    onClick={() => setExpanded(cur => !cur)}
                  >
                    {expanded ? 'Show less' : `+${extraCount} more`}
                  </button>
                </>
              )}
            </p>
            {error && <p className="mt-0.5 text-[11px] text-destructive">{error}</p>}
          </div>
          <div className="flex shrink-0 items-center gap-1.5">
            <button
              type="button"
              disabled={busy}
              onClick={() =>
                void act(
                  available.length > 1 ? { apply_all: true } : { apply: active.notice_id },
                  available.length > 1
                    ? `Enabled ${available.length} organization keys in this project.`
                    : `Enabled $SECRET_${active.name} in this project.`,
                )
              }
              className="rounded-md bg-primary px-2.5 py-1 text-[11px] font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
            >
              {available.length > 1 ? `Use all (${available.length})` : 'Use here'}
            </button>
            <button
              type="button"
              disabled={busy}
              aria-label={`Dismiss ${active.name} notice`}
              className="p-1 text-muted-foreground hover:text-foreground disabled:opacity-50"
              onClick={() => void act({ dismiss: active.notice_id })}
            >
              <X className="h-3.5 w-3.5" />
            </button>
          </div>

          {expanded && available.length > 1 && (
            <div className="mt-1 w-full space-y-1 border-t border-border pt-2">
              {available.map(item => (
                <div
                  key={item.notice_id}
                  className="flex items-center justify-between gap-2 rounded-md border border-border bg-background px-2.5 py-1.5 text-[11px]"
                >
                  <div className="min-w-0 flex-1 truncate">
                    <span className="font-mono font-semibold text-foreground">{item.name}</span>
                    <span className="text-muted-foreground"> · {item.audience}</span>
                  </div>
                  <div className="flex shrink-0 items-center gap-1">
                    <button
                      type="button"
                      disabled={busy}
                      onClick={() =>
                        void act({ apply: item.notice_id }, `Enabled $SECRET_${item.name} in this project.`)
                      }
                      className="rounded border border-border px-2 py-0.5 font-medium hover:bg-muted disabled:opacity-50"
                    >
                      Use here
                    </button>
                    <button
                      type="button"
                      disabled={busy}
                      aria-label={`Dismiss ${item.name}`}
                      onClick={() => void act({ dismiss: item.notice_id })}
                      className="p-0.5 text-muted-foreground hover:text-foreground disabled:opacity-50"
                    >
                      <X className="h-3 w-3" />
                    </button>
                  </div>
                </div>
              ))}
            </div>
          )}
        </>
      )}
    </div>
  )
}
