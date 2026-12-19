// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { describe, expect, it, vi } from 'vitest'
import { SharedWithTeamRow } from './SharedWithTeamRow'

describe('SharedWithTeamRow', () => {
  it('Agents shared with this Team row', async () => {
    const host = document.createElement('div')
    const root = createRoot(host)
    const onAsk = vi.fn()
    const agent = { id: 'r', address: 'a', project_id: 'other', project_name: 'Releases', chat_key: 'other::r', name: 'Release helper' }
    await act(async () => root.render(<SharedWithTeamRow teamName="Engineering" agents={[agent]} onAsk={onAsk} />))
    const chip = host.querySelector('[role="listitem"]') as HTMLButtonElement
    expect(chip.textContent).toBe('Release helper')
    act(() => chip.click())
    expect(onAsk).toHaveBeenCalledWith(agent)
    await act(async () => root.render(<SharedWithTeamRow teamName="Engineering" agents={[]} onAsk={onAsk} />))
    expect(host.textContent).toContain('None. Share an agent with Engineering to show it here.')
    await act(async () => root.render(<SharedWithTeamRow teamName="" agents={[]} onAsk={onAsk} />))
    expect(host.textContent).toContain('Share an agent with this Team to show it here.')
    act(() => root.unmount())
  })
})
