// @vitest-environment happy-dom
import { beforeEach, describe, expect, it, vi } from 'vitest'
import {
  defaultNotificationSoundPrefs,
  initNotificationSoundUnlock,
  isAgentWorksForeground,
  loadNotificationSoundPrefs,
  normalizeSoundEvent,
  playAlertSound,
  playNotificationSound,
  resetNotificationSoundStateForTests,
  saveNotificationSoundPrefs,
} from './sound'

function installMockAudioContext() {
  const start = vi.fn()
  const stop = vi.fn()
  const resume = vi.fn().mockResolvedValue(undefined)
  const createOscillator = vi.fn(() => ({
    type: 'sine',
    frequency: { setValueAtTime: vi.fn() },
    connect: vi.fn(),
    start,
    stop,
  }))
  const createGain = vi.fn(() => ({
    gain: {
      setValueAtTime: vi.fn(),
      linearRampToValueAtTime: vi.fn(),
      exponentialRampToValueAtTime: vi.fn(),
    },
    connect: vi.fn(),
  }))
  class MockAudioContext {
    state = 'suspended'
    currentTime = 1
    destination = {}
    resume = resume
    createOscillator = createOscillator
    createGain = createGain
  }
  ;(window as unknown as { AudioContext: typeof MockAudioContext }).AudioContext = MockAudioContext
  return { start, stop, resume, createOscillator }
}

describe('sound engine', () => {
  beforeEach(() => {
    localStorage.clear()
    resetNotificationSoundStateForTests()
  })

  it('normalizes server events into needs_you, failed, and finished', () => {
    expect(normalizeSoundEvent('needs_you')).toBe('needs_you')
    expect(normalizeSoundEvent('team_clash')).toBe('needs_you')
    expect(normalizeSoundEvent('failed')).toBe('failed')
    expect(normalizeSoundEvent('error')).toBe('failed')
    expect(normalizeSoundEvent('finished')).toBe('finished')
    expect(normalizeSoundEvent(undefined)).toBe('finished')
  })

  it('persists and loads preferences with calm defaults (finished off by default)', () => {
    const defaults = defaultNotificationSoundPrefs()
    expect(defaults.events.needs_you).toBe(true)
    expect(defaults.events.failed).toBe(true)
    expect(defaults.events.finished).toBe(false)
    expect(loadNotificationSoundPrefs()).toEqual(defaults)
    saveNotificationSoundPrefs({
      enabled: true,
      style: 'crisp',
      volume: 'high',
      events: { needs_you: true, finished: true, failed: true },
    })
    const loaded = loadNotificationSoundPrefs()
    expect(loaded.style).toBe('crisp')
    expect(loaded.volume).toBe('high')
    expect(loaded.events.finished).toBe(true)
  })

  it('treats visible Mac window or focused visible browser tab as foreground', () => {
    const win = window as unknown as { electronAPI?: { isNotificationWindowActive?: () => boolean } }
    const origElectron = win.electronAPI
    const origHasFocus = document.hasFocus
    try {
      document.hasFocus = () => false
      win.electronAPI = { isNotificationWindowActive: () => true }
      expect(isAgentWorksForeground()).toBe(true)

      win.electronAPI = { isNotificationWindowActive: () => false }
      expect(isAgentWorksForeground()).toBe(false)

      delete win.electronAPI
      document.hasFocus = () => true
      Object.defineProperty(document, 'visibilityState', { value: 'visible', configurable: true })
      expect(isAgentWorksForeground()).toBe(true)

      document.hasFocus = () => false
      expect(isAgentWorksForeground()).toBe(false)
    } finally {
      win.electronAPI = origElectron
      document.hasFocus = origHasFocus
    }
  })

  it('reuses one AudioContext, resumes when suspended, and deduplicates across calls', () => {
    const mock = installMockAudioContext()
    saveNotificationSoundPrefs({
      enabled: true,
      style: 'subtle',
      volume: 'medium',
      events: { needs_you: true, finished: true, failed: true },
    })

    expect(playAlertSound('needs_you', { dedupeKey: 'sess-1:needs_you' })).toBe(true)
    expect(mock.resume).toHaveBeenCalledTimes(1)
    expect(mock.start).toHaveBeenCalledTimes(3) // 3-note needs_you chime

    // Duplicate within cooldown window is suppressed
    expect(playAlertSound('needs_you', { dedupeKey: 'sess-1:needs_you' })).toBe(false)
    expect(mock.start).toHaveBeenCalledTimes(3)

    // Distinct event plays immediately
    expect(playAlertSound('finished', { dedupeKey: 'sess-2:finished' })).toBe(true)
    expect(mock.start).toHaveBeenCalledTimes(5) // +2-note finished chime
  })

  it('respects muted, off style, per-event toggles, and system OS dedupe', () => {
    installMockAudioContext()
    saveNotificationSoundPrefs({
      enabled: false,
      style: 'subtle',
      volume: 'medium',
      events: { needs_you: true, finished: true, failed: true },
    })
    expect(playAlertSound('finished')).toBe(false)
    // Preview still works when explicitly requested
    expect(playNotificationSound('needs_you')).toBe(true)

    saveNotificationSoundPrefs({
      enabled: true,
      style: 'system',
      volume: 'medium',
      events: { needs_you: true, finished: false, failed: true },
    })
    expect(playAlertSound('finished')).toBe(false)
    expect(playAlertSound('needs_you', { viaOsNotification: true })).toBe(false)
    expect(playAlertSound('needs_you', { viaOsNotification: false })).toBe(true)
  })

  it('defers AudioContext creation off pointerdown, detaches once unlocked, and skips when system sound is active in Electron (#7574)', async () => {
    vi.useFakeTimers()
    const constructed = vi.fn()
    let resumeCalls = 0
    class CountingAudioContext {
      state = 'suspended'
      resume = vi.fn(async () => {
        resumeCalls += 1
        this.state = 'running'
      })
      constructor() { constructed() }
    }
    ;(window as unknown as { AudioContext: typeof CountingAudioContext }).AudioContext = CountingAudioContext

    try {
      saveNotificationSoundPrefs({
        enabled: true,
        style: 'subtle',
        volume: 'medium',
        events: { needs_you: true, finished: false, failed: true },
      })

      initNotificationSoundUnlock()
      window.dispatchEvent(new Event('pointerdown'))
      // Must never construct AudioContext synchronously inside the gesture handler.
      expect(constructed).toHaveBeenCalledTimes(0)

      await vi.runAllTimersAsync()
      await Promise.resolve()
      expect(constructed).toHaveBeenCalledTimes(1)
      expect(resumeCalls).toBe(1)

      // Subsequent gestures after unlock must not re-invoke resume.
      window.dispatchEvent(new Event('pointerdown'))
      window.dispatchEvent(new Event('keydown'))
      await vi.runAllTimersAsync()
      expect(constructed).toHaveBeenCalledTimes(1)
      expect(resumeCalls).toBe(1)

      // When native OS system sound is selected in Electron, never instantiate Web Audio.
      resetNotificationSoundStateForTests()
      constructed.mockClear()
      const win = window as unknown as { electronAPI?: { isNotificationWindowActive?: () => boolean } }
      const origElectron = win.electronAPI
      try {
        win.electronAPI = { isNotificationWindowActive: () => false }
        saveNotificationSoundPrefs({
          enabled: true,
          style: 'system',
          volume: 'medium',
          events: { needs_you: true, finished: false, failed: true },
        })
        initNotificationSoundUnlock()
        window.dispatchEvent(new Event('pointerdown'))
        await vi.runAllTimersAsync()
        expect(constructed).toHaveBeenCalledTimes(0)
      } finally {
        win.electronAPI = origElectron
      }
    } finally {
      vi.useRealTimers()
    }
  })
})
