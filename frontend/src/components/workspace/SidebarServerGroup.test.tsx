// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import { SidebarProjectRow } from './SidebarServerGroup'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

it('shows a + New agent icon button in the left menu when onNewAgent is provided', async () => {
  const host = document.createElement('div')
  const root = createRoot(host)
  const onNewAgent = vi.fn()
  document.body.append(host)
  try {
    await act(async () => root.render(
      <SidebarProjectRow id="p1" name="Example" kind="crew" selected onOpen={() => {}} onNewAgent={onNewAgent} />
    ))
    const add = host.querySelector<HTMLButtonElement>('[data-testid="agent-new"]')
    expect(add).not.toBeNull()
    expect(add?.getAttribute('aria-label')).toBe('New agent in Example')
    expect(add?.className).not.toContain('md:opacity-0')
    await act(async () => add!.click())
    expect(onNewAgent).toHaveBeenCalledOnce()

    await act(async () => root.render(
      <SidebarProjectRow id="p1" name="Example" kind="crew" selected={false} onOpen={() => {}} onNewAgent={onNewAgent} />
    ))
    expect(host.querySelector('[data-testid="agent-new"]')?.className).toContain('md:opacity-0')

    await act(async () => root.render(
      <SidebarProjectRow id="p1" name="Example" kind="crew" selected onOpen={() => {}} />
    ))
    expect(host.querySelector('[data-testid="agent-new"]')).toBeNull()
  } finally {
    await act(async () => root.unmount())
    host.remove()
  }
})
