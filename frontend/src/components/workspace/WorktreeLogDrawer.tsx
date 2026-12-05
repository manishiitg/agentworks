import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Check, Copy, Send, X } from 'lucide-react'
import { workspaceGitApi, type WorktreeJob } from '../../services/workspaceGit'
import { useChatStore } from '../../stores/useChatStore'

// Strips ANSI escape sequences so server logs read cleanly in the drawer.
// eslint-disable-next-line no-control-regex
const ANSI_RE = /\x1B(?:[@-Z\\-_]|\[[0-?]*[ -/]*[@-~])/g

export function stripAnsi(text: string): string {
  return text.replace(ANSI_RE, '')
}

function classifyLogLine(line: string): 'cmd' | 'err' | 'warn' | 'ok' | 'plain' {
  const trimmed = line.trim()
  if (!trimmed) return 'plain'
  if (trimmed.startsWith('$ ')) return 'cmd'
  if (/^\[exit [1-9]/.test(trimmed) || /\b(error|failed|syntaxerror|typeerror|referenceerror|panic|exception)\b/i.test(trimmed)) return 'err'
  if (/\b(warn|warning)\b/i.test(trimmed)) return 'warn'
  if (trimmed.startsWith('✓') || /\b(ready in|listening on|local:\s+http|passed|exit 0)\b/i.test(trimmed)) return 'ok'
  return 'plain'
}

export function formatActionLogMessage(params: {
  repoLabel: string
  job: WorktreeJob
  output: string
  previewUrl?: string
}): string {
  const tail = stripAnsi(params.output).trim().split('\n').slice(-35).join('\n')
  const where = params.previewUrl ? ` (${params.previewUrl})` : ''
  const intro = params.job.state === 'failed'
    ? `The "${params.job.name}" action in ${params.repoLabel}${where} failed${params.job.exit_code ? ` (exit ${params.job.exit_code})` : ''}. Please fix this error:`
    : `Recent log output from "${params.job.name}" in ${params.repoLabel}${where}:`
  return tail ? `${intro}\n\n\`\`\`\n${tail}\n\`\`\`` : intro
}

/** Deduplicates job history into the latest run per action name, running jobs first. */
export function latestJobsByName(jobs: WorktreeJob[]): WorktreeJob[] {
  const map = new Map<string, WorktreeJob>()
  for (const job of jobs) {
    const prev = map.get(job.name)
    if (!prev) {
      map.set(job.name, job)
      continue
    }
    const prevTime = prev.started ? Date.parse(prev.started) : 0
    const nextTime = job.started ? Date.parse(job.started) : 0
    if (job.state === 'running' && prev.state !== 'running') {
      map.set(job.name, job)
    } else if (nextTime >= prevTime) {
      map.set(job.name, job)
    }
  }
  return [...map.values()].sort((a, b) => {
    const aRun = a.state === 'running' ? 0 : 1
    const bRun = b.state === 'running' ? 0 : 1
    if (aRun !== bRun) return aRun - bRun
    return a.name.localeCompare(b.name)
  })
}

export function jobStatusDotClass(job: Pick<WorktreeJob, 'state' | 'port' | 'ready'>): string {
  if (job.state === 'failed') return 'bg-destructive'
  if (job.state === 'running') {
    if (job.port && job.ready === false) return 'animate-pulse bg-amber-500'
    return 'bg-emerald-500'
  }
  return 'bg-muted-foreground/50'
}

export function WorktreeLogDrawer({
  workspacePath,
  repo,
  repoLabel,
  jobs,
  selectedJobName,
  onSelectJobName,
  tabId,
  previewUrl,
  compact = false,
  onClose,
}: {
  workspacePath: string
  repo: string
  repoLabel: string
  jobs: WorktreeJob[]
  selectedJobName?: string
  onSelectJobName?: (name: string) => void
  tabId?: string
  previewUrl?: string
  compact?: boolean
  onClose?: () => void
}) {
  const tabJobs = useMemo(() => latestJobsByName(jobs), [jobs])
  const [internalName, setInternalName] = useState('')
  const activeName = selectedJobName && tabJobs.some(j => j.name === selectedJobName)
    ? selectedJobName
    : internalName && tabJobs.some(j => j.name === internalName)
      ? internalName
      : tabJobs[0]?.name ?? ''
  const activeJob = tabJobs.find(j => j.name === activeName) ?? tabJobs[0] ?? null
  const [output, setOutput] = useState('')
  const [loading, setLoading] = useState(false)
  const [copied, setCopied] = useState(false)
  const [sending, setSending] = useState(false)
  const [sendError, setSendError] = useState('')
  const scrollRef = useRef<HTMLDivElement>(null)
  const stickBottomRef = useRef(true)

  const chooseJob = (name: string) => {
    setInternalName(name)
    onSelectJobName?.(name)
  }

  const logSeqRef = useRef(0)
  const logInFlightRef = useRef(false)
  const fetchLogs = useCallback(async (force = false) => {
    if (!activeJob) {
      setOutput('')
      return
    }
    if (!force && logInFlightRef.current) return
    const seq = ++logSeqRef.current
    logInFlightRef.current = true
    try {
      const res = await workspaceGitApi.worktreeLogs(workspacePath, repo, { jobId: activeJob.id, name: activeJob.name, lines: 200 })
      if (logSeqRef.current !== seq) return
      setOutput(res.output || '')
    } catch {
      // Keep prior output if a transient poll fails.
    } finally {
      if (logSeqRef.current === seq) {
        logInFlightRef.current = false
        setLoading(false)
      }
    }
  }, [workspacePath, repo, activeJob?.id, activeJob?.name])

  useEffect(() => {
    setOutput('')
    if (!activeJob) return
    setLoading(true)
    void fetchLogs(true)
    return () => { logSeqRef.current += 1; logInFlightRef.current = false }
  }, [fetchLogs, activeJob?.id, activeJob?.state])

  useEffect(() => {
    if (!activeJob || activeJob.state !== 'running') return
    const timer = window.setInterval(() => { if (!document.hidden) void fetchLogs() }, 2000)
    return () => window.clearInterval(timer)
  }, [activeJob?.id, activeJob?.state, fetchLogs])

  useEffect(() => {
    const el = scrollRef.current
    if (el && stickBottomRef.current) {
      el.scrollTop = el.scrollHeight
    }
  }, [output])

  const handleScroll = () => {
    const el = scrollRef.current
    if (!el) return
    stickBottomRef.current = el.scrollHeight - el.scrollTop - el.clientHeight < 24
  }

  const copyLogs = async () => {
    try {
      await navigator.clipboard.writeText(stripAnsi(output))
      setCopied(true)
      window.setTimeout(() => setCopied(false), 1600)
    } catch {
      // Clipboard unavailable.
    }
  }

  const sendToChat = async () => {
    if (!activeJob) return
    const targetTabId = tabId || useChatStore.getState().activeTabId
    if (!targetTabId) {
      setSendError('Open a chat to send logs.')
      return
    }
    setSending(true)
    setSendError('')
    try {
      const { sendWorkspacePaneMessageToChat } = await import('../../utils/workspacePaneChat')
      const message = formatActionLogMessage({
        repoLabel,
        job: activeJob,
        output,
        previewUrl: previewUrl || activeJob.url,
      })
      await sendWorkspacePaneMessageToChat({ tabId: targetTabId, message })
    } catch (err) {
      setSendError(err instanceof Error ? err.message : 'Could not send to chat.')
    } finally {
      setSending(false)
    }
  }

  if (tabJobs.length === 0) {
    return (
      <div className="border-t border-border bg-muted/40 px-3 py-2 text-[11px] text-muted-foreground" data-testid="worktree-log-drawer">
        No action output yet. Run setup or an action to stream its logs here.
      </div>
    )
  }

  const lines = stripAnsi(output).split('\n')
  const isError = activeJob?.state === 'failed'
  const smallBtn = 'inline-flex items-center gap-1 rounded border border-border bg-background px-1.5 py-0.5 text-[11px] hover:bg-muted disabled:opacity-50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'

  return (
    <div className="flex flex-col border-t border-border bg-background" data-testid="worktree-log-drawer">
      <div className="flex flex-wrap items-center gap-1 border-b border-border bg-muted/30 px-2 py-1 text-[11px]">
        <div className="flex min-w-0 flex-wrap items-center gap-1" role="tablist" aria-label="Action logs">
          {tabJobs.map(job => {
            const selected = job.name === activeJob?.name
            const suffix = job.state === 'failed'
              ? ` (exit ${job.exit_code ?? 1})`
              : job.state === 'running' && job.port
                ? job.ready === false ? ' (starting)' : ` (:${job.port})`
                : job.state === 'done'
                  ? ' · ok'
                  : job.state === 'stopped'
                    ? ' · stopped'
                    : ''
            return (
              <button
                key={job.name}
                type="button"
                role="tab"
                aria-selected={selected}
                onClick={() => chooseJob(job.name)}
                className={`inline-flex items-center gap-1.5 rounded px-2 py-0.5 text-[11px] transition-colors ${selected ? 'border border-border bg-background font-medium text-foreground' : 'border border-transparent text-muted-foreground hover:bg-muted hover:text-foreground'}`}
              >
                <span className={`h-1.5 w-1.5 shrink-0 rounded-full ${jobStatusDotClass(job)}`} aria-hidden="true" />
                <span>{job.name}{suffix}</span>
              </button>
            )
          })}
        </div>
        <div className="ml-auto flex items-center gap-1">
          <button type="button" className={smallBtn} onClick={() => void copyLogs()} disabled={!output} title="Copy log output">
            {copied ? <Check className="h-3 w-3 text-emerald-500" aria-hidden="true" /> : <Copy className="h-3 w-3" aria-hidden="true" />}
            {copied ? 'Copied' : 'Copy'}
          </button>
          <button
            type="button"
            disabled={sending || !activeJob}
            onClick={() => void sendToChat()}
            className={isError
              ? 'inline-flex items-center gap-1 rounded bg-primary px-2 py-0.5 text-[11px] font-medium text-primary-foreground hover:bg-primary/90 disabled:opacity-50'
              : smallBtn}
          >
            <Send className="h-3 w-3" aria-hidden="true" />
            {sending ? 'Sending…' : isError ? 'Send error to chat' : 'Send log to chat'}
          </button>
          {compact && onClose && (
            <button type="button" aria-label="Hide logs" title="Hide logs" onClick={onClose} className="rounded p-0.5 text-muted-foreground hover:bg-muted hover:text-foreground">
              <X className="h-3.5 w-3.5" aria-hidden="true" />
            </button>
          )}
        </div>
      </div>
      {sendError && <p role="alert" className="border-b border-border bg-destructive/10 px-2 py-1 text-[11px] text-destructive">{sendError}</p>}
      <div
        ref={scrollRef}
        onScroll={handleScroll}
        className="max-h-44 min-h-24 overflow-auto bg-muted/20 px-2.5 py-2 font-mono text-[11px] leading-relaxed"
      >
        {loading && !output ? (
          <p className="text-muted-foreground">Loading logs…</p>
        ) : !output.trim() ? (
          <p className="text-muted-foreground">{activeJob?.state === 'running' ? 'Waiting for output…' : 'No output recorded.'}</p>
        ) : (
          lines.map((line, i) => {
            const kind = classifyLogLine(line)
            const cls = kind === 'cmd'
              ? 'text-muted-foreground'
              : kind === 'err'
                ? 'rounded bg-destructive/10 px-1 text-destructive'
                : kind === 'warn'
                  ? 'text-amber-600 dark:text-amber-400'
                  : kind === 'ok'
                    ? 'text-emerald-600 dark:text-emerald-400'
                    : 'text-foreground'
            return <div key={i} className={`whitespace-pre-wrap break-words ${cls}`}>{line || '\u00A0'}</div>
          })
        )}
      </div>
    </div>
  )
}
