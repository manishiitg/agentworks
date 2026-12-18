import { useEffect, useMemo, useState } from 'react'
import { createPortal } from 'react-dom'
import type { ArtifactShareNotice } from '../../generated/team'
import { Avatar } from '../ui/Avatar'

/** What this browser already showed: shares from before it first looked never pop, and each one pops once. A per-viewer
 * convenience like a remembered tab; the server decides what was shared. */
type Seen = { since: number; keys: string[] }
const seenKey = (viewer: string) => `aw-shared-with-you:${viewer}`
function readSeen(viewer: string): Seen {
  try {
    const saved = JSON.parse(localStorage.getItem(seenKey(viewer)) ?? 'null') as Seen | null
    if (saved && typeof saved.since === 'number' && Array.isArray(saved.keys)) return saved
  } catch { /* storage unavailable: start from now */ }
  return { since: Date.now(), keys: [] }
}
function writeSeen(viewer: string, seen: Seen) {
  try { localStorage.setItem(seenKey(viewer), JSON.stringify(seen)) } catch { /* not kept; fine */ }
}

/** "Asha shared Q4 plan with you · Open · Not now" (#8983): one card at a time, in the Pair/Fork slot, after them. */
export function SharedWithYouCard({ viewer, shares, waiting }: {
  viewer: string
  /** Every connection's notices; one page shared both ways has one key. */
  shares: ArtifactShareNotice[]
  /** A Pair or chat-copy card is showing: this one waits its turn. */
  waiting: boolean
}) {
  const [seen, setSeen] = useState<Seen | null>(null)
  useEffect(() => {
    if (!viewer) { setSeen(null); return }
    const saved = readSeen(viewer)
    writeSeen(viewer, saved)
    setSeen(saved)
  }, [viewer])
  const next = useMemo(() => {
    if (!seen) return undefined
    const done = new Set(seen.keys)
    return [...shares].sort((a, b) => a.at - b.at).find(share => share.at > seen.since && !done.has(share.key))
  }, [shares, seen])
  if (!next || waiting || !seen) return null
  const dismiss = () => {
    const updated = { since: seen.since, keys: [...seen.keys.filter(key => key !== next.key), next.key].slice(-300) }
    writeSeen(viewer, updated)
    setSeen(updated)
  }
  // Opening the link checks access again: the page opens only while it is still shared with you. Always a new tab
  // (the Mac app sends it to the browser): loading it in place replaced the app window with no way back.
  const open = () => {
    dismiss()
    window.open(new URL(next.url, window.location.origin).toString(), '_blank', 'noopener')
  }
  const where = next.kind === 'team' && next.team ? ` · ${next.team}` : next.kind === 'team' ? '' : ' · shared with you directly'
  return createPortal(<div role="status" aria-label="Shared with you" className="fixed bottom-4 right-4 z-50 flex w-80 max-w-[calc(100vw-2rem)] items-start gap-2.5 rounded-xl border border-primary/40 bg-popover p-3 shadow-xl">
    <span className="relative mt-0.5 inline-flex shrink-0">
      <Avatar name={next.by_name || 'Someone'} className="h-6 w-6 shrink-0 rounded-full text-[10px]" />
      {next.icon && <img src={next.icon} alt="" className="absolute -bottom-1 -right-1 h-3.5 w-3.5 rounded-sm border border-popover bg-popover" />}
    </span>
    <div className="min-w-0 flex-1">
      <p className="truncate text-xs font-semibold text-foreground">{next.by_name || 'Someone'} shared {next.title || 'a page'} with you</p>
      <p className="mt-0.5 line-clamp-2 text-[11px] text-muted-foreground">{next.description ? `${next.description}${where}` : `Artifact${where}`}</p>
      <div className="mt-2 flex items-center gap-1.5">
        <button type="button" onClick={open} className="rounded-md border border-primary/40 bg-primary/15 px-2.5 py-1 text-[11px] font-semibold text-primary hover:bg-primary/20">Open</button>
        <button type="button" onClick={dismiss} className="rounded-md border border-border bg-muted px-2.5 py-1 text-[11px] font-medium text-foreground hover:bg-muted/80">Not now</button>
      </div>
    </div>
  </div>, document.body)
}
