// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { beforeEach, expect, it, vi } from 'vitest'

const { apiGet, apiDelete } = vi.hoisted(() => ({
  apiGet: vi.fn(),
  apiDelete: vi.fn(),
}))

vi.mock('../../../services/api', () => ({
  default: { get: apiGet, delete: apiDelete },
}))
vi.mock('../../../components/ui/ConfirmationDialog', () => ({
  default: ({ isOpen, onConfirm, title }: { isOpen: boolean; onConfirm: () => void; title: string }) =>
    isOpen ? (
      <div role="dialog">
        <p>{title}</p>
        <button type="button" onClick={onConfirm}>Confirm remove</button>
      </div>
    ) : null,
}))
vi.mock('../../../components/ui/MarkdownRenderer', () => ({
  MarkdownRenderer: ({ content }: { content: string }) => <div data-testid="markdown-preview">{content}</div>,
}))

import { useAuthStore } from '../../../stores/useAuthStore'
import { CompanySkillsPanel } from './CompanySkillsPanel'

beforeEach(() => {
  ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  apiGet.mockReset()
  apiDelete.mockReset()
  useAuthStore.setState({ user: { id: 'teammate', username: 'teammate', is_admin: false } as never })
})

async function render() {
  const host = document.createElement('div')
  document.body.appendChild(host)
  await act(async () => {
    createRoot(host).render(<CompanySkillsPanel />)
  })
  return host
}

const button = (host: HTMLElement, text: string) =>
  Array.from(host.querySelectorAll('button')).find(b => b.textContent?.includes(text)) as HTMLButtonElement

it('lists company skills with publisher and access, inspects multiple files, and removes an authored text skill', async () => {
  apiGet
    .mockResolvedValueOnce({
      data: {
        can_publish: true,
        can_publish_scripts: false,
        current_user_id: 'teammate',
        skills: [
          {
            slug: 'release-notes',
            name: 'Release notes',
            description: 'Customer-ready release notes.',
            version: 'v_1234567890',
            has_scripts: false,
            file_count: 2,
            published_by: 'teammate',
            published_by_name: 'Priya Nair',
            access: 'users',
            allowed_users: ['u-sam'],
            updated_at: new Date().toISOString(),
            updated_by: 'teammate',
          },
        ],
      },
    })
    .mockResolvedValueOnce({
      data: {
        slug: 'release-notes',
        name: 'Release notes',
        description: 'Customer-ready release notes.',
        version: 'v_1234567890',
        has_scripts: false,
        file_count: 2,
        published_by: 'teammate',
        published_by_name: 'Priya Nair',
        access: 'users',
        allowed_users: ['u-sam'],
        updated_at: new Date().toISOString(),
        updated_by: 'teammate',
        files: [
          { path: 'SKILL.md', content: '---\nname: release-notes\ndescription: Customer-ready release notes.\n---\n# Release Notes\nPrimary guide' },
          { path: 'references/style.md', content: 'Keep it concise.' },
        ],
      },
    })
    .mockResolvedValueOnce({
      data: { can_publish: true, can_publish_scripts: false, skills: [] },
    })
  apiDelete.mockResolvedValueOnce({ data: { deleted: true } })

  const host = await render()
  expect(host.textContent).toContain('Release notes')
  expect(host.textContent).toContain('Published by Priya Nair')
  expect(host.textContent).toContain('1 person')
  expect(host.textContent).toContain('company:release-notes')

  await act(async () => {
    button(host, 'Inspect').click()
  })
  const preview = host.querySelector('[data-testid="markdown-preview"]')
  expect(preview?.textContent).toContain('Primary guide')
  expect(preview?.textContent).not.toContain('description: Customer-ready release notes.')
  expect(host.textContent).toContain('references/style.md')

  await act(async () => {
    button(host, 'Raw').click()
  })
  expect(host.querySelector('pre')?.textContent).toContain('description: Customer-ready release notes.')

  await act(async () => {
    button(host, 'Preview').click()
  })
  await act(async () => {
    button(host, 'references/style.md').click()
  })
  expect(host.textContent).toContain('Keep it concise.')

  await act(async () => {
    button(host, 'Remove skill').click()
  })
  await act(async () => {
    button(host, 'Confirm remove').click()
  })
  expect(apiDelete).toHaveBeenCalledWith('/api/company-skills/release-notes')
  expect(host.textContent).toContain('Publish, update, and assign skills from any chat')
})

it('shows agent chat publishing instructions when empty or toggled', async () => {
  apiGet.mockResolvedValueOnce({ data: { can_publish: true, can_publish_scripts: false, skills: [] } })

  const host = await render()
  expect(host.textContent).toContain('Publish, update, and assign skills from any chat')
  expect(host.textContent).toContain('company_skills')
  expect(host.textContent).toContain('Publish my release-notes skill from this project to Organization Skills')
})
