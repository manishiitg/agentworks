import { useEffect, useRef, useState } from 'react'
import { MoreHorizontal } from 'lucide-react'
import { PagePinMenuItem } from './sidebarPageRegistry'
import type { SidebarPageKind } from './sidebarToolTabs'

/** A page header's ⋯ with "Pin to left menu" / "Unpin from left menu" (owner approved the mockup, 9 Dec, #6619). */
export function PagePinMenu({ projectId, page, pageRef, title }: { projectId: string; page: SidebarPageKind; pageRef?: string; title?: string }) {
  const [open, setOpen] = useState(false)
  const ref = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (!open) return
    const down = (event: MouseEvent) => { if (ref.current && !ref.current.contains(event.target as Node)) setOpen(false) }
    const key = (event: KeyboardEvent) => { if (event.key === 'Escape') setOpen(false) }
    document.addEventListener('mousedown', down)
    document.addEventListener('keydown', key)
    return () => { document.removeEventListener('mousedown', down); document.removeEventListener('keydown', key) }
  }, [open])
  if (!projectId) return null
  return <div ref={ref} className="relative shrink-0">
    <button type="button" aria-label="Page options" aria-haspopup="menu" aria-expanded={open} onClick={() => setOpen(value => !value)}
      className="grid h-7 w-7 place-items-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
      <MoreHorizontal aria-hidden="true" className="h-4 w-4"/>
    </button>
    {open && <div role="menu" className="absolute right-0 top-8 z-40 w-52 rounded-md border border-border bg-popover p-1 text-popover-foreground shadow-lg">
      <PagePinMenuItem projectId={projectId} page={page} pageRef={pageRef} title={title} onDone={() => setOpen(false)}/>
    </div>}
  </div>
}
