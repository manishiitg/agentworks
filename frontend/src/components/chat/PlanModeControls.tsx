import { useEffect, useState } from 'react'
import { createPortal } from 'react-dom'
import { Check, ChevronDown, ChevronUp, ListChecks, Maximize2, Pencil, Send, X } from 'lucide-react'
import { MarkdownRenderer } from '../ui/MarkdownRenderer'
import { summarizePlan } from '../../utils/planSummary'

type PlanAnswer = { approve: () => void; reject: () => void; busy?: boolean }

const buttonClass = 'inline-flex items-center gap-1 rounded-md px-2.5 py-1 text-xs font-medium focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-50'

function focusChatComposer() {
  const textarea = document.querySelector<HTMLTextAreaElement>('[data-tour="chat-input-area"] textarea, textarea[data-testid="chat-input-textarea"]')
  textarea?.focus()
}

function PlanChangeComposer({ busy, onSend, onCancel }: {
  busy?: boolean
  onSend: (changes: string) => void
  onCancel: () => void
}) {
  const [draft, setDraft] = useState('')
  const submit = () => {
    const trimmed = draft.trim()
    if (!trimmed || busy) return
    setDraft('')
    onSend(trimmed)
  }
  return (
    <div data-testid="plan-changes-composer" className="border-t border-border/70 bg-background/80 px-3 py-2">
      <textarea
        autoFocus
        rows={2}
        disabled={busy}
        value={draft}
        onChange={event => setDraft(event.target.value)}
        onKeyDown={event => {
          if (event.key === 'Escape') {
            event.preventDefault()
            event.stopPropagation()
            onCancel()
            return
          }
          if (event.key === 'Enter' && !event.shiftKey) {
            event.preventDefault()
            submit()
          }
        }}
        data-testid="plan-changes-input"
        placeholder="Describe what you’d like to change in this plan…"
        className="w-full resize-none rounded-md border border-input bg-background px-2.5 py-1.5 text-xs text-foreground outline-none focus-visible:ring-2 focus-visible:ring-ring"
      />
      <div className="mt-1.5 flex items-center justify-between gap-2">
        <span className="text-[11px] text-muted-foreground">Enter to send · Shift+Enter for new line</span>
        <div className="flex items-center gap-1.5">
          <button
            type="button"
            disabled={busy}
            onClick={onCancel}
            data-testid="plan-changes-cancel"
            className={`${buttonClass} text-muted-foreground hover:bg-muted hover:text-foreground`}
          >
            Cancel
          </button>
          <button
            type="button"
            disabled={busy || !draft.trim()}
            onClick={submit}
            data-testid="plan-changes-submit"
            className={`${buttonClass} bg-primary text-primary-foreground hover:bg-primary/90`}
          >
            <Send className="h-3 w-3" aria-hidden="true" />
            Send changes
          </button>
        </div>
      </div>
    </div>
  )
}

/** Slim read-only strip above the composer while Plan mode is armed and before a plan is ready. */
export function PlanModeBanner({ onExit }: { onExit: () => void }) {
  return (
    <div
      data-testid="plan-mode-banner"
      className="mb-1.5 flex items-center gap-2 rounded-lg border border-sky-500/25 bg-sky-500/10 px-3 py-1.5 text-xs text-sky-900 dark:text-sky-200"
    >
      <ListChecks className="h-3.5 w-3.5 shrink-0 text-sky-600 dark:text-sky-400" aria-hidden="true" />
      <span className="font-semibold">Plan mode</span>
      <span className="min-w-0 flex-1 truncate text-sky-800/80 dark:text-sky-200/80">
        Read-only — the agent plans first and won’t edit files until you approve.
      </span>
      <button
        type="button"
        onClick={onExit}
        data-testid="plan-banner-exit"
        title="Exit plan mode (Shift+Tab)"
        className="shrink-0 rounded px-1.5 py-0.5 text-[11px] font-medium text-sky-800 hover:bg-sky-500/15 dark:text-sky-200"
      >
        Exit plan
      </button>
    </div>
  )
}

/** Unified docked action bar above the composer when a reply-based plan (Codex, Cursor, Antigravity) is ready. */
export function PlanReadyBar({ plan, onStart, onSendChanges, onMakeChanges, onExit, onReview }: {
  plan?: string
  onStart: () => void
  onSendChanges?: (changes: string) => void
  onMakeChanges?: () => void
  onExit: () => void
  onReview?: () => void
}) {
  const [inlineOpen, setInlineOpen] = useState(false)
  const [paneOpen, setPaneOpen] = useState(false)
  const [editingChanges, setEditingChanges] = useState(false)
  const hasPlan = Boolean(plan?.trim())
  const summary = hasPlan ? summarizePlan(plan!) : undefined
  const meta = summary?.steps ? `${summary.steps} step${summary.steps === 1 ? '' : 's'}` : ''

  const handleMakeChanges = () => {
    if (onSendChanges) {
      setEditingChanges(true)
    } else if (onMakeChanges) {
      onMakeChanges()
    } else {
      focusChatComposer()
    }
  }

  return (
    <div
      data-testid="plan-ready-bar"
      className="mb-1.5 overflow-hidden rounded-xl border border-sky-500/35 bg-card text-xs text-card-foreground shadow-sm"
    >
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1.5 bg-sky-500/10 px-3 py-2">
        <div className="flex min-w-0 flex-1 items-center gap-2">
          <ListChecks className="h-4 w-4 shrink-0 text-sky-600 dark:text-sky-400" aria-hidden="true" />
          <span className="shrink-0 rounded-full bg-sky-500/15 px-2 py-0.5 text-[11px] font-semibold text-sky-800 dark:text-sky-300">
            Plan ready
          </span>
          {summary ? (
            <>
              <span className="min-w-0 truncate text-[13px] font-semibold">{summary.title}</span>
              {meta && <span className="shrink-0 text-xs text-muted-foreground">{meta}</span>}
            </>
          ) : (
            <span className="min-w-0 truncate text-muted-foreground">Review the plan above, request changes, or start building.</span>
          )}
        </div>
        {summary && (
          <div className="flex shrink-0 items-center gap-1">
            <button
              type="button"
              onClick={() => setInlineOpen(open => !open)}
              aria-expanded={inlineOpen}
              data-testid="plan-ready-inline-toggle"
              className="inline-flex items-center gap-1 rounded px-1.5 py-1 text-xs font-medium text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
            >
              {inlineOpen ? <ChevronUp className="h-3.5 w-3.5" aria-hidden="true" /> : <ChevronDown className="h-3.5 w-3.5" aria-hidden="true" />}
              {inlineOpen ? 'Hide' : 'Show plan'}
            </button>
            <button
              type="button"
              onClick={() => setPaneOpen(true)}
              data-testid="plan-ready-view"
              title="Open plan in full side view"
              className="inline-flex items-center gap-1 rounded px-1.5 py-1 text-xs font-medium text-primary hover:bg-primary/10 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
            >
              <Maximize2 className="h-3 w-3" aria-hidden="true" />
              View plan
            </button>
          </div>
        )}
      </div>

      {summary && inlineOpen && (
        <div data-testid="plan-ready-inline-body" className="max-h-60 overflow-y-auto border-t border-border/70 px-3.5 py-2.5 text-sm">
          <MarkdownRenderer content={summary.body} className="text-[13px]" />
        </div>
      )}

      {editingChanges && onSendChanges && (
        <PlanChangeComposer
          onSend={(changes) => {
            setEditingChanges(false)
            onSendChanges(changes)
          }}
          onCancel={() => setEditingChanges(false)}
        />
      )}

      <div className="flex flex-wrap items-center gap-x-2 gap-y-1.5 border-t border-border/70 bg-muted/25 px-3 py-2">
        <button
          type="button"
          onClick={handleMakeChanges}
          data-testid="plan-ready-changes"
          className={`${buttonClass} border border-border bg-background hover:bg-muted ${editingChanges ? 'border-primary/50 text-primary' : ''}`}
        >
          <Pencil className="h-3 w-3" aria-hidden="true" />
          Make changes
        </button>
        {onReview && (
          <button
            type="button"
            onClick={onReview}
            className={`${buttonClass} border border-border bg-background hover:bg-muted`}
          >
            Review with…
          </button>
        )}
        <div className="ml-auto flex shrink-0 items-center gap-1.5">
          <button
            type="button"
            onClick={onExit}
            data-testid="plan-ready-exit"
            className={`${buttonClass} text-muted-foreground hover:bg-muted hover:text-foreground`}
          >
            Exit plan
          </button>
          <button
            type="button"
            onClick={onStart}
            data-testid="plan-start-button"
            className={`${buttonClass} bg-primary text-primary-foreground hover:bg-primary/90`}
          >
            <Check className="h-3.5 w-3.5" aria-hidden="true" />
            Approve &amp; start
          </button>
        </div>
      </div>

      {paneOpen && summary && (
        <PlanPane
          plan={summary.body}
          title={summary.title}
          meta={meta}
          typeChanges
          onStart={onStart}
          onExit={onExit}
          onReview={onReview}
          onSendChanges={onSendChanges}
          onMakeChanges={!onSendChanges ? handleMakeChanges : undefined}
          onClose={() => setPaneOpen(false)}
        />
      )}
    </div>
  )
}

/** Pending plans render readable inline right above the composer with clear Approve & start / Make changes / Reject controls; answered plans shrink to one slim line. */
export function PlanLine({ plan, agent, answer, outcome, typeChanges, start, onReview, onRequestChanges, onSendChanges }: {
  plan: string
  agent?: string
  answer?: PlanAnswer
  // Set once answered: the line shrinks to the outcome.
  outcome?: 'approved' | 'rejected' | 'changed' | 'closed'
  // The message box sends changes to this plan while it waits.
  typeChanges?: boolean
  // Codex and Cursor: their plan is a reply; one step starts the work.
  start?: () => void
  // Optional second-model review trigger before approving or rejecting the plan.
  onReview?: () => void
  // Optional callback when the person clicks Make changes without inline send.
  onRequestChanges?: () => void
  // Sends requested plan changes directly from the inline box or side drawer.
  onSendChanges?: (changes: string) => void
}) {
  const interactive = !outcome && Boolean(answer || start)
  const [inlineOpen, setInlineOpen] = useState(interactive)
  const [paneOpen, setPaneOpen] = useState(false)
  const [editingChanges, setEditingChanges] = useState(false)
  const summary = summarizePlan(plan)
  const meta = [summary.steps ? `${summary.steps} step${summary.steps === 1 ? '' : 's'}` : '', agent || ''].filter(Boolean).join(' · ')
  const handleMakeChanges = () => {
    if (onSendChanges) {
      setPaneOpen(false)
      setEditingChanges(true)
      return
    }
    setPaneOpen(false)
    if (onRequestChanges) onRequestChanges()
    else focusChatComposer()
  }
  const view = (
    <button
      type="button"
      onClick={() => setPaneOpen(true)}
      className="inline-flex items-center gap-1 rounded px-1.5 py-1 text-xs font-medium text-primary hover:bg-primary/10 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
    >
      View plan
    </button>
  )
  const pane = paneOpen && (
    <PlanPane
      plan={summary.body}
      title={summary.title}
      meta={meta}
      answer={outcome ? undefined : answer}
      typeChanges={typeChanges}
      onStart={outcome ? undefined : start}
      onReview={outcome ? undefined : onReview}
      onSendChanges={!outcome ? onSendChanges : undefined}
      onMakeChanges={!onSendChanges && typeChanges && !outcome ? handleMakeChanges : undefined}
      onClose={() => setPaneOpen(false)}
    />
  )
  if (outcome) {
    return <div className="flex w-full min-w-0 items-center gap-2 rounded-lg border border-border bg-card px-2.5 py-1 text-xs" data-testid="plan-line" data-outcome={outcome}>
      {outcome === 'approved' ? <Check className="h-3.5 w-3.5 shrink-0 text-green-600 dark:text-green-400" aria-hidden="true" /> : <X className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />}
      <span className={`shrink-0 font-semibold ${outcome === 'approved' ? 'text-green-700 dark:text-green-400' : 'text-muted-foreground'}`}>
        {outcome === 'approved' ? 'Plan approved' : outcome === 'rejected' ? 'Plan rejected' : outcome === 'changed' ? 'Changes asked' : 'Plan closed'}
      </span>
      <span className="min-w-0 truncate text-muted-foreground">{summary.title}{meta ? ` · ${meta}` : ''}</span>
      <span className="ml-auto shrink-0">{view}</span>
      {pane}
    </div>
  }
  if (!interactive) {
    return <div className="w-full min-w-0 rounded-lg border border-border bg-card px-2.5 py-1.5" data-testid="plan-line">
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
        <ListChecks className="h-3.5 w-3.5 shrink-0 text-primary" aria-hidden="true" />
        <span className="min-w-0 truncate text-[13px] font-semibold">{summary.title}</span>
        {meta && <span className="shrink-0 text-xs text-muted-foreground">{meta}</span>}
        <span className="ml-auto flex shrink-0 items-center gap-1.5">{view}</span>
      </div>
      {summary.peek && <p className="mt-0.5 truncate text-xs text-muted-foreground">{summary.peek}</p>}
      {pane}
    </div>
  }
  return <div className="w-full min-w-0 overflow-hidden rounded-xl border border-sky-500/35 bg-card shadow-sm" data-testid="plan-line">
    <div className="flex flex-wrap items-center gap-x-2 gap-y-1 bg-sky-500/10 px-3 py-2">
      <ListChecks className="h-4 w-4 shrink-0 text-sky-600 dark:text-sky-400" aria-hidden="true" />
      <span className="shrink-0 rounded-full bg-sky-500/15 px-2 py-0.5 text-[11px] font-semibold text-sky-800 dark:text-sky-300">Plan ready</span>
      <span className="min-w-0 truncate text-[13px] font-semibold">{summary.title}</span>
      {meta && <span className="shrink-0 text-xs text-muted-foreground">{meta}</span>}
      <span className="ml-auto flex shrink-0 items-center gap-1">
        <button
          type="button"
          onClick={() => setInlineOpen(open => !open)}
          aria-expanded={inlineOpen}
          data-testid="plan-inline-toggle"
          className="inline-flex items-center gap-1 rounded px-1.5 py-1 text-xs font-medium text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          {inlineOpen ? <ChevronUp className="h-3.5 w-3.5" aria-hidden="true" /> : <ChevronDown className="h-3.5 w-3.5" aria-hidden="true" />}
          {inlineOpen ? 'Hide' : 'Show plan'}
        </button>
        <button
          type="button"
          onClick={() => setPaneOpen(true)}
          title="Open plan in full side view"
          className="inline-flex items-center gap-1 rounded px-1.5 py-1 text-xs font-medium text-primary hover:bg-primary/10 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          <Maximize2 className="h-3 w-3" aria-hidden="true" />
          View plan
        </button>
      </span>
    </div>
    {inlineOpen ? (
      <div data-testid="plan-inline-body" className="max-h-60 overflow-y-auto border-t border-border/70 px-3.5 py-2.5 text-sm">
        <MarkdownRenderer content={summary.body} className="text-[13px]" />
      </div>
    ) : (
      summary.peek && <p className="border-t border-border/60 px-3 py-1.5 truncate text-xs text-muted-foreground">{summary.peek}</p>
    )}
    {editingChanges && onSendChanges && (
      <PlanChangeComposer
        busy={answer?.busy}
        onSend={(changes) => {
          setEditingChanges(false)
          onSendChanges(changes)
        }}
        onCancel={() => setEditingChanges(false)}
      />
    )}
    <div className="flex flex-wrap items-center justify-between gap-2 border-t border-border/70 bg-muted/25 px-3 py-2">
      <div className="flex min-w-0 items-center gap-2">
        {(typeChanges || start || onSendChanges) && (
          <button
            type="button"
            disabled={answer?.busy}
            onClick={handleMakeChanges}
            data-testid="plan-make-changes"
            className={`${buttonClass} border border-border bg-background hover:bg-muted ${editingChanges ? 'border-primary/50 text-primary' : ''}`}
          >
            <Pencil className="h-3 w-3" aria-hidden="true" />
            Make changes
          </button>
        )}
        {!editingChanges && (
          <span className="truncate text-[11px] text-muted-foreground">
            {typeChanges || start || onSendChanges ? 'Or type changes in the message box below.' : 'Reject, then say what to change.'}
          </span>
        )}
      </div>
      <div className="ml-auto flex shrink-0 items-center gap-1.5">
        {onReview && <button type="button" onClick={onReview} className={`${buttonClass} border border-border bg-background hover:bg-muted`}>Review with…</button>}
        {start && <button type="button" onClick={start} className={`${buttonClass} bg-primary text-primary-foreground hover:bg-primary/90`}><Check className="h-3.5 w-3.5" aria-hidden="true" />Approve &amp; start</button>}
        {answer && <>
          <button type="button" disabled={answer.busy} onClick={answer.reject} className={`${buttonClass} border border-border bg-background hover:bg-muted`}>Reject</button>
          <button type="button" disabled={answer.busy} onClick={answer.approve} className={`${buttonClass} bg-primary text-primary-foreground hover:bg-primary/90`}><Check className="h-3.5 w-3.5" aria-hidden="true" />Approve &amp; start</button>
        </>}
      </div>
    </div>
    {pane}
  </div>
}

/** The full plan beside the chat, so the conversation stays where it is. Narrow windows get it over the chat. */
export function PlanPane({ plan, title, meta, answer, typeChanges, onStart, onExit, onReview, onSendChanges, onMakeChanges, onClose }: {
  plan: string
  title: string
  meta?: string
  answer?: PlanAnswer
  typeChanges?: boolean
  onStart?: () => void
  onExit?: () => void
  onReview?: () => void
  onSendChanges?: (changes: string) => void
  onMakeChanges?: () => void
  onClose: () => void
}) {
  const [editingChanges, setEditingChanges] = useState(false)
  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (event.key !== 'Escape') return
      if (editingChanges) setEditingChanges(false)
      else onClose()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [editingChanges, onClose])
  const done = (action: () => void) => () => { action(); onClose() }
  const hasFooter = Boolean(answer || onStart || onExit || onReview || onSendChanges || onMakeChanges)
  return createPortal(<>
    <div
      data-testid="plan-pane-backdrop"
      aria-hidden="true"
      onClick={onClose}
      className="fixed inset-0 z-[89] bg-background/40 backdrop-blur-[1px]"
    />
    <aside role="dialog" aria-label={`Plan: ${title}`} data-testid="plan-pane"
      className="fixed inset-y-0 right-0 z-[90] flex w-[min(480px,100vw)] flex-col border-l border-border bg-background text-foreground shadow-2xl">
      <header className="flex items-center gap-2 border-b border-border px-3.5 py-2.5">
        <ListChecks className="h-4 w-4 text-sky-600 dark:text-sky-400" aria-hidden="true" />
        <b className="text-sm">Plan</b>
        {meta && <span className="text-xs text-muted-foreground">{meta}</span>}
        <button type="button" onClick={onClose} aria-label="Close the plan" className="ml-auto rounded p-1 text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"><X className="h-4 w-4" aria-hidden="true" /></button>
      </header>
      <div className="min-h-0 flex-1 overflow-y-auto px-4 py-3">
        <MarkdownRenderer content={plan} className="text-sm" />
      </div>
      {editingChanges && onSendChanges && (
        <PlanChangeComposer
          busy={answer?.busy}
          onSend={(changes) => {
            setEditingChanges(false)
            onSendChanges(changes)
            onClose()
          }}
          onCancel={() => setEditingChanges(false)}
        />
      )}
      {hasFooter && <footer className="flex flex-wrap items-center justify-end gap-2 border-t border-border px-3.5 py-2.5">
        {onSendChanges ? (
          <button
            type="button"
            disabled={answer?.busy}
            onClick={() => setEditingChanges(true)}
            className={`${buttonClass} mr-auto border border-border bg-background hover:bg-muted ${editingChanges ? 'border-primary/50 text-primary' : ''}`}
          >
            <Pencil className="h-3 w-3" aria-hidden="true" />
            Make changes
          </button>
        ) : onMakeChanges ? (
          <button type="button" disabled={answer?.busy} onClick={onMakeChanges} className={`${buttonClass} mr-auto border border-border bg-background hover:bg-muted`}>
            <Pencil className="h-3 w-3" aria-hidden="true" />
            Make changes
          </button>
        ) : (
          <span className="mr-auto text-[11px] text-muted-foreground">{typeChanges ? 'Or type changes in the message box' : 'Reject, then say what to change'}</span>
        )}
        {onReview && <button type="button" onClick={done(onReview)} className={`${buttonClass} border border-border bg-background hover:bg-muted`}>Review with…</button>}
        {onExit && !answer && <button type="button" onClick={done(onExit)} className={`${buttonClass} text-muted-foreground hover:bg-muted hover:text-foreground`}>Exit plan</button>}
        {onStart && !answer && <button type="button" onClick={done(onStart)} className={`${buttonClass} bg-primary text-primary-foreground hover:bg-primary/90`}><Check className="h-3.5 w-3.5" aria-hidden="true" />Approve &amp; start</button>}
        {answer && <>
          <button type="button" disabled={answer.busy} onClick={done(answer.reject)} className={`${buttonClass} border border-border bg-background hover:bg-muted`}>Reject</button>
          <button type="button" disabled={answer.busy} onClick={done(answer.approve)} className={`${buttonClass} bg-primary text-primary-foreground hover:bg-primary/90`}><Check className="h-3.5 w-3.5" aria-hidden="true" />Approve &amp; start</button>
        </>}
      </footer>}
    </aside>
  </>, document.body)
}
