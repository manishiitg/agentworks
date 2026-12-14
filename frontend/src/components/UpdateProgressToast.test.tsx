// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, expect, it, vi } from 'vitest'
import { UpdateProgressToast } from './UpdateProgressToast'

afterEach(() => {
  vi.unstubAllGlobals()
  delete window.electronAPI
})

async function render(payload: ElectronUpdateProgress, view: object) {
  const snoozeUpdate = vi.fn()
  window.electronAPI = {
    onUpdateProgress: vi.fn(() => () => {}),
    getUpdateState: vi.fn(async () => payload),
    snoozeUpdate,
  }
  vi.stubGlobal('fetch', vi.fn(async () => new Response(JSON.stringify(view), { status: 200 })))
  const host = document.createElement('div')
  document.body.append(host)
  const root = createRoot(host)
  await act(async () => root.render(<UpdateProgressToast />))
  await act(async () => { await Promise.resolve() })
  return { host, snoozeUpdate, done: async () => { await act(async () => root.unmount()); host.remove() } }
}

// The update nudge (#8071) shows only what the Mac's updater and backend say,
// and an app run from source is never nudged.
it('update nudge: banner after the wait, server minimum, never for a source build', async () => {
  const ready: ElectronUpdateProgress = { status: 'ready', version: '1.42.0', packaged: true, stage: 'banner', behind: 3, waitingDays: 2 }

  let r = await render(ready, { nudge: true })
  expect(r.host.textContent).toContain("You're 3 updates behind.")
  const remind = [...r.host.querySelectorAll('button')].find(b => b.textContent === 'Remind me tomorrow')!
  await act(async () => remind.click())
  expect(r.snoozeUpdate).toHaveBeenCalledTimes(1)
  await r.done()

  r = await render({ ...ready, stage: 'card' }, { nudge: true, minimum: '1.41.0', current: '1.39.1' })
  expect(r.host.textContent).toContain('needs AgentWorks 1.41.0 or newer')
  expect(r.host.textContent).toContain('Update now')
  await r.done()

  r = await render({ ...ready, packaged: false }, { nudge: true, minimum: '1.41.0', current: '1.39.1' })
  expect(r.host.textContent).not.toContain('needs AgentWorks')
  expect(r.host.textContent).not.toContain('updates behind')
  await r.done()
})
