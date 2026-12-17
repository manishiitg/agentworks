import { useEffect, useState } from 'react'
import { captureChatIdentity } from '../../utils/chatIdentity'
import type { TeamTabView, TeamTarget } from './teamApi'

export type TeamPanelSectionKey = 'catch_up' | 'onboarding' | 'brain' | 'agents' | 'people'

export const TEAM_PANEL_SECTIONS: readonly { key: TeamPanelSectionKey; label: string }[] = [
  { key: 'catch_up', label: 'Catch up' },
  { key: 'onboarding', label: 'Onboarding' },
  { key: 'brain', label: 'Team Brain' },
  { key: 'agents', label: 'Team Agents' },
  { key: 'people', label: 'People' },
]

/** Available toggleable Team panel sections for this view (#8839). */
export function availableTeamPanelSections(
  view: Pick<TeamTabView, 'team' | 'team_panel' | 'panel_kind' | 'agents' | 'reachable'> | undefined,
  menuKeys?: readonly string[],
): { key: TeamPanelSectionKey; label: string }[] {
  if (!view || (!view.team.on && view.panel_kind !== 'online_team')) return []
  const hasOnboarding = Boolean(
    view.team_panel?.onboarding ||
    view.team_panel?.set_up_onboarding ||
    menuKeys?.includes('onboarding'),
  )
  const hasAgents = Boolean(
    (view.agents || []).some(agent => Boolean(agent.id || agent.key) && (agent.mine ? agent.shared : Boolean(agent.can_message && agent.address && (agent.shared || (!agent.chat_invited && !agent.can_pair_write && !!agent.chat_private_line))))) ||
    (view.reachable || []).some(row => !row.worker && Boolean(row.agent_id) && Boolean(row.address)),
  )
  return TEAM_PANEL_SECTIONS.filter(section => {
    if (section.key === 'onboarding') return hasOnboarding
    if (section.key === 'agents') return hasAgents
    return true
  })
}

const VALID_SECTIONS = new Set<string>(TEAM_PANEL_SECTIONS.map(item => item.key))
const STORAGE_PREFIX = 'team_panel_prefs_v1:'
const CHANGE_EVENT = 'agentworks:team-panel-prefs'

export type TeamPanelPrefs = {
  hidden: TeamPanelSectionKey[]
  onboardingMinimized: boolean
}

const DEFAULT_PREFS: TeamPanelPrefs = { hidden: [], onboardingMinimized: false }

/** Scope key strictly isolated by (account, server, ssh, project) so preferences never leak across accounts or Teams (#8839). */
export function teamPanelPrefsScope(projectId: string, target?: Pick<TeamTarget, 'project' | 'connection' | 'sshConnection'> | null): string {
  const account = captureChatIdentity() || 'anon'
  const server = target?.connection || 'local'
  const ssh = target?.sshConnection || ''
  const project = target?.project || projectId || 'default'
  return JSON.stringify([account, server, ssh, project])
}

function readPrefs(scopeKey: string): TeamPanelPrefs {
  try {
    const raw = window.localStorage.getItem(STORAGE_PREFIX + scopeKey)
    if (!raw) return DEFAULT_PREFS
    const parsed = JSON.parse(raw) as Partial<TeamPanelPrefs> | null
    if (!parsed || typeof parsed !== 'object') return DEFAULT_PREFS
    const hidden = Array.isArray(parsed.hidden)
      ? [...new Set(parsed.hidden.filter((key): key is TeamPanelSectionKey => typeof key === 'string' && VALID_SECTIONS.has(key)))]
      : []
    return {
      hidden,
      onboardingMinimized: parsed.onboardingMinimized === true,
    }
  } catch {
    return DEFAULT_PREFS
  }
}

function writePrefs(scopeKey: string, next: TeamPanelPrefs) {
  try {
    window.localStorage.setItem(STORAGE_PREFIX + scopeKey, JSON.stringify(next))
  } catch {
    /* Optional local view preference when storage is unavailable. */
  }
  window.dispatchEvent(new CustomEvent(CHANGE_EVENT, { detail: { scopeKey } }))
}

export function useTeamPanelPrefs(projectId: string, target?: Pick<TeamTarget, 'project' | 'connection' | 'sshConnection'> | null) {
  const scopeKey = teamPanelPrefsScope(projectId, target)
  const [prefs, setPrefs] = useState<TeamPanelPrefs>(() => readPrefs(scopeKey))

  useEffect(() => {
    setPrefs(readPrefs(scopeKey))
    const sync = (event: Event) => {
      const detail = (event as CustomEvent<{ scopeKey?: string }>).detail
      if (!detail?.scopeKey || detail.scopeKey === scopeKey) {
        setPrefs(readPrefs(scopeKey))
      }
    }
    window.addEventListener(CHANGE_EVENT, sync)
    return () => window.removeEventListener(CHANGE_EVENT, sync)
  }, [scopeKey])

  const hiddenSet = new Set<TeamPanelSectionKey>(prefs.hidden)
  const user = captureChatIdentity() || 'anon'
  const logProject = target?.project || projectId

  const setHidden = (section: TeamPanelSectionKey, hidden: boolean) => {
    const current = readPrefs(scopeKey)
    const set = new Set<TeamPanelSectionKey>(current.hidden)
    const wasHidden = set.has(section)
    if (wasHidden === hidden) return
    if (hidden) set.add(section)
    else set.delete(section)
    const next: TeamPanelPrefs = { ...current, hidden: [...set] }
    writePrefs(scopeKey, next)
    setPrefs(next)
    console.info('[TEAM_PANEL] event=section_visibility', { project: logProject, user, section, hidden })
  }

  const toggleSection = (section: TeamPanelSectionKey) => {
    setHidden(section, !readPrefs(scopeKey).hidden.includes(section))
  }

  const showAll = () => {
    const current = readPrefs(scopeKey)
    if (!current.hidden.length) return
    const next: TeamPanelPrefs = { ...current, hidden: [] }
    writePrefs(scopeKey, next)
    setPrefs(next)
    console.info('[TEAM_PANEL] event=section_visibility', { project: logProject, user, section: 'all', hidden: false })
  }

  const setOnboardingMinimized = (minimized: boolean) => {
    const current = readPrefs(scopeKey)
    if (current.onboardingMinimized === minimized) return
    const next: TeamPanelPrefs = { ...current, onboardingMinimized: minimized }
    writePrefs(scopeKey, next)
    setPrefs(next)
    console.info('[TEAM_PANEL] event=onboarding_minimized', { project: logProject, user, minimized })
  }

  return {
    scopeKey,
    hidden: hiddenSet,
    onboardingMinimized: prefs.onboardingMinimized,
    hideSection: (section: TeamPanelSectionKey) => setHidden(section, true),
    showSection: (section: TeamPanelSectionKey) => setHidden(section, false),
    toggleSection,
    showAll,
    setOnboardingMinimized,
  }
}
