import * as DropdownMenu from '@radix-ui/react-dropdown-menu'
import { useState, type ReactNode } from 'react'
import { Check, ChevronRight, Settings, X } from 'lucide-react'
import { teamChanged, teamFailure, teamRequest, type TeamTabView, type TeamTarget } from './teamApi'
import type { TeamPanelMenuItem, TeamPanelView } from '../../generated/team'
import type { TeamPanelSectionKey } from './teamPanelPrefs'

type MenuKey = TeamPanelMenuItem['key']
export type TeamPanelSheetKey = MenuKey | TeamPanelSectionKey | 'people'
type MenuItem = Omit<TeamPanelMenuItem, 'key'> & { key: TeamPanelSheetKey }

export type TeamPanelSectionControl = {
  sections: readonly { key: TeamPanelSectionKey; label: string }[]
  hidden: ReadonlySet<TeamPanelSectionKey>
  onToggle: (key: TeamPanelSectionKey) => void
  onOpenHidden: (key: TeamPanelSectionKey) => void
}

/** The ⚙ menu's rows: People (owner, 19 Dec: the panel no longer lists them), then the server's, or the full menu from a
 * Team server older than the app. */
export function teamPanelMenu(view: Pick<TeamTabView, 'team_panel' | 'panel_kind'>): MenuItem[] {
  const menu: TeamPanelMenuItem[] = view.team_panel?.menu ?? [{ key: 'context', label: 'Team context' }, { key: 'sync', label: 'Files', note: 'Instructions' },
    { key: 'onboarding', label: 'Recommended' }, { key: 'settings', label: 'Team settings' }]
  return [{ key: 'people', label: 'People', note: 'Roles, invites' }, ...menu.filter(item => item.key !== 'context')]
}

/** Opens a ⚙ menu sheet in the sidebar's Team panel, whose title row sits outside it (owner, 19:38: one header). */
export const openTeamPanelSheet = (projectId: string, key: TeamPanelSheetKey) =>
  window.dispatchEvent(new CustomEvent('agentworks:team-panel-sheet', { detail: { projectId, key } }))

/** The Team panel's one ⚙ menu (approved mockup, #8102, #8839): hidden panel sections at top,
 * server sheet links, and per-user Show-in-panel toggles at bottom. */
export function TeamPanelMenu({ menu, onPick, sectionControl }: {
  menu: MenuItem[]
  onPick: (key: TeamPanelSheetKey) => void
  sectionControl?: TeamPanelSectionControl
}) {
  const hiddenSections = sectionControl
    ? sectionControl.sections.filter(section => sectionControl.hidden.has(section.key))
    : []
  // The Recommended row goes away when nothing is left, so its list stays in this menu; when hidden it is already above.
  const visibleMenu = hiddenSections.some(section => section.key === 'onboarding') ? menu.filter(item => item.key !== 'onboarding')
    : menu.map(item => item.key === 'onboarding' ? { ...item, label: 'Recommended' } : item)

  return <DropdownMenu.Root>
    <DropdownMenu.Trigger aria-label="Team menu" title="Team menu" className="relative grid h-6 w-6 shrink-0 place-items-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground">
      <Settings aria-hidden="true" className="h-3.5 w-3.5" />
      {hiddenSections.length > 0 && (
        <span aria-label={`${hiddenSections.length} hidden`} className="absolute -right-0.5 -top-0.5 grid h-3.5 min-w-3.5 place-items-center rounded-full bg-primary px-0.5 text-[9px] font-semibold leading-none text-primary-foreground">
          {hiddenSections.length}
        </span>
      )}
    </DropdownMenu.Trigger>
    <DropdownMenu.Portal>
      <DropdownMenu.Content align="end" sideOffset={4} collisionPadding={8} className="z-[9999] min-w-56 rounded-xl border border-border bg-background p-1 text-sm text-foreground shadow-lg">
        {hiddenSections.length > 0 && <>
          <DropdownMenu.Label className="px-3 py-1 text-[10px] font-semibold uppercase tracking-wide text-muted-foreground">
            Hidden sections
          </DropdownMenu.Label>
          {hiddenSections.map(section => (
            <DropdownMenu.Item
              key={'hidden:' + section.key}
              onSelect={() => sectionControl!.onOpenHidden(section.key)}
              className="flex cursor-pointer items-center justify-between gap-3 rounded-md px-3 py-1.5 text-xs outline-none focus:bg-muted"
            >
              <span>{section.label}</span>
              <span className="text-[11px] text-muted-foreground">Open ›</span>
            </DropdownMenu.Item>
          ))}
          <DropdownMenu.Separator className="my-1 h-px bg-border" />
        </>}
        {visibleMenu.map(item => <DropdownMenu.Item key={item.key} onSelect={() => onPick(item.key)}
          className={`flex cursor-pointer items-center justify-between gap-3 rounded-md px-3 py-2 outline-none focus:bg-muted ${item.key === 'settings' ? 'mt-1 border-t border-border' : ''}`}>
          {item.label}{item.note && <span className="text-xs text-muted-foreground">{item.note}</span>}
        </DropdownMenu.Item>)}
        {sectionControl && sectionControl.sections.length > 0 && <>
          <DropdownMenu.Separator className="my-1 h-px bg-border" />
          <DropdownMenu.Label className="px-3 py-1 text-[10px] font-semibold uppercase tracking-wide text-muted-foreground">
            Show in panel
          </DropdownMenu.Label>
          {sectionControl.sections.map(section => {
            const shown = !sectionControl.hidden.has(section.key)
            return (
              <DropdownMenu.CheckboxItem
                key={'toggle:' + section.key}
                checked={shown}
                onSelect={event => { event.preventDefault(); sectionControl.onToggle(section.key) }}
                className="flex cursor-pointer items-center gap-2 rounded-md px-3 py-1.5 text-xs outline-none focus:bg-muted"
              >
                <span aria-hidden="true" className={`grid h-3.5 w-3.5 shrink-0 place-items-center rounded border ${shown ? 'border-primary bg-primary text-primary-foreground' : 'border-border bg-background'}`}>
                  {shown && <Check className="h-2.5 w-2.5" />}
                </span>
                <span>{section.label}</span>
              </DropdownMenu.CheckboxItem>
            )
          })}
        </>}
      </DropdownMenu.Content>
    </DropdownMenu.Portal>
  </DropdownMenu.Root>
}

/** The full-page Team header: "Team · name · N online" (the server's count) and the ⚙ menu, or "<project> · N online"
 * where the server sends a header (company Teams on, #8127). In the sidebar the footer's Team row is the only title,
 * so this is not shown there. */
export function TeamPanelHeader({ name, header, online, menu, back, pin, onPick, sectionControl }: {
  name: string
  header?: string
  online?: number
  menu: MenuItem[]
  back?: ReactNode
  pin?: ReactNode
  onPick: (key: TeamPanelSheetKey) => void
  sectionControl?: TeamPanelSectionControl
}) {
  return <div className="flex items-center gap-2">
    {back}
    <p className="min-w-0 flex-1 truncate"><span className="font-semibold">{header || 'Team' + (name ? ' · ' + name : '')}</span>
      {online !== undefined && <span className="text-xs text-muted-foreground"> · {online} online</span>}</p>
    {pin}
    <TeamPanelMenu menu={menu} onPick={onPick} sectionControl={sectionControl} />
  </div>
}

/** The slim lines above Catch me up: the owner's "Recommend apps and skills" while the Team has no steps (Not now hides it for
 * good), and each person's "Finish setting up" while steps are left. The server decides both. */
export function TeamPanelLines({ panel, target, onOnboarding }: { panel: Pick<TeamPanelView, 'onboarding' | 'set_up_onboarding'>; target: TeamTarget; onOnboarding: () => void }) {
  const [hiding, setHiding] = useState(false)
  const [error, setError] = useState('')
  const notNow = async () => {
    setHiding(true); setError('')
    try {
      await teamRequest(target, '/checklists', 'POST', { action: 'setup_hint_dismiss' })
      teamChanged(target.project)
    } catch (cause) {
      setError(teamFailure(cause).message)
    } finally {
      setHiding(false)
    }
  }
  // One slim line each (approved mockup, owner 20:16): the whole line opens the steps; ✕ is Not now.
  const line = 'flex min-w-0 flex-1 items-center gap-1 truncate rounded-md px-1.5 py-1 text-left text-xs font-medium text-primary hover:bg-muted'
  return <>
    {panel.set_up_onboarding && <div className="flex min-w-0 items-center">
      <button type="button" className={line} onClick={onOnboarding}><span className="truncate">Recommend apps and skills to teammates</span><ChevronRight aria-hidden="true" className="h-3 w-3 shrink-0" /></button>
      <button type="button" aria-label="Not now" title="Not now" disabled={hiding} onClick={() => void notNow()} className="shrink-0 rounded p-1 text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"><X aria-hidden="true" className="h-3 w-3" /></button>
    </div>}
    {error && <p role="alert" className="text-xs text-destructive">{error}</p>}
    {!!panel.onboarding && <button type="button" className={line} onClick={onOnboarding}>
      <span className="truncate">Finish setting up · {panel.onboarding} {panel.onboarding === 1 ? 'step' : 'steps'} left</span><ChevronRight aria-hidden="true" className="h-3 w-3 shrink-0" />
    </button>}
  </>
}
