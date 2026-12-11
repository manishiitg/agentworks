import { useEffect, useState, type ReactNode } from 'react'
import { HtmlRenderer } from './ui/HtmlRenderer'
import { useArtifactComments } from './workflow/reportWidgets/ArtifactComments'

/** A teammate's Artifact as the Team holds it, with the Team's comments on it (#7175). code is its link's code; a copy
 * made before links had one takes no comments. */
export function TeamArtifactCopy({ code, html, header }: { code?: string; html: string; header: (buttons: ReactNode) => ReactNode }) {
  const [refresh, setRefresh] = useState(0)
  useEffect(() => {
    const changed = () => setRefresh(value => value + 1)
    window.addEventListener('agentworks:team-updated', changed)
    return () => window.removeEventListener('agentworks:team-updated', changed)
  }, [])
  const comments = useArtifactComments(code && `/api/dashboards/by-code/${encodeURIComponent(code)}/comments`, refresh)
  return <>
    {header(comments.buttons)}
    <div ref={comments.container} className="relative flex min-h-0 flex-1">
      <div className="flex min-w-0 flex-1"><HtmlRenderer content={html} {...comments.frame} /></div>
      {comments.panel}
    </div>
  </>
}
