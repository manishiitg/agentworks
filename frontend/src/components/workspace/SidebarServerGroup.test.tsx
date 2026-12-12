// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import { useChatStore } from '../../stores/useChatStore'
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

it('reveals the full SSH machine on touch without opening the project', async () => {
  const host = document.createElement('div')
  const root = createRoot(host)
  const open = vi.fn()
  const machine = 'Engineering workstation with a long name'
  const title = `Runs on ${machine}`
  const toast = vi.spyOn(useChatStore.getState(), 'addToast').mockImplementation(() => {})
  try {
    await act(async () => root.render(
      <SidebarProjectRow name="Recommendations" kind="crew" remoteKind="ssh" location={machine} serverLine={title} onOpen={open} />
    ))
    const badge = host.querySelector<HTMLElement>(`[title="${title}"]`)!
    expect(badge.textContent).toContain(machine)
    await act(async () => { badge.dispatchEvent(new PointerEvent('click', { bubbles: true, pointerType: 'touch' })) })
    await vi.waitFor(() => expect(toast).toHaveBeenCalledWith(title, 'info'))
    expect(open).not.toHaveBeenCalled()
    await act(async () => badge.click())
    expect(open).toHaveBeenCalledOnce()
  } finally {
    toast.mockRestore()
    await act(async () => root.unmount())
  }
})
