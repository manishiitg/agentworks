import { Monitor } from 'lucide-react'
import { TID } from '../../testids'

/** Which browser the open chat's agent uses, always in view (owner, 11 Dec, #7022). The server names it; a machine has none. */
export function WorkContextBrowser({ detail, note, hint, onClick }: { detail: string; note?: string; hint?: string; onClick?: () => void }) {
  const body = <>
    <span className="flex items-center gap-2 text-xs text-foreground/85">
      <Monitor aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
      <span className="shrink-0">Browser</span>
      <span title={hint} className="min-w-0 flex-1 truncate text-right text-[11px] text-muted-foreground">{detail}</span>
    </span>
    {note && note !== detail && <span className="mt-0.5 block text-[11px] leading-4 text-muted-foreground">{note}</span>}
  </>
  const className = 'mb-1 block w-full rounded-md px-1.5 py-1 text-left'
  return onClick
    ? <button type="button" data-testid={TID.CONTEXT_BROWSER} onClick={onClick} className={`${className} hover:bg-background/40 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring`}>{body}</button>
    : <div data-testid={TID.CONTEXT_BROWSER} className={className}>{body}</div>
}
