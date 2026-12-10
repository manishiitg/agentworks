import { openCrewAccess } from './MacSharedAgents'
import type { TeamDigestCadence, TeamDigestConfig } from './teamApi'
import { whenLine } from './scheduleWhen'

// Team summary's schedule is the first row under Team › Always-on agents (owner, 10 Dec, approved `online-schedules`
// mockup). The gear in the Team panel and the time under Catch up open that row.
const OPEN_EVENT = 'agentworks:open-team-summary-schedule'
let wanted = ''

export function openTeamSummarySchedule(projectId: string) {
  wanted = projectId
  openCrewAccess(projectId, '', 'team', 'online')
  window.dispatchEvent(new CustomEvent(OPEN_EVENT))
}

/** Calls open when this project's Team summary row is asked for, now or later. */
export function onTeamSummaryScheduleOpen(projectId: string, open: () => void): () => void {
  const check = () => {
    if (wanted !== projectId) return
    wanted = ''
    open()
  }
  check()
  window.addEventListener(OPEN_EVENT, check)
  return () => window.removeEventListener(OPEN_EVENT, check)
}

/** The days the Team summary can run, as SCHEDULE_DAYS values: weekly is Sunday on the server. */
export const SUMMARY_CADENCES: { value: TeamDigestCadence; days: string; label: string }[] = [
  { value: 'daily', days: '*', label: 'Every day' },
  { value: 'weekdays', days: '1-5', label: 'Weekdays' },
  { value: 'weekly', days: '0', label: 'Every Sunday' },
]

export function teamSummaryWhen(config: TeamDigestConfig): string {
  return whenLine(SUMMARY_CADENCES.find(item => item.value === config.cadence)?.days || '*', config.time || '08:00', config.timezone)
}
