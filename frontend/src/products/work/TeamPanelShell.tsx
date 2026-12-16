import * as DropdownMenu from '@radix-ui/react-dropdown-menu'
import { useState, type ReactNode } from 'react'
import { ChevronRight, Settings, X } from 'lucide-react'
import { teamChanged, teamFailure, teamRequest, type TeamTabView, type TeamTarget } from './teamApi'
import type { TeamPanelMenuItem, TeamPanelView } from '../../generated/team'

type MenuKey = TeamPanelMenuItem['key']

/** The ⚙ menu's rows: the server's, or the full menu from a Team server older than the app. */
export function teamPanelMenu(view: Pick<TeamTabView, 'team_panel' | 'panel_kind'>): TeamPanelMenuItem[] {
  const menu: TeamPanelMenuItem[] = view.team_panel?.menu ?? [{ key: 'context', label: 'Team context' }, { key: 'sync', label: 'Files', note: 'Instructions' },
    { key: 'onboarding', label: 'Onboarding steps' }, { key: 'settings', label: 'Team settings' }]
  return menu.filter(item => item.key !== 'context')
}

/** Opens a ⚙ menu sheet in the sidebar's Team panel, whose title row sits outside it (owner, 19:38: one header). */
export const openTeamPanelSheet = (projectId: string, key: MenuKey) =>
  window.dispatchEvent(new CustomEvent('agentworks:team-panel-sheet', { detail: { projectId, key } }))

/** The Team panel's one ⚙ menu (approved mockup, #8102): the rows the server lists, each opening a sheet. */
export function TeamPanelMenu({ menu, onPick }: { menu: TeamPanelMenuItem[]; onPick: (key: MenuKey) => void }) {
  return <DropdownMenu.Root>
    <DropdownMenu.Trigger aria-label="Team menu" title="Team menu" className="grid h-6 w-6 shrink-0 place-items-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground">
      <Settings aria-hidden="true" className="h-3.5 w-3.5" />
    </DropdownMenu.Trigger>
    <DropdownMenu.Portal>
      <DropdownMenu.Content align="end" sideOffset={4} collisionPadding={8} className="z-[9999] min-w-56 rounded-xl border border-border bg-background p-1 text-sm text-foreground shadow-lg">
        {menu.map(item => <DropdownMenu.Item key={item.key} onSelect={() => onPick(item.key)}
          className={`flex cursor-pointer items-center justify-between gap-3 rounded-md px-3 py-2 outline-none focus:bg-muted ${item.key === 'settings' ? 'mt-1 border-t border-border' : ''}`}>
          {item.label}{item.note && <span className="text-xs text-muted-foreground">{item.note}</span>}
        </DropdownMenu.Item>)}
      </DropdownMenu.Content>
    </DropdownMenu.Portal>
  </DropdownMenu.Root>
}

/** The full-page Team header: "Team · name · N online" (the server's count) and the ⚙ menu, or "<project> · N online"
 * where the server sends a header (company Teams on, #8127). In the sidebar the footer's Team row is the only title,
 * so this is not shown there. */
export function TeamPanelHeader({ name, header, online, menu, back, pin, onPick }: { name: string; header?: string; online?: number; menu: TeamPanelMenuItem[]; back?: ReactNode; pin?: ReactNode; onPick: (key: MenuKey) => void }) {
  return <div className="flex items-center gap-2">
    {back}
    <p className="min-w-0 flex-1 truncate"><span className="font-semibold">{header || 'Team' + (name ? ' · ' + name : '')}</span>
      {online !== undefined && <span className="text-xs text-muted-foreground"> · {online} online</span>}</p>
    {pin}
    <TeamPanelMenu menu={menu} onPick={onPick} />
  </div>
}

/** The slim lines above Catch me up: the owner's "Set up onboarding" while the Team has no steps (Not now hides it for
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
      <button type="button" className={line} onClick={onOnboarding}><span className="truncate">Set up onboarding for new teammates</span><ChevronRight aria-hidden="true" className="h-3 w-3 shrink-0" /></button>
      <button type="button" aria-label="Not now" title="Not now" disabled={hiding} onClick={() => void notNow()} className="shrink-0 rounded p-1 text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"><X aria-hidden="true" className="h-3 w-3" /></button>
    </div>}
    {error && <p role="alert" className="text-xs text-destructive">{error}</p>}
    {!!panel.onboarding && <button type="button" className={line} onClick={onOnboarding}>
      <span className="truncate">Finish setting up · {panel.onboarding} {panel.onboarding === 1 ? 'step' : 'steps'} left</span><ChevronRight aria-hidden="true" className="h-3 w-3 shrink-0" />
    </button>}
  </>
}
