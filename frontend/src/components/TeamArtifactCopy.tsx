import { useState } from 'react'
import { useLiveRefetch } from '../hooks/useLiveRefetch'
import { HtmlRenderer } from './ui/HtmlRenderer'
import { useArtifactComments } from './workflow/reportWidgets/ArtifactComments'

/** A teammate's Artifact as the Team holds it, with the Team's comments on it (#7175). code is its link's code; a copy
 * made before links had one takes no comments. */
export function TeamArtifactCopy({ code, html }: { code?: string; html: string }) {
  const [refresh, setRefresh] = useState(0)
  useLiveRefetch(() => setRefresh(value => value + 1), { kinds: ['crew_panel'], fallbackMs: 30_000, safetyMs: 60_000, minIntervalMs: 5_000, enabled: Boolean(code) })
  const comments = useArtifactComments(code && `/api/dashboards/by-code/${encodeURIComponent(code)}/comments`, refresh)
  return (
    <div ref={comments.container} className="relative flex min-h-0 flex-1">
      <div className="flex min-w-0 flex-1"><HtmlRenderer content={html} {...comments.frame} /></div>
      {comments.panel}
    </div>
  )
}
