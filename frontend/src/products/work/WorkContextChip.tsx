import { ExternalLink, Tag } from 'lucide-react'
import type { WorkContext } from './teamApi'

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

/**
 * The issue an agent is working on, only when it is in the tracker the Team agreed on (owner, 11 Dec: pull requests and
 * branches are not worth showing). The server decides (team_issue).
 * - interactive=false (default): a plain pill, safe inside row buttons.
 * - interactive=true: links to the issue.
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
  if (!workContext?.team_issue || !workContext.issue_ref) return null
  const className = `inline-flex min-w-0 max-w-[200px] items-center gap-1 rounded-full border border-border bg-muted/60 font-medium leading-none text-muted-foreground ${
    compact ? 'px-1.5 py-0.5 text-[10px]' : 'px-2 py-0.5 text-[11px]'
  }`
  const content = <>
    <Tag aria-hidden="true" className="h-2.5 w-2.5 shrink-0" />
    <span className="min-w-0 truncate">{workContext.issue_ref}</span>
  </>
  if (!interactive || !workContext.issue_url) return <span title="Working on" className={className}>{content}</span>
  return (
    <a href={workContext.issue_url} target="_blank" rel="noopener noreferrer" title="Open the issue" className={`${className} hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring`}>
      {content}
      <ExternalLink aria-hidden="true" className="h-2.5 w-2.5 shrink-0" />
    </a>
  )
}
