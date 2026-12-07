import { useEffect, useRef, useState } from 'react'
import { AlertTriangle, ArrowLeftRight, X } from 'lucide-react'
import type { TeamOverlap, TeamTabState, TeamTarget } from './teamApi'
import { OverlapCoordinateForm } from './OverlapCoordinateForm'
import { teamAgentChatTab } from './AgentSharingRow'
import { openAgentTab } from '../../utils/openAgentTab'
import { useChatStore } from '../../stores/useChatStore'
import { useAuthStore } from '../../stores/useAuthStore'
import { rankOwnAskAgents } from './TeammateChatIdentity'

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
}: {
  overlaps?: TeamOverlap[] | null
  compact?: boolean
  interactive?: boolean
  target?: TeamTarget | null
  team?: TeamTabState
  projectId?: string
  myBranch?: string
}) {
  const [open, setOpen] = useState(false)
  const [expanded, setExpanded] = useState<Record<string, boolean>>({})
  const [coordOv, setCoordOv] = useState<TeamOverlap | null>(null)
  const viewer = useAuthStore(state => state.user?.id)
  const own = rankOwnAskAgents(team?.view?.agents, viewer)[0]
  const wrapRef = useRef<HTMLSpanElement>(null)

  useEffect(() => {
    if (!open) return
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') { setOpen(false); setCoordOv(null) } }
    const onPointer = (e: MouseEvent) => {
      if (wrapRef.current && !wrapRef.current.contains(e.target as Node)) {
        setOpen(false)
        setCoordOv(null)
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
              onClick={() => { setOpen(false); setCoordOv(null) }}
              className="rounded p-0.5 text-muted-foreground hover:bg-muted hover:text-foreground"
            >
              <X className="h-3.5 w-3.5" />
            </button>
          </div>

          {coordOv ? (
            <OverlapCoordinateForm
              overlap={coordOv}
              target={target}
              myBranch={myBranch}
              own={own}
              onCancel={() => setCoordOv(null)}
              onDone={() => { setCoordOv(null); setOpen(false) }}
            />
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
                          onClick={() => setCoordOv(ov)}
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
