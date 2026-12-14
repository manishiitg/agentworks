import * as DropdownMenu from '@radix-ui/react-dropdown-menu'
import { useState, type ReactNode } from 'react'
import { ChevronRight, Settings } from 'lucide-react'
import { Button } from '../../components/ui/Button'
import { teamChanged, teamFailure, teamRequest, type TeamTarget } from './teamApi'
import type { TeamPanelMenuItem, TeamPanelView } from '../../generated/team'

/** The Team panel's header (owner approved mockup "team-panel-mockup", 14 Dec, #8102): no tabs, "Team · name · N online"
 * and one ⚙ menu whose rows the server lists. */
export function TeamPanelHeader({ name, panel, back, pin, onPick }: { name: string; panel: TeamPanelView; back?: ReactNode; pin?: ReactNode; onPick: (key: TeamPanelMenuItem['key']) => void }) {
  return <div className="flex items-center gap-2">
    {back}
    <p className="min-w-0 flex-1 truncate"><span className="font-semibold">Team{name ? ' · ' + name : ''}</span>
      <span className="text-xs text-muted-foreground"> · {panel.online} online</span></p>
    {pin}
    <DropdownMenu.Root>
      <DropdownMenu.Trigger aria-label="Team menu" title="Team menu" className="grid h-7 w-7 shrink-0 place-items-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground">
        <Settings aria-hidden="true" className="h-4 w-4" />
      </DropdownMenu.Trigger>
      <DropdownMenu.Portal>
        <DropdownMenu.Content align="end" sideOffset={4} collisionPadding={8} className="z-[9999] min-w-56 rounded-xl border border-border bg-background p-1 text-sm text-foreground shadow-lg">
          {panel.menu.map(item => <DropdownMenu.Item key={item.key} onSelect={() => onPick(item.key)}
            className={`flex cursor-pointer items-center justify-between gap-3 rounded-md px-3 py-2 outline-none focus:bg-muted ${item.key === 'settings' ? 'mt-1 border-t border-border' : ''}`}>
            {item.label}{item.note && <span className="text-xs text-muted-foreground">{item.note}</span>}
          </DropdownMenu.Item>)}
        </DropdownMenu.Content>
      </DropdownMenu.Portal>
    </DropdownMenu.Root>
  </div>
}

/** The slim lines above Catch me up: the owner's "Set up onboarding" while the Team has no steps (Not now hides it for
 * good), and each person's "Finish setting up" while steps are left. The server decides both. */
export function TeamPanelLines({ panel, target, onOnboarding }: { panel: TeamPanelView; target: TeamTarget; onOnboarding: () => void }) {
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
  const line = 'flex w-full items-center gap-2 rounded-lg border border-dashed border-border px-3 py-2 text-left text-xs'
  return <>
    {panel.set_up_onboarding && <div className={line}>
      <span className="min-w-0 flex-1"><span className="block font-medium text-foreground">Set up onboarding for new teammates</span>
        <span className="block text-muted-foreground">What should someone do on day one?</span></span>
      <Button size="sm" onClick={onOnboarding}>Set up</Button>
      <Button size="sm" variant="outline" disabled={hiding} onClick={() => void notNow()}>Not now</Button>
    </div>}
    {error && <p role="alert" className="text-xs text-destructive">{error}</p>}
    {!!panel.onboarding && <button type="button" className={`${line} hover:bg-muted`} onClick={onOnboarding}>
      <span className="min-w-0 flex-1"><span className="block font-medium text-foreground">Finish setting up</span>
        <span className="block text-muted-foreground">{panel.onboarding} {panel.onboarding === 1 ? 'step' : 'steps'} left · disappears when done</span></span>
      <ChevronRight aria-hidden="true" className="h-3.5 w-3.5 text-muted-foreground" />
    </button>}
  </>
}
