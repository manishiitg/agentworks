import { useEffect, useRef, useState } from 'react'
import { AlertTriangle, ArrowLeftRight, Check, Copy, Loader2, X } from 'lucide-react'
import type { TeamOverlap, TeamTabState, TeamTarget } from './teamApi'
import { teamAgentMail, TeamAgentMailError } from './TeamAgentAsk'
import { teamAgentChatTab } from './AgentSharingRow'
import { openAgentTab } from '../../utils/openAgentTab'
import { randomUUID } from '../../utils/randomUUID'
import { copyToClipboard } from '../../utils/textUtils'
import { useChatStore } from '../../stores/useChatStore'

function overlapSummary(overlaps: TeamOverlap[]): { kind: 'branch' | 'file'; label: string; title: string } {
  const hasBranch = overlaps.some(o => o.kind === 'branch')
  const uniqueFiles = new Set<string>()
  for (const o of overlaps) {
    for (const f of o.files || []) uniqueFiles.add(`${o.repo}:${f}`)
  }
  const peers = overlaps.map(o => (o.peer_mine ? `your tab ${o.peer_name}` : `${o.peer_owner}'s ${o.peer_name}`)).join(', ')
  if (hasBranch) {
    return {
      kind: 'branch',
      label: 'Same branch',
      title: `Same branch active in ${peers}`,
    }
  }
  const n = uniqueFiles.size
  const label = n === 1 ? '1 file overlap' : `${n} files overlap`
  return {
    kind: 'file',
    label,
    title: `${label} with ${peers}`,
  }
}

export function buildCoordinateMessage(ov: TeamOverlap, myBranch?: string): string {
  const files = (ov.files || []).slice(0, 3).map(f => `\`${f}\``).join(', ')
  const more = (ov.files || []).length > 3 ? ` (+${(ov.files || []).length - 3} more)` : ''
  if (ov.kind === 'branch') {
    return `Heads up — we are both active on branch \`${ov.peer_branch || myBranch || 'this branch'}\` in \`${ov.repo}\`. Are you still pushing commits to this branch, or should one of us split onto a new branch?`
  }
  const branchBit = myBranch && ov.peer_branch ? ` (my branch \`${myBranch}\`, yours \`${ov.peer_branch}\`)` : ''
  return `Quick check to avoid a merge conflict — we're both editing ${files || 'the same area'}${more} in \`${ov.repo}\`${branchBit}. What changes are you making there?`
}

type CoordState = {
  ov: TeamOverlap
  text: string
  busy: boolean
  sent?: { delivery?: string }
  error?: string
  offlineChoice?: string
  refused?: boolean
}

/**
 * Compact file/branch overlap indicator (#5088):
 * - interactive=false (default): non-interactive pill safe inside row buttons.
 * - interactive=true: clickable header pill with popover listing colliding agents,
 *   repo/branch/files, "Open tab" for own parallel tabs, and editable prefilled
 *   "Ask to coordinate" over AgentBridge for teammates.
 */
export function OverlapChip({
  overlaps,
  compact = false,
  interactive = false,
  target,
  team,
  projectId,
  myBranch,
  hasOwnAgent,
}: {
  overlaps?: TeamOverlap[] | null
  compact?: boolean
  interactive?: boolean
  target?: TeamTarget | null
  team?: TeamTabState
  projectId?: string
  myBranch?: string
  hasOwnAgent?: boolean
}) {
  const [open, setOpen] = useState(false)
  const [expanded, setExpanded] = useState<Record<string, boolean>>({})
  const [coord, setCoord] = useState<CoordState | null>(null)
  const wrapRef = useRef<HTMLSpanElement>(null)

  useEffect(() => {
    if (!open) return
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') { setOpen(false); setCoord(null) } }
    const onPointer = (e: MouseEvent) => {
      if (wrapRef.current && !wrapRef.current.contains(e.target as Node)) {
        setOpen(false)
        setCoord(null)
      }
    }
    window.addEventListener('keydown', onKey)
    window.addEventListener('mousedown', onPointer)
    return () => {
      window.removeEventListener('keydown', onKey)
      window.removeEventListener('mousedown', onPointer)
    }
  }, [open])

  if (!overlaps || overlaps.length === 0) return null

  const sum = overlapSummary(overlaps)
  const toneClass = sum.kind === 'branch'
    ? 'border-destructive/35 bg-destructive/10 text-destructive'
    : 'border-amber-500/35 bg-amber-500/10 text-amber-700 dark:text-amber-300'
  const baseClass = `inline-flex min-w-0 max-w-[160px] items-center gap-1 rounded-full border font-semibold leading-none ${
    compact ? 'px-1.5 py-0.5 text-[10px]' : 'px-2 py-0.5 text-[11px]'
  } ${toneClass}`

  const icon = sum.kind === 'branch'
    ? <AlertTriangle aria-hidden="true" className="h-2.5 w-2.5 shrink-0" />
    : <ArrowLeftRight aria-hidden="true" className="h-2.5 w-2.5 shrink-0" />

  if (!interactive) {
    return (
      <span title={sum.title} className={baseClass}>
        {icon}
        <span className="min-w-0 truncate">{sum.label}</span>
      </span>
    )
  }

  const openOwnTab = (ov: TeamOverlap) => {
    let tabId: string | undefined
    if (team && projectId && ov.peer_chat_key) {
      tabId = teamAgentChatTab(team, projectId, ov.peer_chat_key)?.tabId
    }
    const allTabs = Object.values(useChatStore.getState().chatTabs)
    if (!tabId && ov.peer_chat_key) {
      const match = allTabs.find(
        t => t.metadata?.agentProfileConversationKey === ov.peer_chat_key && !t.metadata?.isViewOnly
      )
      tabId = match?.tabId
    }
    if (!tabId && projectId && ov.peer_tab) {
      const match = allTabs.find(
        t => t.metadata?.agentProfileProjectId === projectId && !t.metadata?.isViewOnly && (
          ov.peer_tab === 'main'
            ? t.metadata?.agentProfileIsDefaultAgent === true
            : t.metadata?.agentProfileConversationKey?.endsWith(`:chat:${ov.peer_tab}`)
        )
      )
      tabId = match?.tabId
    }
    if (tabId) {
      setOpen(false)
      openAgentTab(tabId)
    } else {
      useChatStore.getState().addToast(`Could not locate your "${ov.peer_name}" tab here. Open it from the agents list.`, 'info')
    }
  }

  const startCoord = (ov: TeamOverlap) => {
    const canSend = Boolean(target && ov.peer_address && (hasOwnAgent ?? true))
    setCoord({
      ov,
      text: buildCoordinateMessage(ov, myBranch),
      busy: false,
      refused: !canSend,
    })
  }

  const sendCoord = async (wait = false) => {
    if (!coord || !target || !coord.ov.peer_address || coord.busy) return
    const msg = coord.text.trim()
    if (!msg) return
    setCoord(prev => prev ? { ...prev, busy: true, error: undefined, offlineChoice: undefined } : null)
    try {
      const res = await teamAgentMail(target, {
        action: 'ask',
        target: coord.ov.peer_address,
        message: msg,
        submission_id: randomUUID(),
        ...(wait ? { offline: 'wait' } : {}),
      })
      setCoord(prev => prev ? { ...prev, busy: false, sent: { delivery: res.delivery } } : null)
      useChatStore.getState().addToast(`Coordinate ask sent to ${coord.ov.peer_owner}'s ${coord.ov.peer_name}.`, 'success')
    } catch (cause) {
      if (cause instanceof TeamAgentMailError && cause.refusal.code === 'offline_choice') {
        setCoord(prev => prev ? { ...prev, busy: false, offlineChoice: cause.refusal.line || 'This agent is offline right now.' } : null)
      } else {
        setCoord(prev => prev ? { ...prev, busy: false, error: cause instanceof Error ? cause.message : 'Could not send coordinate ask.' } : null)
      }
    }
  }

  const copyCoord = async () => {
    if (!coord) return
    const ok = await copyToClipboard(coord.text)
    useChatStore.getState().addToast(ok ? 'Copied coordinate message.' : 'Could not copy message.', ok ? 'success' : 'error')
  }

  return (
    <span ref={wrapRef} className="relative inline-flex shrink-0">
      <button
        type="button"
        aria-expanded={open}
        aria-label={`Overlap warning: ${sum.label}`}
        title={sum.title}
        onClick={() => setOpen(v => !v)}
        className={`${baseClass} cursor-pointer transition-opacity hover:opacity-85 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring`}
      >
        {icon}
        <span className="min-w-0 truncate">{sum.label}</span>
      </button>

      {open && (
        <div
          role="dialog"
          aria-label="Active file and branch overlaps"
          className="absolute right-0 top-full z-40 mt-1.5 w-80 max-w-[calc(100vw-2rem)] rounded-xl border border-border bg-popover p-3 text-xs text-popover-foreground shadow-lg"
        >
          <div className="mb-2 flex items-center justify-between gap-2">
            <span className="font-semibold text-foreground">
              {sum.kind === 'branch' ? 'Same branch active' : 'Overlapping active files'}
            </span>
            <button
              type="button"
              aria-label="Close overlap details"
              onClick={() => { setOpen(false); setCoord(null) }}
              className="rounded p-0.5 text-muted-foreground hover:bg-muted hover:text-foreground"
            >
              <X className="h-3.5 w-3.5" />
            </button>
          </div>

          {coord ? (
            <div className="space-y-2">
              {coord.refused ? (
                <>
                  <p className="text-[11.5px] text-foreground">
                    Share one of your own agents in <strong>Team › Agents</strong> to ask <strong>{coord.ov.peer_name}</strong> automatically, or copy this message into your chat:
                  </p>
                  <textarea
                    readOnly
                    value={coord.text}
                    rows={4}
                    className="w-full rounded-md border border-border bg-muted/40 p-2 text-[11.5px] text-foreground"
                  />
                  <div className="flex items-center justify-end gap-1.5">
                    <button type="button" onClick={() => setCoord(null)} className="rounded-md border border-border bg-background px-2 py-1 text-[11px] hover:bg-muted">Back</button>
                    <button type="button" onClick={copyCoord} className="inline-flex items-center gap-1 rounded-md bg-primary px-2.5 py-1 text-[11px] font-medium text-primary-foreground hover:opacity-90">
                      <Copy className="h-3 w-3" /> Copy message
                    </button>
                  </div>
                </>
              ) : coord.sent ? (
                <div className="space-y-2">
                  <div className="flex items-center gap-1.5 font-medium text-emerald-700 dark:text-emerald-400">
                    <Check className="h-3.5 w-3.5 shrink-0" />
                    <span>{coord.sent.delivery === 'delivered' ? `Delivered to ${coord.ov.peer_name}` : `Sent to ${coord.ov.peer_name} (waiting for reply)`}</span>
                  </div>
                  <p className="rounded-md border border-border bg-muted/40 p-2 text-[11px] text-muted-foreground">{coord.text}</p>
                  <div className="flex justify-end">
                    <button type="button" onClick={() => { setCoord(null); setOpen(false) }} className="rounded-md border border-border bg-background px-2.5 py-1 text-[11px] hover:bg-muted">Done</button>
                  </div>
                </div>
              ) : (
                <>
                  <div className="text-[11px] text-muted-foreground">
                    Ask <strong className="text-foreground">{coord.ov.peer_owner} · {coord.ov.peer_name}</strong> over AgentBridge (respects their <em>when others ask</em> rules):
                  </div>
                  <textarea
                    aria-label="Coordinate message"
                    value={coord.text}
                    onChange={e => setCoord(prev => prev ? { ...prev, text: e.target.value } : null)}
                    rows={4}
                    className="w-full rounded-md border border-border bg-background p-2 text-[11.5px] text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                  />
                  {coord.error && <p className="text-[11px] text-destructive">{coord.error}</p>}
                  {coord.offlineChoice && (
                    <div className="flex items-center justify-between gap-2 rounded-md border border-amber-500/35 bg-amber-500/10 p-2 text-[11px] text-amber-700 dark:text-amber-300">
                      <span>{coord.offlineChoice}</span>
                      <button type="button" onClick={() => void sendCoord(true)} className="shrink-0 rounded border border-amber-500/40 px-2 py-0.5 font-medium hover:bg-amber-500/15">Wait</button>
                    </div>
                  )}
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-[10.5px] text-muted-foreground">{coord.ov.peer_online ? 'Online' : 'Offline · queues until online'}</span>
                    <div className="flex items-center gap-1.5">
                      <button type="button" onClick={() => setCoord(null)} className="rounded-md border border-border bg-background px-2 py-1 text-[11px] hover:bg-muted">Back</button>
                      <button
                        type="button"
                        disabled={coord.busy || !coord.text.trim()}
                        onClick={() => void sendCoord(false)}
                        className="inline-flex items-center gap-1 rounded-md bg-primary px-2.5 py-1 text-[11px] font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
                      >
                        {coord.busy && <Loader2 className="h-3 w-3 animate-spin" />}
                        Send ask
                      </button>
                    </div>
                  </div>
                </>
              )}
            </div>
          ) : (
            <div className="max-h-72 space-y-2 overflow-y-auto">
              {overlaps.map((ov, idx) => {
                const key = `${ov.peer_id}:${ov.repo}:${idx}`
                const files = ov.files || []
                const isExpanded = Boolean(expanded[key])
                const shown = isExpanded ? files : files.slice(0, 3)
                const hidden = files.length - shown.length
                return (
                  <div key={key} className="rounded-lg border border-border bg-card p-2">
                    <div className="flex items-start justify-between gap-2">
                      <div className="min-w-0 flex-1">
                        <div className="truncate font-medium text-foreground" title={ov.peer_name}>{ov.peer_name}</div>
                        <div className="truncate text-[10.5px] text-muted-foreground">
                          {ov.peer_mine ? 'Your other tab' : `${ov.peer_owner}'s agent`}
                          {ov.peer_branch ? <> · <span className="font-mono">{ov.peer_branch}</span></> : null}
                          {!ov.peer_mine && !ov.peer_online ? ' · Offline' : null}
                        </div>
                      </div>
                      <span className={`shrink-0 rounded-full border px-1.5 py-0.5 text-[10px] font-semibold leading-none ${
                        ov.kind === 'branch'
                          ? 'border-destructive/35 bg-destructive/10 text-destructive'
                          : 'border-amber-500/35 bg-amber-500/10 text-amber-700 dark:text-amber-300'
                      }`}>
                        {ov.kind === 'branch' ? 'Same branch' : files.length === 1 ? '1 file' : `${files.length} files`}
                      </span>
                    </div>
                    <div className="mt-1 truncate font-mono text-[10px] text-muted-foreground" title={ov.repo}>{ov.repo}</div>
                    {shown.length > 0 && (
                      <ul className="mt-1.5 space-y-1">
                        {shown.map(f => (
                          <li key={f} title={f} className="truncate rounded border border-border/70 bg-muted/50 px-1.5 py-0.5 font-mono text-[10.5px] text-foreground">
                            {f}
                          </li>
                        ))}
                      </ul>
                    )}
                    <div className="mt-2 flex items-center justify-between gap-2">
                      <div>
                        {hidden > 0 && (
                          <button type="button" onClick={() => setExpanded(prev => ({ ...prev, [key]: true }))} className="text-[10.5px] text-primary hover:underline">
                            +{hidden} more {hidden === 1 ? 'file' : 'files'}
                          </button>
                        )}
                        {isExpanded && files.length > 3 && (
                          <button type="button" onClick={() => setExpanded(prev => ({ ...prev, [key]: false }))} className="text-[10.5px] text-muted-foreground hover:underline">
                            Show fewer
                          </button>
                        )}
                      </div>
                      {ov.peer_mine ? (
                        <button
                          type="button"
                          onClick={() => openOwnTab(ov)}
                          className="rounded-md border border-primary/30 bg-primary/10 px-2 py-1 text-[11px] font-medium text-primary hover:bg-primary/15"
                        >
                          Open tab
                        </button>
                      ) : (
                        <button
                          type="button"
                          onClick={() => startCoord(ov)}
                          className="rounded-md bg-primary px-2 py-1 text-[11px] font-medium text-primary-foreground hover:opacity-90"
                        >
                          Ask to coordinate
                        </button>
                      )}
                    </div>
                  </div>
                )
              })}
            </div>
          )}
        </div>
      )}
    </span>
  )
}
