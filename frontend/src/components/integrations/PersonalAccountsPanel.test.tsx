// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const state = vi.hoisted(() => ({
  accountsResponse: {
    accounts: [] as Record<string, unknown>[],
    can_connect: true,
    notice: 'Anyone who can run or change this item can use this Google account through it.',
    in_use: { id: 'c1', email: 'maya.patel@example.com', company_default: true },
  },
  googleAppConfigured: false,
}))

vi.mock('../../stores/useAuthStore', () => ({
  useAuthStore: (selector: (store: { user: { id: string }; isMultiUserMode: boolean }) => unknown) =>
    selector({ user: { id: 'alice' }, isMultiUserMode: false }),
}))
vi.mock('../../stores/useChatStore', () => ({
  useChatStore: (selector: (store: { chatTabs: Record<string, { sessionId: string }> }) => unknown) =>
    selector({ chatTabs: { 'tab-1': { sessionId: 'sess-1' } } }),
}))
vi.mock('../../services/api', () => ({
  default: {
    get: vi.fn(async () => ({ data: state.accountsResponse })),
    post: vi.fn(async () => ({ data: { message: 'Updated.' } })),
  },
  getApiBaseUrl: () => 'http://localhost:18743',
}))
vi.mock('../../api/googleApp', () => ({
  googleAppApi: { status: vi.fn(async () => ({ configured: state.googleAppConfigured })) },
}))
vi.mock('../../products/work/GoogleAccountConnect', () => ({
  GoogleAccountConnect: () => <div data-testid="google-connect-form">Google connect form</div>,
}))

import api from '../../services/api'
import PersonalAccountsPanel from './PersonalAccountsPanel'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

describe('PersonalAccountsPanel compact project Google mode (#5921)', () => {
  let host: HTMLDivElement
  let root: Root

  beforeEach(() => {
    vi.clearAllMocks()
    state.googleAppConfigured = false
    state.accountsResponse = {
      accounts: [],
      can_connect: true,
      notice: 'Anyone who can run or change this item can use this Google account through it.',
      in_use: { id: 'c1', email: 'maya.patel@example.com', company_default: true },
    }
    host = document.createElement('div')
    document.body.append(host)
    root = createRoot(host)
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    host.remove()
  })

  it('hides contradictory empty copy and nested Google box when a company account is already active', async () => {
    await act(async () => {
      root.render(<PersonalAccountsPanel provider="google" workspacePath="Crew/demo" compact hasCompanyAccounts />)
    })
    expect(host.textContent).not.toContain('No saved Google account available')
    expect(host.textContent).not.toContain('this item')
    expect(host.textContent).not.toContain('the organization default account')
    expect(host.textContent).toContain('Connect another Google account')
  })

  it('shows a clean first-use card when neither personal nor company Google accounts exist', async () => {
    await act(async () => {
      root.render(<PersonalAccountsPanel provider="google" workspacePath="Crew/demo" compact hasCompanyAccounts={false} />)
    })
    expect(host.textContent).toContain('Google apps')
    const connectBtn = [...host.querySelectorAll('button')].find(b => b.textContent?.includes('Connect Google account'))!
    expect(connectBtn).toBeTruthy()
    await act(async () => connectBtn.click())
    expect(host.querySelector('[data-testid="google-connect-form"]')).not.toBeNull()
  })

  it('signs in with one click and every Google app on when the company Google app is set up (#7349)', async () => {
    state.googleAppConfigured = true
    vi.spyOn(window, 'open').mockImplementation(() => null)
    vi.mocked(api.post).mockResolvedValueOnce({ data: { connection_id: 'g-new', auth_url: 'https://accounts.example.com/o/oauth2/auth?x=1' } })
    await act(async () => {
      root.render(<PersonalAccountsPanel provider="google" workspacePath="Crew/demo" compact hasCompanyAccounts={false} />)
    })
    expect(host.textContent).toContain('Gmail, Drive, Docs, Sheets, Slides and Calendar')
    const signIn = [...host.querySelectorAll('button')].find(b => b.textContent === 'Sign in with Google')!
    await act(async () => signIn.click())
    expect(api.post).toHaveBeenCalledWith('/api/integrations/google/accounts', { workspace_path: 'Crew/demo', action: 'connect', everything: true })
    expect(host.textContent).toContain('We opened Google in your default browser')
    const copyBtn = [...host.querySelectorAll('button')].find(b => b.textContent === 'Copy sign-in link')!
    expect(copyBtn).toBeTruthy()
    const writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true })
    const info = vi.spyOn(console, 'info').mockImplementation(() => {})
    await act(async () => copyBtn.click())
    expect(writeText).toHaveBeenCalledWith('https://accounts.example.com/o/oauth2/auth?x=1')
    expect(info).toHaveBeenCalledWith('[GOOGLE_CONNECT] event=link_copied', { surface: 'personal_accounts' })
    expect(JSON.stringify(info.mock.calls)).not.toContain('x=1')
    info.mockRestore()
  })

  it('names the Google apps that Google left out and offers to ask again', async () => {
    state.accountsResponse = { ...state.accountsResponse, accounts: [{
      id: 'g1', owner: 'alice', label: 'alex@example.com', mine: true, selected: true, connected: true,
      can_add: false, can_manage: true, can_reconnect: true, can_detach: true,
      google: { id: 'g1', allow_read_access: true, allow_agent_write_access: true, services: [{ service: 'calendar', write: true }, { service: 'sheets', write: true }],
        auth: { authenticated: true, scopes: ['https://www.googleapis.com/auth/gmail.modify', 'https://www.googleapis.com/auth/calendar'] } },
    }] }
    await act(async () => {
      root.render(<PersonalAccountsPanel provider="google" workspacePath="Crew/demo" compact hasCompanyAccounts={false} />)
    })
    expect(host.textContent).toContain('Google didn’t allow Sheets.')
    expect([...host.querySelectorAll('button')].some(b => b.textContent === 'Sign in again to add Sheets')).toBe(true)
  })

  it('shows all-projects default badge, Turn off here, Make default, and per-chat Google picker (#7447)', async () => {
    state.accountsResponse = {
      ...state.accountsResponse,
      default_connection_id: 'g1',
      project_off: false,
      project_override: false,
      chat_connection_id: '',
      accounts: [
        {
          id: 'g1', owner: 'alice', label: 'alex@example.com', mine: true, selected: true, default_for_all: true, connected: true,
          can_add: false, can_manage: true, can_reconnect: true, can_detach: true,
          google: { id: 'g1', personal: true, allow_read_access: true, allow_agent_write_access: true, services: [], auth: { authenticated: true } },
        },
        {
          id: 'g2', owner: 'alice', label: 'sales@example.com', mine: true, selected: false, default_for_all: false, connected: true,
          can_add: true, can_manage: true, can_reconnect: true, can_detach: false,
          google: { id: 'g2', personal: true, allow_read_access: true, allow_agent_write_access: true, services: [], auth: { authenticated: true } },
        },
      ],
    } as typeof state.accountsResponse
    await act(async () => {
      root.render(<PersonalAccountsPanel provider="google" workspacePath="Crew/demo" tabId="tab-1" compact hasCompanyAccounts={false} />)
    })
    expect(api.get).toHaveBeenCalledWith('/api/integrations/google/accounts', { params: { workspace_path: 'Crew/demo', session_id: 'sess-1' } })
    expect(host.textContent).toContain('All projects')
    expect([...host.querySelectorAll('button')].some(b => b.textContent === 'Turn off here')).toBe(true)
    expect([...host.querySelectorAll('button')].some(b => b.textContent === 'Make default')).toBe(true)

    const picker = host.querySelector('select[aria-label="Google account for this chat"]') as HTMLSelectElement
    expect(picker).toBeTruthy()
    expect(Array.from(picker.options).map(o => o.textContent)).toEqual(['Same as project (alex@example.com)', 'sales@example.com'])

    await act(async () => {
      picker.value = 'g2'
      picker.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(api.post).toHaveBeenCalledWith('/api/integrations/google/accounts', { action: 'attach', scope: 'chat', session_id: 'sess-1', connection_id: 'g2' })
    expect(host.textContent).toContain('This chat now uses sales@example.com.')
  })

  it('shows Turn on card when Google apps are turned off in this project (#7447)', async () => {
    state.accountsResponse = {
      ...state.accountsResponse,
      project_off: true,
      accounts: [{
        id: 'g1', owner: 'alice', label: 'alex@example.com', mine: true, selected: false, default_for_all: true, connected: true,
        can_add: true, can_manage: true, can_reconnect: true, can_detach: false,
        google: { id: 'g1', personal: true, auth: { authenticated: true } },
      }],
    } as typeof state.accountsResponse
    await act(async () => {
      root.render(<PersonalAccountsPanel provider="google" workspacePath="Crew/demo" compact hasCompanyAccounts={false} />)
    })
    expect(host.textContent).toContain('Google apps off in this project')
    const turnOn = [...host.querySelectorAll('button')].find(b => b.textContent === 'Turn on')!
    expect(turnOn).toBeTruthy()
    await act(async () => turnOn.click())
    expect(api.post).toHaveBeenCalledWith('/api/integrations/google/accounts', { action: 'project_on', workspace_path: 'Crew/demo', connection_id: undefined, connection_owner: undefined })
  })
})
