import { useEffect, useRef, useState, type ReactNode } from 'react'
import { ExternalLink, PanelBottomClose, PanelBottomOpen } from 'lucide-react'
import api from '../../services/api'
import { ReportView } from '../../components/workflow/ReportViewer'
import { useChatStore } from '../../stores/useChatStore'
import { useProjectDashboardPage } from './projectDashboardOpen'

const SIZE_KEY = 'agentworks.dashboard-page-size'
const iconButton = 'inline-flex h-8 w-8 items-center justify-center rounded-md border border-border bg-background/95 text-muted-foreground shadow-sm backdrop-blur-sm transition-colors hover:bg-muted hover:text-foreground'

/** The dashboard's own link from the server (its short link when it has one), opened in the system browser from the
 * Mac app or in a new tab on the website. An unpublished dashboard has no link yet. */
async function openInBrowser(workspace: string, path?: string) {
  try {
    const { data } = await api.post<{ dashboards?: { dashboard_id?: string; document_path?: string; short_url?: string; url?: string }[] }>('/api/dashboards', { workspace, action: 'list' })
    const rows = (data.dashboards || []).filter(row => row.short_url || row.url)
    const row = (path && rows.find(item => item.document_path === path)) || (!path && (rows.find(item => item.dashboard_id === 'overview') || rows[0])) || undefined
    const link = row?.short_url || row?.url
    if (!link) { useChatStore.getState().addToast('Publish this dashboard first; then it opens in the browser.', 'info'); return }
    if (window.electronAPI?.openExternal) window.electronAPI.openExternal(link)
    else window.open(link, '_blank', 'noopener,noreferrer')
  } catch {
    useChatStore.getState().addToast('Could not get this dashboard’s link.', 'error')
  }
}

/** A project's dashboard full width in the main area, opened from the left menu. Its own header carries the title,
 * Open in browser, Chat below, Refresh and × (back to the agent); no second header on top. With the chat below, a
 * handle between them sets how tall the dashboard is (remembered in this browser). */
export default function ProjectDashboardPage({ chat }: { chat: ReactNode }) {
  const page = useProjectDashboardPage(state => state.page)
  const close = useProjectDashboardPage(state => state.close)
  const chatBelow = useProjectDashboardPage(state => state.chatBelow)
  const setChatBelow = useProjectDashboardPage(state => state.setChatBelow)
  const [size, setSize] = useState(() => { const saved = Number(localStorage.getItem(SIZE_KEY)); return saved >= 20 && saved <= 80 ? saved : 55 })
  const box = useRef<HTMLDivElement>(null)
  const [dragging, setDragging] = useState(false)
  useEffect(() => {
    if (!dragging) return
    const move = (event: PointerEvent) => {
      const bounds = box.current?.getBoundingClientRect()
      if (!bounds?.height) return
      setSize(Math.min(80, Math.max(20, Math.round((event.clientY - bounds.top) * 100 / bounds.height))))
    }
    const up = () => setDragging(false)
    window.addEventListener('pointermove', move)
    window.addEventListener('pointerup', up)
    return () => { window.removeEventListener('pointermove', move); window.removeEventListener('pointerup', up) }
  }, [dragging])
  useEffect(() => { if (!dragging) try { localStorage.setItem(SIZE_KEY, String(size)) } catch { /* kept for this visit */ } }, [dragging, size])
  if (!page) return null
  const actions = <>
    <button type="button" onClick={() => void openInBrowser(page.workspace, page.path)} aria-label="Open in browser" title={window.electronAPI?.openExternal ? 'Open in your browser' : 'Open in a new tab'} className={iconButton}><ExternalLink className="h-3.5 w-3.5" /></button>
    <button type="button" onClick={() => setChatBelow(!chatBelow)} aria-pressed={chatBelow} aria-label={chatBelow ? 'Full height dashboard' : 'Show chat below'} title={chatBelow ? 'Full height dashboard' : 'Show chat below'} className={iconButton}>
      {chatBelow ? <PanelBottomClose className="h-3.5 w-3.5" /> : <PanelBottomOpen className="h-3.5 w-3.5" />}
    </button>
  </>
  const dashboard = <ReportView key={`${page.workspace}|${page.path || ''}`} workspacePath={page.workspace} documentPath={page.path} dashboardConversation headerActions={actions} onClose={close} />
  if (!chatBelow) return <div className="h-full min-h-0 bg-background">{dashboard}</div>
  return <div ref={box} className={`flex h-full min-h-0 flex-col bg-background ${dragging ? 'select-none' : ''}`}>
    <div className="min-h-0 shrink-0" style={{ height: `${size}%` }}>{dashboard}</div>
    <div role="separator" aria-orientation="horizontal" aria-label="Resize dashboard" aria-valuenow={size} aria-valuemin={20} aria-valuemax={80} tabIndex={0}
      onPointerDown={event => { event.preventDefault(); setDragging(true) }}
      onKeyDown={event => { if (event.key === 'ArrowUp') setSize(value => Math.max(20, value - 5)); if (event.key === 'ArrowDown') setSize(value => Math.min(80, value + 5)) }}
      className="group flex h-2 shrink-0 cursor-row-resize items-center justify-center border-y border-border bg-muted/40 hover:bg-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
      <span aria-hidden="true" className="h-0.5 w-10 rounded-full bg-muted-foreground/40 group-hover:bg-muted-foreground/70" />
    </div>
    {/* While dragging, the frames above and below would swallow the pointer; a cover keeps the drag going. */}
    <div className={`relative min-h-0 flex-1 ${dragging ? 'pointer-events-none' : ''}`}>{chat}</div>
    {dragging && <div className="fixed inset-0 z-50 cursor-row-resize" />}
  </div>
}
