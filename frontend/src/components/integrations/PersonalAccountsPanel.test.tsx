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
}))

vi.mock('../../stores/useAuthStore', () => ({
  useAuthStore: (selector: (store: { user: { id: string }; isMultiUserMode: boolean }) => unknown) =>
    selector({ user: { id: 'alice' }, isMultiUserMode: false }),
}))
vi.mock('../../services/api', () => ({
  default: {
    get: vi.fn(async () => ({ data: state.accountsResponse })),
    post: vi.fn(async () => ({ data: { message: 'Updated.' } })),
  },
  getApiBaseUrl: () => 'http://localhost:18743',
}))
vi.mock('../../products/work/GoogleAccountConnect', () => ({
  GoogleAccountConnect: () => <div data-testid="google-connect-form">Google connect form</div>,
}))

import PersonalAccountsPanel from './PersonalAccountsPanel'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

describe('PersonalAccountsPanel compact project Google mode (#5921)', () => {
  let host: HTMLDivElement
  let root: Root

  beforeEach(() => {
    vi.clearAllMocks()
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
    expect(host.textContent).not.toContain('the company default account')
    expect(host.textContent).toContain('Connect another Google account')
  })

  it('shows a clean first-use card when neither personal nor company Google accounts exist', async () => {
    await act(async () => {
      root.render(<PersonalAccountsPanel provider="google" workspacePath="Crew/demo" compact hasCompanyAccounts={false} />)
    })
    expect(host.textContent).toContain('No Google account connected')
    const connectBtn = [...host.querySelectorAll('button')].find(b => b.textContent?.includes('Connect Google account'))!
    expect(connectBtn).toBeTruthy()
    await act(async () => connectBtn.click())
    expect(host.querySelector('[data-testid="google-connect-form"]')).not.toBeNull()
  })
})
