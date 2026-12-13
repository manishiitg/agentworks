import { useEffect, useState } from 'react'

export type NotificationSoundEvent = 'needs_you' | 'finished' | 'failed'
export type NotificationSoundStyle = 'subtle' | 'crisp' | 'warm' | 'system' | 'off'
export type NotificationSoundVolume = 'low' | 'medium' | 'high'

export interface NotificationSoundPrefs {
  enabled: boolean
  style: NotificationSoundStyle
  volume: NotificationSoundVolume
  events: {
    needs_you: boolean
    finished: boolean
    failed: boolean
  }
}

const PREFS_KEY = 'agentworks_notification_sound_prefs_v1'
const LAST_PLAYED_KEY = 'agentworks_notification_sound_last_played_v1'
export const SOUND_PREFS_CHANGED_EVENT = 'agentworks:sound-prefs-changed'

const EVENT_COOLDOWN_MS = 2500
const DEDUPE_WINDOW_MS = 4000

const VOLUME_GAIN: Record<NotificationSoundVolume, number> = {
  low: 0.06,
  medium: 0.13,
  high: 0.22,
}

function isCoarsePointerDevice(): boolean {
  if (typeof window === 'undefined') return false
  return Boolean(window.matchMedia?.('(pointer: coarse)').matches)
}

export function defaultNotificationSoundPrefs(): NotificationSoundPrefs {
  return {
    enabled: !isCoarsePointerDevice(),
    style: 'subtle',
    volume: 'medium',
    events: {
      needs_you: true,
      finished: false,
      failed: true,
    },
  }
}

/**
 * True while AgentWorks is already visible in front on this device and should stay silent:
 * - On Mac app: whenever Electron reports the notification window as active (visible & not minimized)
 *   or the document itself has focus and is visible.
 * - On web: whenever the browser tab is focused and visible.
 */
export function isAgentWorksForeground(): boolean {
  if (typeof window === 'undefined' || typeof document === 'undefined') return false
  if (window.electronAPI?.isNotificationWindowActive?.()) return true
  return document.hasFocus() && document.visibilityState === 'visible'
}

export function loadNotificationSoundPrefs(): NotificationSoundPrefs {
  const defaults = defaultNotificationSoundPrefs()
  if (typeof window === 'undefined') return defaults
  try {
    const raw = localStorage.getItem(PREFS_KEY)
    if (!raw) return defaults
    const parsed = JSON.parse(raw) as Partial<NotificationSoundPrefs>
    const style = parsed.style && ['subtle', 'crisp', 'warm', 'system', 'off'].includes(parsed.style)
      ? parsed.style
      : defaults.style
    const volume = parsed.volume && ['low', 'medium', 'high'].includes(parsed.volume)
      ? parsed.volume
      : defaults.volume
    return {
      enabled: typeof parsed.enabled === 'boolean' ? parsed.enabled : defaults.enabled,
      style,
      volume,
      events: {
        needs_you: typeof parsed.events?.needs_you === 'boolean' ? parsed.events.needs_you : defaults.events.needs_you,
        finished: typeof parsed.events?.finished === 'boolean' ? parsed.events.finished : defaults.events.finished,
        failed: typeof parsed.events?.failed === 'boolean' ? parsed.events.failed : defaults.events.failed,
      },
    }
  } catch {
    return defaults
  }
}

export function saveNotificationSoundPrefs(next: NotificationSoundPrefs): NotificationSoundPrefs {
  if (typeof window !== 'undefined') {
    try {
      localStorage.setItem(PREFS_KEY, JSON.stringify(next))
    } catch { /* ignore storage errors in private windows */ }
    window.dispatchEvent(new Event(SOUND_PREFS_CHANGED_EVENT))
  }
  return next
}

export function updateNotificationSoundPrefs(
  updater: (current: NotificationSoundPrefs) => NotificationSoundPrefs,
): NotificationSoundPrefs {
  return saveNotificationSoundPrefs(updater(loadNotificationSoundPrefs()))
}

export function useNotificationSoundPrefs(): [NotificationSoundPrefs, (updater: (current: NotificationSoundPrefs) => NotificationSoundPrefs) => void] {
  const [prefs, setPrefs] = useState<NotificationSoundPrefs>(() => loadNotificationSoundPrefs())

  useEffect(() => {
    const sync = () => setPrefs(loadNotificationSoundPrefs())
    const onStorage = (event: StorageEvent) => {
      if (event.key === PREFS_KEY) sync()
    }
    window.addEventListener(SOUND_PREFS_CHANGED_EVENT, sync)
    window.addEventListener('storage', onStorage)
    return () => {
      window.removeEventListener(SOUND_PREFS_CHANGED_EVENT, sync)
      window.removeEventListener('storage', onStorage)
    }
  }, [])

  const update = (updater: (current: NotificationSoundPrefs) => NotificationSoundPrefs) => {
    setPrefs(updateNotificationSoundPrefs(updater))
  }

  return [prefs, update]
}

export function normalizeSoundEvent(raw?: string | null): NotificationSoundEvent {
  if (raw === 'needs_you' || raw === 'team_clash') return 'needs_you'
  if (raw === 'failed' || raw === 'error') return 'failed'
  return 'finished'
}

// --- Single shared AudioContext unlocked on first user gesture ---

let sharedAudioCtx: AudioContext | null = null
let unlockBound = false
let unlockTimer: ReturnType<typeof setTimeout> | null = null
let unlockCleanup: (() => void) | null = null

function getAudioContext(): AudioContext | null {
  if (typeof window === 'undefined') return null
  const Ctor = window.AudioContext || (window as Window & { webkitAudioContext?: typeof AudioContext }).webkitAudioContext
  if (!Ctor) return null
  if (!sharedAudioCtx || sharedAudioCtx.state === 'closed') {
    sharedAudioCtx = new Ctor()
  }
  return sharedAudioCtx
}

function shouldUnlockWebAudio(): boolean {
  const prefs = loadNotificationSoundPrefs()
  if (!prefs.enabled || prefs.style === 'off') return false
  // On Electron with native OS sound selected, Web Audio chimes are skipped for OS alerts.
  if (prefs.style === 'system' && typeof window !== 'undefined' && Boolean(window.electronAPI)) return false
  return true
}

export function initNotificationSoundUnlock(): void {
  if (unlockBound || typeof window === 'undefined') return
  unlockBound = true

  const detach = () => {
    window.removeEventListener('pointerdown', onGesture)
    window.removeEventListener('keydown', onGesture)
    unlockCleanup = null
  }

  const runDeferredUnlock = () => {
    unlockTimer = null
    if (!shouldUnlockWebAudio()) return
    try {
      const ctx = getAudioContext()
      if (!ctx) {
        detach()
        return
      }
      if (ctx.state === 'running') {
        detach()
        return
      }
      if (ctx.state === 'suspended') {
        void ctx.resume().then(() => {
          if (sharedAudioCtx && sharedAudioCtx.state === 'running') detach()
        }).catch(() => { /* ignored */ })
      }
    } catch { /* ignored */ }
  }

  // Never construct AudioContext synchronously inside pointerdown/keydown:
  // waking macOS CoreAudio HAL blocks the gesture handler for 2-3s (#7574).
  const onGesture = () => {
    if (sharedAudioCtx && sharedAudioCtx.state === 'running') {
      detach()
      return
    }
    if (!shouldUnlockWebAudio()) return
    if (unlockTimer !== null) return
    unlockTimer = setTimeout(runDeferredUnlock, 0)
  }

  window.addEventListener('pointerdown', onGesture, { passive: true })
  window.addEventListener('keydown', onGesture, { passive: true })
  unlockCleanup = detach
}

type NoteSpec = {
  freq: number
  at: number
  duration: number
  type?: OscillatorType
  harmonic?: number
  gainScale?: number
}

function notesFor(style: Exclude<NotificationSoundStyle, 'off'>, event: NotificationSoundEvent): NoteSpec[] {
  const effectiveStyle = style === 'system' ? 'subtle' : style
  if (effectiveStyle === 'crisp') {
    if (event === 'needs_you') {
      return [
        { freq: 880, at: 0, duration: 0.14, type: 'sine', harmonic: 2, gainScale: 0.9 },
        { freq: 1318.51, at: 0.08, duration: 0.16, type: 'sine', harmonic: 2, gainScale: 1.0 },
        { freq: 880, at: 0.22, duration: 0.14, type: 'sine', harmonic: 2, gainScale: 0.9 },
        { freq: 1318.51, at: 0.30, duration: 0.22, type: 'sine', harmonic: 2, gainScale: 1.0 },
      ]
    }
    if (event === 'failed') {
      return [
        { freq: 329.63, at: 0, duration: 0.16, type: 'triangle', gainScale: 0.9 },
        { freq: 220, at: 0.12, duration: 0.28, type: 'triangle', gainScale: 0.95 },
      ]
    }
    return [
      { freq: 783.99, at: 0, duration: 0.14, type: 'sine', harmonic: 2, gainScale: 0.85 },
      { freq: 1174.66, at: 0.09, duration: 0.24, type: 'sine', harmonic: 2, gainScale: 1.0 },
    ]
  }

  if (effectiveStyle === 'warm') {
    if (event === 'needs_you') {
      return [
        { freq: 392.0, at: 0, duration: 0.18, type: 'triangle', gainScale: 0.9 },
        { freq: 493.88, at: 0.09, duration: 0.18, type: 'triangle', gainScale: 0.95 },
        { freq: 587.33, at: 0.18, duration: 0.20, type: 'sine', gainScale: 1.0 },
        { freq: 783.99, at: 0.27, duration: 0.30, type: 'sine', gainScale: 1.0 },
      ]
    }
    if (event === 'failed') {
      return [
        { freq: 261.63, at: 0, duration: 0.18, type: 'triangle', gainScale: 0.9 },
        { freq: 196.0, at: 0.13, duration: 0.32, type: 'triangle', gainScale: 0.95 },
      ]
    }
    return [
      { freq: 349.23, at: 0, duration: 0.18, type: 'triangle', gainScale: 0.85 },
      { freq: 440.0, at: 0.08, duration: 0.18, type: 'sine', gainScale: 0.95 },
      { freq: 523.25, at: 0.16, duration: 0.28, type: 'sine', gainScale: 1.0 },
    ]
  }

  // 'subtle' (default)
  if (event === 'needs_you') {
    return [
      { freq: 659.25, at: 0, duration: 0.16, type: 'sine', gainScale: 0.9 },
      { freq: 880.0, at: 0.10, duration: 0.18, type: 'sine', gainScale: 0.95 },
      { freq: 1108.73, at: 0.20, duration: 0.28, type: 'sine', gainScale: 1.0 },
    ]
  }
  if (event === 'failed') {
    return [
      { freq: 329.63, at: 0, duration: 0.18, type: 'triangle', gainScale: 0.85 },
      { freq: 261.63, at: 0.13, duration: 0.30, type: 'triangle', gainScale: 0.9 },
    ]
  }
  return [
    { freq: 523.25, at: 0, duration: 0.18, type: 'sine', gainScale: 0.85 },
    { freq: 783.99, at: 0.10, duration: 0.26, type: 'sine', gainScale: 1.0 },
  ]
}

function playSynthesizedChime(
  style: Exclude<NotificationSoundStyle, 'off'>,
  event: NotificationSoundEvent,
  volume: NotificationSoundVolume,
): boolean {
  try {
    const ctx = getAudioContext()
    if (!ctx) return false
    if (ctx.state === 'suspended') {
      void ctx.resume().catch(() => { /* ignored */ })
    }
    const baseGain = VOLUME_GAIN[volume] ?? VOLUME_GAIN.medium
    const now = ctx.currentTime + 0.01
    for (const note of notesFor(style, event)) {
      const start = now + note.at
      const end = start + note.duration
      const peak = baseGain * (note.gainScale ?? 1)

      const osc = ctx.createOscillator()
      const gain = ctx.createGain()
      osc.type = note.type ?? 'sine'
      osc.frequency.setValueAtTime(note.freq, start)

      gain.gain.setValueAtTime(0.0001, start)
      gain.gain.linearRampToValueAtTime(peak, start + 0.014)
      gain.gain.exponentialRampToValueAtTime(0.0001, end)

      osc.connect(gain)
      gain.connect(ctx.destination)
      osc.start(start)
      osc.stop(end + 0.02)

      if (note.harmonic) {
        const overtone = ctx.createOscillator()
        const overtoneGain = ctx.createGain()
        overtone.type = 'sine'
        overtone.frequency.setValueAtTime(note.freq * note.harmonic, start)
        overtoneGain.gain.setValueAtTime(0.0001, start)
        overtoneGain.gain.linearRampToValueAtTime(peak * 0.22, start + 0.012)
        overtoneGain.gain.exponentialRampToValueAtTime(0.0001, start + note.duration * 0.7)
        overtone.connect(overtoneGain)
        overtoneGain.connect(ctx.destination)
        overtone.start(start)
        overtone.stop(start + note.duration * 0.75)
      }
    }
    return true
  } catch (error) {
    console.error('Failed to play notification sound:', error)
    return false
  }
}

// --- Cross-tab deduplication + per-event cooldown ---

type LastPlayedRecord = {
  key?: string
  event: NotificationSoundEvent
  at: number
}

let inMemoryLastPlayed: LastPlayedRecord | null = null

function claimPlaybackSlot(event: NotificationSoundEvent, dedupeKey?: string, now = Date.now()): boolean {
  let prev = inMemoryLastPlayed
  if (typeof window !== 'undefined') {
    try {
      const raw = localStorage.getItem(LAST_PLAYED_KEY)
      if (raw) {
        const parsed = JSON.parse(raw) as Partial<LastPlayedRecord>
        if (typeof parsed.at === 'number' && parsed.event) {
          if (!prev || parsed.at > prev.at) {
            prev = { key: parsed.key, event: parsed.event, at: parsed.at }
          }
        }
      }
    } catch { /* ignore */ }
  }

  if (prev) {
    const elapsed = now - prev.at
    if (elapsed >= 0) {
      if (dedupeKey && prev.key === dedupeKey && elapsed < DEDUPE_WINDOW_MS) return false
      if (prev.event === event && elapsed < EVENT_COOLDOWN_MS) return false
    }
  }

  const next: LastPlayedRecord = { key: dedupeKey, event, at: now }
  inMemoryLastPlayed = next
  if (typeof window !== 'undefined') {
    try {
      localStorage.setItem(LAST_PLAYED_KEY, JSON.stringify(next))
    } catch { /* ignore */ }
  }
  return true
}

export function resetNotificationSoundStateForTests(): void {
  inMemoryLastPlayed = null
  sharedAudioCtx = null
  if (unlockTimer !== null) {
    clearTimeout(unlockTimer)
    unlockTimer = null
  }
  unlockCleanup?.()
  unlockBound = false
}

export interface PlayAlertSoundOptions {
  dedupeKey?: string
  /** Set true when an OS notification banner already played the OS system sound. */
  viaOsNotification?: boolean
  /** Override stored preferences (used for live previews in Settings). */
  preview?: {
    style?: NotificationSoundStyle
    volume?: NotificationSoundVolume
  }
}

/**
 * Plays a distinct chime for an alert event, respecting user preferences,
 * cross-tab deduplication, and per-event cooldown.
 */
export function playAlertSound(
  event: NotificationSoundEvent = 'finished',
  options?: PlayAlertSoundOptions,
): boolean {
  const prefs = loadNotificationSoundPrefs()
  if (options?.preview) {
    const style = options.preview.style ?? prefs.style
    if (style === 'off') return false
    return playSynthesizedChime(style, event, options.preview.volume ?? prefs.volume)
  }

  if (!prefs.enabled || prefs.style === 'off') return false
  if (!prefs.events[event]) return false
  if (options?.viaOsNotification && prefs.style === 'system') return false
  if (!claimPlaybackSlot(event, options?.dedupeKey)) return false

  return playSynthesizedChime(prefs.style, event, prefs.volume)
}

/** Backwards-compatible preview helper. */
export const playNotificationSound = (event: NotificationSoundEvent = 'finished'): boolean => {
  const prefs = loadNotificationSoundPrefs()
  const style = prefs.style === 'off' ? 'subtle' : prefs.style
  return playAlertSound(event, { preview: { style, volume: prefs.volume } })
}
