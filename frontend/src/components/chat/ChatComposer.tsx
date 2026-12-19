import { forwardRef, useEffect, useState, type HTMLAttributes, type ReactNode, type FormEventHandler } from 'react'
import { FileText, Paperclip, Send, X } from 'lucide-react'
import { LoadingIndicator } from '../ui/LoadingIndicator'
import { Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from '../ui/tooltip'
import { Button, type ButtonProps } from '../ui/Button'
import { Textarea } from '../ui/Textarea'
import { cn } from '../../lib/utils'
import { TID } from '../../testids'

/** Shared composer presentation. Crew and Code use the default variant. */
export const PRODUCT_COMPOSER_BAND_CLASS = 'border-t border-border bg-background py-1.5 shadow-[0_-8px_24px_rgba(15,23,42,0.08)]'
export const PRODUCT_COMPOSER_CARD_CLASS = 'relative space-y-0.5 rounded-[var(--aw-composer-radius,1rem)] border border-border bg-surface-composer px-1.5 py-0.5 [box-shadow:var(--aw-composer-shadow)] transition-colors duration-150 focus-within:border-ring max-md:rounded-[26px] max-md:border-input max-md:px-2 max-md:py-1'

export function ChatComposerBand({ product = false, className, ...props }: HTMLAttributes<HTMLDivElement> & { product?: boolean }) {
  return <div
    data-theme-surface="composer-band"
    data-product-chat-input={product || undefined}
    className={cn(product ? PRODUCT_COMPOSER_BAND_CLASS : 'space-y-1', className)}
    {...props}
  />
}

export type ChatComposerState = 'idle' | 'typing' | 'working' | 'recording' | 'dragging'

export function ChatComposerArea({ product = false, className, ...props }: HTMLAttributes<HTMLDivElement> & { product?: boolean }) {
  return <div
    data-tour="chat-input-area"
    data-testid="tour-chat-input-area"
    data-theme-composer-dock=""
    className={cn('min-w-0 px-2 sm:pl-3 sm:pr-2 pb-[env(safe-area-inset-bottom)]', product ? 'py-1.5' : 'pt-1 pb-2', 'max-md:px-2.5 max-md:pt-2 max-md:pb-[max(0.625rem,env(safe-area-inset-bottom))]', className)}
    {...props}
  />
}

export function ChatComposerCard({ product = false, composerState = 'idle', className, ...props }: HTMLAttributes<HTMLDivElement> & { product?: boolean; composerState?: ChatComposerState }) {
  return <div
    data-theme-surface="composer"
    data-chat-composer-card
    data-theme-composer-state={composerState}
    className={cn(product
      ? PRODUCT_COMPOSER_CARD_CLASS
      : 'relative space-y-1 rounded-[var(--aw-composer-radius,0.75rem)] border border-border bg-surface-composer p-1.5 [box-shadow:var(--aw-composer-shadow)] transition focus-within:border-ring', className)}
    {...props}
  />
}

export const ChatComposerTextarea = forwardRef<HTMLTextAreaElement, React.ComponentProps<'textarea'> & { product?: boolean }>(
  ({ product = false, className, ...props }, ref) => <Textarea
    ref={ref}
    data-testid={TID.COMPOSER_INPUT}
    // Outer [data-chat-composer-card] owns composer borders and :focus-within styling; omit data-theme-control so theme [data-theme-control]:focus-visible rules never outline the inner textarea (#7199).
    data-theme-control={undefined}
    name={props.name ?? 'composer-input'}
    aria-label={props['aria-label'] ?? 'Message'}
    rows={1}
    // A message box, not a form field: no AutoFill bar (keys, cards, places) above the phone keyboard.
    autoComplete="off"
    autoCorrect="on"
    enterKeyHint="send"
    className={cn(product ? '!min-h-[32px] max-h-[100px] !border-0 !bg-transparent !px-1.5 !py-1 text-foreground !shadow-none focus-visible:!outline-none focus-visible:!ring-0 placeholder:text-muted-foreground resize-none overflow-y-auto leading-[1.3]' : '!min-h-[36px] max-h-[100px] !border-0 !bg-transparent !py-1.5 !px-2 !shadow-none focus-visible:!outline-none focus-visible:!ring-0 resize-none overflow-y-auto leading-[1.3]', 'text-base placeholder:text-base md:text-sm md:placeholder:text-sm', className)}
    {...props}
  />,
)
ChatComposerTextarea.displayName = 'ChatComposerTextarea'

export const ChatComposerSendButton = forwardRef<HTMLButtonElement, ButtonProps & { product?: boolean }>(
  ({ product = false, className, children, disabled, ...props }, ref) => <Button
    ref={ref}
    data-testid={TID.COMPOSER_SEND}
    data-disabled={disabled ? 'true' : undefined}
    disabled={disabled}
    data-theme-action="send"
    size="icon"
    className={cn('h-7 w-7 rounded-[var(--aw-send-radius,0.375rem)] p-0', product && 'bg-violet-600 text-primary-foreground hover:bg-violet-500', className)}
    {...props}
  >{children ?? <Send className="h-3.5 w-3.5" />}</Button>,
)
ChatComposerSendButton.displayName = 'ChatComposerSendButton'

export function ChatComposerControls({ className, ...props }: HTMLAttributes<HTMLDivElement>) {
  return <div data-theme-composer-controls="" data-theme-composer-toolbar="" className={cn('flex min-w-0 max-md:flex-nowrap md:flex-wrap justify-between items-center gap-x-1 gap-y-1 max-md:gap-x-1.5 max-md:pt-0.5 md:[&_button]:min-h-7 md:[&_button]:min-w-7 md:[&_button>svg]:!h-3 md:[&_button>svg]:!w-3 max-md:[&_button]:min-h-10 max-md:[&_button]:min-w-10 max-md:[&_button>svg]:!h-5 max-md:[&_button>svg]:!w-5', className)} {...props} />
}

/** Conservative fast-path check for single-line typing: when the textarea is
 * already at its 1-line floor, the text is single-line ASCII, and the character
 * count stays safely under the line capacity at the cached width, skip reading
 * scrollHeight/clientHeight (which otherwise forces a synchronous layout reflow
 * on every keystroke). Falls back to full measurement whenever cachedWidth <= 0
 * (before initial layout or in non-layout test environments). */
export function canSkipSingleLineResize(
  textarea: HTMLTextAreaElement,
  text: string,
  product = false,
  cachedWidth = 0,
): boolean {
  if (cachedWidth <= 0) return false
  if (text.includes('\n') || text.includes('\r')) return false
  // Non-ASCII characters (CJK, emoji) can exceed the conservative Latin width bound; measure normally.
  if (/[^\x20-\x7e]/.test(text)) return false
  const floor = product ? 32 : 36
  const currentPx = Number.parseFloat(textarea.style.height) || 0
  if (currentPx !== floor) return false
  // Reserve 24px for horizontal padding + caret slack and 13px/char upper bound (even wide glyphs like 'W' at 14px).
  const safeSingleLineChars = Math.max(0, Math.floor((cachedWidth - 24) / 13))
  return text.length <= safeSingleLineChars
}

/** Auto-size the composer textarea between its 1-line floor and 100px cap without
 * triggering a per-keystroke height='auto' flex reflow on the transcript above (#7023). */
export function resizeChatComposerTextarea(
  textarea: HTMLTextAreaElement,
  product = false,
  options?: { allowShrink?: boolean },
): void {
  // One line of text plus the textarea's own padding: no spare blank line under an empty box.
  const floor = product ? 32 : 36
  const max = 100
  const currentPx = Number.parseFloat(textarea.style.height) || 0
  const overflows = textarea.scrollHeight > textarea.clientHeight
  // 1. Single-line floor and fits: nothing to do.
  if (currentPx === floor && !overflows) return
  // 2. Already capped at max height and still overflowing (e.g. 5+ lines): height cannot change.
  if (currentPx >= max && overflows) return
  // 3. Content grew past current height below cap: expand directly without collapsing to 'auto'.
  if (overflows && currentPx > 0 && currentPx < max) {
    const next = `${Math.min(Math.max(textarea.scrollHeight, floor), max)}px`
    if (textarea.style.height !== next) textarea.style.height = next
    return
  }
  // 4. Typing forward on lines 2–4 without wrapping: height cannot shrink, skip re-measure.
  if (options?.allowShrink === false && currentPx >= floor && !overflows) return

  // Shrink or initial re-measure: lock the immediate wrapper's outer height during the
  // synchronous 'auto' probe so the flex column above (ChatArea / Virtuoso) never jumps.
  const parent = textarea.parentElement
  const lockHeight = parent && currentPx > 0 ? parent.getBoundingClientRect().height : 0
  const prevParentHeight = parent?.style.height ?? ''
  const prevParentOverflow = parent?.style.overflow ?? ''
  const savedScrollTop = textarea.scrollTop
  if (parent && lockHeight > 0) {
    parent.style.height = `${lockHeight}px`
    parent.style.overflow = 'hidden'
  }
  textarea.style.height = 'auto'
  const next = `${Math.min(Math.max(textarea.scrollHeight, floor), max)}px`
  textarea.style.height = next
  textarea.scrollTop = savedScrollTop
  if (parent && lockHeight > 0) {
    parent.style.height = prevParentHeight
    parent.style.overflow = prevParentOverflow
  }
}

/** One form/card/textarea layout shared by the full ChatInput and API adapters. */
export function ChatComposerForm({ product = false, composerState, className, onSubmit, aboveCard, cardProps, children }: {
  product?: boolean
  composerState?: ChatComposerState
  className?: string
  onSubmit: FormEventHandler<HTMLFormElement>
  aboveCard?: ReactNode
  cardProps?: HTMLAttributes<HTMLDivElement>
  children: ReactNode
}) {
  return <form onSubmit={onSubmit} autoComplete="off" className={cn(product ? 'relative' : 'relative space-y-1', className)}>
    {aboveCard}
    <ChatComposerCard product={product} composerState={composerState} {...cardProps}>{children}</ChatComposerCard>
  </form>
}

/** The message box's paperclip, shared by the chat input and the Ask box under a teammate's agent. */
export function ChatComposerAttachButton({ busy = false, disabled = false, onClick, tip }: { busy?: boolean; disabled?: boolean; onClick: () => void; tip: string }) {
  return <TooltipProvider><Tooltip>
    <TooltipTrigger asChild>
      <Button type="button" variant="outline" size="icon" disabled={disabled || busy} onClick={onClick} className="h-7 w-7 p-0"
        data-theme-action="attach" data-testid={TID.COMPOSER_ATTACH} data-disabled={disabled || busy ? 'true' : undefined} aria-label="Attach files">
        {busy ? <LoadingIndicator className="w-3.5 h-3.5" /> : <Paperclip className="w-3.5 h-3.5" />}
      </Button>
    </TooltipTrigger>
    <TooltipContent><p>{tip}</p></TooltipContent>
  </Tooltip></TooltipProvider>
}

/** Local previews of files in the message box: an image thumbnail or a file icon, with the name; ✕ removes one. */
export function ChatComposerAttachmentTiles({ files, onRemove, dim = false }: { files: File[]; onRemove?: (index: number) => void; dim?: boolean }) {
  const [previews, setPreviews] = useState<(string | undefined)[]>([])
  useEffect(() => {
    const urls = files.map(file => file.type.startsWith('image/') ? URL.createObjectURL(file) : undefined)
    setPreviews(urls)
    return () => { urls.forEach(url => { if (url) URL.revokeObjectURL(url) }) }
  }, [files])
  return <div data-theme-composer-attachments="" className="flex gap-2 overflow-x-auto pt-1">
    {files.map((file, index) => <div key={`${file.name}-${index}`} title={file.name}
      className="relative flex h-24 w-24 shrink-0 items-center justify-center overflow-hidden rounded-xl border border-border bg-muted">
      {previews[index] ? <img src={previews[index]} alt={file.name} className={cn('h-full w-full object-cover', dim && 'opacity-60')} /> : <FileText aria-hidden="true" className="h-6 w-6 text-muted-foreground" />}
      <span className="absolute inset-x-0 bottom-0 truncate bg-background/95 px-1.5 py-1 text-[10px] text-foreground">{file.name}</span>
      {onRemove && <button type="button" aria-label={`Remove ${file.name}`} onClick={() => onRemove(index)}
        className="absolute right-1 top-1 grid h-5 w-5 place-items-center rounded-full border border-border bg-background/95 text-foreground hover:bg-muted"><X className="h-3 w-3" aria-hidden="true" /></button>}
    </div>)}
  </div>
}
