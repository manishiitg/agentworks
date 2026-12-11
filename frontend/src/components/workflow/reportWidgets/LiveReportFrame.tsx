import { useCallback, useEffect, useRef, useState, type ComponentProps } from 'react'
import { RefreshCw } from 'lucide-react'
import { HtmlReportFrame } from './HtmlWidgetFrame'
import type { OpaqueReportFrame, ReportDocumentSnapshot } from './opaqueReportFrame'

type Props = Omit<ComponentProps<typeof HtmlReportFrame>, 'restore' | 'onFrame' | 'onSettled'>
type Version = { id: number; html: string; restore?: ReportDocumentSnapshot; focusToken?: number }

// A page that never settles still takes over after this long.
const SETTLE_MS = 8_000
const ASK_MS = 1_500
// Late content may still be arriving: keep the height so the pane's scroll position holds.
const HOLD_HEIGHT_MS = 3_000

/** Asks the page where the person is in it; a page that does not answer is simply replaced. */
async function place(frame: OpaqueReportFrame | undefined): Promise<ReportDocumentSnapshot | undefined> {
  if (!frame) return undefined
  const asked = frame.request('inspect').then(value => value as ReportDocumentSnapshot).catch(() => undefined)
  return Promise.race([asked, new Promise<undefined>(resolve => setTimeout(() => resolve(undefined), ASK_MS))])
}

/** A dashboard page that moves to each newly saved version by itself (#7153). The new version loads behind the open
 * one and takes its place once ready, at the same tab and scroll position. If the person is using the page, it offers
 * a New version button instead. */
export function LiveReportFrame({ html, focusTarget, ...props }: Props) {
  const { refreshToken } = props
  const [versions, setVersions] = useState<Version[]>([{ id: 0, html }])
  const [offered, setOffered] = useState<string>()
  const [height, setHeight] = useState<number>()
  const wrapper = useRef<HTMLDivElement>(null)
  const frames = useRef(new Map<number, OpaqueReportFrame>())
  const nextId = useRef(1)
  const seen = useRef(html)
  const shown = versions[0], loading = versions[1] as Version | undefined
  const latest = useRef({ shownId: shown.id, focusToken: focusTarget?.token, title: props.title })
  latest.current = { shownId: shown.id, focusToken: focusTarget?.token, title: props.title }

  const load = useCallback((next: string, restore?: ReportDocumentSnapshot) => {
    const id = nextId.current++
    setOffered(undefined)
    setVersions(current => [current[0], { id, html: next, restore, focusToken: latest.current.focusToken }])
  }, [])

  useEffect(() => {
    if (html === seen.current) return
    seen.current = html
    let cancelled = false
    void place(frames.current.get(latest.current.shownId)).then(at => {
      if (cancelled) return
      console.info(`[REPORT_FRAME] event=new_version action=${at?.inUse ? 'offered' : 'loading'} title=${JSON.stringify(latest.current.title)}`)
      if (!at?.inUse) { load(html, at); return }
      setVersions(current => current.slice(0, 1))
      setOffered(html)
    })
    return () => { cancelled = true }
  }, [html, load])

  // New data on the same page: most pages redraw themselves; one that cannot is loaded again, unless it is in use.
  const refreshed = useRef({ refreshToken, html })
  useEffect(() => {
    const before = refreshed.current
    refreshed.current = { refreshToken, html }
    if (before.refreshToken === refreshToken || before.html !== html) return
    let cancelled = false
    void place(frames.current.get(latest.current.shownId)).then(at => {
      if (!cancelled && at?.refreshes === false && !at.inUse) load(html, at)
    })
    return () => { cancelled = true }
  }, [refreshToken, html, load])

  const take = useCallback((id: number) => {
    setHeight(wrapper.current?.offsetHeight)
    setVersions(current => current[1]?.id === id ? [current[1]] : current)
  }, [])
  useEffect(() => {
    if (loading === undefined) return
    const timer = window.setTimeout(() => take(loading.id), SETTLE_MS)
    return () => window.clearTimeout(timer)
  }, [loading?.id, take])
  useEffect(() => {
    if (height === undefined) return
    const timer = window.setTimeout(() => setHeight(undefined), HOLD_HEIGHT_MS)
    return () => window.clearTimeout(timer)
  }, [height])

  return <>
    <div ref={wrapper} className="relative overflow-hidden" style={height === undefined ? undefined : { minHeight: height }}>
      {versions.map(version => {
        const waiting = version.id !== shown.id
        return <div key={version.id} className={waiting ? 'pointer-events-none absolute inset-x-0 top-0 opacity-0' : undefined} aria-hidden={waiting || undefined}>
          <HtmlReportFrame {...props} html={version.html} restore={version.restore}
            focusTarget={focusTarget && focusTarget.token === version.focusToken ? undefined : focusTarget}
            onFrame={frame => { if (frame) frames.current.set(version.id, frame); else frames.current.delete(version.id) }}
            onSettled={waiting ? () => take(version.id) : undefined} />
        </div>
      })}
    </div>
    {offered !== undefined && <div className="pointer-events-none sticky bottom-4 z-10 flex h-0 items-end justify-center">
      <button type="button" onClick={() => { const next = offered; void place(frames.current.get(shown.id)).then(at => load(next, at)) }}
        className="pointer-events-auto inline-flex items-center gap-1.5 rounded-full border border-border bg-background px-3.5 py-1.5 text-xs font-medium text-foreground shadow-lg transition-colors hover:bg-muted">
        <RefreshCw className="h-3.5 w-3.5" aria-hidden="true" />New version
      </button>
    </div>}
  </>
}
