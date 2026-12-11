import { formatTokens } from '../../utils/formatTokens'

/** The one context bar: how full a chat is: neutral, amber past 75%, red past 90% (owner, 22 Nov: red at 16% read as a warning). Used by the chat box chip, the model menu and the transcript footer. */
export function ContextMeter({ used, windowTokens, autoCompactAt, className = '', decorative = false }: { used: number; windowTokens: number; autoCompactAt?: number; className?: string; decorative?: boolean }) {
  const percent = Math.min(100, Math.round((used / windowTokens) * 100))
  const tickPercent = autoCompactAt && windowTokens > 0 && autoCompactAt > 0 && autoCompactAt < windowTokens
    ? Math.min(98, Math.max(2, (autoCompactAt / windowTokens) * 100))
    : 0
  const fillClass = `block h-full rounded-full ${percent > 90 ? 'bg-diff-del' : percent > 75 ? 'bg-amber-500' : 'bg-muted-foreground/60'}`
  return <span className={`relative block h-1 rounded-full bg-muted ${tickPercent ? 'overflow-visible' : 'overflow-hidden'} ${className}`}
    {...(decorative ? { 'aria-hidden': true } : { role: 'meter', 'aria-label': 'Context used', 'aria-valuemin': 0, 'aria-valuemax': windowTokens, 'aria-valuenow': used })}>
    <span className="block h-full w-full overflow-hidden rounded-full">
      <span className={fillClass} style={{ width: `${Math.max(percent, 2)}%` }} />
    </span>
    {tickPercent > 0 && <span aria-hidden="true" title={`Auto-compacts around ${formatTokens(autoCompactAt!)}`} className="absolute -bottom-0.5 -top-0.5 w-0.5 rounded-[1px] bg-foreground/55" style={{ left: `${tickPercent}%` }} />}
  </span>
}
