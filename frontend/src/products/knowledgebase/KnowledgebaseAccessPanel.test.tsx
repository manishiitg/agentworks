// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { it, expect, vi } from 'vitest'

const mocks = vi.hoisted(() => ({
  copyToClipboard: vi.fn().mockResolvedValue(true),
  openDraft: vi.fn().mockResolvedValue(undefined),
}))

vi.mock('../../utils/textUtils', () => ({ copyToClipboard: mocks.copyToClipboard }))
vi.mock('../../components/integrations/useVaultSetupDraft', () => ({
  useVaultSetupDraft: () => ({ open: mocks.openDraft, error: '' }),
}))

import { KnowledgebaseAccessPromptBar } from './KnowledgebaseAccessPanel'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

it('renders copyable agentic prompts for Brain folder access and supports Copy + Open in chat', async () => {
  const host = document.createElement('div')
  document.body.append(host)
  const root = createRoot(host)
  try {
    await act(async () => root.render(<KnowledgebaseAccessPromptBar folder="Shared/Engineering" backupConfigured={false} />))
    expect(host.querySelector('form')).toBeNull()
    expect(host.textContent).toContain('Shared/Engineering')
    expect(host.textContent).toContain('brain_access')
    expect(host.textContent).toContain('Configure Git backup')
    expect(host.textContent).toContain('Not set up')
    expect(host.textContent).toContain('agentworks brain secret set')

    const copyBtn = [...host.querySelectorAll('button')].find(b => b.textContent?.includes('Copy prompt')) as HTMLButtonElement
    await act(async () => copyBtn.click())
    expect(mocks.copyToClipboard).toHaveBeenCalledWith(expect.stringContaining('folder_path="Shared/Engineering"'))

    const openBtn = [...host.querySelectorAll('button')].find(b => b.textContent?.includes('Open in chat')) as HTMLButtonElement
    await act(async () => openBtn.click())
    expect(mocks.openDraft).toHaveBeenCalledWith(expect.stringContaining('Shared/Engineering'))
  } finally {
    await act(async () => root.unmount())
    host.remove()
  }
})
