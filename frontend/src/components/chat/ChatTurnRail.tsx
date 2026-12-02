import React, { memo, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { ArrowUp, Bookmark, Loader2 } from 'lucide-react'
import { TID } from '../../testids'
import { isCaptureMode } from '../../utils/captureMode'
import {
  loadSavedTurnPoints,
  toggleSavedTurnPoint,
  visibleTurnIndices,
  type ChatTurnRailEntry,
  type VisibleIndexRange,
} from '../../utils/chatTurnRail'

export interface ChatTurnRailProps {
  turns: readonly ChatTurnRailEntry[]
  visibleRange: VisibleIndexRange | null
  scopeKey: string
  hasOlder?: boolean
  loadingOlder?: boolean
  onLoadOlder?: () => void
  onJumpToTurn: (entry: ChatTurnRailEntry) => void
}

const POPOVER_CLOSE_DELAY_MS = 120
const POPOVER_ESTIMATED_HEIGHT_PX = 132
const POPOVER_EDGE_PADDING_PX = 12

function tickWidthPx(distance: number | null, isVisible: boolean, isSaved: boolean): number {
  if (distance === 0) return 26
  if (distance === 1) return 20
  if (distance === 2) return 15
  if (isVisible || isSaved) return 14
  return 11
}

export const ChatTurnRail = memo(function ChatTurnRail({
  turns,
  visibleRange,
  scopeKey,
  hasOlder = false,
  loadingOlder = false,
  onLoadOlder,
  onJumpToTurn,
}: ChatTurnRailProps) {
  const containerRef = useRef<HTMLDivElement | null>(null)
  const tickRefs = useRef<Array<HTMLButtonElement | null>>([])
  const closeTimerRef = useRef<number | null>(null)
  const [activeIndex, setActiveIndex] = useState<number | null>(null)
  const [popoverTop, setPopoverTop] = useState<number>(POPOVER_EDGE_PADDING_PX)
  const [savedPoints, setSavedPoints] = useState<Set<string>>(() => loadSavedTurnPoints(scopeKey))

  useEffect(() => {
    setSavedPoints(loadSavedTurnPoints(scopeKey))
    setActiveIndex(null)
  }, [scopeKey])

  useEffect(() => () => {
    if (closeTimerRef.current !== null) window.clearTimeout(closeTimerRef.current)
  }, [])

  // Keep active index bounded if the turn list shrinks (e.g. after rewind/reset).
  useEffect(() => {
    if (activeIndex !== null && activeIndex >= turns.length) {
      setActiveIndex(null)
    }
  }, [activeIndex, turns.length])

  const visibleTurns = useMemo(
    () => visibleTurnIndices(turns, visibleRange),
    [turns, visibleRange],
  )

  const cancelPendingClose = useCallback(() => {
    if (closeTimerRef.current !== null) {
      window.clearTimeout(closeTimerRef.current)
      closeTimerRef.current = null
    }
  }, [])

  const scheduleClose = useCallback(() => {
    cancelPendingClose()
    closeTimerRef.current = window.setTimeout(() => {
      closeTimerRef.current = null
      setActiveIndex(null)
    }, POPOVER_CLOSE_DELAY_MS)
  }, [cancelPendingClose])

  const positionPopoverForTick = useCallback((index: number) => {
    const container = containerRef.current
    const tick = tickRefs.current[index]
    if (!container || !tick) return
    const containerRect = container.getBoundingClientRect()
    const tickRect = tick.getBoundingClientRect()
    const tickCenterY = tickRect.top - containerRect.top + tickRect.height / 2
    const maxTop = Math.max(POPOVER_EDGE_PADDING_PX, containerRect.height - POPOVER_ESTIMATED_HEIGHT_PX - POPOVER_EDGE_PADDING_PX)
    const desiredTop = tickCenterY - POPOVER_ESTIMATED_HEIGHT_PX / 2
    setPopoverTop(Math.max(POPOVER_EDGE_PADDING_PX, Math.min(maxTop, desiredTop)))
  }, [])

  const openForIndex = useCallback((index: number) => {
    cancelPendingClose()
    setActiveIndex(index)
    positionPopoverForTick(index)
  }, [cancelPendingClose, positionPopoverForTick])

  const handleToggleSave = useCallback((entry: ChatTurnRailEntry) => {
    setSavedPoints(current => toggleSavedTurnPoint(scopeKey, entry.savedKey, current))
  }, [scopeKey])

  const handleJump = useCallback((entry: ChatTurnRailEntry) => {
    cancelPendingClose()
    setActiveIndex(null)
    onJumpToTurn(entry)
  }, [cancelPendingClose, onJumpToTurn])

  const handleTickKeyDown = useCallback((event: React.KeyboardEvent<HTMLButtonElement>, index: number) => {
    if (event.key === 'ArrowDown') {
      event.preventDefault()
      const next = Math.min(turns.length - 1, index + 1)
      tickRefs.current[next]?.focus()
      openForIndex(next)
    } else if (event.key === 'ArrowUp') {
      event.preventDefault()
      const prev = Math.max(0, index - 1)
      tickRefs.current[prev]?.focus()
      openForIndex(prev)
    } else if (event.key === 'Escape') {
      event.preventDefault()
      cancelPendingClose()
      setActiveIndex(null)
    }
  }, [cancelPendingClose, openForIndex, turns.length])

  const activeTurn = activeIndex !== null ? turns[activeIndex] ?? null : null
  const activeSaved = activeTurn ? savedPoints.has(activeTurn.savedKey) : false
  const compactTicks = turns.length > 22
  const suppressPopover = isCaptureMode()

  return (
    <div
      ref={containerRef}
      data-testid={TID.CHAT_TURN_RAIL}
      aria-label="Jump to message"
      role="navigation"
      className="pointer-events-none absolute inset-y-0 left-0 z-20 hidden w-8 flex-col justify-center md:flex"
    >
      <div
        className={`pointer-events-auto flex max-h-[calc(100%-24px)] flex-col items-start overflow-y-auto py-2 pl-1.5 pr-1 [scrollbar-width:none] [&::-webkit-scrollbar]:hidden ${compactTicks ? 'gap-0.5' : 'gap-1'}`}
        onMouseLeave={scheduleClose}
      >
        {hasOlder && onLoadOlder && (
          <button
            type="button"
            data-testid={TID.CHAT_TURN_RAIL_OLDER}
            disabled={loadingOlder}
            onClick={onLoadOlder}
            aria-label={loadingOlder ? 'Loading older messages' : 'Load older messages'}
            title={loadingOlder ? 'Loading older messages…' : 'Load older messages'}
            className="mb-1 flex h-5 w-5 shrink-0 items-center justify-center rounded text-muted-foreground transition-colors hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-primary disabled:cursor-wait disabled:opacity-60"
          >
            {loadingOlder ? <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" /> : <ArrowUp className="h-3 w-3" aria-hidden="true" />}
          </button>
        )}

        {turns.map((turn, index) => {
          const isVisible = visibleTurns.has(index)
          const isSaved = savedPoints.has(turn.savedKey)
          const distance = activeIndex === null ? null : Math.abs(index - activeIndex)
          const width = tickWidthPx(distance, isVisible, isSaved)
          const isHovered = distance === 0

          const barColorClass = isSaved
            ? isHovered
              ? 'bg-primary'
              : 'bg-primary/85'
            : isHovered
              ? 'bg-foreground'
              : isVisible
                ? 'bg-foreground/75'
                : 'bg-muted-foreground/40'

          const labelPrefix = isSaved ? `Saved point · Turn ${turn.turnNumber}` : `Turn ${turn.turnNumber}`

          return (
            <button
              key={turn.key}
              ref={node => { tickRefs.current[index] = node }}
              type="button"
              data-testid={TID.CHAT_TURN_RAIL_TICK}
              data-id={turn.savedKey}
              data-active={isVisible ? 'true' : 'false'}
              data-saved={isSaved ? 'true' : 'false'}
              aria-label={`${labelPrefix}: ${turn.prompt.slice(0, 80)}`}
              onMouseEnter={() => openForIndex(index)}
              onFocus={() => openForIndex(index)}
              onBlur={scheduleClose}
              onKeyDown={event => handleTickKeyDown(event, index)}
              onClick={() => handleJump(turn)}
              className={`group flex w-7 shrink-0 items-center rounded-sm focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-primary ${compactTicks ? 'py-[3px]' : 'py-[4px]'}`}
            >
              <span
                className={`block rounded-full transition-[width,background-color] duration-150 ease-out ${isHovered ? 'h-[2.5px]' : 'h-[2px]'} ${barColorClass}`}
                style={{ width: `${width}px` }}
              />
            </button>
          )
        })}
      </div>

      {activeTurn && !suppressPopover && (
        <div
          data-testid={TID.CHAT_TURN_RAIL_POPOVER}
          data-theme-surface="popover"
          role="region"
          aria-label="Message preview"
          style={{ top: `${popoverTop}px` }}
          onMouseEnter={cancelPendingClose}
          onMouseLeave={scheduleClose}
          onFocus={cancelPendingClose}
          onBlur={event => {
            if (!event.currentTarget.contains(event.relatedTarget as Node | null)) {
              scheduleClose()
            }
          }}
          className="pointer-events-auto absolute left-9 z-30 w-80 max-w-[min(22rem,calc(100vw-8rem))] rounded-xl border border-border bg-popover p-3 text-left text-popover-foreground shadow-lg"
        >
          <div className="flex items-start gap-2">
            <button
              type="button"
              onClick={() => handleJump(activeTurn)}
              className="min-w-0 flex-1 text-left focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-primary rounded-sm"
            >
              <div className="truncate text-[13px] font-semibold leading-5 text-foreground">
                {activeTurn.prompt}
              </div>
              <p className="mt-1 line-clamp-3 text-xs leading-[18px] text-muted-foreground">
                {activeTurn.replyPreview || 'No reply yet'}
              </p>
            </button>
            <button
              type="button"
              data-testid={TID.CHAT_TURN_RAIL_SAVE}
              aria-label={activeSaved ? 'Remove saved point' : 'Save point'}
              aria-pressed={activeSaved}
              title={activeSaved ? 'Remove saved point' : 'Save point'}
              onClick={event => {
                event.stopPropagation()
                handleToggleSave(activeTurn)
              }}
              className={`shrink-0 rounded-md p-1 transition-colors hover:bg-muted focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-primary ${activeSaved ? 'text-primary' : 'text-muted-foreground hover:text-foreground'}`}
            >
              <Bookmark className={`h-3.5 w-3.5 ${activeSaved ? 'fill-current' : ''}`} aria-hidden="true" />
            </button>
          </div>
          <div className="mt-2 flex items-center justify-between gap-2 text-[10px] text-muted-foreground">
            <span className="flex items-center gap-1.5 tabular-nums">
              {activeTurn.timestamp && <span>{activeTurn.timestamp}</span>}
              {activeSaved && <span className="font-medium text-primary">Saved</span>}
            </span>
            <span>Click to jump</span>
          </div>
        </div>
      )}
    </div>
  )
})
