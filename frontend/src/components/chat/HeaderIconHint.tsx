import {
  cloneElement,
  memo,
  useCallback,
  useEffect,
  useId,
  useRef,
  useState,
  type FocusEvent,
  type HTMLAttributes,
  type KeyboardEvent,
  type MouseEvent,
  type PointerEvent,
  type ReactElement,
} from 'react'
import { createPortal } from 'react-dom'
import { cn } from '@/lib/utils'

const HOVER_DELAY_MS = 150
const VIEWPORT_PADDING = 8
const SIDE_OFFSET = 8
const TOOLTIP_MAX_WIDTH = 288
const ICON_ENLARGE_CLASS =
  'motion-safe:[&>svg]:transition-[width,height] hover:[&>svg]:size-[18px] focus-visible:[&>svg]:size-[18px]'

type TriggerChildProps = HTMLAttributes<HTMLElement> & {
  'aria-label'?: string
  'aria-describedby'?: string
}

type TooltipCoords = {
  top: number
  left: number
}

function computeTooltipCoords(target: HTMLElement): TooltipCoords {
  const rect = target.getBoundingClientRect()
  const vw = typeof window !== 'undefined' ? window.innerWidth : 1024
  const width = Math.min(TOOLTIP_MAX_WIDTH, Math.max(0, vw - VIEWPORT_PADDING * 2))
  const centered = rect.left + rect.width / 2 - width / 2
  const left = Math.max(VIEWPORT_PADDING, Math.min(centered, vw - width - VIEWPORT_PADDING))
  const top = rect.bottom + SIDE_OFFSET
  return { top, left }
}

// Enlarge only the glyph: the button stays put as the anchor for its dialog.
// Avoids Radix TooltipTrigger `asChild` (SlotClone's unmemoized composeRefs
// detaches/reattaches trigger refs on every parent render and schedules
// synchronous nested-update commits inside the chat header).
export const HeaderIconHint = memo(function HeaderIconHint({
  label,
  heading = label,
  description,
  children,
}: {
  label: string
  heading?: string
  description: string
  children: ReactElement
}) {
  const tooltipId = useId()
  const [coords, setCoords] = useState<TooltipCoords | null>(null)
  const hoverTimerRef = useRef<number | null>(null)

  const clearHoverTimer = useCallback(() => {
    if (hoverTimerRef.current !== null) {
      window.clearTimeout(hoverTimerRef.current)
      hoverTimerRef.current = null
    }
  }, [])

  const close = useCallback(() => {
    clearHoverTimer()
    setCoords(null)
  }, [clearHoverTimer])

  useEffect(() => clearHoverTimer, [clearHoverTimer])

  const childProps = (children.props ?? {}) as TriggerChildProps

  const handleMouseEnter = (event: MouseEvent<HTMLElement>) => {
    childProps.onMouseEnter?.(event)
    clearHoverTimer()
    const target = event.currentTarget
    hoverTimerRef.current = window.setTimeout(() => {
      hoverTimerRef.current = null
      if (target.isConnected) {
        setCoords(computeTooltipCoords(target))
      }
    }, HOVER_DELAY_MS)
  }

  const handleMouseLeave = (event: MouseEvent<HTMLElement>) => {
    childProps.onMouseLeave?.(event)
    close()
  }

  const handleFocus = (event: FocusEvent<HTMLElement>) => {
    childProps.onFocus?.(event)
    clearHoverTimer()
    setCoords(computeTooltipCoords(event.currentTarget))
  }

  const handleBlur = (event: FocusEvent<HTMLElement>) => {
    childProps.onBlur?.(event)
    close()
  }

  const handlePointerDown = (event: PointerEvent<HTMLElement>) => {
    childProps.onPointerDown?.(event)
    close()
  }

  const handleClick = (event: MouseEvent<HTMLElement>) => {
    childProps.onClick?.(event)
    close()
  }

  const handleKeyDown = (event: KeyboardEvent<HTMLElement>) => {
    childProps.onKeyDown?.(event)
    if (event.key === 'Escape') close()
  }

  const trigger = cloneElement(children as ReactElement<TriggerChildProps>, {
    'aria-label': label,
    'aria-describedby': coords ? tooltipId : childProps['aria-describedby'],
    className: cn(ICON_ENLARGE_CLASS, childProps.className),
    onMouseEnter: handleMouseEnter,
    onMouseLeave: handleMouseLeave,
    onFocus: handleFocus,
    onBlur: handleBlur,
    onPointerDown: handlePointerDown,
    onClick: handleClick,
    onKeyDown: handleKeyDown,
  })

  return (
    <>
      {trigger}
      {coords && typeof document !== 'undefined' && createPortal(
        <div
          id={tooltipId}
          role="tooltip"
          data-theme-surface="popover"
          style={{ top: coords.top, left: coords.left }}
          className="pointer-events-none fixed z-[200] w-72 max-w-[calc(100vw-1rem)] break-words rounded-xl border border-border bg-surface-popover px-4 py-3 text-left text-sm text-popover-foreground shadow-md"
        >
          <span className="block text-base font-semibold leading-5">{heading}</span>
          <span className="mt-1 block text-sm leading-5 text-muted-foreground">{description}</span>
        </div>,
        document.body,
      )}
    </>
  )
})
