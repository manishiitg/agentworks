import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Portal as TooltipPortal } from '@radix-ui/react-tooltip'
import { MoreHorizontal, Search, type LucideIcon } from 'lucide-react'
import { Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from '../../components/ui/tooltip'
import { TID } from '../../testids'

export type WorkContextToolItem = {
  id: 'connections' | 'automations' | 'remote' | 'artifacts'
  icon: LucideIcon
  hint: string
  count?: number
  statusDot?: 'on' | 'warn'
  testId: string
  onClick: () => void
}

export type WorkContextOverflowItem = {
  id: string
  label: string
  icon: LucideIcon
  detail?: string
  onClick: () => void
}

const POPOVER_WIDTH = 208

/**
 * Compact 1-click utility icon strip above Context in the right Project Menu (#5754, #5769).
 * Replaces full-width secondary rows (Connections, Automations, Remote Control, Artifacts)
 * and the bottom All tools / Full menu footer with a quiet 5th `⋯` overflow popover.
 */
export function WorkContextToolsStrip({
  items,
  overflowItems = [],
  onSearchAllTools,
  attentionNote,
}: {
  items: WorkContextToolItem[]
  overflowItems?: WorkContextOverflowItem[]
  onSearchAllTools?: () => void
  attentionNote?: string
}) {
  const triggerRef = useRef<HTMLButtonElement>(null)
  const panelRef = useRef<HTMLDivElement>(null)
  const [position, setPosition] = useState<{ top: number; left: number } | null>(null)
  const hasMore = overflowItems.length > 0 || Boolean(onSearchAllTools)
  const open = Boolean(position)

  useLayoutEffect(() => {
    if (!open) return
    const rect = triggerRef.current?.getBoundingClientRect()
    const height = panelRef.current?.getBoundingClientRect().height || 0
    if (!rect) return
    const top = Math.max(8, rect.top - height - 6 >= 8 ? rect.top - height - 6 : rect.bottom + 6)
    const left = Math.max(8, Math.min(rect.right - POPOVER_WIDTH, window.innerWidth - POPOVER_WIDTH - 8))
    setPosition(previous => (previous?.top === top && previous.left === left ? previous : { top, left }))
  }, [open, overflowItems.length])

  useEffect(() => {
    if (!position) return
    const outside = (event: MouseEvent) => {
      const target = event.target as Node
      if (!panelRef.current?.contains(target) && !triggerRef.current?.contains(target)) setPosition(null)
    }
    const escape = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        event.preventDefault()
        setPosition(null)
        triggerRef.current?.focus()
      }
    }
    const dismiss = () => setPosition(null)
    const scroll = (event: Event) => {
      if (!(event.target instanceof Node) || !panelRef.current?.contains(event.target)) dismiss()
    }
    document.addEventListener('mousedown', outside)
    document.addEventListener('keydown', escape)
    window.addEventListener('resize', dismiss)
    window.addEventListener('scroll', scroll, true)
    return () => {
      document.removeEventListener('mousedown', outside)
      document.removeEventListener('keydown', escape)
      window.removeEventListener('resize', dismiss)
      window.removeEventListener('scroll', scroll, true)
    }
  }, [position])

  if (items.length === 0 && !hasMore) return null

  const shortcutLabel = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform) ? '⌘K' : 'Ctrl+K'
  const close = () => setPosition(null)
  const toggleMore = () => {
    if (position) {
      setPosition(null)
      return
    }
    const rect = triggerRef.current?.getBoundingClientRect()
    if (rect) {
      setPosition({
        top: Math.max(8, rect.top - 180),
        left: Math.max(8, Math.min(rect.right - POPOVER_WIDTH, window.innerWidth - POPOVER_WIDTH - 8)),
      })
    } else {
      setPosition({ top: 8, left: 8 })
    }
  }

  return (
    <TooltipProvider delayDuration={200}>
      <div className="space-y-1">
        <div
          role="toolbar"
          aria-label="Project tools"
          data-testid={TID.CONTEXT_TOOLS_STRIP}
          className="grid grid-flow-col auto-cols-fr gap-1"
        >
          {items.map(item => {
            const Icon = item.icon
            return (
              <Tooltip key={item.id}>
                <TooltipTrigger asChild>
                  <button
                    type="button"
                    data-testid={item.testId}
                    data-status={item.statusDot ?? 'idle'}
                    aria-label={item.hint}
                    onClick={() => { close(); item.onClick() }}
                    className="relative flex h-8 min-w-0 items-center justify-center gap-1 rounded-lg border border-transparent bg-muted/45 px-1.5 text-muted-foreground transition-colors hover:border-border hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                  >
                    <span className="relative inline-flex shrink-0">
                      <Icon aria-hidden="true" className="h-3.5 w-3.5" />
                      {item.statusDot && (
                        <span
                          aria-hidden="true"
                          className={`absolute -bottom-0.5 -right-0.5 h-1.5 w-1.5 rounded-full ring-2 ring-card ${item.statusDot === 'on' ? 'bg-success' : 'bg-warning'}`}
                        />
                      )}
                    </span>
                    {item.count !== undefined && item.count > 0 && (
                      <span className="text-[10px] font-medium tabular-nums">{item.count}</span>
                    )}
                  </button>
                </TooltipTrigger>
                <TooltipPortal>
                  <TooltipContent className="max-w-72 break-words">{item.hint}</TooltipContent>
                </TooltipPortal>
              </Tooltip>
            )
          })}
          {hasMore && (
            <Tooltip>
              <TooltipTrigger asChild>
                <button
                  ref={triggerRef}
                  type="button"
                  data-testid={TID.CONTEXT_MORE}
                  aria-label="More project tools"
                  aria-haspopup="menu"
                  aria-expanded={open}
                  onClick={toggleMore}
                  className={`relative flex h-8 min-w-0 items-center justify-center rounded-lg border px-1.5 transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring ${open ? 'border-border bg-muted text-foreground' : 'border-transparent bg-muted/45 text-muted-foreground hover:border-border hover:bg-muted hover:text-foreground'}`}
                >
                  <MoreHorizontal aria-hidden="true" className="h-3.5 w-3.5" />
                </button>
              </TooltipTrigger>
              <TooltipPortal>
                <TooltipContent className="max-w-72 break-words">More tools</TooltipContent>
              </TooltipPortal>
            </Tooltip>
          )}
        </div>
        {attentionNote && (
          <p className="truncate px-1 text-[11px] text-warning">{attentionNote}</p>
        )}
      </div>
      {position && createPortal(
        <div
          ref={panelRef}
          role="menu"
          aria-label="More project tools"
          data-theme-surface="popover"
          style={position}
          className="fixed z-[100] w-52 max-h-[calc(100dvh-16px)] overflow-y-auto rounded-lg border border-border bg-popover p-1 text-popover-foreground shadow-lg"
        >
          {overflowItems.map(item => {
            const Icon = item.icon
            return (
              <button
                key={item.id}
                type="button"
                role="menuitem"
                onClick={() => { close(); item.onClick() }}
                className="flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-xs text-popover-foreground hover:bg-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
              >
                <Icon aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
                <span className="min-w-0 flex-1 truncate">{item.label}</span>
                {item.detail && <span className="shrink-0 text-[11px] tabular-nums text-muted-foreground">{item.detail}</span>}
              </button>
            )
          })}
          {overflowItems.length > 0 && onSearchAllTools && <div className="my-1 border-t border-border" />}
          {onSearchAllTools && (
            <button
              type="button"
              role="menuitem"
              data-testid={TID.CONTEXT_ALL_TOOLS}
              aria-label="Search all tools"
              onClick={() => { close(); onSearchAllTools() }}
              className="flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-xs text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
            >
              <Search aria-hidden="true" className="h-3.5 w-3.5 shrink-0" />
              <span className="min-w-0 flex-1 truncate">Search all tools</span>
              <kbd className="shrink-0 rounded border border-border px-1.5 py-0.5 text-[10px]">{shortcutLabel}</kbd>
            </button>
          )}
        </div>,
        document.body,
      )}
    </TooltipProvider>
  )
}
