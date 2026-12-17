import type { RunFolderInfo, RunMetadata } from '../../services/api-types'
import { formatDuration } from '../../components/workflow/costs/helpers'

/** How a run started, in a few words, from the server's trigger name (#6485). */
export function howStarted(meta: RunMetadata | undefined): string {
  if (!meta) return ''
  if (meta.resume_of) return 'resumed after it failed'
  const label = meta.trigger_label ? ` “${meta.trigger_label}”` : ''
  switch (meta.triggered_by) {
    case 'cron': case 'schedule': case 'workflow_schedule': return `by schedule${label}`
    case 'webhook':
      if ((!meta.trigger_label && meta.updates_to) || meta.trigger_label?.trim().toLowerCase() === 'project invocation') return 'from chat'
      return `by webhook${label}`
    case 'watcher': return `by Watcher${label}`
    case 'interactive': return 'from chat'
    case 'agent_message': return "from an agent's message"
    case 'external': case 'api': return 'from an outside app'
    case 'email': return 'by email'
    case 'function': return 'from a function call'
    case 'manual': return 'by hand'
    case 'workflow_builder': return 'from the Builder'
    case 'restart_continue': case 'usage_limit_continue': return 'continued after a restart'
    default: return ''
  }
}

export type RunState = 'running' | 'finished' | 'failed' | 'stopped' | 'idle'

export function runState(meta: RunMetadata | undefined): RunState {
  if (!meta) return 'idle'
  if (meta.status === 'running') return 'running'
  if (meta.status === 'completed') return 'finished'
  if (meta.stopped || meta.status === 'canceled') return 'stopped'
  if (meta.status === 'failed') return 'failed'
  return 'idle'
}

/** "Stopped", or "Stopped (interrupted)" when the server's own stop cut the run short rather than a person. */
export function stoppedLabel(meta: RunMetadata | undefined): string {
  return meta?.error?.startsWith('interrupted') ? 'Stopped (interrupted)' : 'Stopped'
}

/** Why a run failed, as one line: "Failed at Fetch logs: TimeoutError: …". */
export function failureLine(meta: RunMetadata | undefined): string {
  const step = meta?.failed_step?.name
  const why = meta?.error
  if (step && why) return `Failed at ${step}: ${why}`
  if (step) return `Failed at ${step}`
  return why ? `Failed: ${why}` : 'Failed'
}

/** A run row's first line: what happened and how it started. */
export function runStatusLine(folder: RunFolderInfo): string {
  const meta = folder.metadata
  const how = howStarted(meta)
  const took = meta?.duration_ms ? formatDuration(meta.duration_ms) : ''
  switch (runState(meta)) {
    case 'running': {
      const step = Object.values(meta?.python_steps ?? {}).filter(item => item.status === 'running').sort((a, b) => b.started_at.localeCompare(a.started_at))[0]
      return ['Running', step ? `now: ${step.name}` : '', how].filter(Boolean).join(' · ')
    }
    case 'finished': return [took ? `Finished in ${took}` : 'Finished', how].filter(Boolean).join(' · ')
    case 'stopped': return [stoppedLabel(meta), took ? `after ${took}` : '', how].filter(Boolean).join(' · ')
    case 'failed': return failureLine(meta)
    default: return how
  }
}

/** "Today", "Yesterday", or "Mon 7 Dec": the day header a run sits under. */
export function runDayLabel(iso: string, now = new Date()): string {
  const at = new Date(iso)
  if (!iso || Number.isNaN(at.getTime())) return 'Earlier'
  if (at.toDateString() === now.toDateString()) return 'Today'
  if (at.toDateString() === new Date(now.getTime() - 86_400_000).toDateString()) return 'Yesterday'
  return at.toLocaleDateString([], { weekday: 'short', day: 'numeric', month: 'short' })
}
