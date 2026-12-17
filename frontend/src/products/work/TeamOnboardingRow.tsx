import { useState } from 'react'
import { ChevronRight, Sparkles, X } from 'lucide-react'
import type { TeamPanelView } from '../../generated/team'
import { teamChanged, teamFailure, teamRequest, type TeamTarget } from './teamApi'

/** Direct Onboarding section on the Team panel (#8839).
 * Folds only the two panel banners (TeamPanelLines) into one minimizable/hideable section.
 * Minimizing or hiding is a personal view preference only: it never calls setup_hint_dismiss,
 * never marks onboarding steps done, and never dismisses updates. */
export function TeamOnboardingRow({
  panel,
  target,
  minimized,
  onToggleMinimize,
  onOpen,
  onHide,
}: {
  panel: Pick<TeamPanelView, 'onboarding' | 'set_up_onboarding'>
  target: TeamTarget
  minimized: boolean
  onToggleMinimize: (minimized: boolean) => void
  onOpen: () => void
  onHide?: () => void
}) {
  const [hidingHint, setHidingHint] = useState(false)
  const [error, setError] = useState('')

  const stepsLeft = panel.onboarding ?? 0
  const needsOwnerSetup = Boolean(panel.set_up_onboarding)
  const hasAttention = needsOwnerSetup || stepsLeft > 0
  const statusText = stepsLeft > 0
    ? `${stepsLeft} ${stepsLeft === 1 ? 'step' : 'steps'} left`
    : (needsOwnerSetup ? 'Set up' : 'Done')

  // Default to a compact 1-line row once there are no pending steps/setup banners, or when minimized by the user.
  const isCompact = minimized || !hasAttention

  const dismissOwnerSetupHint = async () => {
    setHidingHint(true)
    setError('')
    try {
      await teamRequest(target, '/checklists', 'POST', { action: 'setup_hint_dismiss' })
      teamChanged(target.project)
    } catch (cause) {
      setError(teamFailure(cause).message)
    } finally {
      setHidingHint(false)
    }
  }

  if (isCompact) {
    return (
      <div aria-label="Onboarding" className="flex min-h-8 min-w-0 items-center gap-1 rounded-lg border border-border px-2 py-1 text-xs">
        <button
          type="button"
          onClick={() => (hasAttention ? onToggleMinimize(false) : onOpen())}
          aria-expanded={hasAttention ? false : undefined}
          className="flex min-w-0 flex-1 items-center gap-2 rounded text-left hover:text-primary focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          <Sparkles aria-hidden="true" className="size-3.5 shrink-0 text-primary" />
          <span className="shrink-0 font-medium">Onboarding</span>
          <span className="truncate text-[11px] text-muted-foreground">{statusText}</span>
        </button>
        <button
          type="button"
          onClick={onOpen}
          className="shrink-0 rounded px-1.5 py-0.5 text-[11px] font-medium text-primary hover:bg-muted"
        >
          Open
        </button>
        {onHide && (
          <button
            type="button"
            aria-label="Hide Onboarding"
            title="Hide Onboarding into ⚙"
            onClick={onHide}
            className="shrink-0 rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground"
          >
            Hide
          </button>
        )}
      </div>
    )
  }

  return (
    <section aria-label="Onboarding" className="space-y-1.5 rounded-xl border border-border p-2.5 text-xs">
      <div className="flex items-center justify-between gap-1.5">
        <span className="flex min-w-0 items-center gap-1.5 font-medium">
          <Sparkles aria-hidden="true" className="size-3.5 shrink-0 text-primary" />
          <span className="truncate">Onboarding</span>
          <span className="shrink-0 rounded-full bg-primary/10 px-1.5 py-0.5 text-[10px] font-medium text-primary">
            {statusText}
          </span>
        </span>
        <span className="flex shrink-0 items-center gap-0.5">
          <button
            type="button"
            aria-label="Minimize Onboarding"
            title="Minimize Onboarding to one line"
            onClick={() => onToggleMinimize(true)}
            className="rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground"
          >
            Minimize
          </button>
          {onHide && (
            <button
              type="button"
              aria-label="Hide Onboarding"
              title="Hide Onboarding into ⚙"
              onClick={onHide}
              className="rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground"
            >
              Hide
            </button>
          )}
        </span>
      </div>

      {needsOwnerSetup && (
        <div className="flex min-w-0 items-center gap-1">
          <button
            type="button"
            onClick={onOpen}
            className="flex min-w-0 flex-1 items-center gap-1 truncate rounded-md px-1.5 py-1 text-left font-medium text-primary hover:bg-muted"
          >
            <span className="truncate">Set up onboarding for new teammates</span>
            <ChevronRight aria-hidden="true" className="h-3 w-3 shrink-0" />
          </button>
          <button
            type="button"
            aria-label="Not now"
            title="Not now"
            disabled={hidingHint}
            onClick={() => void dismissOwnerSetupHint()}
            className="shrink-0 rounded p-1 text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"
          >
            <X aria-hidden="true" className="h-3 w-3" />
          </button>
        </div>
      )}

      {stepsLeft > 0 && (
        <button
          type="button"
          onClick={onOpen}
          className="flex w-full min-w-0 items-center justify-between gap-1 rounded-md bg-muted/40 px-2 py-1.5 text-left font-medium text-primary hover:bg-muted"
        >
          <span className="truncate">Finish setting up · {stepsLeft} {stepsLeft === 1 ? 'step' : 'steps'} left</span>
          <ChevronRight aria-hidden="true" className="h-3.5 w-3.5 shrink-0" />
        </button>
      )}

      {error && <p role="alert" className="text-xs text-destructive">{error}</p>}
    </section>
  )
}
