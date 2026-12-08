import React, { createContext, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'

export type MessageContextMenuEntry =
  | {
      kind: 'item'
      id: string
      label: string
      description?: string
      disabled?: boolean
      title?: string
      onSelect: () => void | Promise<void>
    }
  | {
      kind: 'separator'
      id: string
    }

export interface MessageContextMenuRequest {
  x: number
  y: number
  items: MessageContextMenuEntry[]
}

export const MessageContextMenuContext = createContext<((request: MessageContextMenuRequest) => void) | null>(null)

/** Preserve native browser menu on Shift+Right-click or inside editable controls. */
export function shouldBypassMessageContextMenu(event: React.MouseEvent): boolean {
  if (event.shiftKey) return true
  const target = event.target instanceof Element ? event.target : null
  if (!target) return false
  return Boolean(target.closest('input, textarea, select, [contenteditable="true"]'))
}

/** Selected text when the active DOM selection lies entirely inside `container`. */
export function selectedTextWithin(container: HTMLElement | null): string {
  if (!container || typeof window === 'undefined') return ''
  const selection = window.getSelection()
  if (!selection || selection.isCollapsed || selection.rangeCount === 0) return ''
  const anchor = selection.anchorNode
  const focus = selection.focusNode
  if (!anchor || !focus || !container.contains(anchor) || !container.contains(focus)) return ''
  return selection.toString().trim()
}

/** Convert Markdown source to readable plain text for "Copy message". */
export function markdownToPlainText(markdown: string): string {
  return markdown
    .replace(/\r\n/g, '\n')
    .replace(/```[^\n]*\n([\s\S]*?)```/g, (_, code: string) => code.trimEnd())
    .replace(/!\[([^\]]*)\]\([^)]*\)/g, '$1')
    .replace(/\[([^\]]+)\]\([^)]*\)/g, '$1')
    .replace(/`([^`]+)`/g, '$1')
    .replace(/^#{1,6}\s+/gm, '')
    .replace(/^\s*>\s?/gm, '')
    .replace(/(\*\*|__)(.*?)\1/g, '$2')
    .replace(/~~(.*?)~~/g, '$1')
    .replace(/(^|[^\w*])\*([^*\n]+)\*(?!\w)/g, '$1$2')
    .replace(/(^|[^\w_])_([^_\n]+)_(?!\w)/g, '$1$2')
    .replace(/\n{3,}/g, '\n\n')
    .trim()
}

export async function copyTextToClipboard(text: string): Promise<boolean> {
  if (!text) return false
  try {
    if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text)
      return true
    }
  } catch {
    // Fall through to legacy execCommand copy.
  }
  if (typeof document === 'undefined') return false
  const area = document.createElement('textarea')
  area.value = text
  area.setAttribute('readonly', '')
  area.style.position = 'fixed'
  area.style.opacity = '0'
  document.body.appendChild(area)
  area.select()
  let copied = false
  try {
    copied = document.execCommand('copy')
  } catch {
    copied = false
  } finally {
    document.body.removeChild(area)
  }
  return copied
}

const VIEWPORT_MARGIN = 8

export function MessageContextMenuPortal({
  menu,
  onClose,
}: {
  menu: MessageContextMenuRequest | null
  onClose: () => void
}) {
  const menuRef = useRef<HTMLDivElement>(null)
  const [position, setPosition] = useState<{ left: number; top: number }>({ left: 0, top: 0 })

  useLayoutEffect(() => {
    if (!menu) return
    const el = menuRef.current
    const width = el?.offsetWidth || 256
    const height = el?.offsetHeight || 220
    const maxLeft = Math.max(VIEWPORT_MARGIN, window.innerWidth - width - VIEWPORT_MARGIN)
    const maxTop = Math.max(VIEWPORT_MARGIN, window.innerHeight - height - VIEWPORT_MARGIN)
    setPosition({
      left: Math.min(Math.max(VIEWPORT_MARGIN, menu.x), maxLeft),
      top: Math.min(Math.max(VIEWPORT_MARGIN, menu.y), maxTop),
    })
  }, [menu])

  useEffect(() => {
    if (!menu) return
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        event.preventDefault()
        onClose()
        return
      }
      if (event.key !== 'ArrowDown' && event.key !== 'ArrowUp' && event.key !== 'Home' && event.key !== 'End') return
      const el = menuRef.current
      if (!el) return
      const buttons = Array.from(el.querySelectorAll<HTMLButtonElement>('[role="menuitem"]:not(:disabled)'))
      if (buttons.length === 0) return
      event.preventDefault()
      const current = buttons.indexOf(document.activeElement as HTMLButtonElement)
      if (event.key === 'Home') {
        buttons[0].focus()
      } else if (event.key === 'End') {
        buttons[buttons.length - 1].focus()
      } else if (event.key === 'ArrowDown') {
        buttons[current < 0 ? 0 : (current + 1) % buttons.length].focus()
      } else {
        buttons[current <= 0 ? buttons.length - 1 : current - 1].focus()
      }
    }
    const handlePointerDown = (event: MouseEvent) => {
      if (menuRef.current && event.target instanceof Node && menuRef.current.contains(event.target)) return
      onClose()
    }
    const handleDismiss = () => onClose()
    document.addEventListener('keydown', handleKeyDown)
    document.addEventListener('mousedown', handlePointerDown, true)
    document.addEventListener('scroll', handleDismiss, true)
    window.addEventListener('resize', handleDismiss)
    window.addEventListener('blur', handleDismiss)
    return () => {
      document.removeEventListener('keydown', handleKeyDown)
      document.removeEventListener('mousedown', handlePointerDown, true)
      document.removeEventListener('scroll', handleDismiss, true)
      window.removeEventListener('resize', handleDismiss)
      window.removeEventListener('blur', handleDismiss)
    }
  }, [menu, onClose])

  if (!menu || menu.items.length === 0) return null

  return createPortal(
    <div
      ref={menuRef}
      role="menu"
      aria-label="Message actions"
      data-testid="chat-message-context-menu"
      style={{ left: position.left, top: position.top }}
      onContextMenu={event => event.preventDefault()}
      className="fixed z-50 w-64 rounded-xl border border-border bg-popover p-1.5 text-popover-foreground shadow-xl ring-1 ring-border/40"
    >
      {menu.items.map(entry =>
        entry.kind === 'separator' ? (
          <div key={entry.id} role="separator" className="my-1 h-px bg-border/70" />
        ) : (
          <button
            key={entry.id}
            type="button"
            role="menuitem"
            data-testid={`chat-context-${entry.id}`}
            disabled={entry.disabled}
            title={entry.title}
            onClick={() => {
              onClose()
              void entry.onSelect()
            }}
            className="flex w-full flex-col items-start rounded-lg px-2.5 py-1.5 text-left transition-colors hover:bg-muted focus-visible:bg-muted focus-visible:outline-none disabled:cursor-not-allowed disabled:opacity-50"
          >
            <span className="text-[13px] font-medium leading-4 text-popover-foreground">{entry.label}</span>
            {entry.description && (
              <span className="mt-0.5 text-[11px] leading-[15px] text-muted-foreground">{entry.description}</span>
            )}
          </button>
        ),
      )}
    </div>,
    document.body,
  )
}
