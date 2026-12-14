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

const openDraft = vi.hoisted(() => vi.fn())
vi.mock('../../utils/workspacePaneChat', () => ({ openWorkspacePaneChatWithDraft: openDraft }))

vi.mock('../../api/skills', () => ({
  skillsApi: {
    packages: vi.fn(async () => ({ installed: [{ current: { id: 'one', name: 'Test kit', source: 'sample/kit', version: '1.0', digest: 'abc', skills: [{ name: 'one' }, { name: 'two' }] } }] })),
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
  default: ({ headerAction, renderInventory }: React.ComponentProps<typeof import('../../components/skills/SkillsManagerPanel').default>) => (
    <section aria-label="Installed skills">{headerAction}{renderInventory?.([{
      folder_name: 'demo', frontmatter: { name: 'demo', description: 'Show a demo' }, content: '', file_path: 'skills/demo/SKILL.md',
    }], vi.fn())}</section>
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

it('shows the Company option in local/SSH mode when linked to a company server', async () => {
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

  await act(async () => { Array.from(host.querySelectorAll('button')).find(b => b.textContent === 'More install options')!.click() })
  const companyTab = Array.from(host.querySelectorAll('button')).find(b => b.textContent?.trim() === 'Organization')
  expect(companyTab).toBeTruthy()

  await act(async () => {
    companyTab!.click()
  })
  expect(host.textContent).toContain('Release notes')
  expect(listCompanySkills).toHaveBeenCalledWith(undefined, 'Crew/ssh-proj')
})

it('hides the Company option in local mode when no company server is linked', async () => {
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

  await act(async () => { Array.from(host.querySelectorAll('button')).find(b => b.textContent === 'More install options')!.click() })
  const companyTab = Array.from(host.querySelectorAll('button')).find(b => b.textContent?.trim() === 'Organization')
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
  await click('Manage built-ins')
  await click('Remove…')
  await click('Cancel')
  await click('Remove…')
  await click('Remove command')
  expect(host.textContent).toContain('Removed')
  await click('Restore')
  expect(host.textContent).toContain('Remove…')
  await act(async () => root.unmount())
})

it('lists packages, project skills and built-ins together and opens a draft in this chat', async () => {
  const host = document.createElement('div')
  const root = createRoot(host)
  await act(async () => root.render(<WorkSkillsPanel workspacePath="Crew/draft" projectId="draft" tabId="chat-a" onSelectedSkillsChange={async () => {}} />))
  expect(host.querySelector('[role="tablist"]')).toBeNull()
  expect(host.textContent).toContain('Installed · 3')
  expect(host.textContent).toContain('2 skills · GitHub')
  expect(host.textContent).toContain('/demo')
  expect(host.textContent).toContain('/review')
  expect(listCompanySkills).not.toHaveBeenCalled()
  const click = async (text: string) => {
    await act(async () => { Array.from(host.querySelectorAll('button')).find(b => b.textContent?.includes(text))!.click() })
  }
  await click('Install in chat')
  expect(openDraft).toHaveBeenCalledWith({ tabId: 'chat-a', message: expect.stringContaining('ask before installing') })
  await click('Test kit')
  expect(host.textContent).toContain('Check for updates')
  expect(host.querySelector('form')).toBeNull()
  await act(async () => root.unmount())
})

it('dismisses a no-install notice on this device without suppressing later withdrawals', async () => {
  const { skillsApi } = await import('../../api/skills')
  const host = document.createElement('div')
  const root = createRoot(host)
  const open = async (event: string, key: number) => {
    vi.mocked(skillsApi.packages).mockResolvedValueOnce({ installed: [], withdrawals: [event], cleanup_incomplete: key === 1 })
    await act(async () => root.render(<WorkSkillsPanel key={key} workspacePath="Crew/empty" projectId="empty" tabId="a" onSelectedSkillsChange={async () => {}} />))
  }
  const done = () => Array.from(host.querySelectorAll('button')).find(b => b.textContent === 'Done')
  await open('first', 1)
  expect(host.textContent).not.toMatch(/Nothing to remove|not installed/)
  expect(host.textContent).toContain('old plugin files')
  await act(async () => { done()!.click() })
  await open('first', 2)
  expect(done()).toBeUndefined()
  await open('next', 3)
  expect(done()).toBeTruthy()
  await act(async () => root.unmount())
})
