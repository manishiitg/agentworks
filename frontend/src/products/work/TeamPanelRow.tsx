import type { ReactNode } from 'react'
import { ChevronRight, type LucideIcon } from 'lucide-react'

export function TeamPanelRow({ icon: Icon, label, count, expanded, onClick, children, action }: {
  icon: LucideIcon
  label: string
  count?: number
  expanded?: boolean
  onClick: () => void
  children?: ReactNode
  action?: ReactNode
}) {
  const button = <button type="button" aria-label={count == null ? label : label + ' (' + count + ')'}
    aria-expanded={expanded} onClick={onClick}
    className={`flex min-h-8 ${action ? 'min-w-0 flex-1' : 'w-full min-w-0'} items-center gap-2 rounded-md px-1.5 py-1 text-left text-xs hover:bg-background/40 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring`}>
    <Icon aria-hidden className="size-4 shrink-0 text-muted-foreground" />
    <span className="shrink-0 font-medium">{label}</span>
    {count != null && <span className="text-[11px] tabular-nums text-muted-foreground">{count}</span>}
    {children && <span className="flex min-w-0 flex-1 items-center gap-2">{children}</span>}
    <ChevronRight aria-hidden className={'ml-auto size-3.5 shrink-0' + (expanded ? ' rotate-90' : '')} />
  </button>
  if (!action) return button
  return <div className="flex min-w-0 items-center gap-1">{button}{action}</div>
}
