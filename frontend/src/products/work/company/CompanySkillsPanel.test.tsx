// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { beforeEach, expect, it, vi } from 'vitest'

const { apiGet, apiPost, apiPut, apiDelete } = vi.hoisted(() => ({
  apiGet: vi.fn(),
  apiPost: vi.fn(),
  apiPut: vi.fn(),
  apiDelete: vi.fn(),
}))

vi.mock('../../../services/api', () => ({
  default: { get: apiGet, post: apiPost, put: apiPut, delete: apiDelete },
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

import { useAuthStore } from '../../../stores/useAuthStore'
import { CompanySkillsPanel } from './CompanySkillsPanel'

beforeEach(() => {
  ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  apiGet.mockReset()
  apiPost.mockReset()
  apiPut.mockReset()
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

function setInputValue(input: HTMLInputElement, value: string) {
  Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')?.set?.call(input, value)
  input.dispatchEvent(new Event('input', { bubbles: true }))
}

it('lists company skills, inspects multiple files, and removes an authored text skill', async () => {
  apiGet
    .mockResolvedValueOnce({
      data: {
        can_publish: true,
        can_publish_scripts: false,
        skills: [
          {
            slug: 'release-notes',
            name: 'Release notes',
            description: 'Customer-ready release notes.',
            version: 'v_1234567890',
            has_scripts: false,
            file_count: 2,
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
        updated_at: new Date().toISOString(),
        updated_by: 'teammate',
        files: [
          { path: 'SKILL.md', content: '# Release Notes\nPrimary guide' },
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
  expect(host.textContent).toContain('company:release-notes')

  await act(async () => {
    button(host, 'Inspect').click()
  })
  expect(host.textContent).toContain('Primary guide')
  expect(host.textContent).toContain('references/style.md')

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
  expect(host.textContent).toContain('No company skills yet')
})

it('publishes an instruction-only skill from the Write SKILL.md tab with Specific people access', async () => {
  apiGet
    .mockResolvedValueOnce({ data: { can_publish: true, can_publish_scripts: false, skills: [] } })
    .mockResolvedValueOnce({
      data: {
        users: [
          { id: 'u-priya', username: 'Priya Nair', email: 'priya@example.com' },
          { id: 'u-sam', username: 'Sam Chen', email: 'sam@example.com' },
        ],
      },
    })
    .mockResolvedValueOnce({
      data: {
        can_publish: true,
        can_publish_scripts: false,
        skills: [
          {
            slug: 'weekly-digest',
            name: 'weekly-digest',
            description: 'Summarize the week',
            version: 'v_abcdef12',
            has_scripts: false,
            file_count: 1,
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
  apiPost.mockResolvedValueOnce({
    data: {
      slug: 'weekly-digest',
      name: 'weekly-digest',
      description: 'Summarize the week',
      version: 'v_abcdef12',
      has_scripts: false,
      file_count: 1,
      published_by: 'teammate',
      published_by_name: 'Priya Nair',
      access: 'users',
      allowed_users: ['u-sam'],
      updated_at: new Date().toISOString(),
      updated_by: 'teammate',
    },
  })

  const host = await render()
  await act(async () => {
    button(host, 'Add skill').click()
  })
  await act(async () => {
    button(host, 'Write SKILL.md').click()
  })
  const nameInput = host.querySelector('#company-skill-name') as HTMLInputElement
  const descInput = host.querySelector('#company-skill-desc') as HTMLInputElement
  await act(async () => {
    setInputValue(nameInput, 'weekly-digest')
    setInputValue(descInput, 'Summarize the week')
  })
  await act(async () => {
    button(host, 'Specific people').click()
  })
  await act(async () => {
    button(host, 'Sam Chen').click()
  })
  await act(async () => {
    button(host, 'Publish skill').click()
  })
  expect(apiPost).toHaveBeenCalledWith(
    '/api/company-skills',
    expect.objectContaining({
      slug: 'weekly-digest',
      access: 'users',
      allowed_users: ['u-sam'],
      files: [expect.objectContaining({ path: 'SKILL.md' })],
    }),
  )
  expect(host.textContent).toContain('Published company:weekly-digest')
  expect(host.textContent).toContain('Published by Priya Nair')
})
