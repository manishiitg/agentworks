import api from '../services/api'
import { teamRequest, type TeamTarget } from '../products/work/teamApi'

export type TeamOnboardingItemKind =
  | 'plugin'
  | 'skill'
  | 'command'
  | 'schedule'
  | 'secret'
  | 'app'
  | 'vault_mcp'
  | 'connect_app'
  | 'mcp'
  | 'step'

export type TeamOnboardingItemMode = 'direct' | 'vault' | 'connect' | 'chat'

export type TeamOnboardingProvenance = 'org' | 'team' | 'org_team'

export type TeamOnboardingItemState =
  | 'new'
  | 'update'
  | 'conflict'
  | 'removed'
  | 'skipped'
  | 'done'
  | 'available'
  | 'waiting'

export type TeamOnboardingAppState =
  | 'connect'
  | 'sign_in_again'
  | 'use_here'
  | 'ask_access'
  | 'asked'
  | 'connected'

export type TeamOnboardingPerson = {
  id: string
  name: string
  you?: boolean
}

export type TeamOnboardingItem = {
  id: string
  kind: TeamOnboardingItemKind
  name: string
  description?: string
  version?: string
  digest: string
  audience?: 'everyone' | 'specific'
  assignees?: string[]
  audience_label?: string
  for_me?: boolean
  updated_by?: string
  updated_by_name?: string
  updated_at?: string
  source?: string
  provenance?: TeamOnboardingProvenance
  auto_available?: boolean
  connect_screen?: string
  app_state?: TeamOnboardingAppState
  company_account?: boolean
  linked_key?: string
  has_scripts?: boolean
  command_name?: string
  command_content?: string
  schedule_name?: string
  schedule_cron?: string
  schedule_tz?: string
  schedule_prompt?: string
  instructions?: string
  checklist?: string[]
  mode: TeamOnboardingItemMode
  state: TeamOnboardingItemState
  prev_version?: string
  local_schedule_id?: string
}

export type TeamOnboardingStateResponse = {
  enabled: boolean
  setup_allowed?: boolean
  project: string
  revision: number
  items: TeamOnboardingItem[]
  people?: TeamOnboardingPerson[]
  pending_count: number
  actionable_count: number
  auto_available_count?: number
  conflict_count: number
  removed_count: number
  banner_dismissed?: boolean
  banner_revision?: string
  personal_mcp_catchup?: boolean
}

export type TeamOnboardingApplyOp =
  | 'apply_all'
  | 'apply_item'
  | 'skip'
  | 'unskip'
  | 'keep_mine'
  | 'take_team'
  | 'remove_local'
  | 'keep_local'
  | 'dismiss_banner'

export type CompanyTeamDefaultsSummaryLink = {
  tab: 'skills' | 'vault' | 'teams' | 'brain'
  section?: 'keys' | 'mcps'
  team_id: string
}

export type CompanyTeamDefaultsSummary = {
  team_id: string
  skills_count: number
  plugins_count: number
  vault_keys_count: number
  mcps_count: number
  brain_repos_count?: number
  onboarding_items_count: number
  links: Record<string, CompanyTeamDefaultsSummaryLink>
}

export type TeamOnboardingApplyResponse = {
  state: TeamOnboardingStateResponse
  applied_direct: number
  skipped_edited: number
  skipped_scripted: number
  batched_prompt?: string
  errors?: string[]
}

export type TeamOnboardingPublishItem = {
  id?: string
  kind: TeamOnboardingItemKind
  name: string
  description?: string
  version?: string
  audience?: 'everyone' | 'specific'
  assignees?: string[]
  source?: string
  command_name?: string
  command_content?: string
  schedule_name?: string
  schedule_cron?: string
  schedule_tz?: string
  schedule_prompt?: string
  instructions?: string
  checklist?: string[]
}

const localTimezone = () => {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || ''
  } catch {
    return ''
  }
}

export const teamOnboardingApi = {
  async state(workspacePath: string, project?: string): Promise<TeamOnboardingStateResponse> {
    const res = await api.post<TeamOnboardingStateResponse>('/api/team-onboarding/state', {
      workspace_path: workspacePath,
      project: project || undefined,
    })
    return res.data
  },

  async apply(
    workspacePath: string,
    project: string | undefined,
    op: TeamOnboardingApplyOp,
    itemId?: string,
  ): Promise<TeamOnboardingApplyResponse> {
    const res = await api.post<TeamOnboardingApplyResponse>('/api/team-onboarding/apply', {
      workspace_path: workspacePath,
      project: project || undefined,
      op,
      item_id: itemId || undefined,
      timezone: localTimezone() || undefined,
    })
    return res.data
  },

  async publish(
    target: TeamTarget,
    bundleItems: TeamOnboardingPublishItem[],
    removeIds?: string[],
  ): Promise<{ notice?: string; added?: number; updated?: number; removed?: number }> {
    return teamRequest(target, '/checklists', 'POST', {
      action: 'onboarding_bundle_publish',
      bundle_items: bundleItems,
      remove_ids: removeIds?.length ? removeIds : undefined,
    })
  },

  async companyTeamDefaultsSummary(teamId: string): Promise<CompanyTeamDefaultsSummary> {
    const res = await api.get<CompanyTeamDefaultsSummary>(
      `/api/company-teams/${encodeURIComponent(teamId)}/defaults-summary`,
      { skipSessionContext: true },
    )
    return res.data
  },
}
