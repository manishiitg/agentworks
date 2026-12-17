// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { beforeEach, expect, it, vi } from 'vitest'

const { apiGet } = vi.hoisted(() => ({
  apiGet: vi.fn(),
}))

vi.mock('../../../services/api', () => ({
  default: { get: apiGet },
}))
vi.mock('../../../components/ui/MarkdownRenderer', () => ({
  MarkdownRenderer: ({ content }: { content: string }) => <div data-testid="markdown-preview">{content}</div>,
}))

import { useAuthStore } from '../../../stores/useAuthStore'
import { CompanySkillsPanel } from './CompanySkillsPanel'

beforeEach(() => {
  ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  apiGet.mockReset()
  useAuthStore.setState({ user: { id: 'teammate', username: 'teammate', is_admin: false } as never })
})

async function render() {
  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  await act(async () => {
    root.render(<CompanySkillsPanel />)
  })
  return { host, unmount: async () => { await act(async () => { root.unmount() }); host.remove() } }
}

const button = (host: HTMLElement, text: string) =>
  Array.from(host.querySelectorAll('button')).find(b => b.textContent?.includes(text)) as HTMLButtonElement | undefined

it('shows Organization Plugins with resolved Team & People names, omits Instructions pill, and stays view-only for non-admins', async () => {
  apiGet
    .mockResolvedValueOnce({
      data: {
        is_admin: false,
        can_publish: false,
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
            published_by: 'admin',
            published_by_name: 'Alex Rivera',
            access: 'users',
            allowed_teams: ['cteam_eng'],
            allowed_team_names: ['Engineering'],
            allowed_users: ['u-sam'],
            allowed_user_names: ['Sam Chen'],
            updated_at: new Date().toISOString(),
            updated_by: 'admin',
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
        published_by: 'admin',
        published_by_name: 'Alex Rivera',
        access: 'users',
        allowed_team_names: ['Engineering'],
        allowed_user_names: ['Sam Chen'],
        updated_at: new Date().toISOString(),
        updated_by: 'admin',
        files: [
          { path: 'SKILL.md', content: '---\nname: release-notes\ndescription: Customer-ready release notes.\n---\n# Release Notes\nPrimary guide' },
          { path: 'references/style.md', content: 'Keep it concise.' },
        ],
      },
    })

  const { host, unmount } = await render()
  expect(host.textContent).toContain('Plugins')
  expect(host.textContent).toContain('Release notes')
  expect(host.textContent).toContain('Engineering, Sam Chen')
  expect(host.textContent).not.toContain('Instructions')
  expect(host.textContent).not.toContain('1 team')
  expect(host.textContent).not.toContain('1 person')
  // Non-admin does not see Manage via chat or any UI Remove button
  expect(button(host, 'Manage via chat')).toBeUndefined()

  await act(async () => {
    button(host, 'Inspect')!.click()
  })
  const preview = host.querySelector('[data-testid="markdown-preview"]')
  expect(preview?.textContent).toContain('Primary guide')
  expect(preview?.textContent).not.toContain('description: Customer-ready release notes.')
  expect(host.textContent).not.toContain('Remove skill')
  expect(host.textContent).not.toContain('Remove plugin')

  await act(async () => {
    button(host, 'Raw')!.click()
  })
  expect(host.querySelector('pre')?.textContent).toContain('description: Customer-ready release notes.')

  await unmount()
})

it('shows Manage via chat guide to admins only', async () => {
  useAuthStore.setState({ user: { id: 'admin', username: 'admin', is_admin: true } as never })
  apiGet.mockResolvedValueOnce({
    data: {
      is_admin: true,
      can_publish: true,
      can_publish_scripts: true,
      skills: [
        {
          slug: 'deploy-helper',
          name: 'Deploy helper',
          description: 'Runs checks.',
          version: 'v_1',
          has_scripts: true,
          file_count: 1,
          access: 'company',
          updated_at: new Date().toISOString(),
          updated_by: 'admin',
        },
      ],
    },
  })

  const { host, unmount } = await render()
  expect(host.textContent).toContain('Includes scripts')
  const manageBtn = button(host, 'Manage via chat')
  expect(manageBtn).toBeTruthy()
  await act(async () => {
    manageBtn!.click()
  })
  expect(host.querySelector('[data-testid="company-skills-agent-guide"]')?.textContent).toContain('Remove a plugin')

  await unmount()
})
