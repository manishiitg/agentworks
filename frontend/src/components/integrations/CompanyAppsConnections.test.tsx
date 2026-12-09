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
  expect(host.textContent).toContain('Your company’s apps')
  expect(host.textContent).toContain('1/4')
  expect(row(host, 'Notion').textContent).toContain('Connected')
  expect(row(host, 'Asana').textContent).toContain('Waiting for your admin')
  expect(button(row(host, 'Jira'), 'Use here')).toBeTruthy()
  await act(async () => { button(row(host, 'Linear'), 'Connect').click() })
  expect(apiPost).toHaveBeenCalledWith('/api/company-apps/connect', { workspace_path: 'Crew/demo', name: 'Linear' })
  expect(opened).toHaveBeenCalledWith('https://linear.example.com/authorize?x=1', '_blank', 'noopener,noreferrer')
  expect(row(host, 'Linear').textContent).toContain('Finish signing in…')
  opened.mockRestore()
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
  await act(async () => { button(host, 'Your company’s apps').click() })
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
