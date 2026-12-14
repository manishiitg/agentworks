// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { beforeEach, expect, it, vi } from 'vitest'

const { listCompanySkills, installIntoWorkspace, detachFromWorkspace, listWorkspaceSkills, deleteSkill } = vi.hoisted(() => ({
  listCompanySkills: vi.fn(),
  installIntoWorkspace: vi.fn(),
  detachFromWorkspace: vi.fn(),
  listWorkspaceSkills: vi.fn(),
  deleteSkill: vi.fn(),
}))

vi.mock('../../api/companySkills', async () => {
  const actual = await vi.importActual<typeof import('../../api/companySkills')>('../../api/companySkills')
  return {
    ...actual,
    companySkillsApi: {
      notices: vi.fn(),
      list: listCompanySkills,
      installIntoWorkspace,
      detachFromWorkspace,
    },
  }
})

vi.mock('../../api/skills', () => ({
  skillsApi: {
    packages: vi.fn(),
    listSkills: listWorkspaceSkills,
    deleteSkill,
  },
}))

vi.mock('../../products/productSurfaceConfig', () => ({
  isLocalDeployment: () => false,
}))

import { NewCompanySkillBanner } from './NewCompanySkillBanner'

beforeEach(() => {
  ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  window.localStorage.clear()
  listCompanySkills.mockReset()
  installIntoWorkspace.mockReset()
  detachFromWorkspace.mockReset()
  listWorkspaceSkills.mockReset()
  deleteSkill.mockReset()
})

const button = (host: HTMLElement, text: string) =>
  Array.from(host.querySelectorAll('button')).find(b => b.textContent?.includes(text)) as HTMLButtonElement

it('renders nothing for uninstalled company skills in a new project', async () => {
  listCompanySkills.mockResolvedValueOnce({
    skills: [
      {
        slug: 'release-notes',
        name: 'Release notes',
        description: 'Customer-ready notes',
        version: 'v_2',
        display_version: '1.0',
        has_scripts: false,
        file_count: 1,
        updated_at: '2026-12-09T09:00:00Z',
        updated_by: 'priya',
      },
    ],
  })
  listWorkspaceSkills.mockResolvedValueOnce({ skills: [] })

  const host = document.createElement('div')
  document.body.appendChild(host)
  await act(async () => {
    createRoot(host).render(<NewCompanySkillBanner workspacePath="Crew/new-project" />)
  })

  expect(host.textContent).toBe('')
})

it('shows update banner for installed company skills with a newer version and lets user update or ignore', async () => {
  listCompanySkills.mockResolvedValueOnce({
    skills: [
      {
        slug: 'release-notes',
        name: 'Release notes',
        description: 'Updated format',
        version: 'v_new',
        display_version: '1.2',
        has_scripts: false,
        file_count: 1,
        published_by_name: 'Priya Nair',
        updated_at: '2026-12-09T09:00:00Z',
        updated_by: 'priya',
      },
      {
        slug: 'deploy-checklist',
        name: 'Deploy checklist',
        description: 'Pre-flight checks',
        version: 'v_2',
        display_version: '2.0',
        has_scripts: false,
        file_count: 1,
        updated_at: '2026-12-09T08:00:00Z',
        updated_by: 'sam',
      },
    ],
  })
  listWorkspaceSkills.mockResolvedValueOnce({
    skills: [
      {
        folder_name: 'release-notes',
        frontmatter: { name: 'Release notes', description: '' },
        brain_source: JSON.stringify({ slug: 'release-notes', version: 'v_old' }),
        brain_edited: true,
      },
      {
        folder_name: 'deploy-checklist',
        frontmatter: { name: 'Deploy checklist', description: '' },
        brain_source: JSON.stringify({ slug: 'deploy-checklist', version: 'v_1' }),
        brain_edited: false,
      },
    ],
  })
  const draft = vi.fn(() => true)

  const onChanged = vi.fn()
  const host = document.createElement('div')
  document.body.appendChild(host)
  await act(async () => {
    createRoot(host).render(<NewCompanySkillBanner workspacePath="Crew/demo" draftRequest={draft} onChanged={onChanged} />)
  })

  expect(host.textContent).toContain('Skill update: Release notes v1.2')
  expect(host.textContent).toContain('Locally edited')
  expect(host.textContent).toContain('(+1 more)')

  await act(async () => {
    button(host, 'Update').click()
  })
  expect(installIntoWorkspace).not.toHaveBeenCalled()
  expect(draft).toHaveBeenCalledWith('company:release-notes', 'v_new', true)

  // Second skill update advances into view; Ignore persists the ignored version.
  expect(host.textContent).toContain('Skill update: Deploy checklist v2.0')
  await act(async () => {
    button(host, 'Ignore').click()
  })
  expect(host.textContent).toBe('')
  expect(window.localStorage.getItem('agentworks:ignored-company-skill-updates:Crew/demo')).toContain('"deploy-checklist":"v_2"')
})

it('shows removed banner when an installed company skill is removed and supports Remove or Keep local copy', async () => {
  listCompanySkills.mockResolvedValueOnce({ skills: [] })
  listWorkspaceSkills.mockResolvedValueOnce({
    skills: [
      {
        folder_name: 'old-skill',
        frontmatter: { name: 'Old skill', description: '' },
        brain_source: JSON.stringify({ slug: 'old-skill', version: 'v_1' }),
      },
      {
        folder_name: 'revoked-skill',
        frontmatter: { name: 'Revoked skill', description: '' },
        brain_source: JSON.stringify({ slug: 'revoked-skill', version: 'v_1' }),
      },
    ],
  })
  deleteSkill.mockResolvedValueOnce(undefined)
  detachFromWorkspace.mockResolvedValueOnce({ detached: true, slug: 'revoked-skill' })

  const onChanged = vi.fn()
  const host = document.createElement('div')
  document.body.appendChild(host)
  await act(async () => {
    createRoot(host).render(<NewCompanySkillBanner workspacePath="Crew/demo" onChanged={onChanged} />)
  })

  expect(host.textContent).toContain('Old skill was removed from Organization Skills')
  await act(async () => {
    button(host, 'Remove from project').click()
  })
  expect(deleteSkill).toHaveBeenCalledWith('old-skill', 'Crew/demo')
  expect(onChanged).toHaveBeenCalledWith('Removed Old skill from this project.')

  expect(host.textContent).toContain('Revoked skill was removed from Organization Skills')
  await act(async () => {
    button(host, 'Keep local copy').click()
  })
  expect(detachFromWorkspace).toHaveBeenCalledWith('revoked-skill', 'Crew/demo')
  expect(onChanged).toHaveBeenCalledWith('Kept Revoked skill as a local project skill.')
  expect(host.textContent).toBe('')
})

it('skips company skills list when no installed skills have a company source marker', async () => {
  listWorkspaceSkills.mockResolvedValueOnce({
    skills: [{ folder_name: 'local-only', frontmatter: { name: 'Local only', description: '' } }],
  })

  const host = document.createElement('div')
  document.body.appendChild(host)
  await act(async () => {
    createRoot(host).render(<NewCompanySkillBanner workspacePath="Crew/local-only" />)
  })

  expect(listCompanySkills).not.toHaveBeenCalled()
  expect(host.textContent).toBe('')
})

it('does not show false removed banners when company server is unavailable or unlinked (local/SSH)', async () => {
  listWorkspaceSkills.mockResolvedValueOnce({
    skills: [
      {
        folder_name: 'release-notes',
        frontmatter: { name: 'Release notes', description: '' },
        brain_source: JSON.stringify({ slug: 'release-notes', version: 'v_1' }),
      },
    ],
  })
  listCompanySkills.mockResolvedValueOnce({
    skills: [],
    available: false,
    reason: 'unreachable',
  })

  const host = document.createElement('div')
  document.body.appendChild(host)
  await act(async () => {
    createRoot(host).render(<NewCompanySkillBanner workspacePath="Crew/ssh-proj" />)
  })

  expect(listCompanySkills).toHaveBeenCalledWith(undefined, 'Crew/ssh-proj')
  expect(host.textContent).toBe('')
})

it('only drafts a current share after rechecking the exact release', async () => {
  const { companySkillsApi } = await import('../../api/companySkills')
  const { skillsApi } = await import('../../api/skills')
  const share = { id: 'company-plugin:guide', name: 'Guide', notice: 'event', digest: 'one', audience: 'Team' as const }
  const older = { ...share, notice: 'old', name: 'Earlier', id: 'company:earlier', audience: 'Company' as const }
  const installed = { ...share, notice: 'done', name: 'Installed', id: 'company:done' }
  vi.mocked(companySkillsApi.notices).mockResolvedValue([older, installed, share])
  vi.mocked(skillsApi.packages).mockResolvedValue({ installed: [], plugins: [{...share, state: 'available'}, {...older, state: 'available'}, {...installed, state: 'installed'}] })
  listWorkspaceSkills.mockResolvedValue({ skills: [] })
  const host = document.createElement('div')
  const root = createRoot(host)
  const draft = vi.fn(() => true)
  await act(async () => root.render(<NewCompanySkillBanner workspacePath="Crew/example" project="team" draftRequest={draft} />))
  expect(host.textContent).toContain('Guide')
  await act(async () => button(host, '+1 more').click())
  expect(host.textContent).not.toContain('Installed')
  await act(async () => button(host, 'Earlier').click())
  expect(host.textContent).toContain('Earlier')
  expect(draft).not.toHaveBeenCalled()
  await act(async () => button(host, 'Install in chat').click())
  expect(draft).toHaveBeenCalledWith(older.id, older.digest, false)
  draft.mockClear()
  await act(async () => root.render(null))
  await act(async () => root.render(<NewCompanySkillBanner workspacePath="Crew/example" project="team" draftRequest={draft} />))
  expect(host.textContent).not.toContain('Earlier')
  expect(host.textContent).toContain('Guide')
  vi.mocked(companySkillsApi.notices).mockResolvedValue([])
  await act(async () => button(host, 'Install in chat').click())
  expect(draft).not.toHaveBeenCalled()
  expect(host.textContent).not.toContain('Guide')
  await act(async () => root.unmount())
})

it('uses a single event-driven refresh without 60s/focus/visibility/busy-churn polling (#7919)', async () => {
  const { companySkillsApi } = await import('../../api/companySkills')
  const { skillsApi } = await import('../../api/skills')
  const noticesMock = vi.mocked(companySkillsApi.notices)
  const packagesMock = vi.mocked(skillsApi.packages)
  noticesMock.mockReset()
  packagesMock.mockReset()
  const share = { id: 'company-plugin:guide', name: 'Guide', notice: 'notice-1', digest: 'd1', audience: 'Team' as const }
  noticesMock.mockResolvedValue([share])
  packagesMock.mockResolvedValue({ installed: [], plugins: [{ ...share, state: 'available' }] })
  listWorkspaceSkills.mockResolvedValue({ skills: [] })

  vi.useFakeTimers()
  const host = document.createElement('div')
  const root = createRoot(host)
  const draft = vi.fn(() => true)
  try {
    await act(async () => {
      root.render(<NewCompanySkillBanner workspacePath="Crew/example" project="proj-a" draftRequest={draft} />)
    })
    expect(noticesMock).toHaveBeenCalledTimes(1)
    expect(packagesMock).toHaveBeenCalledTimes(1)

    // Advancing 5 minutes, focusing window, changing visibility, and unrelated team-updated must NOT poll.
    await act(async () => {
      vi.advanceTimersByTime(5 * 60_000)
      window.dispatchEvent(new Event('focus'))
      document.dispatchEvent(new Event('visibilitychange'))
      window.dispatchEvent(new CustomEvent('agentworks:team-updated', { detail: { project: 'proj-other' } }))
      await Promise.resolve()
    })
    expect(noticesMock).toHaveBeenCalledTimes(1)
    expect(packagesMock).toHaveBeenCalledTimes(1)

    // Matching project team-updated triggers one refresh (coalescing bursts while in-flight).
    let resolveNotices!: (value: typeof share[]) => void
    noticesMock.mockImplementationOnce(() => new Promise(resolve => { resolveNotices = resolve }))
    await act(async () => {
      window.dispatchEvent(new CustomEvent('agentworks:team-updated', { detail: { project: 'proj-a' } }))
      window.dispatchEvent(new CustomEvent('agentworks:team-updated', { detail: { project: 'proj-a' } }))
      await Promise.resolve()
    })
    expect(noticesMock).toHaveBeenCalledTimes(2)
    await act(async () => {
      resolveNotices([share])
      await Promise.resolve()
    })
    expect(packagesMock).toHaveBeenCalledTimes(2)

    // Dismissing calls notices ONCE with the dismiss ID (no self-echo or busy-flip refetch).
    noticesMock.mockResolvedValueOnce([])
    const dismissBtn = host.querySelector<HTMLButtonElement>('button[aria-label="Dismiss plugin notice"]')!
    expect(dismissBtn).toBeTruthy()
    await act(async () => {
      dismissBtn.click()
      await Promise.resolve()
    })
    expect(noticesMock).toHaveBeenCalledTimes(3)
    expect(noticesMock).toHaveBeenLastCalledWith('Crew/example', 'proj-a', 'notice-1')
  } finally {
    await act(async () => root.unmount())
    vi.useRealTimers()
  }
})
