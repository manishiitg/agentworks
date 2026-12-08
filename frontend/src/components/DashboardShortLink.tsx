import { useEffect, useState } from 'react'
import api from '../services/api'
import { ReportPage } from '../pages/ReportPage'

type Resolved = { root: string; document_path: string }

/** Opens /d/<code>: asks the server which dashboard the code names (it answers
 * only for a signed-in person who can already open it), then shows it with the
 * app's normal report page. The address bar stays on /d/<code>, so what people
 * copy from it is the same share link. */
export function DashboardShortLink({ code }: { code: string }) {
  const [resolved, setResolved] = useState<Resolved | null>(null)
  const [removed, setRemoved] = useState(false)
  const [failed, setFailed] = useState(false)
  useEffect(() => {
    let cancelled = false
    setResolved(null)
    setRemoved(false)
    setFailed(false)
    void (async () => {
      try {
        const response = await api.get<Resolved>(`/api/dashboards/by-code/${encodeURIComponent(code)}`)
        const found = response?.data
        if (cancelled) return
        if (!found?.root || !found?.document_path) { setFailed(true); return }
        setResolved({ root: found.root, document_path: found.document_path })
      } catch (error) {
        if (!cancelled) {
          const response = (error as { response?: { status?: number; data?: { error?: string } } }).response
          setRemoved(response?.status === 410)
          setFailed(true)
        }
      }
    })()
    return () => { cancelled = true }
  }, [code])
  if (resolved) return <ReportPage workspace={resolved.root} documentPath={resolved.document_path} />
  return failed
    ? <div role="alert" className="grid min-h-screen place-items-center p-6 text-center text-sm">{removed ? 'This dashboard was removed. Ask the person who shared it.' : 'This link does not open a dashboard you can use. It may have been removed, or you may need access.'}</div>
    : <div role="status" className="grid min-h-screen place-items-center text-sm">Opening dashboard…</div>
}
