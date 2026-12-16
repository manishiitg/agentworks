import { openWorkspaceSettings } from '../../utils/workspaceSettingsNavigation'
import { LoadingIndicator } from '../ui/LoadingIndicator'
import { memo, useEffect, useRef, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import * as Menu from '@radix-ui/react-dropdown-menu'
import { ChevronLeft, ChevronRight, Cloud, Image as ImageIcon, LogIn, Paperclip, Plus, RotateCcw, Search, Square, Wand2, X } from 'lucide-react'
import { SlashCommandsSubmenu, useComposerCommandPreviewList, type ComposerCommandPreview } from './SlashCommandsSubmenu'
import { ChatSendOptions, ComposerSendKeys, type ChatSendOptionsProps } from './ChatSendModeButton'
import { useMobileViewport } from '../../hooks/useMobileViewport'
import { TID } from '../../testids'

/** Presentation only: every action keeps its existing handler and admission. */
export type ComposerActions = {
  uploading: boolean
  /** Absent where files can't be attached (an online agent's tab, #4121): no Attach files row or button. */
  onAttach?: () => void
  /** A phone's photo picker, its own row in the phone menu. */
  onImage?: () => void
  /** A phone's extra rows (mode, usage…): run closes the menu, then acts. */
  phoneOptions?: (rowClass: string, run: (action: () => void) => void) => ReactNode
  /** Hand off a fresh task to an online agent (#6721 v4): Mac project chats only. */
  onHandOff?: () => void
  commands?: ComposerCommandPreview & { onOpenCommands: () => void }
  sendOptions?: ChatSendOptionsProps
  onOpenChange?: (open: boolean) => void
  /** Closes an open menu when the active tab changes without remounting Radix DropdownMenu (#8300). */
  resetKey?: string | null
  // Plan first (#3711): only for programs with a plan mode.
}

function MobileSlashCommandList({ commands, onPick, onOpenAll }: {
  commands: ComposerCommandPreview & { onOpenCommands: () => void }
  onPick: (name: string) => void
  onOpenAll: () => void
}) {
  const preview = useComposerCommandPreviewList(commands.catalog, commands.skillsEntry)
  const itemClass = 'flex w-full items-center gap-3 rounded-xl px-3 py-2.5 text-left text-sm text-foreground hover:bg-muted active:bg-muted'
  return (
    <div className="space-y-0.5 p-2" data-testid="mobile-slash-commands-list">
      {preview.map(command => (
        <button key={command.command} type="button" data-testid={TID.SLASH_OPTION} data-id={command.command} onClick={() => onPick(command.command)} className={itemClass}>
          <span className="flex shrink-0 text-muted-foreground">{command.icon}</span>
          <span className="min-w-0 flex-1">
            <span className="block truncate font-medium">{command.label || `/${command.command}`}</span>
            {command.description && <span className="block truncate text-xs text-muted-foreground">{command.description}</span>}
          </span>
        </button>
      ))}
      {preview.length > 0 && <div className="my-1.5 h-px bg-border" />}
      <button type="button" onClick={onOpenAll} className={itemClass}>
        <Search className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
        <span>Search all commands…</span>
      </button>
    </div>
  )
}

export const ComposerActionsMenu = memo(function ComposerActionsMenu({ uploading, onAttach, onImage, phoneOptions, onHandOff, commands, sendOptions, onOpenChange, resetKey }: ComposerActions) {
  const phone = useMobileViewport()
  const afterClose = useRef<(() => void) | null>(null)
  const [open, setOpen] = useState(false)
  const [subView, setSubView] = useState<'main' | 'commands'>('main')
  const prevResetKeyRef = useRef(resetKey)

  useEffect(() => {
    if (prevResetKeyRef.current === resetKey) return
    prevResetKeyRef.current = resetKey
    afterClose.current = null
    setOpen(prev => (prev ? false : prev))
    setSubView(prev => (prev === 'main' ? prev : 'main'))
  }, [resetKey])

  const setSheetOpen = (next: boolean) => {
    setOpen(next)
    if (!next) setSubView('main')
    onOpenChange?.(next)
  }

  useEffect(() => {
    if (!phone || !open) return
    const onKey = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        setOpen(false)
        setSubView('main')
        onOpenChange?.(false)
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [phone, open, onOpenChange])

  // On phones, nested Radix submenus open off the right edge of the viewport; use a bottom sheet with in-place drill-down.
  if (phone) {
    const runAndClose = (action: () => void) => {
      setSheetOpen(false)
      window.setTimeout(action, 0)
    }
    const rowClass = 'flex min-h-12 w-full items-center gap-3 rounded-xl px-3.5 py-3 text-left text-[15px] font-medium text-foreground hover:bg-muted active:bg-muted disabled:pointer-events-none disabled:opacity-50'
    return <>
      <button data-theme-action="composer-menu" data-theme-control="button" type="button" aria-label="Add files and actions" title="Add files and actions" aria-expanded={open}
        onClick={() => setSheetOpen(!open)}
        className="relative inline-flex h-10 w-10 shrink-0 items-center justify-center rounded-full bg-muted text-foreground transition-transform hover:bg-muted/80 active:scale-95 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
        {uploading ? <LoadingIndicator className="h-5 w-5" aria-hidden="true" /> : <Plus className="h-5 w-5" aria-hidden="true" />}
      </button>
      {open && typeof document !== 'undefined' && createPortal(
        <div data-mobile-sheet="" className="fixed inset-0 z-[100] flex flex-col justify-end bg-overlay/60 backdrop-blur-[2px]" role="dialog" aria-modal="true" aria-label={subView === 'commands' ? 'Slash commands' : 'Actions'} onClick={() => setSheetOpen(false)}>
          <div data-theme-surface="menu" data-testid="mobile-composer-actions-sheet" className="max-h-[82dvh] w-full max-w-none overflow-y-auto overscroll-contain rounded-t-3xl border-t border-border bg-popover text-popover-foreground shadow-2xl pb-[max(1.25rem,env(safe-area-inset-bottom))]" onClick={event => event.stopPropagation()}>
            <div aria-hidden="true" className="mx-auto mt-2.5 h-1 w-10 rounded-full bg-border" />
            <div className="flex items-center justify-between gap-2 border-b border-border px-4 py-2.5">
              {subView === 'commands' ? (
                <button type="button" data-testid="mobile-slash-commands-back" onClick={() => setSubView('main')} className="inline-flex min-h-10 items-center gap-1 rounded-xl py-1 pr-2.5 text-base font-bold text-foreground hover:bg-muted">
                  <ChevronLeft className="h-5 w-5 text-muted-foreground" aria-hidden="true" />
                  <span>Slash commands</span>
                </button>
              ) : (
                <span className="text-base font-bold text-foreground">Chat controls</span>
              )}
              <button type="button" aria-label="Close" onClick={() => setSheetOpen(false)} className="inline-flex h-10 w-10 items-center justify-center rounded-full text-muted-foreground transition-transform hover:bg-muted hover:text-foreground active:scale-95">
                <X className="h-5 w-5" aria-hidden="true" />
              </button>
            </div>
            {subView === 'commands' && commands ? (
              <MobileSlashCommandList
                commands={commands}
                onPick={name => runAndClose(() => commands.onSelectCommand(name))}
                onOpenAll={() => runAndClose(commands.onOpenCommands)}
              />
            ) : (
              <div className="space-y-0.5 p-2">
                {onImage && (
                  <button type="button" disabled={uploading} onClick={() => runAndClose(onImage)} data-testid="mobile-photo-attach-button" className={rowClass}>
                    <ImageIcon className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
                    <span>{uploading ? 'Uploading…' : 'Photo or screenshot'}</span>
                  </button>
                )}
                {onAttach && (
                  <button type="button" disabled={uploading} onClick={() => runAndClose(onAttach)} data-theme-action="attach" data-testid={TID.COMPOSER_ATTACH} data-disabled={uploading ? 'true' : undefined} className={rowClass}>
                    <Paperclip className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
                    <span>{uploading ? 'Uploading files…' : 'File'}</span>
                  </button>
                )}
                {onHandOff && (
                  <button type="button" onClick={() => runAndClose(onHandOff)} data-testid="composer-hand-off" className={rowClass}>
                    <Cloud className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
                    <span>Hand off to an online agent</span>
                  </button>
                )}
                {commands && (
                  <button type="button" data-testid={TID.MODEL_SETUP_SLASH} onClick={() => setSubView('commands')} className={rowClass}>
                    <Wand2 className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
                    <span className="flex-1">Slash commands</span>
                    <ChevronRight className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
                  </button>
                )}
                {phoneOptions ? phoneOptions(rowClass, runAndClose) : <button type="button" onClick={() => runAndClose(() => openWorkspaceSettings('providers'))} className={rowClass}>
                  <LogIn className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
                  <span>AI accounts / Sign in</span>
                </button>}
                {sendOptions && (sendOptions.onNewChat || sendOptions.onOpenCommands || sendOptions.onStop) && <>
                  <div className="my-1.5 h-px bg-border" />
                  {sendOptions.onNewChat && (
                    <button type="button" data-testid="chat-new-chat" onClick={() => runAndClose(sendOptions.onNewChat!)} className={rowClass}>
                      <RotateCcw className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
                      <span>Clear chat</span>
                    </button>
                  )}
                  {sendOptions.onOpenCommands && (
                    <button type="button" data-testid={TID.MODEL_SETUP_SLASH} onClick={() => runAndClose(sendOptions.onOpenCommands!)} className={rowClass}>
                      <Wand2 className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
                      <span>Slash commands</span>
                    </button>
                  )}
                  {sendOptions.onStop && (
                    <button type="button" data-testid={TID.COMPOSER_STOP} onClick={() => runAndClose(sendOptions.onStop!)} className="flex w-full items-center gap-3 rounded-xl px-3 py-3 text-left text-sm text-destructive hover:bg-destructive/10">
                      <Square className="h-3.5 w-3.5 shrink-0" fill="currentColor" aria-hidden="true" />
                      <span>Stop current turn</span>
                    </button>
                  )}
                </>}
              </div>
            )}
          </div>
        </div>,
        document.body,
      )}
    </>
  }

  return <Menu.Root modal={false} onOpenChange={onOpenChange}>
    <Menu.Trigger data-theme-action="composer-menu" data-theme-control="button" type="button" aria-label="Add files and actions" title="Add files and actions"
      className="relative inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-full text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring data-[state=open]:bg-muted">
      {uploading ? <LoadingIndicator className="h-4 w-4" aria-hidden="true" /> : <Plus className="h-4 w-4" aria-hidden="true" />}
    </Menu.Trigger>
    <Menu.Portal><Menu.Content data-theme-surface="menu" side="top" align="start" sideOffset={8} collisionPadding={12}
      onCloseAutoFocus={event => {
        const action = afterClose.current
        afterClose.current = null
        if (action) { event.preventDefault(); action() }
      }}
      className="z-[100] max-h-[var(--radix-dropdown-menu-content-available-height)] w-[min(320px,calc(100vw-24px))] overflow-y-auto overscroll-contain scroll-py-1.5 rounded-xl border border-border bg-popover p-1.5 text-popover-foreground shadow-lg">
      <ComposerActionItems uploading={uploading} onAttach={onAttach} onHandOff={onHandOff} commands={commands} sendOptions={sendOptions} deferAction={action => { afterClose.current = action }} />
      <ComposerSendKeys busy={Boolean(sendOptions?.busy)} />
    </Menu.Content></Menu.Portal>
  </Menu.Root>
})

/** Reuse the exact actions inside the chat's model/context menu. */
export function ComposerActionItems({ uploading, onAttach, onHandOff, commands, sendOptions, deferAction, attachOnBar = false, showAccountLink = true, onOpenAccounts }: ComposerActions & { deferAction: (action: () => void) => void; attachOnBar?: boolean; showAccountLink?: boolean; onOpenAccounts?: () => void }) {
  const rowClass = 'flex cursor-pointer items-center gap-2.5 rounded-md px-2.5 py-2 text-sm outline-none data-[highlighted]:bg-muted data-[disabled]:pointer-events-none data-[disabled]:opacity-50'
  const hasPrimaryItems = Boolean((!attachOnBar && onAttach) || onHandOff || commands || showAccountLink)
  const hasSendOptions = Boolean(sendOptions && (sendOptions.onNewChat || sendOptions.onOpenCommands || sendOptions.onStop))
  return <>
      {!attachOnBar && onAttach && <Menu.Item disabled={uploading} onSelect={onAttach} data-theme-action="attach" data-testid={TID.COMPOSER_ATTACH} data-disabled={uploading ? 'true' : undefined} className={rowClass}>
        <Paperclip className="h-4 w-4" aria-hidden="true" />{uploading ? 'Uploading files…' : 'Attach files'}
      </Menu.Item>}
      {onHandOff && <Menu.Item onSelect={() => deferAction(onHandOff)} data-testid="composer-hand-off" className={rowClass}>
        <Cloud className="h-4 w-4" aria-hidden="true" />Hand off to an online agent
      </Menu.Item>}
      {commands && <SlashCommandsSubmenu {...commands} deferAction={deferAction} rowClass={rowClass} />}
      {showAccountLink && <Menu.Item onSelect={() => deferAction(() => (onOpenAccounts ? onOpenAccounts() : openWorkspaceSettings('providers')))} className={rowClass}>
        <LogIn className="h-4 w-4" aria-hidden="true" />AI accounts / Sign in
      </Menu.Item>}
      {hasSendOptions && sendOptions && <>
        {hasPrimaryItems && <Menu.Separator className="my-1.5 h-px bg-border" />}
        <ChatSendOptions {...sendOptions} deferAction={deferAction} />
      </>}
  </>
}

/** One click attaches: the paperclip sits on the chat box's bottom row beside the model chip, not inside its menu. */
export function ComposerAttachButton({ uploading, onAttach }: Pick<ComposerActions, 'uploading' | 'onAttach'>) {
  if (!onAttach) return null
  const label = uploading ? 'Uploading files…' : 'Attach files'
  return <button type="button" disabled={uploading} onClick={onAttach} data-theme-action="attach" data-testid={TID.COMPOSER_ATTACH} data-disabled={uploading ? 'true' : undefined} aria-label={label} title={label}
    className="inline-flex h-6 w-6 shrink-0 items-center justify-center rounded text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-60">
    {uploading ? <LoadingIndicator className="h-3.5 w-3.5" aria-hidden="true" /> : <Paperclip className="h-3.5 w-3.5" aria-hidden="true" />}
  </button>
}

/** Account setup is a separate, admitted sign-in flow, not the chat Terminal view. */
export const ComposerAccountButton = memo(function ComposerAccountButton() {
 return <button type="button" title="Sign in or reconnect your coding program" onClick={()=>openWorkspaceSettings('providers')} className="rounded px-2 py-1 text-xs text-muted-foreground hover:bg-muted hover:text-foreground">AI accounts / Sign in</button>
})
