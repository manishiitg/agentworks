import { useCallback, useState } from 'react'
import { useLiveRefetch, type LiveRefetchOptions } from '../../hooks/useLiveRefetch'

/** How often an open page checks for a newer version when the live feed is down (and on return to the tab). */
export const PAGE_UPDATE_CHECK_MS = 30_000

/**
 * "This page was updated" (#8935): shown over a page when a newer version of it was saved. The open page never
 * changes on its own; Reload swaps it in. Data-only changes keep updating in place and never show this.
 */
export function PageUpdatedBar({ detail, onReload, onDismiss }: { detail?: string; onReload: () => void; onDismiss: () => void }) {
  return (
    <div role="status" data-testid="page-updated-bar" className="flex shrink-0 items-center gap-2.5 border-b border-primary/30 bg-primary/10 px-3 py-2 text-sm text-foreground">
      <span aria-hidden="true" className="h-2 w-2 shrink-0 rounded-full bg-primary" />
      <span className="min-w-0 flex-1"><b className="font-semibold">This page was updated.</b>{detail && <span className="text-muted-foreground"> {detail}</span>}</span>
      <button type="button" onClick={onReload} className="rounded-md bg-primary px-3 py-1 text-xs font-semibold text-primary-foreground hover:bg-primary/90 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">Reload</button>
      <button type="button" onClick={onDismiss} aria-label="Dismiss" className="rounded px-1 text-lg leading-none text-muted-foreground hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">×</button>
    </div>
  )
}

/**
 * Tracks a newer version of an open page. `check` reads the current version cheaply; it runs on live notices of
 * `kinds`, on return to the tab, and every PAGE_UPDATE_CHECK_MS while the feed is down. A dismissed version stays
 * hidden until a different one is saved.
 */
export function usePageVersionWatch(open: string | undefined, check: () => Promise<string | undefined>, options: Pick<LiveRefetchOptions, 'kinds' | 'workflow' | 'enabled'>) {
  const [newer, setNewer] = useState<string>()
  const [dismissed, setDismissed] = useState<string>()
  const run = useCallback(() => {
    if (!open) return
    void check().then(version => {
      if (version && version !== open) setNewer(version)
    }).catch(() => undefined)
  }, [open, check])
  useLiveRefetch(run, { ...options, enabled: options.enabled !== false && Boolean(open), fallbackMs: PAGE_UPDATE_CHECK_MS, safetyMs: PAGE_UPDATE_CHECK_MS, refreshOnFocus: true, minIntervalMs: 2_000 })
  const shown = newer && newer !== open && newer !== dismissed ? newer : undefined
  return { newer: shown, dismiss: useCallback(() => setDismissed(shown), [shown]) }
}
