import { useEffect, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { X } from 'lucide-react'
import { type CrewAgentRow } from '../chat/AgentCard'

type MoveControls = {
  targetName: string
  makeWorker: boolean
  onMakeWorkerChange: (checked: boolean) => void
  busy: boolean
  error?: string
  onCancel: () => void
  onConfirm: () => void
}

function MoveDialog({ subject, targetName, makeWorker, onMakeWorkerChange, busy, error, onCancel, onConfirm,
  preview, workerHelp, children, confirmLabel, empty }: MoveControls & {
  subject: string
  preview?: ReactNode
  workerHelp: ReactNode
  children: ReactNode
  confirmLabel: string
  empty?: boolean
}) {
  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape' && !busy) { event.preventDefault(); onCancel() }
    }
    document.addEventListener('keydown', onKeyDown)
    return () => document.removeEventListener('keydown', onKeyDown)
  }, [busy, onCancel])
  return createPortal(
    <div className="fixed inset-0 z-[100] flex items-center justify-center bg-background/70 p-4 backdrop-blur-[1px]" onMouseDown={event => { if (event.target === event.currentTarget && !busy) onCancel() }}>
      <div role="dialog" aria-modal="true" aria-label={`Move ${subject} under ${targetName}`} data-theme-surface="dialog"
        className="w-full max-w-md max-h-[calc(100vh-2rem)] overflow-y-auto rounded-xl border border-border bg-surface-panel p-4 text-xs text-foreground shadow-xl">
        <div className="flex items-start justify-between gap-2">
          <h3 className="text-sm font-semibold text-foreground">Move {subject} under {targetName}?</h3>
          <button type="button" aria-label="Close" disabled={busy} onClick={onCancel} className="grid h-6 w-6 shrink-0 place-items-center rounded text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"><X aria-hidden="true" className="h-3.5 w-3.5" /></button>
        </div>

        <div className="mt-3 space-y-2.5">
          {preview}
          <label className="flex cursor-pointer items-start gap-2.5 rounded-lg border border-border bg-background/60 p-2.5">
            <input type="checkbox" checked={makeWorker} disabled={busy} onChange={event => onMakeWorkerChange(event.target.checked)} className="mt-0.5 h-3.5 w-3.5 shrink-0 accent-primary" />
            <span className="min-w-0 space-y-0.5">
              <span className="block font-medium text-foreground">Make worker</span>
              <span className="block text-[11px] leading-snug text-muted-foreground">
                {workerHelp}
              </span>
            </span>
          </label>
          {children}
          {error && <p role="alert" className="text-[11px] text-destructive">{error}</p>}
        </div>

        <div className="mt-4 flex items-center justify-end gap-2">
          <button type="button" disabled={busy} onClick={onCancel} className="rounded-md border border-border px-3 py-1.5 text-xs font-medium text-foreground hover:bg-muted disabled:opacity-50">Cancel</button>
          <button type="button" disabled={busy || empty} onClick={onConfirm} className="rounded-md bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50">
            {busy ? 'Moving…' : confirmLabel}
          </button>
        </div>
      </div>
    </div>,
    document.body,
  )
}

export function MoveAgentUnderDialog({ agentName, alreadyWorker, ...controls }: MoveControls & {
  agentName: string
  alreadyWorker: boolean
}) {
  const { targetName, makeWorker } = controls
  return <MoveDialog {...controls} subject={agentName} confirmLabel={`Move under ${targetName}`}
    workerHelp={<>{targetName} answers its questions on turns {targetName} starts and can change its CLI, model, and effort.</>}>
      {alreadyWorker && <p className="text-[11px] text-warning">{agentName} is already a worker — it will report to {targetName} instead.</p>}

      <div className="space-y-1 rounded-lg border border-border bg-muted/35 p-2.5 text-[11px] text-muted-foreground">
        <p>{targetName} will be able to delete {agentName} while it is nested under it.</p>
        {!makeWorker && !alreadyWorker && <p>Unchecked: {agentName} stays independent for sidebar organization only.</p>}
      </div>
  </MoveDialog>
}

export function MoveGroupUnderDialog({ group, willMove, willSkip, ...controls }: MoveControls & {
  group: string
  willMove: CrewAgentRow[]
  willSkip: { name: string; reason: string }[]
}) {
  const { targetName, makeWorker } = controls
  const hasWorkers = willMove.some(agent => agent.worker)
  return <MoveDialog {...controls} subject={group} empty={willMove.length === 0}
    confirmLabel={`Move ${willMove.length} chat${willMove.length === 1 ? '' : 's'}`}
    workerHelp={<>{targetName} answers their questions on turns {targetName} starts and can change their CLI, model, and effort.</>}
    preview={
      <div>
        <p className="mb-1 text-[11px] font-medium text-muted-foreground">Will move under {targetName} ({willMove.length})</p>
        <ul className="max-h-36 space-y-1 overflow-y-auto rounded-lg border border-border bg-background/60 p-2">
          {willMove.map(agent => <li key={agent.tabId} className="flex items-center justify-between gap-2">
            <span className="min-w-0 truncate font-medium text-foreground">{agent.name}</span>
            {agent.worker && <span className="shrink-0 rounded-full bg-warning/15 px-1.5 py-0.5 text-[10px] font-medium text-warning">Worker</span>}
          </li>)}
        </ul>
        {hasWorkers && <p className="mt-1 text-[11px] text-warning">Existing workers will report to {targetName} instead.</p>}
      </div>
    }>
      {willSkip.length > 0 && <div>
        <p className="mb-1 text-[11px] font-medium text-muted-foreground">Will stay in {group} ({willSkip.length})</p>
        <ul className="max-h-28 space-y-1 overflow-y-auto rounded-lg border border-border bg-muted/40 p-2">
          {willSkip.map((item, idx) => <li key={`${item.name}:${idx}`} className="flex items-center justify-between gap-2 text-[11px]">
            <span className="min-w-0 truncate text-foreground">{item.name}</span>
            <span className="shrink-0 text-muted-foreground">{item.reason}</span>
          </li>)}
        </ul>
      </div>}

      <div className="space-y-1 rounded-lg border border-border bg-muted/35 p-2.5 text-[11px] text-muted-foreground">
        <p>{targetName} will be able to delete chats nested under it. {makeWorker ? `Moved chats will become workers under ${targetName}.` : 'Unchecked: existing worker settings won’t change.'}</p>
        <p>{willSkip.length > 0 ? `Skipped chats stay together in ${group}.` : `${group} will be removed once its chats move.`}</p>
      </div>
  </MoveDialog>
}
