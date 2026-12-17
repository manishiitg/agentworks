import type { ReactElement } from 'react'
import { Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from '../ui/tooltip'

// Keep the control itself as the anchor for the existing chat dialogs.
export function HeaderIconHint({ label, children }: { label: string; children: ReactElement }) {
  return <TooltipProvider delayDuration={200}>
    <Tooltip>
      <TooltipTrigger asChild aria-label={label}>{children}</TooltipTrigger>
      <TooltipContent side="bottom" className="max-w-72 break-words text-xs">{label}</TooltipContent>
    </Tooltip>
  </TooltipProvider>
}
