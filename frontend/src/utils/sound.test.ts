// @vitest-environment happy-dom
import { beforeEach, describe, expect, it, vi } from 'vitest'
import {
  defaultNotificationSoundPrefs,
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

  it('persists and loads preferences with safe defaults', () => {
    const defaults = defaultNotificationSoundPrefs()
    expect(loadNotificationSoundPrefs()).toEqual(defaults)
    saveNotificationSoundPrefs({
      enabled: true,
      style: 'crisp',
      volume: 'high',
      events: { needs_you: true, finished: false, failed: true },
    })
    const loaded = loadNotificationSoundPrefs()
    expect(loaded.style).toBe('crisp')
    expect(loaded.volume).toBe('high')
    expect(loaded.events.finished).toBe(false)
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
})
