import { useEffect, useState } from 'react'
import { createPortal } from 'react-dom'
import { Cloud, Laptop, Link2, Loader2, Terminal, Unlink } from 'lucide-react'
import { Button } from '../ui/Button'
import type {
  SectionLinkBatchResult,
  SectionLinkCandidate,
  SectionLinkOperation,
  SectionProjectRef,
} from './sectionProjectLinking'

export type SectionLinkPromptState =
  | {
      kind: 'link'
      sectionName: string
      subject: SectionProjectRef
      candidates: SectionLinkCandidate[]
    }
  | {
      kind: 'unlink'
      sectionName: string
      subject: SectionProjectRef
      candidates: SectionLinkCandidate[]
    }
  | {
      kind: 'delete'
      sectionId: string
      sectionName: string
      projects: SectionProjectRef[]
    }

interface SectionLinkPromptDialogProps {
  prompt: SectionLinkPromptState
  onClose: () => void
  onConfirmLink: (operations: SectionLinkOperation[]) => Promise<SectionLinkBatchResult>
  onConfirmUnlink: (operations: SectionLinkOperation[]) => Promise<SectionLinkBatchResult>
  onConfirmDelete: (unlinkAll: boolean) => Promise<void>
}

function PlacePill({ project }: { project: SectionProjectRef }) {
  if (project.offline) {
    return (
      <span className="inline-flex max-w-32 shrink-0 items-center gap-1 rounded bg-[hsl(var(--warning)/0.14)] px-1.5 py-0.5 text-[10px] font-medium text-[hsl(var(--warning))]">
        <Terminal className="h-2.5 w-2.5 shrink-0" aria-hidden="true" />
        <span className="truncate">{project.connectionName} · Offline</span>
      </span>
    )
  }
  if (project.connectionKind === 'ssh') {
    return (
      <span className="inline-flex max-w-32 shrink-0 items-center gap-1 rounded bg-muted px-1.5 py-0.5 text-[10px] font-medium text-muted-foreground">
        <Terminal className="h-2.5 w-2.5 shrink-0" aria-hidden="true" />
        <span className="truncate">{project.connectionName}</span>
      </span>
    )
  }
  if (project.connectionId !== 'local') {
    return (
      <span className="inline-flex max-w-32 shrink-0 items-center gap-1 rounded bg-primary/10 px-1.5 py-0.5 text-[10px] font-medium text-primary">
        <Cloud className="h-2.5 w-2.5 shrink-0" aria-hidden="true" />
        <span className="truncate">{project.connectionName}</span>
      </span>
    )
  }
  return (
    <span className="inline-flex max-w-28 shrink-0 items-center gap-1 rounded bg-muted px-1.5 py-0.5 text-[10px] font-medium text-muted-foreground">
      <Laptop className="h-2.5 w-2.5 shrink-0" aria-hidden="true" />
      <span className="truncate">{project.connectionName}</span>
    </span>
  )
}

export function SectionLinkPromptDialog({
  prompt,
  onClose,
  onConfirmLink,
  onConfirmUnlink,
  onConfirmDelete,
}: SectionLinkPromptDialogProps) {
  const [selectedIds, setSelectedIds] = useState<Set<string>>(() => {
    if (prompt.kind === 'delete') return new Set()
    return new Set(prompt.candidates.filter(c => Boolean(c.operation)).map(c => `${c.project.connectionId}:${c.project.id}`))
  })
  const [busy, setBusy] = useState(false)
  const [failedOps, setFailedOps] = useState<Array<{ operation: SectionLinkOperation; message: string }>>([])
  const [succeededCount, setSucceededCount] = useState(0)

  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape' && !busy) {
        event.preventDefault()
        onClose()
      }
    }
    document.addEventListener('keydown', onKeyDown)
    return () => document.removeEventListener('keydown', onKeyDown)
  }, [busy, onClose])

  const candidateKey = (c: SectionLinkCandidate) => `${c.project.connectionId}:${c.project.id}`
  const selectable = prompt.kind === 'delete' ? [] : prompt.candidates.filter(c => Boolean(c.operation))
  const chosenOps = prompt.kind === 'delete'
    ? []
    : selectable.filter(c => selectedIds.has(candidateKey(c))).map(c => c.operation!)

  const runOperations = async (ops: SectionLinkOperation[]) => {
    if (prompt.kind === 'delete' || ops.length === 0 || busy) return
    setBusy(true)
    try {
      const result = prompt.kind === 'link'
        ? await onConfirmLink(ops)
        : await onConfirmUnlink(ops)
      setSucceededCount(prev => prev + result.succeeded.length)
      if (result.failed.length > 0) {
        setFailedOps(result.failed)
      } else {
        onClose()
      }
    } finally {
      setBusy(false)
    }
  }

  const runDelete = async (unlinkAll: boolean) => {
    if (prompt.kind !== 'delete' || busy) return
    setBusy(true)
    try {
      await onConfirmDelete(unlinkAll)
      onClose()
    } finally {
      setBusy(false)
    }
  }

  const title = prompt.kind === 'link'
    ? `Link ${prompt.subject.name} with projects in “${prompt.sectionName}”?`
    : prompt.kind === 'unlink'
      ? `Unlink ${prompt.subject.name} from projects in “${prompt.sectionName}”?`
      : `Delete section “${prompt.sectionName}”?`

  const subtitle = prompt.kind === 'link'
    ? 'Agents in linked projects can discover and message each other without typing #. Files and databases stay separate.'
    : prompt.kind === 'unlink'
      ? `${prompt.subject.name} is linked with ${prompt.candidates.length} ${prompt.candidates.length === 1 ? 'project' : 'projects'} in this section. Unlinking stops automatic reach between them.`
      : `Projects stay in More projects. You can keep existing links between the ${prompt.projects.length} projects in this section or unlink them.`

  return createPortal(
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-background/70 p-4 backdrop-blur-[2px]"
      role="dialog"
      aria-modal="true"
      aria-label={title}
      onClick={event => {
        if (event.target === event.currentTarget && !busy) onClose()
      }}
    >
      <div className="w-full max-w-md rounded-xl border border-border bg-card p-4 text-card-foreground shadow-xl">
        <div className="flex items-start gap-2.5">
          <div
            className={`grid h-8 w-8 shrink-0 place-items-center rounded-lg ${
              prompt.kind === 'link'
                ? 'bg-primary/10 text-primary'
                : 'bg-[hsl(var(--warning)/0.14)] text-[hsl(var(--warning))]'
            }`}
          >
            {prompt.kind === 'link'
              ? <Link2 className="h-4 w-4" aria-hidden="true" />
              : <Unlink className="h-4 w-4" aria-hidden="true" />}
          </div>
          <div className="min-w-0 flex-1">
            <h2 className="break-words text-sm font-semibold leading-snug text-foreground">{title}</h2>
            <p className="mt-1 text-xs text-muted-foreground">{subtitle}</p>
          </div>
        </div>

        {prompt.kind !== 'delete' && (
          <>
            <div className="mt-3 mb-1.5 flex items-center justify-between text-[11px] text-muted-foreground">
              <span>{chosenOps.length} of {selectable.length} selected</span>
              {selectable.length > 2 && (
                <div className="flex items-center gap-1">
                  <button
                    type="button"
                    disabled={busy}
                    onClick={() => setSelectedIds(new Set(selectable.map(candidateKey)))}
                    className="rounded px-1.5 py-0.5 hover:bg-muted hover:text-foreground disabled:opacity-50"
                  >
                    Select all
                  </button>
                  <button
                    type="button"
                    disabled={busy}
                    onClick={() => setSelectedIds(new Set())}
                    className="rounded px-1.5 py-0.5 hover:bg-muted hover:text-foreground disabled:opacity-50"
                  >
                    Clear
                  </button>
                </div>
              )}
            </div>

            <div className="max-h-56 overflow-y-auto rounded-lg border border-border bg-background p-1">
              {prompt.candidates.map(candidate => {
                const key = candidateKey(candidate)
                const disabled = !candidate.operation
                const checked = !disabled && selectedIds.has(key)
                return (
                  <label
                    key={key}
                    className={`flex items-start gap-2 rounded-md px-2 py-1.5 text-xs ${
                      disabled ? 'cursor-not-allowed opacity-65' : 'cursor-pointer hover:bg-muted/70'
                    }`}
                  >
                    <input
                      type="checkbox"
                      checked={checked}
                      disabled={disabled || busy}
                      onChange={() => {
                        setSelectedIds(prev => {
                          const next = new Set(prev)
                          if (next.has(key)) next.delete(key)
                          else next.add(key)
                          return next
                        })
                      }}
                      className="mt-0.5 h-3.5 w-3.5 shrink-0 rounded border-border accent-primary"
                    />
                    <div className="min-w-0 flex-1">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <span className="truncate font-medium text-foreground">{candidate.project.name}</span>
                        <PlacePill project={candidate.project} />
                      </div>
                      {candidate.disabledReason && (
                        <p className="mt-0.5 text-[11px] text-muted-foreground">{candidate.disabledReason}</p>
                      )}
                    </div>
                  </label>
                )
              })}
            </div>
          </>
        )}

        {failedOps.length > 0 ? (
          <div className="mt-3 rounded-lg border border-[hsl(var(--warning)/0.35)] bg-[hsl(var(--warning)/0.12)] p-2.5 text-xs">
            <p className="text-foreground">
              {succeededCount > 0 ? `${succeededCount} updated. ` : ''}
              {failedOps.map(f => f.message).join(' ')}
            </p>
            <div className="mt-2 flex items-center justify-end gap-1.5">
              <Button type="button" variant="outline" size="sm" onClick={onClose} disabled={busy}>
                Done
              </Button>
              <Button
                type="button"
                size="sm"
                disabled={busy}
                onClick={() => void runOperations(failedOps.map(f => f.operation))}
              >
                {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : 'Retry'}
              </Button>
            </div>
          </div>
        ) : (
          <div className="mt-4 flex flex-wrap items-center justify-end gap-2">
            {prompt.kind === 'link' && (
              <>
                <Button type="button" variant="outline" size="sm" onClick={onClose} disabled={busy}>
                  Just move
                </Button>
                <Button
                  type="button"
                  size="sm"
                  disabled={busy || chosenOps.length === 0}
                  onClick={() => void runOperations(chosenOps)}
                >
                  {busy
                    ? <><Loader2 className="mr-1.5 h-3.5 w-3.5 animate-spin" />Linking…</>
                    : `Link ${chosenOps.length} ${chosenOps.length === 1 ? 'project' : 'projects'}`}
                </Button>
              </>
            )}
            {prompt.kind === 'unlink' && (
              <>
                <Button type="button" variant="outline" size="sm" onClick={onClose} disabled={busy}>
                  Keep linked
                </Button>
                <Button
                  type="button"
                  variant="destructive"
                  size="sm"
                  disabled={busy || chosenOps.length === 0}
                  onClick={() => void runOperations(chosenOps)}
                >
                  {busy
                    ? <><Loader2 className="mr-1.5 h-3.5 w-3.5 animate-spin" />Unlinking…</>
                    : `Unlink ${chosenOps.length} ${chosenOps.length === 1 ? 'project' : 'projects'}`}
                </Button>
              </>
            )}
            {prompt.kind === 'delete' && (
              <>
                <Button type="button" variant="outline" size="sm" onClick={onClose} disabled={busy}>
                  Cancel
                </Button>
                <Button type="button" variant="outline" size="sm" onClick={() => void runDelete(false)} disabled={busy}>
                  Delete &amp; keep links
                </Button>
                <Button type="button" variant="destructive" size="sm" onClick={() => void runDelete(true)} disabled={busy}>
                  {busy
                    ? <><Loader2 className="mr-1.5 h-3.5 w-3.5 animate-spin" />Unlinking…</>
                    : 'Delete & unlink all'}
                </Button>
              </>
            )}
          </div>
        )}
      </div>
    </div>,
    document.body,
  )
}
