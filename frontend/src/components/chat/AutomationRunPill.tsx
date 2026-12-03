import { useState } from 'react'
import { ChevronRight, Clock, Webhook } from 'lucide-react'
import {
  formatAutomationDuration,
  type AutomationRunReceipt,
  type AutomationRunStatus,
} from '../../../shared/session/transcript/automationRunReceipt'
import { RowButton, StatusPill, type AutomationStatus } from '../automation/AutomationKit'
import { useProductSurfaceStore } from '../../stores/useProductSurfaceStore'
import { useWorkflowRunNavigation } from '../../products/work/workflowRunNavigation'

const STATUS_MAP: Record<AutomationRunStatus, { tone: AutomationStatus; label: string }> = {
  started: { tone: 'idle', label: 'Started' },
  completed: { tone: 'on', label: 'Done' },
  failed: { tone: 'failing', label: 'Failed' },
  stopped: { tone: 'paused', label: 'Stopped' },
}

/**
 * Compact single-line chat row for webhook/schedule workflow run notices (#5555).
 * Matches the AutomationKit / Watcher pattern: per-kind icon tile, static StatusPill,
 * clickable Open run button, and inline chevron disclosure for failures.
 */
export function AutomationRunPill({
  receipt,
  timestamp = '',
}: {
  receipt: AutomationRunReceipt
  timestamp?: string
}) {
  const [errorOpen, setErrorOpen] = useState(false)
  const selectedWorkProjectId = useProductSurfaceStore(state => state.selectedWorkProjectId)
  const crewId = receipt.crewId || selectedWorkProjectId || ''
  const canOpenRun = Boolean(crewId && receipt.workflowId)

  const isWebhook = receipt.triggerKind === 'webhook'
  const Icon = isWebhook ? Webhook : Clock
  const iconTone = isWebhook
    ? 'bg-violet-500/10 text-violet-600 dark:text-violet-300'
    : 'bg-sky-500/10 text-sky-600 dark:text-sky-300'

  const statusInfo = STATUS_MAP[receipt.status]
  const duration = receipt.status !== 'started' ? formatAutomationDuration(receipt.durationMs) : ''
  const statusLabel = duration ? `${statusInfo.label} · ${duration}` : statusInfo.label
  const hasError = receipt.status === 'failed' && Boolean(receipt.error)

  const handleOpenRun = () => {
    if (!canOpenRun) return
    useWorkflowRunNavigation.setState({
      target: {
        crewId,
        executableId: receipt.workflowId,
        workspacePath: receipt.workspacePath || '',
        runFolder: receipt.runFolder || undefined,
        section: 'runs',
      },
    })
  }

  return (
    <div
      data-testid="automation-run-pill"
      data-run-id={receipt.runId}
      data-run-status={receipt.status}
      className="my-2 overflow-hidden rounded-xl border border-border bg-card"
    >
      <div className="flex min-w-0 items-center gap-2.5 px-3 py-2 text-xs text-muted-foreground">
        <span
          className={`grid h-6 w-6 shrink-0 place-items-center rounded-md ${iconTone}`}
          title={isWebhook ? 'Webhook' : 'Schedule'}
        >
          <Icon className="h-3.5 w-3.5" aria-hidden="true" />
        </span>
        <span className="min-w-0 flex-1 truncate font-medium text-foreground" title={receipt.triggerName}>
          {receipt.triggerName}
        </span>
        <StatusPill status={statusInfo.tone} label={statusLabel} />
        {timestamp && (
          <span className="hidden shrink-0 tabular-nums text-[11px] text-muted-foreground sm:inline">
            {timestamp}
          </span>
        )}
        {canOpenRun && (
          <RowButton onClick={handleOpenRun}>Open run</RowButton>
        )}
        {hasError && (
          <button
            type="button"
            aria-expanded={errorOpen}
            aria-label={errorOpen ? 'Hide error details' : 'Show error details'}
            onClick={() => setErrorOpen(value => !value)}
            className="shrink-0 text-muted-foreground hover:text-foreground"
          >
            <ChevronRight
              aria-hidden="true"
              className={`h-4 w-4 transition-transform ${errorOpen ? 'rotate-90' : ''}`}
            />
          </button>
        )}
      </div>
      {hasError && errorOpen && (
        <div
          data-testid="automation-run-error"
          className="border-t border-border bg-muted/20 px-3 py-2 font-mono text-[11px] text-destructive break-words"
        >
          {receipt.error}
        </div>
      )}
    </div>
  )
}
