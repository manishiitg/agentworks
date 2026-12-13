import { useEffect, useRef, useState } from 'react'
import { ChevronRight } from 'lucide-react'
import { runAgentActivityApi, type AgentActivityItem } from '../../api/runAgentActivity'
import type { RunPythonAgent } from '../../services/api-types'
import { MarkdownRenderer } from '../../components/ui/MarkdownRenderer'
import { formatDuration } from '../../components/workflow/costs/helpers'

const LOOK_EVERY_MS = 2_000

const CLI_LABELS: Record<string, string> = {
  'agy-cli': 'AGY',
  'claude-code': 'Claude Code',
  'codex-cli': 'Codex',
  'cursor-cli': 'Cursor',
  'pi-cli': 'Pi',
  'muse-cli': 'Muse',
}

/** Human-readable CLI + model label for an AI step (#7648, #7675). */
export function formatAgentCli(provider?: string, model?: string): { cli: string; model: string; full: string } | null {
  const rawProvider = provider?.trim() || ''
  const rawModel = model?.trim() || ''
  if (!rawProvider && !rawModel) return null
  const cli = rawProvider ? (CLI_LABELS[rawProvider] ?? rawProvider) : rawModel
  const displayModel = rawProvider && rawModel ? rawModel : ''
  const full = displayModel ? `${cli} · ${displayModel}` : cli
  return { cli, model: displayModel, full }
}

/** Adds newly read items; a tool's end record replaces its start, where it first appeared. */
export function mergeAgentActivity(current: AgentActivityItem[], incoming: AgentActivityItem[]): AgentActivityItem[] {
  const next = [...current]
  for (const item of incoming) {
    if (item.kind === 'tool' && item.id) {
      const index = next.findIndex(other => other.kind === 'tool' && other.id === item.id)
      if (index >= 0) {
        const prev = next[index]
        next[index] = {
          ...prev,
          ...item,
          tool: item.tool || prev.tool,
          text: item.text || prev.text,
          args: item.args || prev.args,
        }
        continue
      }
    }
    if (item.kind === 'thinking' && item.delta && next.length > 0) {
      const prev = next[next.length - 1]
      if (prev.kind === 'thinking' && prev.delta) {
        const sep = prev.text && item.text && !prev.text.endsWith(' ') && !item.text.startsWith(' ') ? ' ' : ''
        next[next.length - 1] = {
          ...prev,
          at: item.at,
          text: `${prev.text}${sep}${item.text}`.slice(0, 8000),
        }
        continue
      }
    }
    next.push(item)
  }
  return next
}

function clock(iso: string) {
  const at = new Date(iso)
  return Number.isNaN(at.getTime()) ? '' : at.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', second: '2-digit' })
}

function Line({ item }: { item: AgentActivityItem }) {
  if (item.kind === 'said') return <span className="italic">“{item.text}”</span>
  if (item.kind === 'thinking') return <span className="italic text-muted-foreground">Thinking: {item.text}</span>
  if (item.kind === 'asked') return <span className="text-muted-foreground">Given: {item.text}</span>
  return <span className={item.status === 'error' ? 'text-destructive' : undefined}>
    {item.tool}{item.text && <> <code className="rounded bg-muted px-1 font-mono text-[11px]">{item.text}</code></>}
    {item.status === 'running' && <span className="text-muted-foreground"> · running…</span>}
    {item.result && <span className="text-muted-foreground"> → {item.result}</span>}
  </span>
}

/**
 * What one AI step's agent did (#6485): the tools it ran with their results, what it said and what it was given,
 * read from the server a little at a time. While the agent works the list follows it live; after it finishes the list
 * is folded, except when the agent failed.
 */
export function CrewAgentActivity({ workspacePath, runFolder, agent }: { workspacePath: string; runFolder: string; agent: RunPythonAgent }) {
  const live = agent.status === 'running'
  const [open, setOpen] = useState(live || agent.status === 'failed')
  const [items, setItems] = useState<AgentActivityItem[]>([])
  const [error, setError] = useState('')
  const offset = useRef(0)
  const [loaded, setLoaded] = useState(false)
  useEffect(() => {
    if (!open) return
    let current = true
    let timer: ReturnType<typeof setTimeout> | undefined
    const read = async () => {
      try {
        const page = await runAgentActivityApi.get(workspacePath, runFolder, agent.id, offset.current)
        if (!current) return
        offset.current = page.next
        if (page.items.length) setItems(existing => mergeAgentActivity(existing, page.items))
        setError(''); setLoaded(true)
      } catch {
        if (current) setError("Couldn't read what this agent did. The run's full log below has it too.")
      }
      if (current && live) timer = setTimeout(() => { void read() }, LOOK_EVERY_MS)
    }
    void read()
    return () => { current = false; clearTimeout(timer) }
  }, [open, live, workspacePath, runFolder, agent.id])
  const transcript = `${workspacePath}/runs/${runFolder}/logs/helpers/${agent.id}-provider.log`
  const cliInfo = formatAgentCli(agent.provider, agent.model)
  const tools = items.filter(item => item.kind === 'tool').length
  const summary = live ? 'Live · what the agent is doing'
    : `What the agent did${loaded ? ` · ${tools} tool${tools === 1 ? '' : 's'}` : ''}${agent.duration_ms ? ` · ${formatDuration(agent.duration_ms)}` : ''}`
  return <div data-testid="agent-activity" className="ml-5 border-l-2 border-violet-400/50 pl-3 text-xs">
    <button type="button" aria-expanded={open} onClick={() => setOpen(value => !value)}
      className={`flex flex-wrap items-center gap-1.5 py-1 ${live ? 'font-medium text-amber-600 dark:text-amber-400' : 'text-muted-foreground hover:text-foreground'}`}>
      <ChevronRight aria-hidden="true" className={`h-3.5 w-3.5 transition-transform ${open ? 'rotate-90' : ''}`} />
      {live && <span aria-hidden="true" className="h-1.5 w-1.5 animate-pulse rounded-full bg-amber-500" />}
      <span>{agent.name ? `${agent.name}: ` : ''}{summary}</span>
      {cliInfo && (
        <span className="rounded-full border border-violet-500/35 bg-violet-500/10 px-1.5 text-[10px] font-medium leading-4 text-violet-600 dark:text-violet-400" title={cliInfo.full}>
          {cliInfo.full}
        </span>
      )}
    </button>
    {open && <div className="space-y-0.5 pb-2">
      {error && <p role="alert" className="text-destructive">{error}</p>}
      {!error && loaded && items.length === 0 && <p className="text-muted-foreground">{live ? 'Starting…' : 'Nothing was recorded for this agent.'}</p>}
      {items.map((item, index) => <p key={`${item.id ?? 'line'}:${index}`} className="flex min-w-0 gap-2">
        <time className="w-16 shrink-0 tabular-nums text-muted-foreground">{clock(item.at)}</time>
        <span className="min-w-0 flex-1 break-words"><Line item={item} /></span>
      </p>)}
      {live && <p className="flex gap-2 text-muted-foreground"><span className="w-16 shrink-0">now</span><span>working…</span></p>}
      {agent.status === 'failed' && agent.detail && <p className="text-destructive">{agent.detail}</p>}
      <MarkdownRenderer content={`[Open full conversation](#workspace/${encodeURIComponent(transcript)})`} />
    </div>}
  </div>
}
