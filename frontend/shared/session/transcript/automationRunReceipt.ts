import type { PollingEvent } from '../types'

export type AutomationRunStatus = 'started' | 'completed' | 'failed' | 'stopped'
export type AutomationTriggerKind = 'webhook' | 'schedule'

export interface AutomationRunReceipt {
  runId: string
  workflowId: string
  crewId?: string
  triggerId?: string
  triggerName: string
  triggerKind: AutomationTriggerKind
  status: AutomationRunStatus
  runFolder?: string
  workspacePath?: string
  startedAt?: string
  completedAt?: string
  durationMs?: number
  error?: string
}

const TERMINAL_STATUSES = new Set<AutomationRunStatus>(['completed', 'failed', 'stopped'])
const LIFECYCLE_STATUSES = new Set<AutomationRunStatus>(['started', 'completed', 'failed', 'stopped'])
const RUN_FILES_RE = /Run files:\s*`([^`]+?)\/runs\/([^`/\s]+)`/i

function stringField(value: unknown): string {
  return typeof value === 'string' ? value.trim() : ''
}

function numberField(value: unknown): number | undefined {
  return typeof value === 'number' && Number.isFinite(value) && value >= 0 ? value : undefined
}

function unwrapEventPayload(event: PollingEvent): Record<string, unknown> {
  const outer = event.data as unknown as Record<string, unknown> | undefined
  if (!outer || typeof outer !== 'object') return {}
  if (outer.data && typeof outer.data === 'object') return outer.data as Record<string, unknown>
  return outer
}

function rawAutomationMeta(event: PollingEvent): Record<string, unknown> | null {
  // Backend persists receipts as `streaming_chunk` (`source: "transcript"`),
  // which live SSE, restore, and `normalizeTranscriptChunkEvents` project to
  // `llm_generation_end` while preserving `metadata.automation` (#5555).
  if (event.type !== 'streaming_chunk' && event.type !== 'llm_generation_end') return null
  const fields = unwrapEventPayload(event)
  const metadata = fields.metadata && typeof fields.metadata === 'object'
    ? fields.metadata as Record<string, unknown>
    : undefined
  const automation = metadata?.automation
  if (!automation || typeof automation !== 'object') return null
  return automation as Record<string, unknown>
}

function parseLegacyContent(content: string, status: AutomationRunStatus): {
  triggerName: string
  workspacePath?: string
  runFolder?: string
  error?: string
} {
  const lines = content.split(/\r?\n/)
  const firstLine = (lines[0] || '').trim()
  let triggerName = ''
  const suffix = ` · ${status}`
  if (firstLine.endsWith(suffix)) {
    triggerName = firstLine.slice(0, -suffix.length).trim()
  } else {
    const dot = firstLine.lastIndexOf(' · ')
    if (dot > 0) triggerName = firstLine.slice(0, dot).trim()
  }

  let workspacePath: string | undefined
  let runFolder: string | undefined
  const runFilesMatch = RUN_FILES_RE.exec(content)
  if (runFilesMatch) {
    workspacePath = runFilesMatch[1].trim() || undefined
    runFolder = runFilesMatch[2].trim() || undefined
  }

  let error: string | undefined
  if (status === 'failed') {
    const body = lines.slice(1).join('\n').replace(RUN_FILES_RE, '').trim()
    if (body) error = body
  }

  return { triggerName, workspacePath, runFolder, error }
}

/**
 * Parses a webhook/schedule run lifecycle receipt (`started`, `completed`,
 * `failed`, `stopped`). Script progress updates (`status === 'update'`) return
 * null so they remain ordinary chat updates.
 */
export function parseAutomationRunReceipt(event: PollingEvent): AutomationRunReceipt | null {
  const meta = rawAutomationMeta(event)
  if (!meta) return null

  const rawStatus = stringField(meta.status).toLowerCase() as AutomationRunStatus
  if (!LIFECYCLE_STATUSES.has(rawStatus)) return null

  const runId = stringField(meta.run_id)
  if (!runId) return null

  const fields = unwrapEventPayload(event)
  const content = typeof fields.content === 'string' ? fields.content : ''
  const legacy = parseLegacyContent(content, rawStatus)

  const triggerName = stringField(meta.trigger_name) || legacy.triggerName || 'Workflow run'
  const triggerKind: AutomationTriggerKind =
    stringField(meta.trigger_kind).toLowerCase() === 'webhook' ? 'webhook' : 'schedule'
  const runFolder = stringField(meta.run_folder) || legacy.runFolder
  const workspacePath = stringField(meta.workspace_path) || legacy.workspacePath
  const error = stringField(meta.error) || legacy.error

  return {
    runId,
    workflowId: stringField(meta.workflow_id),
    crewId: stringField(meta.crew_id) || undefined,
    triggerId: stringField(meta.trigger_id) || undefined,
    triggerName,
    triggerKind,
    status: rawStatus,
    runFolder,
    workspacePath,
    startedAt: stringField(meta.started_at) || undefined,
    completedAt: stringField(meta.completed_at) || undefined,
    durationMs: numberField(meta.duration_ms),
    error,
  }
}

function mergeReceiptEvent(startEvent: PollingEvent, endEvent: PollingEvent): PollingEvent {
  const startMeta = rawAutomationMeta(startEvent) ?? {}
  const endMeta = rawAutomationMeta(endEvent) ?? {}

  let durationMs = numberField(endMeta.duration_ms)
  if (durationMs === undefined) {
    const startMs = Date.parse(stringField(startMeta.started_at) || startEvent.timestamp || '')
    const endMs = Date.parse(stringField(endMeta.completed_at) || endEvent.timestamp || '')
    if (Number.isFinite(startMs) && Number.isFinite(endMs) && endMs >= startMs) {
      durationMs = endMs - startMs
    }
  }

  const mergedMeta: Record<string, unknown> = {
    ...startMeta,
    ...endMeta,
    ...(durationMs !== undefined ? { duration_ms: durationMs } : {}),
  }

  const outer = endEvent.data as unknown as Record<string, unknown> | undefined
  const fields = unwrapEventPayload(endEvent)
  const existingMetadata = fields.metadata && typeof fields.metadata === 'object'
    ? fields.metadata as Record<string, unknown>
    : {}
  const nextFields = { ...fields, metadata: { ...existingMetadata, automation: mergedMeta } }
  const nextData = outer?.data && typeof outer.data === 'object'
    ? { ...outer, data: nextFields }
    : nextFields

  return {
    ...endEvent,
    id: startEvent.id || endEvent.id,
    data: nextData as PollingEvent['data'],
  }
}

/**
 * Pairs webhook/schedule start and finish receipts by `automation.run_id` so
 * one compact row updates in place (`Started` -> `Done` / `Failed` / `Stopped`)
 * instead of showing two separate messages in chat.
 */
export function collapseAutomationRunReceipts(events: PollingEvent[]): PollingEvent[] {
  const terminalByRunId = new Map<string, PollingEvent>()
  for (const event of events) {
    const receipt = parseAutomationRunReceipt(event)
    if (receipt && TERMINAL_STATUSES.has(receipt.status)) {
      terminalByRunId.set(receipt.runId, event)
    }
  }
  if (terminalByRunId.size === 0) return events

  const mergedRunIds = new Set<string>()
  const out: PollingEvent[] = []
  for (const event of events) {
    const receipt = parseAutomationRunReceipt(event)
    if (!receipt) {
      out.push(event)
      continue
    }
    if (receipt.status === 'started') {
      const terminal = terminalByRunId.get(receipt.runId)
      if (terminal) {
        mergedRunIds.add(receipt.runId)
        out.push(mergeReceiptEvent(event, terminal))
        continue
      }
    }
    if (TERMINAL_STATUSES.has(receipt.status) && mergedRunIds.has(receipt.runId)) {
      continue
    }
    out.push(event)
  }
  return out
}

export function formatAutomationDuration(durationMs?: number): string {
  if (durationMs === undefined || !Number.isFinite(durationMs) || durationMs < 0) return ''
  const totalSeconds = Math.round(durationMs / 1000)
  if (totalSeconds < 1) return '<1s'
  if (totalSeconds < 60) return `${totalSeconds}s`
  const minutes = Math.floor(totalSeconds / 60)
  const seconds = totalSeconds % 60
  if (minutes < 60) return seconds > 0 ? `${minutes}m ${seconds}s` : `${minutes}m`
  const hours = Math.floor(minutes / 60)
  const remMinutes = minutes % 60
  return remMinutes > 0 ? `${hours}h ${remMinutes}m` : `${hours}h`
}
