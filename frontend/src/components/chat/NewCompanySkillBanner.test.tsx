// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { beforeEach, expect, it, vi } from 'vitest'

const { listCompany, installCompany, listProject } = vi.hoisted(() => ({
  listCompany: vi.fn(),
  installCompany: vi.fn(),
  listProject: vi.fn(),
}))

vi.mock('../../products/productSurfaceConfig', () => ({ isLocalDeployment: () => false }))
vi.mock('../../api/companySkills', () => ({
  companySkillsApi: { list: listCompany, installIntoWorkspace: installCompany },
}))
vi.mock('../../api/skills', () => ({
  skillsApi: { listSkills: listProject },
}))

import { NewCompanySkillBanner } from './NewCompanySkillBanner'

beforeEach(() => {
  ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  window.localStorage.clear()
  listCompany.mockReset()
  installCompany.mockReset()
  listProject.mockReset()
})

it('shows newly shared uninstalled skill in chat area and supports Install and Ignore', async () => {
  listCompany.mockResolvedValue({
    skills: [
      {
        slug: 'release-notes',
        name: 'Release Notes',
        description: 'Draft release notes',
        version: 'v_111',
        has_scripts: false,
        file_count: 2,
        published_by_name: 'Priya Nair',
        updated_at: '2026-12-09T04:00:00Z',
        updated_by: 'u-priya',
      },
      {
        slug: 'incident-triage',
        name: 'Incident Triage',
        description: 'Triage alerts',
        version: 'v_222',
        has_scripts: false,
        file_count: 1,
        published_by_name: 'Alex Rivera',
        updated_at: '2026-12-08T04:00:00Z',
        updated_by: 'u-alex',
      },
    ],
  })
  listProject.mockResolvedValue({ skills: [] })
  installCompany.mockResolvedValue({ installed: true, slug: 'release-notes', version: 'v_111', files: 2 })

  const onInstalled = vi.fn()
  const host = document.createElement('div')
  document.body.appendChild(host)
  await act(async () => {
    createRoot(host).render(<NewCompanySkillBanner workspacePath="Crew/demo" onInstalled={onInstalled} />)
  })

  expect(host.textContent).toContain('New skill: Release Notes')
  expect(host.textContent).toContain('Priya Nair')
  expect(host.textContent).toContain('(+1 more)')

  const installBtn = Array.from(host.querySelectorAll('button')).find(b => b.textContent === 'Install')!
  await act(async () => {
    installBtn.click()
  })
  expect(installCompany).toHaveBeenCalledWith('release-notes', 'Crew/demo', false)
  expect(onInstalled).toHaveBeenCalled()
  expect(host.textContent).toContain('New skill: Incident Triage')

  const ignoreBtn = Array.from(host.querySelectorAll('button')).find(b => b.textContent === 'Ignore')!
  await act(async () => {
    ignoreBtn.click()
  })
  expect(host.textContent).toBe('')
  expect(window.localStorage.getItem('agentworks:ignored-company-skills:Crew/demo')).toContain('incident-triage')
})
