// HTML report viewer. A workspace owns one or more reporting documents under
// db/reports/. The shared toolbar selects the active document; each HTML file
// tabs, sections, a sidebar, or a single scrolling page.

import { memo, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { LayoutDashboard, Loader2, RefreshCw } from 'lucide-react'
import { DashboardEmptyState } from './DashboardEmptyState'
import api, { agentApi, getApiBaseUrl } from '../../services/api'
import { useReportFilePreviewStore } from '../../stores/useReportFilePreviewStore'
import { useWorkspaceViewTargetStore } from '../../stores/useWorkspaceViewTargetStore'
import ModalPortal from '../ui/ModalPortal'
import { FilePreviewModal } from './reportWidgets/FilePreviewModal'
import { LiveReportFrame } from './reportWidgets/LiveReportFrame'
import { DashboardPageFrame, type DashboardPageCapability } from './reportWidgets/DashboardPageFrame'
import { useArtifactComments } from './reportWidgets/ArtifactComments'
import { ReportEmbedProvider, type ReportDataApi } from './reportWidgets/reportEmbedContext'
import { createReportQuery } from './reportWidgets/reportQuery'
import { isStreamableReportMediaPath } from './reportWidgets/reportMedia'
import { allowedReportPath, normalizeReportSource, renderReportMarkdown, reportMarkdownBasePath } from './reportWidgets/reportMarkdown'

import { WORKFLOW_REPORT_REFRESH_EVENT } from './reportRefreshEvent'
import { useLiveRefetch } from '../../hooks/useLiveRefetch'
import { usePageHead } from '../../hooks/usePageHead'
import { loadReportDocumentCatalog, selectReportDocument, useSelectedReportDocument, type ReportDocumentCatalog } from './reportDocuments'
import { reportDocumentLabel } from './reportDocumentLabels'
import { WorkspaceViewHeader } from './WorkspaceViewHeader'
import { PAGE_UPDATE_CHECK_MS, PageUpdatedBar } from './PageUpdatedBar'
import { ShareDashboardButton } from './ShareDashboardButton'

function debugReportView(event: string, detail?: Record<string, unknown>) {
  if (!import.meta.env.DEV) return
  console.debug('[ReportView]', event, detail)
}

type ReportDocument = {
  path: string
  label: string
  html?: string
  /** The page that was asked for, whichever revision of it is open. */
  source?: string
  /** The refresh this came from: the same page read again only refreshes its data. */
  refresh?: number
  /** The server's current automatic page: it follows the project, so a new version swaps in without asking. */
  live?: boolean
  /** A published dashboard's server identity, for its function buttons. */
  published?: { resourceId: string; capability: DashboardPageCapability; product: string; artifact: boolean }
}

const otherWorkspacePrefix = 'workspace:'

interface ReportViewerProps {
  workspacePath: string
  isOpen: boolean
  onClose: () => void
}

interface ReportViewProps {
  workspacePath: string
  selectedRunFolder?: string | null
  reviewData?: unknown
  onClose?: () => void
  focusTier?: 'mobile'
  reserveTopControlsSpace?: boolean
  documentPath?: string
  emptyDescription?: string
  emptyAction?: React.ReactNode
  /** Open managed dashboards as their published page, with function buttons (dashboards have no chat, #6414). */
  publishedView?: boolean
  /** Standalone dashboard pages show the dashboard alone, without the app's help, refresh and close buttons. */
  hideToolbar?: boolean
  /** Extra header buttons, before Refresh (the left-menu dashboard page's Open in browser). */
  shareAction?: React.ReactNode
  headerActions?: React.ReactNode
  /** A project's own dashboards and its workflows' dashboards live in separate folders; they share this one picker. */
  workspaceName?: string
  otherWorkspaces?: { workspace_path: string; name: string }[]
  onOpenWorkspace?: (workspacePath: string) => void
  /** When set, stream report files from the owner's paired Mac project (#6517). */
  macProject?: string
}

const normalizeSource = normalizeReportSource

async function readWorkspaceText(workspacePath: string, path: string, macProject?: string): Promise<string | null> {
  try {
    const response = await api.get<string>('/api/workflow/report-preview/file', {
      params: { workspace: workspacePath, path, ...(macProject ? { mac_project: macProject } : {}) },
      responseType: 'text',
    })
    return typeof response.data === 'string' ? response.data : null
  } catch { return null }
}

// The endpoint answers a failed script with {error, stderr}; surface both so
// the report (and whoever reads its error box) sees why, not just "422".
function reportRunError(error: unknown): string {
  const data = (error as { response?: { data?: unknown } })?.response?.data
  if (data && typeof data === 'object') {
    const body = data as { error?: string; stderr?: string }
    if (body.error) return body.stderr ? `${body.error}\n${body.stderr}` : body.error
  }
  if (typeof data === 'string' && data.trim()) return data.trim()
  return error instanceof Error ? error.message : 'Script failed.'
}

function useReportDataApi(workspacePath: string, macProject?: string): ReportDataApi {
  return useMemo(() => {
    const getText = async (path: string): Promise<string | null> => {
      const allowed = allowedReportPath(path)
      return allowed ? readWorkspaceText(workspacePath, allowed, macProject) : null
    }
    const renderMarkdown = (markdown: string): string => renderReportMarkdown(markdown)
    const mediaUrl = async (allowedPath: string): Promise<string> => {
      // `api` uses the origin itself in web deployments, so API routes must
      // retain their `/api` prefix. Without it the SPA fallback answers with
      // index.html (HTTP 200), leaving response.data.url undefined and every
      // native media element pointed at `/undefined`.
      let response
      try {
        response = await api.post('/api/workflow/report-preview/media-url', { workspace: workspacePath, path: allowedPath })
      } catch (error) {
        const detail = (error as { response?: { data?: unknown } })?.response?.data
        throw new Error(typeof detail === 'string' && detail.trim() ? detail.trim() : 'This video could not be loaded. Ask the Builder to check its saved export.')
      }
      // Resolve against the configured API origin (also supports remote workspaces).
      return new URL(response.data.url, new URL(getApiBaseUrl(), window.location.href)).href
    }
    return {
      workspacePath,
      uploadFile: async (file: File) => {
        const body = new FormData()
        body.append("workspace", workspacePath)
        body.append("file", file)
        try {
          const response = await api.post("/api/workflow/report-preview/upload", body, { params: { workspace: workspacePath }, headers: { "Content-Type": "multipart/form-data" } })
          return { ...response.data, name: file.name, size: file.size, content_type: file.type }
        } catch (cause) {
          const detail = (cause as { response?: { data?: { error?: string | { message?: string } } } })?.response?.data?.error
          throw new Error(typeof detail === 'string' ? detail : detail?.message || 'This file could not be added.')
        }
      },

      getCosts: (options) => agentApi.getCosts(workspacePath, { ...options, view: 'summary' }),
      query: createReportQuery(workspacePath, async body => {
        const response = await api.post('/api/workflow/report-preview/query', body)
        return response.data
      }),
      getText,
      get: async (path: string) => {
        const text = await getText(path)
        if (!text?.trim()) return null
        try { return JSON.parse(text) } catch { return text }
      },
      renderMarkdown,
      getHtml: async (path: string) => {
        const text = await getText(path)
        if (text == null) return null
        return renderReportMarkdown(text, reportMarkdownBasePath(path)) || null
      },
      mediaUrl: async (path: string) => {
        return mediaUrl(path)
      },
      fileUrl: async (path: string) => {
        const allowed = allowedReportPath(path)
        if (!allowed) return null
        // Compatibility for existing reports that used fileUrl for recordings:
        // return a range-streaming URL instead of downloading the entire media
        // file into a Blob before the report can render.
        if (allowed.startsWith('db/assets/') && isStreamableReportMediaPath(allowed)) {
          return mediaUrl(allowed)
        }
        try {
          const response = await api.get('/api/workflow/report-preview/file', {
            params: { workspace: workspacePath, path: allowed, ...(macProject ? { mac_project: macProject } : {}) }, responseType: 'blob', headers: { Accept: 'application/octet-stream' }, transformResponse: [(data) => data],
          })
          const blob = response.data instanceof Blob ? response.data : new Blob([response.data])
          return URL.createObjectURL(blob)
        } catch {
          return null
        }
      },
      openFile: (path: string) => {
        const allowed = allowedReportPath(path)
        if (allowed) useReportFilePreviewStore.getState().show({ path: `${workspacePath}/${allowed}` })
      },
      updateField: async (table, rowId, column, value) => {
        const response = await agentApi.updateReportFields(`${workspacePath}/db/db.sqlite`, table, rowId, { [column]: value })
        if (!response.success || !response.data) throw new Error(response.error || 'Update failed.')
        return { oldValue: response.data.old_values[column], newValue: response.data.new_values[column] }
      },
      updateFields: async (table, rowId, fields) => {
        const response = await agentApi.updateReportFields(`${workspacePath}/db/db.sqlite`, table, rowId, fields)
        if (!response.success || !response.data) throw new Error(response.error || 'Update failed.')
        return { oldValues: response.data.old_values, newValues: response.data.new_values }
      },
      run: async (path: string, args?: unknown) => {
        try {
          const response = await api.post('/api/workflow/report-preview/run', { workspace: workspacePath, path, args: args ?? {} })
          return response.data.data
        } catch (error) {
          throw new Error(reportRunError(error))
        }
      },
    }
  }, [workspacePath, macProject])
}

async function loadReportDocument(workspacePath: string, documentPath = 'db/reports/index.html', publishedView = false, macProject?: string): Promise<ReportDocument | null> {
  let allowedDocumentPath = allowedReportPath(documentPath)
  if (!allowedDocumentPath) return null
  if (macProject) {
    const html = await readWorkspaceText(normalizeSource(workspacePath), allowedDocumentPath, macProject)
    if (html == null) return null
    const title = html.match(/<title[^>]*>\s*([^<]+?)\s*<\/title>/i)?.[1]?.trim()
    return { path: `${normalizeSource(workspacePath)}/${allowedDocumentPath}`, html, label: title || 'App' }
  }
  let published: ReportDocument['published']
  let liveHTML: string | undefined
  // An explicit immutable revision is resolved by the server, including its
  // permission check.
  const explicitRevision = /^db\/reports\/managed\/[^/]+\/[a-f0-9]{64}\//.test(allowedDocumentPath)
  if (publishedView && allowedDocumentPath.startsWith('db/reports/managed/')) {
    const slug = allowedDocumentPath.split('/')[3]
    const { data: discovery } = await api.post<{ resource_id?: string; dashboard?: { revision?: string } }>('/api/dashboards', { workspace: workspacePath, action: 'get', dashboard_id: slug })
    const currentRevision = discovery.dashboard?.revision
    if (discovery.resource_id && (!explicitRevision || allowedDocumentPath.startsWith(`db/reports/managed/${slug}/${currentRevision}/`))) {
      const { data: view } = await api.get<{ resource_id: string; product: string; dashboard: { revision: string; artifact?: boolean; motion?: boolean }; capability: DashboardPageCapability; live_page?: { document_path: string; html: string } }>(`/api/dashboards/${encodeURIComponent(discovery.resource_id)}`)
      // Authored pages keep their saved revision. The server may supply
      // current HTML for its untouched automatic page on the stable URL.
      if (view.live_page && allowedDocumentPath === view.live_page.document_path) {
        allowedDocumentPath = view.live_page.document_path
        liveHTML = view.live_page.html
      } else if (!explicitRevision) {
        allowedDocumentPath = `db/reports/managed/${slug}/${view.dashboard.revision}/index.html`
      }
      published = { resourceId: view.resource_id, capability: view.capability, product: view.product, artifact: Boolean(view.dashboard.artifact) && !view.dashboard.motion }
    }
  }
  if (!published && allowedDocumentPath.startsWith('db/reports/managed/')) {
    const { data } = await api.post<{ resolved_path: string }>('/api/dashboards', { workspace: workspacePath, action: 'resolve', document_path: allowedDocumentPath })
    allowedDocumentPath = data.resolved_path
  }
  const path = `${normalizeSource(workspacePath)}/${allowedDocumentPath}`
  const html = liveHTML ?? await readWorkspaceText(normalizeSource(workspacePath), allowedDocumentPath)
  if (html == null) return null
  const title = html.match(/<title[^>]*>\s*([^<]+?)\s*<\/title>/i)?.[1]?.trim()
  return { path, html, label: title || 'App', published, live: liveHTML != null }
}

function ReportViewComponent({ workspacePath, onClose, focusTier, documentPath, emptyDescription, emptyAction, hideToolbar = false, shareAction, headerActions, publishedView = false, workspaceName, otherWorkspaces, onOpenWorkspace, macProject }: ReportViewProps) {
  const [report, setReport] = useState<ReportDocument | null>(null)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)
  const [refreshNonce, setRefreshNonce] = useState(0)
  // A newer version of the open page waits here behind "This page was updated" until Reload (#8935).
  const [pending, setPending] = useState<ReportDocument | null>(null)
  const shown = useRef<ReportDocument | null>(null)
  // A page opened on its own names the browser tab, with its own icon (#8954).
  usePageHead(report?.html, publishedView)
  shown.current = report
  const dismissedHtml = useRef('')
  // What is on screen; empty while nothing is.
  const loadedFor = useRef('')
  const [catalog, setCatalog] = useState<(ReportDocumentCatalog & { workspacePath: string; activePath: string }) | null>(null)
  // open_workspace_view(view="report", target="<tab>") lands here; the frame
  // hands it to the report HTML, which owns its own tabs.
  const viewTarget = useWorkspaceViewTargetStore(state => state.workspaceViewTarget)
  const reportFocus = useMemo(() => viewTarget?.view === 'report'
    ? { value: viewTarget.target, token: viewTarget.token }
    : undefined, [viewTarget])
  const dataApi = useReportDataApi(workspacePath, macProject)
  const selectedDocumentPath = useSelectedReportDocument(workspacePath, documentPath)

  const refresh = useCallback(() => setRefreshNonce(value => value + 1), [])
  // The Refresh button starts the page again; everything else updates the open page in place (#7153).
  const reload = useCallback(() => { loadedFor.current = ''; setPending(null); refresh() }, [refresh])
  // Re-read the page when its HTML or its workflow DB is written through the tools, or a run in this workflow
  // finishes (at most every 2s during a burst); also on return to the tab and, while the live feed is down, every
  // 30s. New data updates the open page in place; a new version of the page itself waits behind the bar.
  useLiveRefetch(refresh, { kinds: ['report'], workflow: workspacePath, fallbackMs: PAGE_UPDATE_CHECK_MS, safetyMs: 0, minIntervalMs: 2_000, refreshOnFocus: true })
  useEffect(() => {
    window.addEventListener(WORKFLOW_REPORT_REFRESH_EVENT, refresh)
    return () => window.removeEventListener(WORKFLOW_REPORT_REFRESH_EVENT, refresh)
  }, [refresh])
  useEffect(() => {
    debugReportView('report loading', { workspacePath, refreshNonce })
    let cancelled = false
    const page = JSON.stringify([workspacePath, selectedDocumentPath, publishedView, documentPath, macProject])
    const open = loadedFor.current === page
    if (!open) {
      loadedFor.current = ''
      setPending(null)
      setLoading(true)
      setReport(null)
      setError(null)
    }
    const load = async () => {
      // Direct links and restored dashboards do not mount the context card or
      // its document picker. Read the catalog here too so server-provided
      // project defaults are ready before looking for a legacy index.html.
      let path = selectedDocumentPath
      let documents: ReportDocumentCatalog | undefined
      if (!documentPath && !macProject) {
        documents = await loadReportDocumentCatalog(workspacePath)
        if (cancelled) return null
        if (documents.documents.length && !documents.documents.some(document => document.path === path)) path = documents.defaultPath
      }
      const next = await loadReportDocument(workspacePath, path, publishedView, macProject)
      if (cancelled) return null
      setCatalog(documents ? { ...documents, workspacePath, activePath: path } : null)
      const named = documents?.documents.find(document => document.path === path)
      return next && { ...next, source: path, refresh: refreshNonce, ...(named?.title && named.title !== 'App' ? { label: reportDocumentLabel(named, documents!.documents) } : {}) }
    }
    void load().then(next => {
      // A page already open stays when a later read finds nothing to show.
      if (cancelled || (open && !next)) return
      const current = shown.current
      if (open && next?.html && !next.live && current?.html && current.source === next.source && current.html !== next.html) {
        // Keep the open page (its data still refreshes) and offer the new version, unless this one was dismissed.
        setReport({ ...current, refresh: next.refresh })
        if (next.html !== dismissedHtml.current) setPending(next)
        return
      }
      setPending(null)
      loadedFor.current = next ? page : ''
      setError(null)
      setReport(next)
    }).catch(reason => {
      if (cancelled) return
      // Removed, or no longer shared: say so. Anything else is passing trouble, and the open page stays.
      if (open && ![403, 404, 410].includes((reason as { response?: { status?: number } })?.response?.status ?? 0)) return
      loadedFor.current = ''
      setReport(null)
      setError(reason instanceof Error ? reason.message : 'Failed to load report.')
    }).finally(() => { if (!cancelled) setLoading(false) })
    return () => { cancelled = true }
  }, [refreshNonce, selectedDocumentPath, workspacePath, publishedView, documentPath, macProject])

  useEffect(() => {
    debugReportView('mounted', { workspacePath })
    return () => debugReportView('unmounted', { workspacePath })
  }, [workspacePath])

  const currentCatalog = catalog?.workspacePath === workspacePath ? catalog : null
  const dashboardTitle = !loading && !error && report ? report.label : 'App'
  const others = onOpenWorkspace ? otherWorkspaces ?? [] : []
  const ownOptions = currentCatalog?.documents.map(document => <option key={document.path} value={document.path}>{reportDocumentLabel(document, currentCatalog.documents)}</option>)
  const title = !documentPath && currentCatalog && (currentCatalog.documents.length > 1 || (others.length > 0 && currentCatalog.documents.length > 0))
    ? <select aria-label="Choose app" title={dashboardTitle} value={currentCatalog.activePath} disabled={loading}
        onChange={event => event.target.value.startsWith(otherWorkspacePrefix) ? onOpenWorkspace?.(event.target.value.slice(otherWorkspacePrefix.length)) : selectReportDocument(workspacePath, event.target.value)}
        className="max-w-full cursor-pointer truncate rounded-md border-0 bg-transparent py-1 pr-1 text-sm font-semibold focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-60">
        {others.length ? <optgroup label={workspaceName || 'This app'}>{ownOptions}</optgroup> : ownOptions}
        {others.length > 0 && <optgroup label="Other apps">{others.map(other => <option key={other.workspace_path} value={otherWorkspacePrefix + other.workspace_path}>{other.name}</option>)}</optgroup>}
      </select>
    : dashboardTitle
  const shellClass = focusTier === 'mobile' ? 'mx-auto w-full max-w-[480px] p-1.5' : 'w-full max-w-full'
  const runtime = useMemo(() => ({ data: dataApi }), [dataApi])
  const comments = useArtifactComments(report?.published?.artifact ? `/api/dashboards/${encodeURIComponent(report.published.resourceId)}/comments` : undefined, report?.refresh)

  const actions = <>
    {report && (shareAction ?? <ShareDashboardButton workspacePath={workspacePath} documentPath={report.path} />)}
    {headerActions}
    <button type="button" onClick={reload} aria-label="Refresh page" title="Refresh page" className="inline-flex h-8 w-8 items-center justify-center rounded-md border border-border bg-background/95 text-muted-foreground shadow-sm backdrop-blur-sm transition-colors hover:bg-muted hover:text-foreground">
      <RefreshCw className="h-3.5 w-3.5" />
    </button>
    {onClose && <button type="button" onClick={onClose} aria-label="Close page" className="inline-flex h-8 w-8 items-center justify-center rounded-md border border-border bg-background/95 text-lg text-muted-foreground shadow-sm backdrop-blur-sm transition-colors hover:bg-muted hover:text-foreground">×</button>}
  </>

  return (
    <ReportEmbedProvider value={runtime}>
      <div className="relative flex h-full w-full flex-col overflow-hidden bg-background text-foreground">
        {!hideToolbar && !publishedView && <WorkspaceViewHeader icon={LayoutDashboard} title={title} actions={actions} />}
        {pending && <PageUpdatedBar detail="A newer version was saved." onReload={() => { setReport(pending); setPending(null) }} onDismiss={() => { dismissedHtml.current = pending.html ?? ''; setPending(null) }} />}
        <div ref={comments.container} className="relative flex min-h-0 flex-1">
        {!hideToolbar && publishedView && <div role="group" aria-label="Page actions" className={`absolute top-3 z-10 flex max-w-[calc(100%-1.5rem)] flex-wrap items-center justify-end gap-1 rounded-xl border border-border bg-popover p-1 shadow-lg ${comments.sidebar ? 'right-[312px]' : 'right-3'}`}>
          {typeof title === 'string' ? <span className="sr-only">{title}</span> : title}
          {actions}
        </div>}
        <div
          tabIndex={0}
          aria-label="Page content"
          data-report-viewport={publishedView ? 'page' : 'embedded'}
          className={`min-h-0 min-w-0 flex-1 overflow-y-auto overscroll-y-contain ${!loading && !error && !report ? 'flex flex-col' : ''}`}
        >
          <div data-report-shell className={`${shellClass} ${!loading && !error && !report ? 'flex flex-1 items-center justify-center' : ''}`}>
            {loading && !report && <div className="flex min-h-64 items-center justify-center gap-2 text-sm text-muted-foreground"><Loader2 className="h-4 w-4 animate-spin" /> Loading page…</div>}
            {error && <div className="m-3 rounded-md border border-destructive/30 bg-destructive/10 p-3 text-sm text-destructive">Failed to load report: {error}</div>}

            {!loading && !error && !report && (
              <DashboardEmptyState description={emptyDescription} action={emptyAction} onRefresh={reload} />
            )}
            {!loading && report && !report.html && <div className="m-3 rounded-md border border-destructive/30 bg-destructive/10 p-3 text-sm text-destructive">Could not read {report.label}.</div>}
            {report?.html && (report.published
              ? <DashboardPageFrame key={report.published.resourceId} resourceId={report.published.resourceId} capability={report.published.capability} product={report.published.product} {...comments.frame} html={report.html} title={report.label} autoHeight refreshToken={report.refresh} focusTarget={reportFocus} className="block w-full border-0" />
              : <LiveReportFrame key={report.source} html={report.html} title={report.label} autoHeight refreshToken={report.refresh} focusTarget={reportFocus} className="block w-full border-0" />)}
          </div>
        </div>
        {comments.panel}
        </div>
        <FilePreviewModal />
      </div>
    </ReportEmbedProvider>
  )
}

export const ReportView = memo(ReportViewComponent)

export function ReportViewer({ workspacePath, isOpen, onClose }: ReportViewerProps) {
  if (!isOpen) return null
  return (
    <ModalPortal>
      <div className="fixed inset-0 z-[9999] flex items-center justify-center bg-black/60 px-2 py-3 backdrop-blur-sm sm:px-4 sm:py-6" onClick={onClose}>
        <div className="flex max-h-[94vh] w-full max-w-6xl flex-col overflow-hidden rounded-xl border border-border/70 bg-background shadow-[0_24px_80px_rgba(0,0,0,0.45)] sm:max-h-[90vh] sm:rounded-2xl" onClick={event => event.stopPropagation()}>
          <ReportView workspacePath={workspacePath} onClose={onClose} publishedView />
        </div>
      </div>
    </ModalPortal>
  )
}
