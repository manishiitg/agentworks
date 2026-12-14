// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { beforeEach, expect, it, vi } from 'vitest'

const { apiGet, apiPost } = vi.hoisted(() => ({ apiGet: vi.fn(), apiPost: vi.fn() }))
vi.mock('../../services/api', () => ({ default: { get: apiGet, post: apiPost } }))

import { CompanyAppsConnections } from './CompanyAppsConnections'

const mine = (apps: unknown[], collapsed = false) => ({ data: { apps, collapsed } })

beforeEach(() => {
  ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  apiGet.mockReset(); apiPost.mockReset()
})

async function render() {
  const host = document.createElement('div')
  document.body.appendChild(host)
  await act(async () => { createRoot(host).render(<CompanyAppsConnections workspacePath="Crew/demo" />) })
  return host
}
const button = (host: HTMLElement, text: string) => Array.from(host.querySelectorAll('button')).find(b => b.textContent === text || b.getAttribute('aria-label') === text) as HTMLButtonElement
const row = (host: HTMLElement, name: string) => host.querySelector(`[data-testid="company-app-row-${name}"]`) as HTMLElement

it('shows nothing when the company has no apps', async () => {
  apiGet.mockResolvedValueOnce(mine([]))
  const host = await render()
  expect(host.textContent).toBe('')
  expect(apiGet).toHaveBeenCalledWith('/api/company-apps', { params: { workspace_path: 'Crew/demo' } })
})

it('shows each state the server decides and opens the sign-in for Connect', async () => {
  apiGet.mockResolvedValueOnce(mine([
    { name: 'Notion', state: 'connected' },
    { name: 'Linear', state: 'connect' },
    { name: 'Asana', state: 'waiting_for_admin' },
    { name: 'Jira', state: 'use_here' },
  ])).mockResolvedValue(mine([
    { name: 'Notion', state: 'connected' },
    { name: 'Linear', state: 'connect' },
    { name: 'Asana', state: 'waiting_for_admin' },
    { name: 'Jira', state: 'use_here' },
  ]))
  apiPost.mockResolvedValueOnce({ data: { name: 'Linear', auth_url: 'https://linear.example.com/authorize?x=1', connection_id: 'c1' } })
  const opened = vi.spyOn(window, 'open').mockReturnValue(null)
  const host = await render()
  expect(host.textContent).toContain('Organization')
  expect(host.textContent).toContain('1/4')
  expect(row(host, 'Notion').textContent).toContain('Connected')
  expect(row(host, 'Asana').textContent).toContain('Waiting for your admin')
  expect(button(row(host, 'Jira'), 'Use here')).toBeTruthy()
  await act(async () => { button(row(host, 'Linear'), 'Connect').click() })
  expect(apiPost).toHaveBeenCalledWith('/api/company-apps/connect', { workspace_path: 'Crew/demo', name: 'Linear' })
  expect(opened).toHaveBeenCalledWith('https://linear.example.com/authorize?x=1', '_blank', 'noopener,noreferrer')
  expect(row(host, 'Linear').textContent).toContain('Finish signing in…')
  expect(button(row(host, 'Linear'), 'Copy Linear sign-in link')).toBeTruthy()
  opened.mockRestore()
})

it('shows a copy-link icon for Google Connect in Organization and logs without the URL', async () => {
  const authUrl = 'https://accounts.google.com/o/oauth2/v2/auth?state=secret-google-state'
  apiGet.mockResolvedValue(mine([{ name: 'Google', state: 'connect' }]))
  apiPost.mockResolvedValueOnce({ data: { name: 'Google', auth_url: authUrl, connection_id: 'gmail_001' } })
  const opened = vi.spyOn(window, 'open').mockReturnValue(null)
  const writeText = vi.fn().mockResolvedValue(undefined)
  Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true })
  const info = vi.spyOn(console, 'info').mockImplementation(() => {})
  const host = await render()
  await act(async () => { button(row(host, 'Google'), 'Connect').click() })
  expect(row(host, 'Google').textContent).toContain('Finish signing in…')
  const copyBtn = button(row(host, 'Google'), 'Copy Google sign-in link')
  expect(copyBtn).toBeTruthy()
  await act(async () => { copyBtn.click() })
  expect(writeText).toHaveBeenCalledWith(authUrl)
  expect(info).toHaveBeenCalledWith('[GOOGLE_CONNECT] event=link_copied', { surface: 'organization_connections' })
  expect(JSON.stringify(info.mock.calls)).not.toContain('secret-google-state')
  opened.mockRestore()
  info.mockRestore()
})

it('hides an app for this person, shows it again, and folds the list', async () => {
  apiGet.mockResolvedValueOnce(mine([{ name: 'Linear', state: 'connect' }, { name: 'Figma', state: 'connect', hidden: true }]))
  apiPost.mockResolvedValue({ data: {} })
  const host = await render()
  expect(row(host, 'Figma')).toBeNull()
  await act(async () => { button(host, 'Hide Linear for me').click() })
  expect(apiPost).toHaveBeenCalledWith('/api/company-apps/view', { name: 'Linear', hidden: true })
  expect(host.textContent).toContain('You’ve hidden all of them.')
  await act(async () => { button(host, 'Hidden · 2').click() })
  await act(async () => { button(row(host, 'Figma'), 'Show').click() })
  expect(apiPost).toHaveBeenCalledWith('/api/company-apps/view', { name: 'Figma', hidden: false })
  await act(async () => { button(host, 'Organization').click() })
  expect(apiPost).toHaveBeenCalledWith('/api/company-apps/view', { collapsed: true })
  expect(host.textContent).toContain('0 connected · 2 more')
})

// RTS, 9 Dec: Slack's Connect opened a setup screen the project didn't have, and nothing happened.
it('says so when Connect names a setup screen this project does not have', async () => {
  apiGet.mockResolvedValue(mine([{ name: 'Google', state: 'connect' }]))
  apiPost.mockResolvedValueOnce({ data: { name: 'Google', open: 'mcp:gmail' } })
  const host = document.createElement('div')
  document.body.appendChild(host)
  const onOpenSetup = vi.fn(() => false)
  await act(async () => { createRoot(host).render(<CompanyAppsConnections workspacePath="Crew/demo" onOpenSetup={onOpenSetup} />) })
  await act(async () => { button(row(host, 'Google'), 'Connect').click() })
  expect(onOpenSetup).toHaveBeenCalledWith('mcp:gmail')
  expect(host.querySelector('[role="alert"]')?.textContent).toContain('Open Connections › Google to connect it.')
})

// Owner, 9 Dec: "From the company Vault" shows what the company Vault gives this person, with Use here where it can.
it('lists what the company Vault shares with the person and uses one here', async () => {
  localStorage.clear()
  const shared = [
    { kind: 'mcp', id: 'c-linear', name: 'Linear', from: ['Engineering'], state: 'used_here' },
    { kind: 'mcp', id: 'c-dd', name: 'Datadog', from: ['Engineering'], state: 'use_here' },
    { kind: 'shared_secret', id: 'OPENAI_API_KEY', name: 'OPENAI_API_KEY', from: ['everyone'], state: 'automatic' },
  ]
  apiGet.mockResolvedValueOnce({ data: { apps: [], collapsed: false, vault_shared: shared } })
    .mockResolvedValue({ data: { apps: [], collapsed: false, vault_shared: shared.map(item => item.id === 'c-dd' ? { ...item, state: 'used_here' } : item) } })
  apiPost.mockResolvedValueOnce({ data: { used: true } })
  const host = await render()
  const list = host.querySelector('[data-testid="company-vault-shared"]') as HTMLElement
  expect(list.textContent).toContain('2/3 used here')
  expect(host.querySelector('[data-testid="company-vault-shared-c-linear"]')?.textContent).toContain('connection · Engineering')
  expect(host.querySelector('[data-testid="company-vault-shared-OPENAI_API_KEY"]')?.textContent).toContain('Used automatically')
  await act(async () => { button(host.querySelector('[data-testid="company-vault-shared-c-dd"]') as HTMLElement, 'Use here').click() })
  expect(apiPost).toHaveBeenCalledWith('/api/company-apps/vault-use', { workspace_path: 'Crew/demo', kind: 'mcp', id: 'c-dd' })
  expect(host.querySelector('[data-testid="company-vault-shared-c-dd"]')?.textContent).toContain('Used here')
  expect(host.textContent).toContain('Datadog is now used in this project.')
})
