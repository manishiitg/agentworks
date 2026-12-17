// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { it, expect, vi } from 'vitest'
import { KnowledgebaseAccessPanel } from './KnowledgebaseAccessPanel'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

it('renders Brain folder access as a read-only view with no UI mutation forms even for owners/admins', async () => {
  const host = document.createElement('div')
  document.body.append(host)
  const root = createRoot(host)
  const onFolder = vi.fn()
  const access = {
    folder_path: 'Shared/Team',
    effective_role: 'owner' as const,
    acl_version: 'acl-42',
    identities: [
      { id: 'bob', name: 'Bob', type: 'user' },
      { id: 'svc_1', name: 'Deploy Bot', type: 'service' },
    ],
    grants: [
      { identity_id: 'bob', role: 'editor' as const, folder_path: 'Shared', inherited: true },
    ],
  }
  try {
    await act(async () => root.render(<KnowledgebaseAccessPanel access={access} isAdmin onFolder={onFolder} />))
    expect(host.querySelector('form')).toBeNull()
    expect([...host.querySelectorAll('button')].some(b => /Remove|Review|Disable/i.test(b.textContent || ''))).toBe(false)
    expect(host.textContent).toContain('Bob')
    expect(host.textContent).toContain('Can edit')
    expect(host.textContent).toContain('Deploy Bot')
    expect(host.textContent).toContain('brain_access')
    expect(host.textContent).toContain('agentworks brain access')
    const sharedFrom = host.querySelector('table button') as HTMLButtonElement
    await act(async () => sharedFrom.click())
    expect(onFolder).toHaveBeenCalledWith('Shared')
  } finally {
    await act(async () => root.unmount())
    host.remove()
  }
})
