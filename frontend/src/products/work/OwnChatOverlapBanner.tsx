import { useState } from 'react'
import { AlertTriangle, ArrowLeftRight, Check, Loader2, X } from 'lucide-react'
import { teamAgentForTab, useTeamTab, type TeamOverlap } from './teamApi'
import { buildCoordinateMessage } from './OverlapChip'
import { teamAgentMail, TeamAgentMailError } from './TeamAgentAsk'
import { teamAgentChatTab } from './AgentSharingRow'
import { openAgentTab } from '../../utils/openAgentTab'
import { randomUUID } from '../../utils/randomUUID'
import { useChatStore } from '../../stores/useChatStore'

function overlapSignature(overlaps: TeamOverlap[]): string {
  return overlaps
    .map(o => `${o.kind}:${o.repo}:${o.peer_id}:${o.peer_branch || ''}:${(o.files || []).join(',')}`)
    .join('|')
}

function fileBasename(p: string): string {
  const clean = p.replace(/\\/g, '/')
  const idx = clean.lastIndexOf('/')
  return idx >= 0 ? clean.slice(idx + 1) : clean
}

/**
 * Slim 1-line dismissible overlap nudge strip mounted right above the composer
 * inside the user's own colliding chat tab (#5714). Reads directly from the
 * existing cached useTeamTab projection (zero extra polling).
 */
export function OwnChatOverlapBanner({
  projectId,
  chatKey,
  isDefault,
}: {
  projectId: string
  chatKey?: string
  isDefault?: boolean
}) {
  const team = useTeamTab(projectId)
  const agent = teamAgentForTab(team, chatKey, Boolean(isDefault), true)
  const overlaps = agent?.overlaps || []
  const sig = overlapSignature(overlaps)

  const [dismissedSig, setDismissedSig] = useState('')
  const [coordOpen, setCoordOpen] = useState(false)
  const [coordText, setCoordText] = useState('')
  const [busy, setBusy] = useState(false)
  const [sent, setSent] = useState(false)
  const [offlineChoice, setOfflineChoice] = useState<string | undefined>()
  const [error, setError] = useState<string | undefined>()

  if (overlaps.length === 0 || dismissedSig === sig) return null

  const primary = overlaps[0]
  const morePeers = overlaps.length - 1
  const peerLabel = primary.peer_mine
    ? `Your tab "${primary.peer_name}"`
    : `${primary.peer_owner}'s ${primary.peer_name}`
  const files = primary.files || []
  const shownFiles = files.slice(0, 2).map(fileBasename)
  const extraFiles = files.length - shownFiles.length
  const target = team.target
  const hasOwnAgent = Boolean(team.view?.agents.some(a => a.mine && Boolean(a.address)))
  const canCoordinate = !primary.peer_mine && Boolean(target && primary.peer_address && hasOwnAgent)

  const openOwnPeerTab = () => {
    const tab = primary.peer_chat_key ? teamAgentChatTab(team, projectId, primary.peer_chat_key) : undefined
    if (tab?.tabId) {
      openAgentTab(tab.tabId)
    } else {
      useChatStore.getState().addToast(`Could not locate your "${primary.peer_name}" tab here. Open it from the agents list.`, 'info')
    }
  }

  const toggleCoordinate = () => {
    if (coordOpen) {
      setCoordOpen(false)
      setError(undefined)
      setOfflineChoice(undefined)
      return
    }
    setCoordText(buildCoordinateMessage(primary, agent?.work_context?.branch))
    setSent(false)
    setError(undefined)
    setOfflineChoice(undefined)
    setCoordOpen(true)
  }

  const sendCoordinate = async (wait = false) => {
    if (!target || !primary.peer_address || busy) return
    const msg = coordText.trim()
    if (!msg) return
    setBusy(true)
    setError(undefined)
    setOfflineChoice(undefined)
    try {
      await teamAgentMail(target, {
        action: 'ask',
        target: primary.peer_address,
        message: msg,
        submission_id: randomUUID(),
        ...(wait ? { offline: 'wait' } : {}),
      })
      setBusy(false)
      setSent(true)
      setCoordOpen(false)
      useChatStore.getState().addToast(`Coordinate ask sent to ${primary.peer_owner}'s ${primary.peer_name}.`, 'success')
    } catch (cause) {
      setBusy(false)
      if (cause instanceof TeamAgentMailError && cause.refusal.code === 'offline_choice') {
        setOfflineChoice(cause.refusal.line || 'This agent is offline right now.')
      } else {
        setError(cause instanceof Error ? cause.message : 'Could not send coordinate ask.')
      }
    }
  }

  return (
    <div
      role="status"
      aria-label="Overlap notice"
      className="mx-3 mb-1.5 rounded-lg border border-amber-500/35 bg-amber-500/10 px-2.5 py-1.5 text-xs text-amber-900 dark:text-amber-200"
    >
      <div className="flex min-w-0 items-center gap-2">
        <AlertTriangle aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-amber-600 dark:text-amber-400" />
        <span className="min-w-0 flex-1 truncate">
          {primary.kind === 'branch' ? (
            <>
              Same branch <code className="rounded bg-amber-500/15 px-1 font-mono text-[11px]">{primary.peer_branch || agent?.work_context?.branch}</code> with <span className="font-medium">{peerLabel}</span>
            </>
          ) : (
            <>
              <span className="font-medium">{peerLabel}</span> is also editing{' '}
              {shownFiles.map((f, i) => (
                <span key={f}>
                  {i > 0 && ', '}
                  <code className="rounded bg-amber-500/15 px-1 font-mono text-[11px]" title={files[i]}>{f}</code>
                </span>
              ))}
              {extraFiles > 0 && <span className="text-amber-800/80 dark:text-amber-300/80"> +{extraFiles} more</span>}
              {primary.peer_branch && <span className="text-amber-800/75 dark:text-amber-300/75"> ({primary.peer_branch})</span>}
            </>
          )}
          {morePeers > 0 && <span className="ml-1.5 text-[11px] text-amber-800/75 dark:text-amber-300/75">· +{morePeers} more</span>}
        </span>

        {primary.peer_mine ? (
          <button
            type="button"
            onClick={openOwnPeerTab}
            className="inline-flex shrink-0 items-center gap-1 rounded border border-amber-500/40 bg-background/80 px-2 py-0.5 text-[11px] font-medium text-foreground hover:bg-background"
          >
            Open tab
          </button>
        ) : canCoordinate ? (
          sent ? (
            <span className="inline-flex shrink-0 items-center gap-1 text-[11px] font-medium text-emerald-700 dark:text-emerald-400">
              <Check aria-hidden="true" className="h-3 w-3" /> Asked
            </span>
          ) : (
            <button
              type="button"
              onClick={toggleCoordinate}
              className="inline-flex shrink-0 items-center gap-1 rounded border border-amber-500/40 bg-background/80 px-2 py-0.5 text-[11px] font-medium text-foreground hover:bg-background"
            >
              <ArrowLeftRight aria-hidden="true" className="h-3 w-3" />
              Ask to coordinate
            </button>
          )
        ) : null}

        <button
          type="button"
          aria-label="Dismiss overlap notice"
          title="Dismiss until files change"
          onClick={() => { setDismissedSig(sig); setCoordOpen(false) }}
          className="inline-flex h-5 w-5 shrink-0 items-center justify-center rounded text-amber-800/70 hover:bg-amber-500/15 hover:text-amber-950 dark:text-amber-300/70 dark:hover:text-amber-100"
        >
          <X aria-hidden="true" className="h-3.5 w-3.5" />
        </button>
      </div>

      {coordOpen && (
        <div className="mt-2 space-y-1.5 border-t border-amber-500/25 pt-2">
          <textarea
            rows={2}
            value={coordText}
            onChange={e => setCoordText(e.target.value)}
            aria-label="Coordinate message"
            className="w-full resize-none rounded border border-border bg-background px-2 py-1.5 text-xs text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          />
          {offlineChoice && (
            <div className="flex flex-wrap items-center justify-between gap-2 text-[11px] text-amber-900 dark:text-amber-200">
              <span>{offlineChoice}</span>
              <button
                type="button"
                disabled={busy}
                onClick={() => void sendCoordinate(true)}
                className="rounded border border-amber-500/40 bg-background px-2 py-0.5 font-medium text-foreground hover:bg-muted disabled:opacity-50"
              >
                Queue until online
              </button>
            </div>
          )}
          {error && <p className="text-[11px] text-destructive">{error}</p>}
          <div className="flex items-center justify-end gap-1.5">
            <button
              type="button"
              onClick={() => setCoordOpen(false)}
              className="rounded px-2 py-0.5 text-[11px] text-muted-foreground hover:bg-muted"
            >
              Cancel
            </button>
            <button
              type="button"
              disabled={busy || !coordText.trim()}
              onClick={() => void sendCoordinate(false)}
              className="inline-flex items-center gap-1 rounded bg-primary px-2.5 py-0.5 text-[11px] font-medium text-primary-foreground hover:bg-primary/90 disabled:opacity-50"
            >
              {busy && <Loader2 aria-hidden="true" className="h-3 w-3 animate-spin" />}
              Send ask
            </button>
          </div>
        </div>
      )}
    </div>
  )
}
