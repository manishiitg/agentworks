import { memo, useEffect, useState } from 'react'
import { AlertTriangle, ArrowLeftRight, Check, X } from 'lucide-react'
import { teamAgentForTab, useTeamTab, type TeamOverlap } from './teamApi'
import { OverlapCoordinateForm } from './OverlapCoordinateForm'
import { useAuthStore } from '../../stores/useAuthStore'
import { rankOwnAskAgents } from './TeammateChatIdentity'

/** One teammate's agent in one repository: what closing the notice silences in this chat. */
const overlapPeer = (o: TeamOverlap) => `${o.repo}:${o.peer_id}`

// Closed notices stay closed: kept per chat in this browser, so switching chats or reloading doesn't bring them back.
// The header's overlap chip still lists every overlap.
function readClosed(key: string): string[] {
  try {
    const saved: unknown = JSON.parse(localStorage.getItem(key) || '[]')
    return Array.isArray(saved) ? saved.filter((v): v is string => typeof v === 'string') : []
  } catch {
    return []
  }
}
function saveClosed(key: string, peers: string[]) {
  try {
    localStorage.setItem(key, JSON.stringify(peers))
  } catch { /* closed until the next reload */ }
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
export const OwnChatOverlapBanner = memo(function OwnChatOverlapBanner({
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
  // Banner is strictly for teammate collisions (#5729); own parallel tabs stay in the quiet header chip.
  const closedKey = `overlap-closed:${projectId}:${chatKey || ''}`
  const rawOverlaps = agent?.overlaps || []
  const [closedState, setClosedState] = useState<{ key: string; peers: string[] }>(() => ({
    key: closedKey,
    peers: rawOverlaps.length > 0 ? readClosed(closedKey) : [],
  }))
  const closed = closedState.key === closedKey
    ? closedState.peers
    : (rawOverlaps.length > 0 ? readClosed(closedKey) : [])
  const setClosed = (peers: string[]) => setClosedState({ key: closedKey, peers })
  const overlaps = rawOverlaps.filter(o => !o.peer_mine && !closed.includes(overlapPeer(o)))

  const [coordOpen, setCoordOpen] = useState(false)
  const [sentPeer, setSentPeer] = useState('')
  useEffect(() => {
    setCoordOpen(false)
    setSentPeer('')
  }, [closedKey])
  const viewer = useAuthStore(state => state.user?.id)

  if (overlaps.length === 0) return null

  const primary = overlaps[0]
  const morePeers = overlaps.length - 1
  const peerLabel = `${primary.peer_owner}'s ${primary.peer_name}`
  const files = primary.files || []
  const shownFiles = files.slice(0, 2).map(fileBasename)
  const extraFiles = files.length - shownFiles.length
  const target = team.target
  const own = rankOwnAskAgents(team.view?.agents, viewer)[0]
  const canCoordinate = Boolean(target && primary.peer_address && own)
  const peer = overlapPeer(primary)
  const sent = sentPeer === peer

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

        {canCoordinate ? (
          sent ? (
            <span className="inline-flex shrink-0 items-center gap-1 text-[11px] font-medium text-emerald-700 dark:text-emerald-400">
              <Check aria-hidden="true" className="h-3 w-3" /> Asked
            </span>
          ) : (
            <button
              type="button"
              onClick={() => setCoordOpen(v => !v)}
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
          title="Don't show this again in this chat"
          onClick={() => {
            const next = [...new Set([...closed, ...overlaps.map(overlapPeer)])]
            saveClosed(closedKey, next)
            setClosed(next)
            setCoordOpen(false)
          }}
          className="inline-flex h-5 w-5 shrink-0 items-center justify-center rounded text-amber-800/70 hover:bg-amber-500/15 hover:text-amber-950 dark:text-amber-300/70 dark:hover:text-amber-100"
        >
          <X aria-hidden="true" className="h-3.5 w-3.5" />
        </button>
      </div>

      {coordOpen && (
        <OverlapCoordinateForm
          key={peer}
          compact
          overlap={primary}
          target={target}
          myBranch={agent?.work_context?.branch}
          own={own}
          onCancel={() => setCoordOpen(false)}
          onSent={() => {
            // Asked: "Asked" shows until you leave the chat, then the notice stays away.
            saveClosed(closedKey, [...new Set([...closed, peer])])
            setSentPeer(peer)
            setCoordOpen(false)
          }}
        />
      )}
    </div>
  )
})
