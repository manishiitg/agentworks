import { useEffect, useState } from 'react'
import { ArrowLeft, Users } from 'lucide-react'
import api from '../services/api'
import { useMobileViewport } from '../hooks/useMobileViewport'
import { openAppPage } from '../utils/appNavigation'
import { ReportPage } from '../pages/ReportPage'
import { TeamArtifactCopy } from './TeamArtifactCopy'

type Resolved = { root: string; document_path: string; mac_project?: string }
type TeamCopy = { team_copy: true; title: string; shared_by?: string; html: string }

/** Opens /d/<code>: asks the server which dashboard the code names (it answers
 * only for a signed-in person who can already open it), then shows it with the
 * app's normal report page. The address bar stays on /d/<code>, so what people
 * copy from it is the same share link. A teammate's Artifact opens as the copy their Team holds (#7062). */
export function DashboardShortLink({ code }: { code: string }) {
  const phone = useMobileViewport()
  const macProjectParam = new URLSearchParams(window.location.search).get('mac_project') || undefined
  // A teammate's link names them, so a page they haven't shared says whom to ask.
  const owner = new URLSearchParams(window.location.search).get('owner') || ''
  const [resolved, setResolved] = useState<Resolved | null>(null)
  const [copy, setCopy] = useState<TeamCopy | null>(null)
  const [removed, setRemoved] = useState(false)
  const [failed, setFailed] = useState(false)
  useEffect(() => {
    let cancelled = false
    setResolved(null)
    setCopy(null)
    setRemoved(false)
    setFailed(false)
    void (async () => {
      try {
        const response = await api.get<Resolved | TeamCopy>(
          `/api/dashboards/by-code/${encodeURIComponent(code)}`,
          macProjectParam ? { params: { mac_project: macProjectParam } } : undefined,
        )
        const found = response?.data
        if (cancelled) return
        if (found && 'team_copy' in found) { setCopy(found); return }
        if (!found?.root || !found?.document_path) { setFailed(true); return }
        setResolved({ root: found.root, document_path: found.document_path, mac_project: found.mac_project })
      } catch (error) {
        if (!cancelled) {
          const response = (error as { response?: { status?: number; data?: { error?: string } } }).response
          setRemoved(response?.status === 410)
          setFailed(true)
        }
      }
    })()
    return () => { cancelled = true }
  }, [code, macProjectParam])
  if (resolved) return <ReportPage workspace={resolved.root} documentPath={resolved.document_path} macProject={resolved.mac_project} />
  const goBackMobile = () => {
    if (window.history.length > 1) {
      window.history.back()
      return
    }
    openAppPage('/')
  }
  return (
    <div className="flex min-h-[100dvh] flex-col bg-background text-foreground">
      {phone && (
        <nav aria-label="Dashboard navigation" className="flex min-h-11 shrink-0 items-center border-b border-border bg-card/95 px-3 pt-[env(safe-area-inset-top)]">
          <button type="button" data-testid="mobile-report-back" onClick={goBackMobile} className="inline-flex min-h-9 items-center gap-1.5 rounded-md px-2 text-sm font-medium text-foreground hover:bg-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
            <ArrowLeft className="h-4 w-4" aria-hidden="true" />
            Back
          </button>
        </nav>
      )}
      {copy && <TeamArtifactCopy code={code} html={copy.html} header={buttons =>
        <div className="flex shrink-0 items-center gap-2 border-b border-border px-4 py-2 text-sm">
          <h1 className="min-w-0 truncate font-semibold">{copy.title}</h1>
          <span className="flex shrink-0 items-center gap-1 text-xs text-muted-foreground"><Users aria-hidden="true" className="h-3.5 w-3.5" />{copy.shared_by ? `Shared with the Team by ${copy.shared_by}` : 'Shared with the Team'}</span>
          {buttons && <span className="ml-auto flex shrink-0 items-center gap-2">{buttons}</span>}
        </div>} />}
      {copy ? null : failed
        ? <div role="alert" className="grid flex-1 place-items-center p-6 text-center text-sm">{removed ? 'This dashboard was removed. Ask the person who shared it.' : owner ? `This artifact isn't shared with the Team. Ask ${owner} to press Share with Team next to its link.` : 'This link does not open a dashboard you can use. It may have been removed, or you may need access.'}</div>
        : <div role="status" className="grid flex-1 place-items-center text-sm">Opening dashboard…</div>}
    </div>
  )
}
