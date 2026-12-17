// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { beforeEach, describe, expect, it, vi } from 'vitest'

const mocks = vi.hoisted(() => ({
  get: vi.fn(),
  delete: vi.fn(),
}))

vi.mock('../../services/api', () => ({
  default: {
    get: mocks.get,
    delete: mocks.delete,
  },
}))

import { GatewayConnectPanel } from './GatewayConnectPanel'

describe('GatewayConnectPanel (#8857)', () => {
  beforeEach(() => {
    ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
    mocks.get.mockReset()
    mocks.delete.mockReset()
  })

  it('shows the organization server URL immediately, switches client tabs without drill-in, and revokes OAuth apps via the connected server', async () => {
    mocks.get.mockImplementation((url: string) => {
      if (url === '/api/vault/connection') {
        return Promise.resolve({ data: { endpoint: 'https://org.example.com/api/vault/mcp' } })
      }
      if (url === '/api/oauth/vault/connections') {
        return Promise.resolve({
          data: {
            connections: [
              { id: 'c1', client_name: 'Claude Desktop', scopes: ['vault:mcp'], expires_at: '2026-12-31T00:00:00Z' },
            ],
          },
        })
      }
      return Promise.resolve({ data: {} })
    })
    mocks.delete.mockResolvedValue({ data: {} })

    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)

    try {
      await act(async () => {
        root.render(<GatewayConnectPanel connection="org-1" networkLabel="Acme Org" />)
      })

      expect(mocks.get).toHaveBeenCalledWith('/api/vault/connection', { connection: 'org-1', skipSessionContext: true })
      expect(mocks.get).toHaveBeenCalledWith('/api/oauth/vault/connections', { connection: 'org-1', skipSessionContext: true })

      // URL and Claude connector button visible immediately on first render
      expect(host.textContent).toContain('https://org.example.com/api/vault/mcp')
      expect(host.textContent).toContain('Acme Org')
      const addToClaude = host.querySelector('a[href*="claude.ai/customize/connectors"]')
      expect(addToClaude?.getAttribute('href')).toContain(encodeURIComponent('https://org.example.com/api/vault/mcp'))

      // Switch directly to Claude Code tab
      const claudeCodeTab = Array.from(host.querySelectorAll<HTMLButtonElement>('button[role="tab"]')).find(b => b.textContent === 'Claude Code')
      expect(claudeCodeTab).toBeTruthy()
      await act(async () => { claudeCodeTab!.click() })
      expect(host.textContent).toContain("claude mcp add --transport http vault 'https://org.example.com/api/vault/mcp'")

      // Switch to Codex tab
      const codexTab = Array.from(host.querySelectorAll<HTMLButtonElement>('button[role="tab"]')).find(b => b.textContent === 'Codex')
      await act(async () => { codexTab!.click() })
      expect(host.textContent).toContain("codex mcp add vault --url 'https://org.example.com/api/vault/mcp'")
      expect(host.textContent).toContain('codex mcp login vault')

      // Switch to Cursor & other tab
      const otherTab = Array.from(host.querySelectorAll<HTMLButtonElement>('button[role="tab"]')).find(b => b.textContent === 'Cursor & other')
      await act(async () => { otherTab!.click() })
      expect(host.textContent).toContain('"mcpServers"')

      // Revoke connected OAuth app on the connected network server
      expect(host.textContent).toContain('Claude Desktop')
      const revokeBtn = Array.from(host.querySelectorAll('button')).find(b => b.textContent === 'Revoke')
      expect(revokeBtn).toBeTruthy()
      await act(async () => { revokeBtn!.click() })
      expect(mocks.delete).toHaveBeenCalledWith('/api/oauth/vault/connections/c1', { connection: 'org-1', skipSessionContext: true })
      expect(host.textContent).not.toContain('Claude Desktop')
    } finally {
      await act(async () => { root.unmount() })
      host.remove()
    }
  })

  it('shows a loopback warning without hiding CLI setup when the server returns a local URL', async () => {
    mocks.get.mockImplementation((url: string) => {
      if (url === '/api/vault/connection') {
        return Promise.resolve({ data: { endpoint: 'http://127.0.0.1:8080/api/vault/mcp' } })
      }
      return Promise.resolve({ data: { connections: [] } })
    })

    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)

    try {
      await act(async () => { root.render(<GatewayConnectPanel />) })
      expect(host.textContent).toContain('http://127.0.0.1:8080/api/vault/mcp')
      expect(host.textContent).toContain('local address')
      expect(host.querySelector('a[href*="claude.ai/customize/connectors"]')).toBeNull()

      const claudeCodeTab = Array.from(host.querySelectorAll<HTMLButtonElement>('button[role="tab"]')).find(b => b.textContent === 'Claude Code')
      await act(async () => { claudeCodeTab!.click() })
      expect(host.textContent).toContain("claude mcp add --transport http vault 'http://127.0.0.1:8080/api/vault/mcp'")
    } finally {
      await act(async () => { root.unmount() })
      host.remove()
    }
  })
})
