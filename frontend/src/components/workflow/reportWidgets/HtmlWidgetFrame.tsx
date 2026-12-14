import { memo, useEffect, useLayoutEffect, useRef } from 'react'
import { useReportDataApi, useReportWidgetFactory } from './reportEmbedContext'
import { OpaqueReportFrame, type ReportDocumentSnapshot, type ReportFrameOptions } from './opaqueReportFrame'
import type { ReportTabSelection } from './reportTabSelection'
import type { PageCommentEvent, PageComments } from './pageComments'

const APP_SHORTCUTS = new Set(['1', '2', '3', '6', '7', 'k', 'n'])
function forwardShortcut(key: KeyboardEvent) {
  if (!(key.ctrlKey || key.metaKey) || key.altKey || !APP_SHORTCUTS.has(key.key.toLowerCase())) return false
  window.dispatchEvent(key)
  return true
}

/** Authored HTML owns its rendering in an opaque document. Only report values and named controls cross. */
function HtmlReportFrameComponent({ html, title, className, autoHeight = false, refreshToken = 0, focusTarget, restore, comments, onComment, onFrame, onSettled }: {
  html: string; title: string; className: string; autoHeight?: boolean; refreshToken?: number
  focusTarget?: { value: string; token: number }
  /** Where the person was in the version this one replaces (LiveReportFrame). */
  restore?: Pick<ReportDocumentSnapshot, 'selection' | 'scroll'>
  /** An Artifact's comments, and what people do with them on the page (#7168). */
  comments?: PageComments
  onComment?: (event: PageCommentEvent, frame: HTMLIFrameElement | null) => void
  onFrame?: (frame: OpaqueReportFrame | null) => void
  /** The page drew its data, or failed to. */
  onSettled?: () => void
}) {
  const dataApi = useReportDataApi()
  const factory = useReportWidgetFactory()
  const frame = useRef<HTMLIFrameElement>(null)
  const document = useRef<OpaqueReportFrame | null>(null)
  const binding = useRef<ReturnType<NonNullable<typeof factory>> | null>(null)
  const savedSelection = useRef<ReportTabSelection | undefined>(restore?.selection)
  const applied = useRef({ dataApi, factory, refreshToken, focusTarget })
  const latest = useRef({ dataApi, factory, title, autoHeight, refreshToken, focusTarget, restore, comments, onComment, onFrame, onSettled })
  latest.current = { dataApi, factory, title, autoHeight, refreshToken, focusTarget, restore, comments, onComment, onFrame, onSettled }

  const fitLogged = useRef<string | undefined>(undefined)
  const resize = (state: ReportDocumentSnapshot) => {
    const element = frame.current
    if (!element || !latest.current.autoHeight) return
    // Once per page and whenever the choice changes (#5374), so a cut-off report can be explained.
    // #8124: a published page is a browser viewport, not an inline widget.
    // Measuring its children feeds 100vh + margins back into the next resize.
    const pane = element.closest<HTMLElement>('[data-report-viewport]')
    const page = pane?.dataset.reportViewport === 'page'
    const fit = page ? 'viewport reason=page' : state.fitViewport ? `viewport reason=${state.fitReason || 'authored'}` : 'content'
    if (state.state === 'ready' && fitLogged.current !== fit) { fitLogged.current = fit; console.info(`[REPORT_FRAME] event=fit mode=${fit} title=${JSON.stringify(latest.current.title)}`) }
    let height = state.height
    if (page && pane) {
      const padding = element.parentElement?.closest('[data-report-shell]')
      const style = padding && getComputedStyle(padding)
      height = pane.clientHeight - (style ? parseFloat(style.paddingTop) + parseFloat(style.paddingBottom) : 0)
    } else if (state.fitViewport) {
      const bounds = element.closest('[data-report-viewport]')?.getBoundingClientRect()
      height = Math.min(window.innerHeight, bounds?.bottom ?? window.innerHeight) - Math.max(element.getBoundingClientRect().top, bounds?.top ?? 0)
    }
    if (Number.isFinite(height) && height > 0) {
      const next = Math.ceil(height) + 'px'
      if (element.style.height !== next) element.style.height = next
    }
  }
  const options = (): ReportFrameOptions => ({
    title: latest.current.title, dataApi: latest.current.dataApi,
    theme: window.document.documentElement.classList.contains('dark') || window.document.documentElement.classList.contains('dark-plus') ? 'dark' : 'light',
    tokenSource: frame.current, widgets: () => binding.current?.context() ?? {},
    focus: latest.current.focusTarget, selection: savedSelection.current, scroll: latest.current.restore?.scroll, comments: latest.current.comments,
    onComment: event => {
      if (event.type !== 'at') { latest.current.onComment?.(event, frame.current); return }
      // The page is as tall as its content, so the pane around it does the scrolling.
      const pane = frame.current?.closest('[data-report-viewport]'), view = pane?.getBoundingClientRect()
      if (pane && view && frame.current) pane.scrollBy({ top: frame.current.getBoundingClientRect().top + event.top - view.top - view.height / 3, behavior: 'smooth' })
    },
    onState: state => { resize(state); if (state.state === 'ready' || state.state === 'error') latest.current.onSettled?.() }, onShortcut: forwardShortcut,
  })

  useLayoutEffect(() => {
    const element = frame.current
    if (!element) return
    const next = new OpaqueReportFrame(element, options)
    document.current = next
    binding.current = latest.current.factory?.(next.bridge) ?? null
    applied.current = { dataApi: latest.current.dataApi, factory: latest.current.factory, refreshToken: latest.current.refreshToken, focusTarget: latest.current.focusTarget }
    next.load(html)
    latest.current.onFrame?.(next)
    return () => {
      latest.current.onFrame?.(null)
      savedSelection.current = next.state.selection
      binding.current?.dispose(); binding.current = null
      next.dispose()
      if (document.current === next) document.current = null
    }
  }, [html])

  useEffect(() => {
    const next = document.current, element = frame.current
    if (!next || !element) return
    const previous = applied.current
    if (previous.factory !== factory) { binding.current?.dispose(); binding.current = factory?.(next.bridge) ?? null }
    const refresh = previous.dataApi !== dataApi || previous.refreshToken !== refreshToken
    if (refresh || previous.factory !== factory || previous.focusTarget?.token !== focusTarget?.token) next.update(refresh)
    applied.current = { dataApi, factory, refreshToken, focusTarget }
  }, [dataApi, factory, refreshToken, focusTarget?.token])

  useEffect(() => { document.current?.bridge.notify('comments', [comments]) }, [comments])

  useEffect(() => {
    const changed = () => { const current = document.current; if (current) { resize(current.state); current.update(false) } }
    const theme = new MutationObserver(changed)
    theme.observe(window.document.documentElement, { attributes: true, attributeFilter: ['class'] })
    const viewport = new ResizeObserver(changed)
    if (frame.current) {
      viewport.observe(frame.current)
      const pane = frame.current.closest('[data-report-viewport="page"]')
      if (pane) viewport.observe(pane)
    }
    window.addEventListener('resize', changed)
    return () => { theme.disconnect(); viewport.disconnect(); window.removeEventListener('resize', changed) }
  }, [])
  return <iframe ref={frame} title={title} sandbox="allow-scripts" referrerPolicy="no-referrer" className={className} />
}
export const HtmlReportFrame = memo(HtmlReportFrameComponent)
