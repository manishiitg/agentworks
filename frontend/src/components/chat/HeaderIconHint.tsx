import type { ReactElement } from 'react'
import { Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from '../ui/tooltip'

// Enlarge only the glyph: the button stays put as the anchor for its dialog.
export function HeaderIconHint({ label, heading = label, description, children }: {
  label: string; heading?: string; description: string; children: ReactElement
}) {
  return <TooltipProvider delayDuration={150}>
    <Tooltip>
      <TooltipTrigger asChild aria-label={label}
        className="motion-safe:[&>svg]:transition-[width,height] hover:[&>svg]:size-[18px] focus-visible:[&>svg]:size-[18px]">
        {children}
      </TooltipTrigger>
      <TooltipContent side="bottom" sideOffset={8} collisionPadding={8}
        className="w-72 max-w-[calc(100vw-1rem)] break-words rounded-xl px-4 py-3 text-left">
        <span className="block text-base font-semibold leading-5">{heading}</span>
        <span className="mt-1 block text-sm leading-5 text-muted-foreground">{description}</span>
      </TooltipContent>
    </Tooltip>
  </TooltipProvider>
}
