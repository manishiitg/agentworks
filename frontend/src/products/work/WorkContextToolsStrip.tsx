import { Portal as TooltipPortal } from '@radix-ui/react-tooltip'
import type { LucideIcon } from 'lucide-react'
import { Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from '../../components/ui/tooltip'
import { TID } from '../../testids'

export type WorkContextToolItem = {
  id: 'connections' | 'automations' | 'remote' | 'artifacts' | 'brain'
  icon: LucideIcon
  hint: string
  count?: number
  statusDot?: 'on' | 'warn'
  testId: string
  onClick: () => void
}

/**
 * Compact 1-click utility icon strip above Context in the right Project Menu (#5754, #5769, #6657, #7423, #7507).
 * Shows Connections (including Database, Costs & usage, and Settings), Automations, Artifacts —
 * plus Sharing on teammate-shared projects. Remote Control lives at Mac level in the left menu and Settings.
 */
export function WorkContextToolsStrip({
  items,
  attentionNote,
}: {
  items: WorkContextToolItem[]
  attentionNote?: string
}) {
  if (items.length === 0) return null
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
                    onClick={item.onClick}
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
        </div>
        {attentionNote && (
          <p className="truncate px-1 text-[11px] text-warning">{attentionNote}</p>
        )}
      </div>
    </TooltipProvider>
  )
}
