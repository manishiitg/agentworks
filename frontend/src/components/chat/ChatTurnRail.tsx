import React, { memo, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { ArrowUp, Bookmark, GitFork, Loader2 } from 'lucide-react'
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
  revealed?: boolean
  hasOlder?: boolean
  loadingOlder?: boolean
  onLoadOlder?: () => void
  onJumpToTurn: (entry: ChatTurnRailEntry) => void
  onForkFromTurn?: (entry: ChatTurnRailEntry) => void | Promise<void>
  forkingFromTurn?: boolean
  savedPoints?: ReadonlySet<string>
  onToggleSavePoint?: (savedKey: string) => void
}

const POPOVER_CLOSE_DELAY_MS = 120
const POPOVER_ESTIMATED_HEIGHT_PX = 136
const POPOVER_EDGE_PADDING_PX = 12

function tickWidthPx(distance: number | null, isVisible: boolean, isSaved: boolean): number {
  if (distance === 0) return 16
  if (distance === 1) return 12
  if (distance === 2) return 9
  if (isVisible || isSaved) return 8
  return 6
}

export const ChatTurnRail = memo(function ChatTurnRail({
  turns,
  visibleRange,
  scopeKey,
  revealed = false,
  hasOlder = false,
  loadingOlder = false,
  onLoadOlder,
  onJumpToTurn,
  onForkFromTurn,
  forkingFromTurn = false,
  savedPoints: controlledSavedPoints,
  onToggleSavePoint,
}: ChatTurnRailProps) {
  const containerRef = useRef<HTMLDivElement | null>(null)
  const listRef = useRef<HTMLDivElement | null>(null)
  const tickRefs = useRef<Array<HTMLButtonElement | null>>([])
  const closeTimerRef = useRef<number | null>(null)
  const [activeIndex, setActiveIndex] = useState<number | null>(null)
  const [railHovered, setRailHovered] = useState(false)
  const [focusWithin, setFocusWithin] = useState(false)
  const [popoverTop, setPopoverTop] = useState<number>(POPOVER_EDGE_PADDING_PX)
  const [localSavedPoints, setLocalSavedPoints] = useState<Set<string>>(() => loadSavedTurnPoints(scopeKey))
  const controlled = controlledSavedPoints !== undefined
  const savedPoints = controlledSavedPoints ?? localSavedPoints

  useEffect(() => {
    if (!controlled) {
      setLocalSavedPoints(loadSavedTurnPoints(scopeKey))
    }
    setActiveIndex(null)
  }, [controlled, scopeKey])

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

  const primaryVisibleIndex = useMemo(() => {
    if (visibleTurns.size === 0) return -1
    let last = -1
    for (const idx of visibleTurns) last = idx
    return last
  }, [visibleTurns])

  // Keep the currently visible turn centered inside the compact rail scroll
  // window while the user is not hovering/inspecting the rail.
  useEffect(() => {
    if (activeIndex !== null || primaryVisibleIndex < 0) return
    const list = listRef.current
    const tick = tickRefs.current[primaryVisibleIndex]
    if (!list || !tick || list.scrollHeight <= list.clientHeight) return
    const target = tick.offsetTop - list.clientHeight / 2 + tick.offsetHeight / 2
    list.scrollTop = Math.max(0, Math.min(list.scrollHeight - list.clientHeight, target))
  }, [activeIndex, primaryVisibleIndex, turns.length])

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
    if (onToggleSavePoint) {
      onToggleSavePoint(entry.savedKey)
      return
    }
    setLocalSavedPoints(current => toggleSavedTurnPoint(scopeKey, entry.savedKey, current))
  }, [onToggleSavePoint, scopeKey])

  const handleJump = useCallback((entry: ChatTurnRailEntry) => {
    cancelPendingClose()
    setActiveIndex(null)
    onJumpToTurn(entry)
  }, [cancelPendingClose, onJumpToTurn])

  const handleFork = useCallback((entry: ChatTurnRailEntry) => {
    if (!onForkFromTurn || !entry.canFork || forkingFromTurn) return
    cancelPendingClose()
    setActiveIndex(null)
    void onForkFromTurn(entry)
  }, [cancelPendingClose, forkingFromTurn, onForkFromTurn])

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
  const showForkAction = Boolean(onForkFromTurn && activeTurn?.canFork)
  const scrollableCluster = turns.length > 14
  const suppressPopover = isCaptureMode()
  const isRevealed = Boolean(revealed || railHovered || focusWithin || activeIndex !== null)

  return (
    <div
      ref={containerRef}
      data-testid={TID.CHAT_TURN_RAIL}
      data-theme-surface="turn-rail"
      data-revealed={isRevealed ? 'true' : 'false'}
      aria-label="Jump to message"
      role="navigation"
      className="pointer-events-none absolute inset-y-0 right-0 z-20 hidden w-5 flex-col items-end justify-center md:flex"
    >
      <div
        className={`flex max-h-[min(240px,46%)] flex-col items-end transition-opacity duration-200 ease-out ${isRevealed ? 'pointer-events-auto opacity-100' : 'pointer-events-none opacity-0'}`}
        onMouseEnter={() => {
          cancelPendingClose()
          setRailHovered(true)
        }}
        onMouseLeave={() => {
          setRailHovered(false)
          scheduleClose()
        }}
        onFocus={() => {
          cancelPendingClose()
          setFocusWithin(true)
        }}
        onBlur={event => {
          if (!event.currentTarget.contains(event.relatedTarget as Node | null)) {
            setFocusWithin(false)
            scheduleClose()
          }
        }}
      >
        {hasOlder && onLoadOlder && (
          <button
            type="button"
            data-testid={TID.CHAT_TURN_RAIL_OLDER}
            disabled={loadingOlder}
            onClick={onLoadOlder}
            aria-label={loadingOlder ? 'Loading older messages' : 'Load older messages'}
            title={loadingOlder ? 'Loading older messages…' : 'Load older messages'}
            className="mb-1 flex h-3.5 w-3.5 shrink-0 items-center justify-center rounded text-muted-foreground transition-colors hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-primary disabled:cursor-wait disabled:opacity-60"
          >
            {loadingOlder ? <Loader2 className="h-2.5 w-2.5 animate-spin" aria-hidden="true" /> : <ArrowUp className="h-2.5 w-2.5" aria-hidden="true" />}
          </button>
        )}

        <div
          ref={listRef}
          className={`no-scrollbar flex flex-col items-end gap-1.5 overflow-y-auto overflow-x-visible py-2 ${scrollableCluster ? '[mask-image:linear-gradient(to_bottom,transparent,black_12px,black_calc(100%-12px),transparent)]' : ''}`}
        >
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
                  ? 'bg-foreground/80'
                  : 'bg-muted-foreground/35'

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
                className="group flex w-5 shrink-0 items-center justify-end rounded-sm py-[2px] pr-1 focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-primary"
              >
                <span
                  className={`block rounded-full transition-[width,background-color] duration-150 ease-out ${isHovered ? 'h-[2.5px]' : 'h-[2px]'} ${barColorClass}`}
                  style={{ width: `${width}px` }}
                />
              </button>
            )
          })}
        </div>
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
          className="pointer-events-auto absolute right-6 z-30 w-80 max-w-[min(22rem,calc(100vw-8rem))] rounded-xl border border-border bg-popover p-3 text-left text-popover-foreground shadow-lg"
        >
          <div className="flex items-start gap-2">
            <button
              type="button"
              onClick={() => handleJump(activeTurn)}
              className="min-w-0 flex-1 rounded-sm text-left focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-primary"
            >
              <div className="truncate text-[13px] font-semibold leading-5 text-foreground">
                {activeTurn.prompt}
              </div>
              <p className="mt-1 line-clamp-3 text-xs leading-[18px] text-muted-foreground">
                {activeTurn.replyPreview || 'No reply yet'}
              </p>
            </button>
            <div className="flex shrink-0 items-center gap-0.5">
              {showForkAction && (
                <button
                  type="button"
                  data-testid={TID.CHAT_TURN_RAIL_FORK}
                  disabled={forkingFromTurn}
                  aria-label="Fork from here"
                  title="Fork from here"
                  onClick={event => {
                    event.stopPropagation()
                    handleFork(activeTurn)
                  }}
                  className="rounded-md p-1 text-muted-foreground transition-colors hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-primary disabled:cursor-wait disabled:opacity-50"
                >
                  {forkingFromTurn ? <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" /> : <GitFork className="h-3.5 w-3.5" aria-hidden="true" />}
                </button>
              )}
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
                className={`rounded-md p-1 transition-colors hover:bg-muted focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-primary ${activeSaved ? 'text-primary' : 'text-muted-foreground hover:text-foreground'}`}
              >
                <Bookmark className={`h-3.5 w-3.5 ${activeSaved ? 'fill-current' : ''}`} aria-hidden="true" />
              </button>
            </div>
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
