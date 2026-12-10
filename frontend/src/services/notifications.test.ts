// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { clearLocalNotificationsForSession } from './notifications'

describe('clearLocalNotificationsForSession (#6972)', () => {
  const originalSW = navigator.serviceWorker

  beforeEach(() => {
    vi.restoreAllMocks()
  })

  afterEach(() => {
    Object.defineProperty(navigator, 'serviceWorker', { configurable: true, value: originalSW })
  })

  it('closes lingering local notifications tagged with the opened session', async () => {
    const closeA = vi.fn()
    const closeB = vi.fn()
    const getNotifications = vi.fn().mockResolvedValue([{ close: closeA }, { close: closeB }])
    const getRegistration = vi.fn().mockResolvedValue({ getNotifications })

    Object.defineProperty(navigator, 'serviceWorker', {
      configurable: true,
      value: { getRegistration },
    })

    await clearLocalNotificationsForSession('crew-proj:chat:abc')

    expect(getRegistration).toHaveBeenCalledWith('/notify-sw.js')
    expect(getNotifications).toHaveBeenCalledWith({ tag: 'crew-proj:chat:abc' })
    expect(closeA).toHaveBeenCalledTimes(1)
    expect(closeB).toHaveBeenCalledTimes(1)
  })
})
