import { ReportDocumentBridge } from './reportDocumentBridge'
import { applyReportDocumentTheme, installReportDocumentHost, readReportDocumentState, reportFillsViewport, reportRefreshes, REPORT_THEME_VARS } from './reportHostRuntime'
import { renderReportMarkdown } from './reportMarkdown'
import { readReportTheme } from './reportTheme'
import { installDashboardActionButtons } from './reportActionButtons'
import { readReportTabSelection, restoreReportTabSelection } from './reportTabSelection'
import { reportMotionCapture } from './reportMotion'
import { readReportScroll, reportScrollRestorer, trackReportUse } from './reportPlace'
import { installPageComments, type PageComments } from './pageComments'
import { inspectReportUI } from '../../../report-preview/uiChecks'
import type { ReportDataApi } from './reportEmbedContext'
import type { ReportDocumentContext } from './opaqueReportFrame'
import { REPORT_OPEN_ATTR } from './reportMarkdownLinks'

/** Runs inside the opaque document. No app storage, credentials or parent DOM are available. */
export function startReportFrameDocument(initial: ReportDocumentContext & { channel: string }) {
  const bridge = new ReportDocumentBridge(() => window.parent, initial.channel)
  let context = initial as ReportDocumentContext
  let actions: ReturnType<typeof installDashboardActionButtons> | undefined
  let lastTheme = ''
  let focusToken: number | undefined
  let selectionRestored = false
  let animation = 0
  const inUse = trackReportUse(document, () => reportMotionCapture(document).some(motion => motion.playing))
  const restoreScroll = reportScrollRestorer(document, initial.scroll ?? [])
  let showComments: ReturnType<typeof installPageComments> | undefined
  const setComments = (next: PageComments | undefined) => {
    if (!document.body || !showComments && !next) return
    showComments ??= installPageComments(document, event => bridge.notify('comment', [event]))
    showComments(next)
  }
  let readsData = false
  const call = (name: string, args: unknown[]) => { readsData = true; return bridge.request('data.' + name, args) }
  const api: ReportDataApi = {
    workspacePath: initial.workspacePath,
    query: (sql, params) => call('query', [sql, params]) as ReturnType<ReportDataApi['query']>,
    get: path => call('get', [path]),
    getText: path => call('getText', [path]) as ReturnType<ReportDataApi['getText']>,
    getHtml: path => call('getHtml', [path]) as ReturnType<ReportDataApi['getHtml']>,
    renderMarkdown: renderReportMarkdown,
    fileUrl: async path => { const blob = await call('fileUrl', [path]); return blob instanceof Blob ? URL.createObjectURL(blob) : null },
    mediaUrl: path => call('mediaUrl', [path]) as ReturnType<ReportDataApi['mediaUrl']>,
    openFile: path => { void call('openFile', [path]) },
    updateField: (...args) => call('updateField', args) as ReturnType<ReportDataApi['updateField']>,
    updateFields: (...args) => call('updateFields', args) as ReturnType<ReportDataApi['updateFields']>,
    run: (...args) => call('run', args),
    uploadFile: file => call('uploadFile', [file]) as ReturnType<NonNullable<ReportDataApi['uploadFile']>>,
  }
  const snapshot = () => {
    const authored = document.documentElement.getAttribute('data-report-fit') === 'viewport'
    const fit = authored ? 'authored' as const : reportFillsViewport(document) ? 'viewport_root' as const : undefined
    return { ...readReportDocumentState(document), renderer: document.documentElement.dataset.reportRenderer, fitViewport: !!fit, fitReason: fit, selection: readReportTabSelection(document) ?? undefined }
  }
  // The page's own --report-* look, for the host's function form.
  const publishTheme = () => {
    if (context.kind !== 'report') return
    const root = getComputedStyle(document.documentElement)
    const theme = readReportTheme(name => root.getPropertyValue(name))
    const key = JSON.stringify(theme)
    if (key !== lastTheme) { lastTheme = key; bridge.notify('widgets.theme', [theme]) }
  }
  const publishState = () => {
    if (animation) return
    animation = requestAnimationFrame(() => {
      animation = 0
      publishTheme()
      if (document.documentElement.getAttribute('data-report-state') === 'ready') {
        if (!selectionRestored && context.selection) selectionRestored = restoreReportTabSelection(document, context.selection)
        restoreScroll()
        if (context.focus && context.focus.token !== focusToken) {
          focusToken = context.focus.token
          const report = (window as unknown as { report?: { focus?: string } }).report
          if (report) { report.focus = context.focus.value; window.dispatchEvent(new Event('report:focus')) }
        }
      }
      bridge.notify('state', [snapshot()])
    })
  }
  const apply = (next: ReportDocumentContext, dispatchData: boolean) => {
    const themeChanged = context.theme !== next.theme
    if (context.functionsAvailable !== next.functionsAvailable) { actions?.dispose(); actions = undefined }
    lastTheme = '' // a new host binding hears the current theme again
    context = next
    api.workspacePath = next.workspacePath
    api.getCosts = next.dataMethods.includes('getCosts') ? options => call('getCosts', [options]) as ReturnType<NonNullable<ReportDataApi['getCosts']>> : undefined
    for (const name of REPORT_THEME_VARS) document.documentElement.style.setProperty('--' + name, next.tokens[name] || '')
    if (next.kind === 'report') {
      if (!actions) actions = installDashboardActionButtons(document, { available: next.functionsAvailable, open: request => { void bridge.request('action.open', [request]) } })
      actions.setBlocked(next.blockedFunctions)
      installReportDocumentHost(document, {
        title: next.title, dataApi: next.dataAvailable ? api : null, theme: next.theme, tokenSource: null, dispatchData,
        forwardShortcut: key => {
          if (!(key.ctrlKey || key.metaKey) || key.altKey || !['1', '2', '3', '6', '7', 'k', 'n'].includes(key.key.toLowerCase())) return false
          bridge.notify('shortcut', [{ key: key.key, ctrlKey: key.ctrlKey, metaKey: key.metaKey, altKey: key.altKey, shiftKey: key.shiftKey }]); return true
        },
      })
    }
    if (next.kind === 'html' && document.documentElement.getAttribute('data-report-state') !== 'error') document.documentElement.setAttribute('data-report-state', 'ready')
    applyReportDocumentTheme(document, null, next.theme, themeChanged && !dispatchData)
    window.dispatchEvent(new Event('resize'))
    setComments(next.comments)
    publishState()
  }
  bridge.handle('context', (next, refresh) => {
    if (next && typeof next === 'object') apply(next as ReportDocumentContext, refresh === true)
  })
  bridge.handle('actions.blocked', names => { if (Array.isArray(names)) actions?.setBlocked(names.filter(name => typeof name === 'string')) })
  bridge.handle('comments', next => { context = { ...context, comments: next as PageComments | undefined }; setComments(context.comments) })
  bridge.handle('inspect', () => ({ ...snapshot(), scroll: readReportScroll(document), inUse: inUse(), refreshes: !readsData || reportRefreshes(document) }))
  bridge.handle('ui.checks', () => inspectReportUI(document, window.innerWidth))
  bridge.handle('motion', seconds => reportMotionCapture(document, typeof seconds === 'number' ? seconds : undefined))
  bridge.handle('fonts', async () => { await document.fonts.ready; return true })
  document.addEventListener('click', event => {
    const link = (event.target as Element | null)?.closest<HTMLAnchorElement>('a[href]')
    const href = link?.getAttribute('href')
    if (href && !href.startsWith('#') && !link?.hasAttribute(REPORT_OPEN_ATTR)) { event.preventDefault(); event.stopImmediatePropagation(); void bridge.request('link.open', [href]) }
    publishState()
  }, true)
  const start = async () => {
    apply(await bridge.request('initialize') as ReportDocumentContext, true)
    new ResizeObserver(publishState).observe(document.documentElement)
    new MutationObserver(publishState).observe(document.documentElement, { attributes: true, attributeFilter: ['data-report-state', 'data-report-fit', 'aria-selected', 'data-state', 'class'], childList: true, subtree: true, characterData: true })
    window.addEventListener('resize', publishState)
  }
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', () => { void start() }, { once: true })
  else void start()
}
