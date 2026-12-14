// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import { PluginShortcut } from './PluginShortcut'

it('does not silently use the last plugin when the project default disappears', async () => {
  const choose = vi.fn()
  const row = { saved: true, choices: [{ id: 'plugin:other', name: 'Other', description: 'Review spelling' }] }
  const host = document.createElement('div')
  const root = createRoot(host)
  await act(async () => root.render(<PluginShortcut name="review" row={row} open onOpen={vi.fn()} choose={choose} refresh={vi.fn()} />))
  expect(host.textContent).toContain('no longer available')
  expect(choose).not.toHaveBeenCalled()
  const other = Array.from(host.querySelectorAll('button')).find(button => button.textContent?.includes('Other'))!
  await act(async () => other.click())
  expect(choose).toHaveBeenCalledWith('plugin:other', false)
  await act(async () => host.querySelector('input')!.click())
  await act(async () => other.click())
  expect(choose).toHaveBeenLastCalledWith('plugin:other', true)
  await act(async () => root.unmount())
})
