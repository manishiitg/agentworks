import type { ReactNode } from 'react'
import { ArrowLeft, ChevronRight, List, Search, type LucideIcon } from 'lucide-react'
import { TID } from '../../testids'
export function WorkspaceContextCard({ children, title, summary, subtle = false, onFullMenu, onBack, footerContent, toolsContent, endContent, toolsAtTop = false, hideFooter = false }: { children: ReactNode; title?: string; summary?: string; subtle?: boolean; onFullMenu?: () => void; onBack?: () => void; footerContent?: ReactNode; toolsContent?: ReactNode; endContent?: ReactNode; toolsAtTop?: boolean; hideFooter?: boolean }) {
  const toolsSearch = (
    <button
      type="button"
      data-testid={TID.CONTEXT_ALL_TOOLS}
      aria-label={toolsAtTop ? 'Search all tools' : 'All tools'}
      onClick={() => window.dispatchEvent(new CustomEvent('open-quick-switcher', { detail: { query: '@panels ' } }))}
      className="flex min-h-8 min-w-0 flex-1 items-center gap-1.5 rounded px-1 text-xs text-muted-foreground hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
    >
      <Search aria-hidden="true" className="h-3.5 w-3.5 shrink-0" />
      <span className="flex-1 whitespace-nowrap text-left">{toolsAtTop ? 'Search all tools' : 'All tools'}</span>
      <kbd className="shrink-0 rounded border border-border px-1.5 py-0.5 text-[10px]">
        {typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform) ? '⌘K' : 'Ctrl+K'}
      </kbd>
    </button>
  )
  return (
    <div className="flex h-full min-h-0 flex-col py-3 pl-1.5 pr-3 sm:py-3.5 sm:pl-2 sm:pr-3.5">
      <aside
        aria-label="Workspace context"
        data-testid={TID.CONTEXT_PANEL}
        data-state="open"
        data-theme-surface="panel"
        data-workspace-context-card
        className={`flex max-h-full min-h-0 flex-col gap-2 overflow-hidden rounded-2xl border border-border p-3 shadow-sm bg-surface-panel text-card-foreground ${subtle ? 'shadow-none' : ''}`}
      >
        {(title || summary) && <header className="shrink-0 border-b border-border pb-2.5">
          {title && <h2 className="text-sm font-semibold text-foreground">{onBack ? <button type="button" aria-label="Back to workspace" title="Back to workspace" onClick={onBack} className="inline-flex min-h-8 items-center gap-2 rounded hover:text-foreground/80 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"><ArrowLeft aria-hidden="true" className="h-3.5 w-3.5"/>{title}</button> : title}</h2>}
          {summary && <p className="mt-1 text-[11px] leading-4 text-muted-foreground">{summary}</p>}
        </header>}
        {toolsAtTop && <div className="flex shrink-0">{toolsSearch}</div>}
        <div className="workspace-menu-scroll min-h-0 flex-1 space-y-1 overflow-y-auto overscroll-contain">
          {children}
          {/* Team groups belong to the scrollable body, not a shrink-0 footer
              that can grow past the panel and clip its final rows. */}
          {footerContent && <div className="mt-1.5 border-t border-border pt-2">{footerContent}</div>}
          {/* Secondary project tools strip (Connections, Automations, Remote Control, Artifacts) above Context (#5754). */}
          {toolsContent && <div className="mt-1.5 border-t border-border pt-2">{toolsContent}</div>}
          {/* The very last thing in the body, under the Team and utility strip (owner, 22 Nov: Context at the full end). */}
          {endContent && <div className="mt-1.5 border-t border-border pt-2">{endContent}</div>}
        </div>
        {!toolsAtTop && !hideFooter && <footer className="shrink-0 border-t border-border pt-2">
          <div className="flex items-center gap-3">
            {toolsSearch}
            {onFullMenu && <button type="button" data-testid={TID.CONTEXT_FULL_MENU} aria-label="Full menu" onClick={onFullMenu} className="flex min-h-8 shrink-0 items-center gap-1.5 rounded px-1 text-xs text-muted-foreground hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
              <List className="h-3.5 w-3.5 shrink-0"/><span className="whitespace-nowrap text-left">Full menu</span><ChevronRight className="h-3 w-3"/>
            </button>}
          </div>
        </footer>}
      </aside>
    </div>
  )
}
export function WorkspaceContextSection({
  title,
  action,
  children,
}: {
  title: string
  action?: ReactNode
  children: ReactNode
}) {
  return (
    <section>
      <div className="mb-1.5 flex items-center justify-between gap-2">
        <h2 className="text-[11px] font-medium text-muted-foreground">{title}</h2>
        {action}
      </div>
      {children}
    </section>
  )
}

/** Secondary destinations remain reachable without crowding everyday work. */
export function WorkspaceContextGroup({ title, collapsed = false, defaultOpen = false, count, children }: { title: string; collapsed?: boolean; defaultOpen?: boolean; count?: number; children: ReactNode }) {
  if (!collapsed) return <WorkspaceContextSection title={title}>{children}</WorkspaceContextSection>
  return <details open={defaultOpen || undefined} className="group/ops border-t border-border pt-2 first:border-t-0 first:pt-0">
    <summary className="flex cursor-pointer list-none items-center gap-1.5 py-1 text-[11px] font-medium text-muted-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring [&::-webkit-details-marker]:hidden">
      <ChevronRight aria-hidden="true" className="h-3 w-3 transition-transform group-open/ops:rotate-90" />{title}
      {count !== undefined && <span className="font-normal tabular-nums opacity-75">{count}</span>}
    </summary>
    <div className="mt-1 space-y-1">{children}</div>
  </details>
}
export function WorkspaceContextRow({
  icon: Icon,
  children,
  detail,
  onClick,
  hint,
  attention = false,
  active = false,
  testId,
}: {
  icon: LucideIcon
  children: ReactNode
  detail?: ReactNode
  onClick: () => void
  hint?: string
  attention?: boolean
  active?: boolean
  testId?: string
}) {
  return (
    <button
      type="button"
      data-testid={testId}
      onClick={onClick}
      title={hint}
      aria-current={active ? 'page' : undefined}
      className={`flex w-full items-center gap-2 rounded-md px-1.5 min-h-7 py-1 text-left text-xs ${attention ? 'bg-warning/10 text-warning' : active ? 'bg-background/50 text-foreground' : 'text-foreground/85'} hover:bg-background/40 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring`}
    >
      <Icon className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
      <span className={detail ? 'shrink-0' : 'min-w-0 flex-1 truncate'}>{children}</span>
      {detail && (
        <span className="min-w-0 flex-1 truncate text-right text-[11px] text-muted-foreground">{detail}</span>
      )}
    </button>
  )
}
