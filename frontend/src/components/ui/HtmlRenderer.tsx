import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { OpaqueReportFrame } from '../workflow/reportWidgets/opaqueReportFrame'
import type { PageCommentEvent, PageComments } from '../workflow/reportWidgets/pageComments'

interface HtmlRendererProps { content: string; onLinkClick?: (href: string) => boolean; autoHeight?: boolean; initialHeight?: number; comments?: PageComments; onComment?: (event: PageCommentEvent, frame: HTMLIFrameElement | null) => void }

export function HtmlRenderer({ content, onLinkClick, autoHeight = false, initialHeight = 600, comments, onComment }: HtmlRendererProps) {
  const frame = useRef<HTMLIFrameElement>(null)
  const shown = useRef<OpaqueReportFrame | null>(null)
  const [height, setHeight] = useState(initialHeight)
  const latest = useRef({ autoHeight, onLinkClick, comments, onComment })
  latest.current = { autoHeight, onLinkClick, comments, onComment }
  useEffect(() => setHeight(initialHeight), [content, initialHeight])
  useLayoutEffect(() => {
    if (!frame.current || !content) return
    const document = new OpaqueReportFrame(frame.current, () => ({
      title: 'HTML Viewer', kind: 'html', dataApi: null, theme: window.document.documentElement.classList.contains('dark') ? 'dark' : 'light',
      onLink: latest.current.onLinkClick,
      comments: latest.current.comments,
      onComment: event => latest.current.onComment?.(event, frame.current),
      onState: state => { if (latest.current.autoHeight && Number.isFinite(state.height) && state.height > 0) setHeight(state.height) },
    }))
    shown.current = document
    document.load(content)
    return () => { shown.current = null; document.dispose() }
  }, [content])
  useEffect(() => { shown.current?.bridge.notify('comments', [comments]) }, [comments])
  if (!content) return <div className="p-4 text-gray-500">Loading HTML...</div>
  return <div className={autoHeight ? 'w-full' : 'w-full h-full flex flex-col'}>
    <iframe ref={frame} className={autoHeight ? 'block w-full border-0' : 'flex-1 w-full border-0'} style={autoHeight ? { height: `${height}px` } : undefined}
      title="HTML Viewer" sandbox="allow-scripts" referrerPolicy="no-referrer" />
  </div>
}
