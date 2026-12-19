import { useEffect, useRef, useState } from 'react'
import { FileText, Globe, LayoutDashboard, ListChecks, MoreHorizontal, PanelRight, PinOff, Terminal as TerminalIcon, Users, Workflow } from 'lucide-react'
import { type SidebarPageKind, type SidebarToolTab } from '../../products/work/sidebarToolTabs'
import { menuItem, nameInput, sidebarHoverRowClass, sidebarRowRadiusClass, sidebarSelectedRowClass } from './sidebarAgentLayout'

function sidebarPageIcon(page: SidebarPageKind) {
  const cls = 'h-3.5 w-3.5 shrink-0 text-muted-foreground'
  switch (page) {
    case 'autopilot': return <ListChecks aria-hidden="true" className={cls} />
    case 'team': return <Users aria-hidden="true" className={cls} />
    case 'workflows': return <Workflow aria-hidden="true" className={cls} />
    case 'dashboard': return <LayoutDashboard aria-hidden="true" className={cls} />
    case 'file': return <FileText aria-hidden="true" className={cls} />
  }
}

/** Pinned left-menu row (Terminal, Browser Preview, or generic Page) sitting above agent rows (#6512, #6619). */
export function SidebarToolTabRow({
  tab,
  active,
  groupNamesList,
  popup,
  unavailableReason,
  onOpen,
  onRename,
  onMove,
  onUnpin,
  onMoveRight,
}: {
  tab: SidebarToolTab
  active: boolean
  groupNamesList: string[]
  popup: boolean
  unavailableReason?: string | null
  onOpen: () => void
  onRename: (name: string) => void
  onMove: (group: string | null) => void
  onUnpin: () => void
  onMoveRight: () => void
}) {
  const [menu, setMenu] = useState(false)
  const [renaming, setRenaming] = useState(false)
  const [draft, setDraft] = useState(tab.title)
  const box = useRef<HTMLDivElement>(null)

  useEffect(() => {
    if (!menu) return
    const close = (event: MouseEvent) => { if (!box.current?.contains(event.target as Node)) setMenu(false) }
    const esc = (event: KeyboardEvent) => { if (event.key === 'Escape') setMenu(false) }
    document.addEventListener('mousedown', close)
    document.addEventListener('keydown', esc)
    return () => {
      document.removeEventListener('mousedown', close)
      document.removeEventListener('keydown', esc)
    }
  }, [menu])

  const commitRename = () => {
    const trimmed = draft.trim()
    if (trimmed && trimmed !== tab.title) {
      onRename(trimmed)
    }
    setRenaming(false)
  }

  const isTerminal = tab.kind === 'terminal'
  const isPreview = tab.kind === 'preview'
  const isPage = tab.kind === 'page'
  const unavailable = Boolean(unavailableReason)
  const metaLabel = isPreview ? (tab.mode === 'localhost' ? 'local' : 'web') : undefined
  const titleHint = unavailableReason
    ? `${tab.title} · ${unavailableReason}`
    : isTerminal
      ? `${tab.title} · Terminal`
      : isPreview
        ? `${tab.title} · ${tab.url}`
        : tab.ref
          ? `${tab.title} · ${tab.ref}`
          : tab.title

  if (renaming) {
    return (
      <form
        className="flex items-center gap-1 px-1 py-0.5"
        onSubmit={event => { event.preventDefault(); commitRename() }}
      >
        <input
          autoFocus
          value={draft}
          aria-label={`Rename ${tab.title}`}
          onChange={e => setDraft(e.target.value)}
          onBlur={commitRename}
          onKeyDown={e => { if (e.key === 'Escape') { e.preventDefault(); setDraft(tab.title); setRenaming(false) } }}
          className={nameInput}
        />
      </form>
    )
  }

  return (
    <div
      ref={box}
      role="listitem"
      data-testid={isPage ? `sidebar-tool-tab-page-${tab.page}` : `sidebar-tool-tab-${tab.kind}`}
      data-tool-tab-id={tab.id}
      data-pin-unavailable={unavailable ? 'true' : undefined}
      className={`group relative ${sidebarRowRadiusClass} ${active ? sidebarSelectedRowClass : sidebarHoverRowClass}`}
    >
      <div className="flex min-w-0 items-center">
        <button
          type="button"
          title={titleHint}
          aria-current={active ? 'page' : undefined}
          onClick={onOpen}
          className="flex h-[30px] max-md:min-h-10 min-w-0 flex-1 items-center gap-2 rounded-md px-2 text-left text-[12.5px] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          {isTerminal ? (
            <TerminalIcon aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
          ) : isPreview ? (
            <Globe aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
          ) : (
            sidebarPageIcon(tab.page)
          )}
          <span
            className={`min-w-0 flex-1 truncate ${
              unavailable
                ? 'text-muted-foreground/80'
                : active
                  ? 'font-medium text-foreground'
                  : 'text-foreground/90'
            }`}
          >
            {tab.title}
          </span>
          {metaLabel && !unavailable && (
            <span className="shrink-0 font-mono text-[10px] text-muted-foreground/80 group-hover:hidden">
              {metaLabel}
            </span>
          )}
        </button>
        {unavailable ? (
          <button
            type="button"
            data-testid={`sidebar-pin-quick-unpin-${tab.id}`}
            title={`Unpin ${tab.title}`}
            aria-label={`Unpin ${tab.title}`}
            onClick={onUnpin}
            className="mr-1 shrink-0 rounded px-1.5 py-0.5 text-[11px] font-medium text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          >
            Unpin
          </button>
        ) : (
          <button
            type="button"
            aria-label={`More for ${tab.title}`}
            aria-expanded={menu}
            onClick={() => setMenu(v => !v)}
            className={`absolute right-1 ${popup ? 'top-0.5' : 'top-1/2 -translate-y-1/2'} h-6 w-6 place-items-center rounded text-muted-foreground hover:bg-muted hover:text-foreground max-md:h-9 max-md:w-9 ${menu ? 'grid' : 'hidden group-hover:grid group-focus-within:grid max-md:grid [@media(hover:none)]:grid'}`}
          >
            <MoreHorizontal aria-hidden="true" className="h-3.5 w-3.5" />
          </button>
        )}
      </div>
      {menu && !unavailable && (
        <div
          role="menu"
          aria-label={`Options for ${tab.title}`}
          className={`${popup ? 'relative mx-1 my-1' : 'absolute right-0 top-full z-50 mt-1 w-48'} rounded-xl border border-border bg-popover p-1 shadow-lg`}
        >
          <button
            type="button"
            role="menuitem"
            className={menuItem}
            onClick={() => { setMenu(false); setDraft(tab.title); setRenaming(true) }}
          >
            <span>Rename</span>
          </button>
          {groupNamesList.length > 0 && (
            <div className="my-0.5 border-y border-border py-0.5">
              {tab.group && (
                <button
                  type="button"
                  role="menuitem"
                  className={menuItem}
                  onClick={() => {
                    onMove(null)
                    setMenu(false)
                  }}
                >
                  <span>Move out of {tab.group}</span>
                </button>
              )}
              {groupNamesList.filter(g => g !== tab.group).map(groupName => (
                <button
                  key={groupName}
                  type="button"
                  role="menuitem"
                  className={menuItem}
                  onClick={() => {
                    onMove(groupName)
                    setMenu(false)
                  }}
                >
                  <span className="truncate">Move to {groupName}</span>
                </button>
              ))}
            </div>
          )}
          {!isPage && (
            <button
              type="button"
              role="menuitem"
              className={menuItem}
              onClick={() => {
                setMenu(false)
                onMoveRight()
              }}
            >
              <PanelRight aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
              <span>Move to right pane</span>
            </button>
          )}
          <div className="my-0.5 border-t border-border" />
          <button
            type="button"
            role="menuitem"
            className={menuItem}
            onClick={() => {
              setMenu(false)
              onUnpin()
            }}
          >
            <PinOff aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
            <span>Unpin</span>
          </button>
        </div>
      )}
    </div>
  )
}
