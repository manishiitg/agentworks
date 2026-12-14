import type { TeamTabView } from './teamApi'

/** The tab response decides whether this is a Team. Membership and sharing are separate. */
export function hasTeamPanel(view?: Pick<TeamTabView, 'panel_kind'>) {
  return view?.panel_kind === 'mac_team' || view?.panel_kind === 'online_team'
}
