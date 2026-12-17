// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { TeamWelcome } from './TeamWelcome'
import { JoiningTeamProject } from './teamWelcomeScope'
import { openCrewAccess } from './MacSharedAgents'
import { teamKit, teamRequest, type TeamTabView, type TeamKitView } from './teamApi'
import { teamOnboardingApi, type TeamOnboardingStateResponse } from '../../api/teamOnboarding'
import { companyAppsApi } from '../../api/companyApps'

vi.mock('./teamApi', () => ({ teamRequest: vi.fn(), teamKit: vi.fn(), teamUpdateMatchesProject: () => true }))
vi.mock('./MacSharedAgents', () => ({ openCrewAccess: vi.fn() }))
vi.mock('../../api/teamOnboarding', () => ({ teamOnboardingApi: { state: vi.fn(), apply: vi.fn() } }))
vi.mock('../../api/companyApps', () => ({ companyAppsApi: { mine: vi.fn() } }))
vi.mock('../../components/ui/Avatar', () => ({ Avatar: () => null }))
vi.mock('../../stores/useWorkspaceConnectionStore', () => ({ getWorkspaceScopedStorageKey: (key: string) => key }))
vi.mock('./CoOwnerWelcome', () => ({ WelcomeDialog: ({ children }: { children: React.ReactNode }) => <div role="dialog">{children}</div> }))

let root: Root, host: HTMLDivElement
const emptyKit: TeamKitView = { items: [], people: [], have: 0, missing: 0, total: 0 }
const bundle = { project: 'team', enabled: true, setup_allowed: true, items: [], pending_count: 0, revision: 1, actionable_count: 0, conflict_count: 0, removed_count: 0 } satisfies TeamOnboardingStateResponse
const target = { project: 'team', connection: 'server', localProject: 'copy' }
function welcome(user = 'member', onClose?: () => void, workspacePath: string = 'Crew/copy') {
  const view = {
    team: { name: 'Team', on: true, owner_id: 'owner' },
    people: [
      { user_id: user, name: 'Member', you: true, active: true },
      { user_id: 'peer', name: 'Teammate', active: true, presence: { online: false } },
      { user_id: 'waiting', name: 'Not joined', note: 'invited', active: true },
    ],
  } as TeamTabView
  return <TeamWelcome name="Project" projectId="copy" workspacePath={workspacePath} onClose={onClose}
    team={{ target, view, error: '', retry: vi.fn() }} />
}
const click = async (label: string) => act(async () => {
  const btn = Array.from(host.querySelectorAll('button')).find(el => el.textContent?.trim() === label)
  expect(btn).toBeDefined()
  btn!.click()
})
beforeEach(() => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })
  localStorage.clear()
  root = createRoot(host = document.body.appendChild(document.createElement('div')))
  vi.mocked(teamRequest).mockResolvedValue({ welcome: true, setup: true })
  vi.mocked(teamKit).mockResolvedValue(emptyKit)
  vi.mocked(teamOnboardingApi.state).mockResolvedValue(bundle)
  vi.mocked(companyAppsApi.mine).mockResolvedValue({ collapsed: false, apps: [] })
})
afterEach(async () => {
  await act(async () => root.unmount())
  host.remove()
  vi.resetAllMocks()
})

it('uses viewer presence and actual connections, counts one checklist once and navigates without applying it', async () => {
  vi.mocked(teamKit).mockResolvedValue({ ...emptyKit, items: [
    { kind: 'step', id: 'step:one', name: 'Read the guide', section: 'steps', mine: 'missing' },
    { kind: 'mcp', id: 'tool', name: 'Tool', section: 'tools', mine: 'missing', setup_ids: ['one'] },
    { kind: 'skill', id: 'skill:one', name: 'Review', section: 'skills', mine: 'auto' },
    { kind: 'key', id: 'key:one', name: 'Hidden key name', section: 'tools', mine: 'auto' },
  ] })
  vi.mocked(teamOnboardingApi.state).mockResolvedValue({ ...bundle, pending_count: 1, items: [
    { kind: 'step', id: 'checklist:one', name: 'Read the guide', state: 'new', mode: 'chat', digest: '1' },
    { kind: 'skill', id: 's', name: 'review', state: 'done', mode: 'direct', digest: '2' },
  ] })
  vi.mocked(companyAppsApi.mine).mockResolvedValue({ collapsed: false, apps: [
    { name: 'github', state: 'connected' }, { name: 'Slack', state: 'connected' }, { name: 'Docs', state: 'connect' },
  ] })
  const close = vi.fn()
  await act(async () => root.render(welcome('member', close)))
  expect(host.textContent).toContain('2 members · 1 online')
  expect(host.textContent).toContain('GitHub connected')
  expect(host.textContent).toContain('1 skill available')
  expect(host.textContent).toContain('1 integration connected')
  expect(host.textContent).toContain('1 setup step remaining · Read the guide')
  expect(host.textContent).not.toMatch(/Not joined|Hidden key|Agents to meet|First task/)
  expect(teamOnboardingApi.state).toHaveBeenCalledWith('Crew/copy', 'team')
  await click('Continue setup')
  expect(close).toHaveBeenCalledOnce()
  expect(openCrewAccess).toHaveBeenCalledWith('copy', '', 'team', 'onboarding')
  expect(teamOnboardingApi.apply).not.toHaveBeenCalled()
  expect(teamRequest).toHaveBeenCalledTimes(1)
})
it('does not run setup probes for project Users, or reopen under the same viewer after dismissal', async () => {
  vi.mocked(teamRequest).mockResolvedValue({ welcome: true, setup: false })
  await act(async () => root.render(welcome()))
  expect(host.textContent).not.toContain('Your setup')
  await click('Open project')
  await act(async () => root.render(null))
  await act(async () => root.render(welcome()))
  expect(host.textContent).toBe('')
  await act(async () => root.render(welcome('second')))
  expect(host.textContent).toContain('Open project')
  expect(openCrewAccess).not.toHaveBeenCalled()
  expect(teamKit).not.toHaveBeenCalled()
  expect(companyAppsApi.mine).not.toHaveBeenCalled()
  expect(teamOnboardingApi.state).not.toHaveBeenCalled()
})
it('never mistakes a failed read for completion and retries the real checks', async () => {
  vi.mocked(teamKit).mockRejectedValueOnce(new Error('failed'))
  await act(async () => root.render(welcome()))
  expect(host.textContent).not.toMatch(/Setup complete|Open project/)
  await click('Try again')
  expect(host.textContent).toContain('Setup complete')
  await click('Open project')
  expect(openCrewAccess).not.toHaveBeenCalled()
})
it('suppresses duplicate welcomes under a join and honors the server welcome gate', async () => {
  await act(async () => root.render(<JoiningTeamProject.Provider value="copy">{welcome()}</JoiningTeamProject.Provider>))
  expect(teamRequest).not.toHaveBeenCalled()
  vi.mocked(teamRequest).mockResolvedValue({ welcome: false, setup: true })
  await act(async () => root.render(welcome()))
  expect(host.textContent).toBe('')
  expect(teamKit).not.toHaveBeenCalled()
})

it('does not claim completion before the workspace is available', async () => {
  await act(async () => root.render(welcome('member', vi.fn(), '')))
  expect(host.textContent).toContain('Your team')
  expect(host.textContent).not.toContain('Setup complete')
  expect(teamOnboardingApi.state).not.toHaveBeenCalled()
  await act(async () => root.render(welcome('member', vi.fn())))
  expect(host.textContent).toContain('Setup complete')
})
