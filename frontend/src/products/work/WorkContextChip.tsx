import { useEffect, useRef, useState } from 'react'
import { Check, ExternalLink, GitBranch, GitMerge, GitPullRequest, Loader2, Tag, X } from 'lucide-react'
import type { WorkContext } from './teamApi'
import { formatRelativeIso } from '../../utils/relativeTime'

/** Short plain-text description of live work context for tooltips and Catch me up prompts. */
export function formatWorkContextSummary(wc?: WorkContext | null): string {
  if (!wc) return ''
  const parts: string[] = []
  if (wc.repo) parts.push(`Repo: ${wc.repo}`)
  if (wc.issue_ref) parts.push(`Issue: ${wc.issue_ref}${wc.issue_url ? ` (${wc.issue_url})` : ''}`)
  if (wc.branch) parts.push(`Branch: ${wc.branch}`)
  if (wc.pr_number) {
    const ci = wc.ci_state === 'pass' ? ', CI passing' : wc.ci_state === 'fail' ? ', CI failing' : wc.ci_state === 'pending' ? ', CI running' : ''
    const state = wc.pr_state ? ` (${wc.pr_state}${ci})` : ci ? ` (${ci.slice(2)})` : ''
    parts.push(`PR #${wc.pr_number}${wc.pr_title ? ` "${wc.pr_title}"` : ''}${state}${wc.pr_url ? ` ${wc.pr_url}` : ''}`)
  }
  return parts.join(' · ')
}

function chipTone(wc: WorkContext): string {
  if (wc.pr_number) {
    if (wc.pr_state === 'merged') {
      return 'border-purple-500/30 bg-purple-500/10 text-purple-700 dark:text-purple-300'
    }
    if (wc.pr_state === 'closed') {
      return 'border-border bg-muted/70 text-muted-foreground'
    }
    if (wc.ci_state === 'fail') {
      return 'border-destructive/35 bg-destructive/10 text-destructive'
    }
    if (wc.ci_state === 'pending') {
      return 'border-amber-500/35 bg-amber-500/10 text-amber-700 dark:text-amber-300'
    }
    if (wc.ci_state === 'pass') {
      return 'border-emerald-500/35 bg-emerald-500/10 text-emerald-700 dark:text-emerald-400'
    }
    return 'border-border bg-muted/60 text-foreground'
  }
  return 'border-border bg-muted/60 text-muted-foreground'
}

function ciGlyph(ci?: string) {
  if (ci === 'pass') return <Check aria-label="CI passing" className="h-2.5 w-2.5 shrink-0" />
  if (ci === 'fail') return <X aria-label="CI failing" className="h-2.5 w-2.5 shrink-0" />
  if (ci === 'pending') return <Loader2 aria-label="CI running" className="h-2.5 w-2.5 shrink-0 animate-spin" />
  return null
}

function primaryIcon(wc: WorkContext) {
  if (wc.pr_number) {
    if (wc.pr_state === 'merged') return <GitMerge aria-hidden="true" className="h-2.5 w-2.5 shrink-0" />
    return <GitPullRequest aria-hidden="true" className="h-2.5 w-2.5 shrink-0" />
  }
  if (wc.branch) return <GitBranch aria-hidden="true" className="h-2.5 w-2.5 shrink-0" />
  return <Tag aria-hidden="true" className="h-2.5 w-2.5 shrink-0" />
}

function chipLabel(wc: WorkContext): string {
  const parts: string[] = []
  if (wc.issue_ref) parts.push(wc.issue_ref)
  if (wc.pr_number) {
    parts.push(`PR #${wc.pr_number}`)
  } else if (wc.branch) {
    parts.push(wc.branch)
  }
  return parts.join(' · ')
}

/**
 * Compact live work-context chip (#5071): shows active issue, branch, PR & CI.
 * - interactive=false (default): non-interactive pill safe to place inside row buttons.
 * - interactive=true: clickable header pill with a compact detail popover linking to the tracker & PR.
 */
export function WorkContextChip({
  workContext,
  compact = false,
  interactive = false,
}: {
  workContext?: WorkContext | null
  compact?: boolean
  interactive?: boolean
}) {
  const [open, setOpen] = useState(false)
  const wrapRef = useRef<HTMLSpanElement>(null)

  useEffect(() => {
    if (!open) return
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') setOpen(false) }
    const onPointer = (e: MouseEvent) => {
      if (wrapRef.current && !wrapRef.current.contains(e.target as Node)) setOpen(false)
    }
    window.addEventListener('keydown', onKey)
    window.addEventListener('mousedown', onPointer)
    return () => {
      window.removeEventListener('keydown', onKey)
      window.removeEventListener('mousedown', onPointer)
    }
  }, [open])

  if (!workContext) return null
  const label = chipLabel(workContext)
  if (!label) return null

  const tooltip = formatWorkContextSummary(workContext)
  const baseClass = `inline-flex min-w-0 max-w-[200px] items-center gap-1 rounded-full border font-medium leading-none ${
    compact ? 'px-1.5 py-0.5 text-[10px]' : 'px-2 py-0.5 text-[11px]'
  } ${chipTone(workContext)}`

  const content = <>
    {primaryIcon(workContext)}
    <span className="min-w-0 truncate">{label}</span>
    {workContext.pr_number ? ciGlyph(workContext.ci_state) : null}
  </>

  if (!interactive) {
    return (
      <span title={tooltip} className={baseClass}>
        {content}
      </span>
    )
  }

  const updatedRel = formatRelativeIso(workContext.updated_at)
  const prStateLabel = workContext.pr_state === 'merged' ? 'Merged'
    : workContext.pr_state === 'draft' ? 'Draft'
    : workContext.pr_state === 'closed' ? 'Closed'
    : 'Open'
  const ciLabel = workContext.ci_state === 'pass' ? 'Checks passing'
    : workContext.ci_state === 'fail' ? 'Checks failing'
    : workContext.ci_state === 'pending' ? 'Checks running'
    : ''

  return (
    <span ref={wrapRef} className="relative inline-flex shrink-0">
      <button
        type="button"
        aria-expanded={open}
        aria-label={`Work context: ${label}`}
        title={tooltip}
        onClick={() => setOpen(v => !v)}
        className={`${baseClass} cursor-pointer transition-opacity hover:opacity-85 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring`}
      >
        {content}
      </button>
      {open && (
        <div
          role="dialog"
          aria-label="Current work context"
          className="absolute right-0 top-full z-40 mt-1.5 w-72 rounded-xl border border-border bg-popover p-3 text-xs text-popover-foreground shadow-lg"
        >
          <div className="mb-2 flex items-center justify-between gap-2">
            <span className="font-semibold text-foreground">Working on</span>
            {updatedRel && <span className="text-[10.5px] text-muted-foreground">{updatedRel}</span>}
          </div>
          <dl className="space-y-1.5">
            {workContext.repo && (
              <div className="flex items-baseline justify-between gap-2">
                <dt className="shrink-0 text-muted-foreground">Repo</dt>
                <dd className="min-w-0 truncate font-mono text-[11px]">{workContext.repo}</dd>
              </div>
            )}
            {workContext.branch && (
              <div className="flex items-baseline justify-between gap-2">
                <dt className="shrink-0 text-muted-foreground">Branch</dt>
                <dd className="min-w-0 truncate font-mono text-[11px]" title={workContext.branch}>{workContext.branch}</dd>
              </div>
            )}
            {workContext.issue_ref && (
              <div className="flex items-baseline justify-between gap-2">
                <dt className="shrink-0 text-muted-foreground">Issue</dt>
                <dd className="min-w-0 truncate">
                  {workContext.issue_url ? (
                    <a
                      href={workContext.issue_url}
                      target="_blank"
                      rel="noopener noreferrer"
                      className="inline-flex max-w-full items-center gap-1 font-medium text-primary hover:underline"
                    >
                      <span className="truncate">{workContext.issue_ref}</span>
                      <ExternalLink aria-hidden="true" className="h-3 w-3 shrink-0" />
                    </a>
                  ) : (
                    <span className="font-medium">{workContext.issue_ref}</span>
                  )}
                </dd>
              </div>
            )}
            {workContext.pr_number ? (
              <div className="space-y-1 border-t border-border/60 pt-1.5">
                <div className="flex items-baseline justify-between gap-2">
                  <dt className="shrink-0 text-muted-foreground">Pull request</dt>
                  <dd className="min-w-0 truncate">
                    {workContext.pr_url ? (
                      <a
                        href={workContext.pr_url}
                        target="_blank"
                        rel="noopener noreferrer"
                        className="inline-flex items-center gap-1 font-medium text-primary hover:underline"
                      >
                        <span>PR #{workContext.pr_number}</span>
                        <ExternalLink aria-hidden="true" className="h-3 w-3 shrink-0" />
                      </a>
                    ) : (
                      <span className="font-medium">PR #{workContext.pr_number}</span>
                    )}
                  </dd>
                </div>
                {workContext.pr_title && (
                  <p className="line-clamp-2 text-[11px] text-foreground">{workContext.pr_title}</p>
                )}
                <p className="text-[11px] text-muted-foreground">
                  {prStateLabel}{ciLabel ? ` · ${ciLabel}` : ''}
                </p>
              </div>
            ) : null}
          </dl>
        </div>
      )}
    </span>
  )
}
