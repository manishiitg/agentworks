// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { beforeEach, expect, it, vi } from 'vitest'

const { listCompanySkills, installIntoWorkspace, listWorkspaceSkills } = vi.hoisted(() => ({
  listCompanySkills: vi.fn(),
  installIntoWorkspace: vi.fn(),
  listWorkspaceSkills: vi.fn(),
}))

vi.mock('../../api/companySkills', async () => {
  const actual = await vi.importActual<typeof import('../../api/companySkills')>('../../api/companySkills')
  return {
    ...actual,
    companySkillsApi: {
      list: listCompanySkills,
      get: vi.fn(),
      installIntoWorkspace,
    },
  }
})

vi.mock('../../api/skills', () => ({
  skillsApi: {
    defaultPlugins: vi.fn(async (_: string, change?: { installed: boolean }) => ({
      can_manage: true,
      plugins: [{ id: 'agentworks.review', command: 'review', description: 'Review a plan', installed: change?.installed ?? true }],
    })),
    listSkills: listWorkspaceSkills,
    deleteSkill: vi.fn(),
  },
}))

vi.mock('../productSurfaceConfig', () => ({
  isLocalDeployment: () => true,
}))

vi.mock('../../components/skills/SkillsManagerPanel', () => ({
  default: ({ headerAction }: { headerAction?: React.ReactNode }) => (
    <section aria-label="Installed skills">{headerAction}</section>
  ),
}))

vi.mock('../../components/skills/DiscoverSkillsDialog', () => ({
  default: () => null,
}))

vi.mock('./projectProduct', () => ({
  useProjectProduct: () => ({ profileId: 'work', profileVersion: 1, noun: 'project' }),
}))

vi.mock('../../stores/useChatStore', () => ({
  useChatStore: Object.assign(
    (select: (state: unknown) => unknown) => select({ chatTabs: {} }),
    { getState: () => ({ chatTabs: {}, addToast: vi.fn(), setTabConfig: vi.fn(), setTabMetadata: vi.fn() }) },
  ),
}))

import { WorkSkillsPanel } from './WorkSkillsPanel'

beforeEach(() => {
  ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  listCompanySkills.mockReset()
  installIntoWorkspace.mockReset()
  listWorkspaceSkills.mockReset()
})

it('shows the Company tab in local/SSH mode when linked to a company server', async () => {
  const companyResp = {
    skills: [
      {
        slug: 'release-notes',
        name: 'Release notes',
        description: 'Draft release notes',
        version: 'v_1',
        display_version: '1.0',
        has_scripts: false,
        file_count: 1,
        updated_at: '2026-12-09T10:00:00Z',
        updated_by: 'priya',
      },
    ],
    available: true,
    server_name: 'Example Corp',
    can_publish: true,
    can_publish_scripts: false,
  }
  listCompanySkills.mockResolvedValue(companyResp)
  listWorkspaceSkills.mockResolvedValue({ skills: [] })

  const host = document.createElement('div')
  document.body.appendChild(host)
  await act(async () => {
    createRoot(host).render(
      <WorkSkillsPanel workspacePath="Crew/ssh-proj" projectId="ssh-proj" tabId="tab-1" onSelectedSkillsChange={async () => {}} />,
    )
  })

  const companyTab = Array.from(host.querySelectorAll('button')).find(b => b.textContent?.trim() === 'Company')
  expect(companyTab).toBeTruthy()

  await act(async () => {
    companyTab!.click()
  })
  expect(host.textContent).toContain('Release notes')
  expect(listCompanySkills).toHaveBeenCalledWith(undefined, 'Crew/ssh-proj')
})

it('hides the Company tab in local mode when no company server is linked', async () => {
  listCompanySkills.mockResolvedValue({
    skills: [],
    available: false,
    reason: 'no_server',
    can_publish: false,
    can_publish_scripts: false,
  })

  const host = document.createElement('div')
  document.body.appendChild(host)
  await act(async () => {
    createRoot(host).render(
      <WorkSkillsPanel workspacePath="Crew/local-only" projectId="local-only" tabId="tab-1" onSelectedSkillsChange={async () => {}} />,
    )
  })

  const companyTab = Array.from(host.querySelectorAll('button')).find(b => b.textContent?.trim() === 'Company')
  expect(companyTab).toBeFalsy()
})

it('confirms removal and restores a default even without a company connection', async () => {
  listCompanySkills.mockResolvedValue({ available: false, skills: [] })
  const host = document.createElement('div')
  const root = createRoot(host)
  const click = async (text: string) => {
    const button = Array.from(host.querySelectorAll('button')).find(b => b.textContent?.trim() === text)
    expect(button, text).toBeTruthy()
    await act(async () => { button!.click() })
  }
  await act(async () => {
    root.render(<WorkSkillsPanel workspacePath="Crew/defaults" projectId="defaults" tabId="a" onSelectedSkillsChange={async () => {}} />)
  })
  await click('Default plugins')
  await click('Remove…')
  await click('Cancel')
  await click('Remove…')
  await click('Remove command')
  expect(host.textContent).toContain('Removed')
  await click('Restore')
  expect(host.textContent).toContain('Remove…')
  await act(async () => root.unmount())
})
