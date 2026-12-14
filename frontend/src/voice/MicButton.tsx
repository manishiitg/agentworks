import { LoadingIndicator } from '../components/ui/LoadingIndicator'
import { forwardRef, useCallback, useEffect, useImperativeHandle, useRef, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { ArrowUp, Check, Clock, Download, Lock, Mic, Square, X } from 'lucide-react'
import { useVoiceDictation, type VoiceMark } from '../../shared/voice/useVoiceDictation'
import { getApiBaseUrl, getAuthToken } from '../services/api'
import type { VoiceEngineStatus } from '../services/api-types'
import { useCapabilitiesStore } from '../stores/useCapabilitiesStore'
import { useChatDisplayStore } from '../stores/useChatDisplayStore'
import { buildVoiceStreamUrl } from './voiceStreamUrl'
import { keepVoicePhrase } from './voiceVocabulary'

/** Shared dictation states for chat composers. */
export type MicState = 'idle' | 'preparing' | 'recording' | 'transcribing'
export type VoiceDeliveryMode = 'steer' | 'queue'

export type MicButtonHandle = {
  /** Starts listening, as a press does. No-op while already listening. */
  startDictation: () => void
  /** No-op unless currently recording: stops, waits for the committed
   *  transcript, and places it in the composer — what Enter does mid-dictation.
   *  Pass 'queue' (e.g. from ⌘↵ while busy) to auto-submit as queued. */
  stopDictation: (deliveryMode?: VoiceDeliveryMode) => void
}

interface MicButtonProps {
  /** Product profile whose runtime.capabilities.voice gates the stream, or ''
   * from AgentWorks' own composer (gated by capabilities.voice.available). */
  profileId: string
  /** The open project ("Crew/<project>"), so its Voice Vocabulary applies (#7978). */
  vocabularyWorkspace?: string
  /** Fired ONCE per session, on stop, with the whole utterance. `autoSubmit`
   * is true when a hold-to-talk release or explicit action (such as ⌘↵ Queue
   * or phone Queue/Steer) should submit right away; `deliveryMode` says whether
   * a busy chat should steer or queue. */
  onText: (text: string, autoSubmit: boolean, deliveryMode?: VoiceDeliveryMode) => void
  /** Lets the composer know when Enter should stop+send instead of send. */
  onStateChange?: (state: MicState) => void
  /** Whether the host chat currently has an agent turn in flight (enables live
   * ⌘ Steer↔Queue flipping on hold-release, ⌘↵ hands-free queue, and phone
   * Queue/Steer actions). */
  chatBusy?: boolean
  /** Where the full-width live banner renders (a `relative` host above the
   * composer). Falls back to a bubble beside the button. */
  bannerHost?: HTMLElement | null
  /** Only the visible composer should own the global ⌥ / ⌘⇧M shortcuts. */
  shortcutEnabled?: boolean
  /** An open box over the chat (a comment): while it is mounted it has the voice
   * keys and the chat composer does not. */
  takesShortcuts?: boolean
  disabled?: boolean
  /** Called at the moment a recording stops; true sends the transcript right
   * away instead of leaving it for the user to send. A function, not a plain boolean, so a Settings toggle
   * flipped mid-recording is read fresh at stop time, not from render-time
   * props. Omit to never auto-send. */
  autoSubmitOnStop?: () => boolean
  /** Keep the voice engine state, download progress banner, and shortcuts mounted
   * while hiding the mic button itself (e.g. when typing shows Send in the compact
   * composer slot). */
  hideButton?: boolean
  /** Returns true when holding Space may trigger push-to-talk (the chat composer
   * is focused and empty). Only checked when voiceHoldSpaceEmpty is enabled. */
  canHoldSpace?: () => boolean
}

type SetupPhase = 'unknown' | 'needed' | 'offer' | 'downloading' | 'ready' | 'failed'
type DictationTrigger = 'click' | 'hold-alt' | 'hold-space' | 'hold-touch' | 'tap'

// Open boxes that take the voice keys, the newest last.
const shortcutTakers: object[] = []

const ALT_HOLD_MS = 300
const SPACE_HOLD_MS = 280
const TOUCH_HOLD_MS = 250
const HOLD_RELEASE_TAIL_MS = 250
const TOUCH_SLIDE_CANCEL_PX = 72
const TOUCH_SLIDE_LOCK_PX = 56

function formatElapsed(seconds: number): string {
  const mins = Math.floor(seconds / 60)
  const secs = seconds % 60
  return `${mins}:${secs < 10 ? '0' : ''}${secs}`
}

function isCompactTouchDevice(): boolean {
  return typeof window !== 'undefined'
    && typeof window.matchMedia === 'function'
    && window.matchMedia('(max-width: 767px), (pointer: coarse)').matches
}

/**
 * Push-to-talk mic for the chat composer, on the shared
 * AgentWorks engine (frontend/shared/voice/useVoiceDictation.ts →
 * /api/voice/stream → agent_go/pkg/voicestt), with the same UX:
 *
 * - click / ⌥ tap / ⌘⇧M to start; the button turns red with a level ring that
 *   scales with LIVE input, and a "Listening" banner above the composer shows
 *   the running transcript as the engine hears it (it may revise itself
 *   between updates, as any live captioning does);
 * - click / ⌥ tap / Enter while recording = stop; the committed text lands
 *   in the composer for the user to review and send. AgentWorks never
 *   passes autoSubmitOnStop, so it is always sent by hand there; other callers
 *   may opt into auto-send;
 * - "Starting — getting voice ready…" covers opening the mic and a cold
 *   engine load, so an impatient re-click can't begin a second session;
 * - errors (nearly always a denied mic permission) show in place, dismiss on
 *   click.
 *
 * The engine's model is a
 * one-time ~690MB download on the server, so the first click offers that
 * explicitly and shows progress from GET /api/voice/status, rather than the
 * first click silently waiting on it (60+ seconds looking broken, caught live).
 *
 * Only mounted where the stream can work — see the call site in ChatInput.
 */
export const MicButton = forwardRef(function MicButton({
  profileId,
  vocabularyWorkspace,
  onText,
  onStateChange,
  chatBusy = false,
  bannerHost,
  shortcutEnabled = true,
  takesShortcuts = false,
  disabled,
  autoSubmitOnStop,
  hideButton = false,
  canHoldSpace,
}: MicButtonProps, ref: React.ForwardedRef<MicButtonHandle>) {
  const initialStatus = useCapabilitiesStore(state => state.capabilities?.voice)
  const shortcutTipDismissed = useChatDisplayStore(state => state.voiceShortcutTipDismissed)
  const dismissShortcutTip = useChatDisplayStore(state => state.dismissVoiceShortcutTip)
  const holdSpaceEmpty = useChatDisplayStore(state => state.voiceHoldSpaceEmpty)
  const autoSendHold = useChatDisplayStore(state => state.voiceAutoSendHold)
  const autoSendPhone = useChatDisplayStore(state => state.voiceAutoSendPhone)
  const voiceBusyDelivery = useChatDisplayStore(state => state.voiceBusyDelivery)
  // The capabilities snapshot is fetched once at app start. If the engine was still loading then,
  // it says "loading" for the rest of the session, and every remount (each workflow or Crew switch)
  // put the loading bar back up until the first poll. An in-flight snapshot is only a hint: start
  // unknown and ask the server below.
  const [setup, setSetup] = useState<SetupPhase>(() => {
    const phase = phaseFor(initialStatus)
    return phase === 'downloading' ? 'unknown' : phase
  })
  const [engine, setEngine] = useState<VoiceEngineStatus | undefined>(initialStatus)
  const [setupError, setSetupError] = useState<string | null>(null)
  const [triggerMode, setTriggerMode] = useState<DictationTrigger>('click')
  const triggerModeRef = useRef<DictationTrigger>('click')
  const [touchSlideCancel, setTouchSlideCancel] = useState(false)
  const [elapsedSec, setElapsedSec] = useState(0)
  const [cmdFlip, setCmdFlip] = useState(false)
  const cmdFlipRef = useRef(false)
  const cmdReleasedAtRef = useRef(0)
  const finishWhenListeningRef = useRef(false)
  const altHoldActiveRef = useRef(false)
  const spaceHoldActiveRef = useRef(false)
  const touchPressRef = useRef<{
    pointerId: number
    startX: number
    startY: number
    timer: number | null
    holding: boolean
    cancelledBySlide: boolean
  } | null>(null)
  const suppressClickUntilRef = useRef(0)

  const levelBarRef = useRef<HTMLSpanElement | null>(null)
  const levelRingRef = useRef<HTMLSpanElement | null>(null)
  const handleMicLevel = useCallback((next: number) => {
    if (levelBarRef.current) {
      levelBarRef.current.style.width = `${Math.min(100, Math.max(12, Math.round(next * 140)))}%`
    }
    if (levelRingRef.current) {
      levelRingRef.current.style.transform = `scale(${1 + next * 0.7})`
    }
  }, [])

  // /api/voice/stream on this agent server. Auth rides in the query because
  // a browser cannot set a custom header on a WebSocket upgrade; profile_id
  // (when set) is what the server gates the product's capability on.
  const streamUrl = useCallback(() => buildVoiceStreamUrl({ profileId, workspace: vocabularyWorkspace }), [profileId, vocabularyWorkspace])
  const { state, error, transcript, marks, keepMark, start, stop, cancel, clearError } = useVoiceDictation({ streamUrl, onLevel: handleMicLevel })
  // The underlined word the person clicked in the live banner (#7978).
  const [pickedMark, setPickedMark] = useState<VoiceMark | null>(null)

  const micState: MicState =
    state === 'starting' ? 'preparing'
      : state === 'listening' ? 'recording'
        : state === 'finishing' ? 'transcribing'
          : 'idle'
  const micStateRef = useRef<MicState>(micState)
  micStateRef.current = micState
  useEffect(() => { onStateChange?.(micState) }, [micState, onStateChange])
  useEffect(() => { if (micState === 'idle') setPickedMark(null) }, [micState])
  const keepPicked = useCallback((never: boolean) => {
    if (!pickedMark) return
    keepMark?.(pickedMark, never)
    if (never) void keepVoicePhrase(pickedMark.from)
    setPickedMark(null)
  }, [pickedMark, keepMark])

  const authHeaders = useCallback((): HeadersInit | undefined => {
    const token = getAuthToken()
    return token ? { Authorization: `Bearer ${token}` } : undefined
  }, [])

  const refreshStatus = useCallback(async (): Promise<VoiceEngineStatus | undefined> => {
    try {
      const res = await fetch(`${getApiBaseUrl()}/api/voice/status`, { headers: authHeaders() })
      if (!res.ok) return undefined
      const status = (await res.json()) as VoiceEngineStatus
      setEngine(status)
      setSetup(phaseFor(status))
      // Keep the shared snapshot current so the next mount starts from the truth.
      useCapabilitiesStore.setState(state => state.capabilities ? { capabilities: { ...state.capabilities, voice: status } } : {})
      return status
    } catch {
      return undefined
    }
  }, [authHeaders])

  // A snapshot that said "in flight" at app start: check once instead of showing the bar.
  const staleInFlight = useRef(phaseFor(initialStatus) === 'downloading')
  useEffect(() => {
    if (!staleInFlight.current) return
    staleInFlight.current = false
    void refreshStatus()
  }, [refreshStatus])

  // Poll only while a download or load is in flight — the progress bar is
  // the only reason to hit the server repeatedly.
  useEffect(() => {
    if (setup !== 'downloading') return
    let misses = 0
    const id = window.setInterval(() => {
      void refreshStatus().then((status) => {
        if (status) {
          misses = 0
          // While setting up, only "ready" or an error ends the banner: a
          // snapshot that merely hasn't caught up yet must not dismiss it.
          if (!status.ready && !status.error) setSetup('downloading')
          return
        }
        // Ten seconds without an answer: the server went away mid-download
        // (seen live). Say so rather than showing a frozen spinner.
        if (++misses >= 10) {
          setSetup('failed')
          setSetupError('The server stopped answering during the download. Once it is back, click the mic to resume.')
        }
      })
    }, 1000)
    return () => window.clearInterval(id)
  }, [setup, refreshStatus])

  const beginSetup = useCallback(async () => {
    setSetup('downloading')
    try {
      const params = new URLSearchParams()
      if (profileId) params.set('profile_id', profileId)
      const res = await fetch(`${getApiBaseUrl()}/api/voice/warm?${params.toString()}`, { method: 'POST', headers: authHeaders() })
      if (!res.ok) { setSetup('failed'); return }
      const status = (await res.json()) as VoiceEngineStatus
      setEngine(status)
      // The server has just been ASKED to download; keep the progress banner
      // up regardless of what this first snapshot says. Polling below moves
      // to ready/failed when the server actually gets there.
      setSetup(status.ready ? 'ready' : status.error ? 'failed' : 'downloading')
    } catch {
      setSetup('failed')
    }
  }, [profileId, authHeaders])

  const clearTouchPress = useCallback(() => {
    const active = touchPressRef.current
    if (active?.timer !== null && active?.timer !== undefined) {
      window.clearTimeout(active.timer)
    }
    touchPressRef.current = null
    setTouchSlideCancel(false)
  }, [])

  const finish = useCallback(async (explicitDelivery?: VoiceDeliveryMode) => {
    finishWhenListeningRef.current = false
    clearTouchPress()
    const trigger = triggerModeRef.current
    const isHoldTrigger = trigger === 'hold-alt' || trigger === 'hold-space' || trigger === 'hold-touch'
    const wasKeyboardHold = trigger === 'hold-alt' || trigger === 'hold-space'
    const flipped = wasKeyboardHold && (cmdFlipRef.current || (Date.now() - cmdReleasedAtRef.current < 120))
    cmdFlipRef.current = false
    cmdReleasedAtRef.current = 0
    setCmdFlip(false)
    const text = (await stop(isHoldTrigger ? { tailMs: HOLD_RELEASE_TAIL_MS } : undefined)).trim()
    if (!text) return
    if (explicitDelivery) {
      onText(text, true, explicitDelivery)
      return
    }
    const shouldAutoSubmit = autoSubmitOnStop
      ? autoSubmitOnStop()
      : (wasKeyboardHold && useChatDisplayStore.getState().voiceAutoSendHold)
    const busyDefault = useChatDisplayStore.getState().voiceBusyDelivery
    const deliveryMode: VoiceDeliveryMode | undefined = chatBusy
      ? (wasKeyboardHold
          ? (flipped ? (busyDefault === 'steer' ? 'queue' : 'steer') : busyDefault)
          : trigger === 'hold-touch'
            ? busyDefault
            : undefined)
      : undefined
    if (deliveryMode) onText(text, shouldAutoSubmit, deliveryMode)
    else onText(text, shouldAutoSubmit)
  }, [stop, onText, autoSubmitOnStop, clearTouchPress, chatBusy])

  const cancelDictation = useCallback(() => {
    finishWhenListeningRef.current = false
    altHoldActiveRef.current = false
    spaceHoldActiveRef.current = false
    cmdFlipRef.current = false
    cmdReleasedAtRef.current = 0
    setCmdFlip(false)
    clearTouchPress()
    cancel()
  }, [cancel, clearTouchPress])

  const lockHandsFree = useCallback(() => {
    clearTouchPress()
    triggerModeRef.current = 'click'
    setTriggerMode('click')
  }, [clearTouchPress])

  useEffect(() => clearTouchPress, [clearTouchPress])

  useEffect(() => {
    if (micState === 'idle') {
      setElapsedSec(0)
      return
    }
    if (micState !== 'recording') return
    setElapsedSec(0)
    const id = window.setInterval(() => {
      setElapsedSec(prev => prev + 1)
    }, 1000)
    return () => window.clearInterval(id)
  }, [micState])

  // If the user released a hold-to-talk key while the mic/socket was still
  // opening, finish cleanly as soon as capture transitions to listening.
  useEffect(() => {
    if (micState === 'recording' && finishWhenListeningRef.current) {
      finishWhenListeningRef.current = false
      void finish()
    } else if (micState === 'idle') {
      finishWhenListeningRef.current = false
    }
  }, [micState, finish])

  const begin = useCallback(async (trigger: DictationTrigger = 'click') => {
    setSetupError(null)
    finishWhenListeningRef.current = false
    triggerModeRef.current = trigger
    setTriggerMode(trigger)
    if (trigger !== 'click') dismissShortcutTip()
    if (setup === 'ready') { void start(); return }
    if (setup === 'downloading') return
    if (setup === 'offer') { void beginSetup(); return }
    // 'unknown' / 'needed' / 'failed': ask the server what the truth is now,
    // then either start or put the offer up.
    const status = await refreshStatus()
    if (status?.ready) { void start(); return }
    if (status && (status.downloading || status.loading)) { setSetup('downloading'); return }
    if (status && !status.installed) { setSetup('offer'); return }
    if (status?.installed && !status.ready) {
      // On disk but cold: warm and start; the stream waits for the load.
      void fetch(`${getApiBaseUrl()}/api/voice/warm?${profileId ? `profile_id=${encodeURIComponent(profileId)}` : ''}`, { method: 'POST', headers: authHeaders() }).catch(() => {})
      void start()
      return
    }
    setSetupError('Voice isn’t reachable right now.')
  }, [setup, start, beginSetup, refreshStatus, profileId, authHeaders, dismissShortcutTip])

  const toggle = useCallback((trigger: DictationTrigger = 'click') => {
    if (micStateRef.current === 'recording') void finish()
    else if (micStateRef.current === 'idle') void begin(trigger)
  }, [finish, begin])

  const beginRef = useRef(begin)
  beginRef.current = begin
  const finishRef = useRef(finish)
  finishRef.current = finish
  const toggleRef = useRef(toggle)
  toggleRef.current = toggle

  const stopDictation = useCallback((deliveryMode?: VoiceDeliveryMode) => {
    if (micStateRef.current !== 'recording') return
    void finish(deliveryMode)
  }, [finish])
  const startDictation = useCallback(() => {
    if (micStateRef.current === 'idle') void beginRef.current('click')
  }, [])
  useImperativeHandle(ref, () => ({ startDictation, stopDictation }), [startDictation, stopDictation])

  // While holding ⌥ or Space on a busy chat, pressing ⌘ (or Ctrl) flips
  // release delivery live between Steer and Queue.
  useEffect(() => {
    if (!chatBusy || micState === 'idle') {
      cmdFlipRef.current = false
      cmdReleasedAtRef.current = 0
      setCmdFlip(false)
      return
    }
    const isFlipKey = (e: KeyboardEvent) => e.key === 'Meta' || e.key === 'Control'
    const isKeyboardHold = () =>
      altHoldActiveRef.current
      || spaceHoldActiveRef.current
      || triggerModeRef.current === 'hold-alt'
      || triggerModeRef.current === 'hold-space'
    const onKeyDown = (e: KeyboardEvent) => {
      if (!isFlipKey(e) || !isKeyboardHold()) return
      cmdFlipRef.current = true
      cmdReleasedAtRef.current = 0
      setCmdFlip(true)
    }
    const onKeyUp = (e: KeyboardEvent) => {
      if (!isFlipKey(e) || !cmdFlipRef.current) return
      cmdFlipRef.current = false
      cmdReleasedAtRef.current = Date.now()
      setCmdFlip(false)
    }
    const onBlur = () => {
      cmdFlipRef.current = false
      cmdReleasedAtRef.current = 0
      setCmdFlip(false)
    }
    window.addEventListener('keydown', onKeyDown)
    window.addEventListener('keyup', onKeyUp)
    window.addEventListener('blur', onBlur)
    return () => {
      window.removeEventListener('keydown', onKeyDown)
      window.removeEventListener('keyup', onKeyUp)
      window.removeEventListener('blur', onBlur)
    }
  }, [chatBusy, micState])

  // Esc cancels an active dictation without inserting partial text and before
  // any chat-level Escape handler (such as stopping a running agent turn).
  // While busy, ⌘↵ / Ctrl↵ finishes hands-free dictation and queues directly.
  useEffect(() => {
    if (micState === 'idle') return
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.preventDefault()
        e.stopPropagation()
        e.stopImmediatePropagation()
        cancelDictation()
        return
      }
      if (chatBusy && micState === 'recording' && e.key === 'Enter' && (e.metaKey || e.ctrlKey) && !e.shiftKey && !e.altKey) {
        e.preventDefault()
        e.stopPropagation()
        e.stopImmediatePropagation()
        void finishRef.current('queue')
      }
    }
    window.addEventListener('keydown', onKeyDown, true)
    return () => window.removeEventListener('keydown', onKeyDown, true)
  }, [micState, chatBusy, cancelDictation])

  const shortcutSelf = useRef({})
  const hasShortcuts = useCallback(() => !shortcutTakers.length || shortcutTakers[shortcutTakers.length - 1] === shortcutSelf.current, [])
  useEffect(() => {
    if (!takesShortcuts) return
    const self = shortcutSelf.current
    shortcutTakers.push(self)
    return () => { shortcutTakers.splice(shortcutTakers.indexOf(self), 1) }
  }, [takesShortcuts])

  // ⌘⇧M (Ctrl⇧M) toggles dictation from anywhere in the window.
  useEffect(() => {
    if (!shortcutEnabled || disabled) return
    const onKey = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.shiftKey && (e.key === 'm' || e.key === 'M') && hasShortcuts()) {
        e.preventDefault()
        toggle('tap')
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [shortcutEnabled, disabled, toggle, hasShortcuts])

  // ⌥ (Option) supports BOTH hold-to-talk (>300 ms, release to finish) and
  // quick solo tap (<300 ms, hands-free toggle). Combined ⌥ chords (⌥+arrow,
  // ⌥+letter) cancel the solo guard and are left untouched.
  useEffect(() => {
    if (!shortcutEnabled || disabled) return
    let downAt = 0
    let solo = false
    let holdTimer: number | null = null

    const clearHoldTimer = () => {
      if (holdTimer !== null) {
        window.clearTimeout(holdTimer)
        holdTimer = null
      }
    }

    const finishHoldIfNeeded = () => {
      clearHoldTimer()
      if (!altHoldActiveRef.current) return
      altHoldActiveRef.current = false
      if (micStateRef.current === 'recording') {
        void finishRef.current()
      } else {
        finishWhenListeningRef.current = true
      }
    }

    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Alt') {
        if (e.repeat || e.metaKey || e.ctrlKey || e.shiftKey || !hasShortcuts()) return
        downAt = Date.now()
        solo = true
        altHoldActiveRef.current = false
        clearHoldTimer()
        if (micStateRef.current === 'idle') {
          holdTimer = window.setTimeout(() => {
            holdTimer = null
            if (!solo || micStateRef.current !== 'idle') return
            altHoldActiveRef.current = true
            void beginRef.current('hold-alt')
          }, ALT_HOLD_MS)
        }
        return
      }
      solo = false
      clearHoldTimer()
    }

    const onKeyUp = (e: KeyboardEvent) => {
      if (e.key !== 'Alt') return
      clearHoldTimer()
      if (altHoldActiveRef.current) {
        solo = false
        finishHoldIfNeeded()
        return
      }
      const wasTap = solo && Date.now() - downAt < ALT_HOLD_MS
      solo = false
      if (wasTap) toggleRef.current('tap')
    }

    const onMouseDown = () => {
      // Cancel any pending pre-hold solo/tap guard (so ⌥+click never starts voice),
      // without cutting off an already-active recording.
      solo = false
      clearHoldTimer()
    }

    const onBlur = () => {
      solo = false
      clearHoldTimer()
      // Another window (e.g. browser automation on a second monitor) stole focus.
      // Because the OS swallows Alt keyup while unfocused, never stop or auto-send
      // mid-sentence — promote the active hold to hands-free instead so the user
      // keeps speaking uninterrupted and finishes via Tap ⌥, Enter, ⌘↵, or Stop.
      if (!altHoldActiveRef.current) return
      altHoldActiveRef.current = false
      triggerModeRef.current = 'tap'
      setTriggerMode('tap')
    }

    window.addEventListener('keydown', onKeyDown)
    window.addEventListener('keyup', onKeyUp)
    window.addEventListener('mousedown', onMouseDown)
    window.addEventListener('blur', onBlur)
    return () => {
      clearHoldTimer()
      window.removeEventListener('keydown', onKeyDown)
      window.removeEventListener('keyup', onKeyUp)
      window.removeEventListener('mousedown', onMouseDown)
      window.removeEventListener('blur', onBlur)
    }
  }, [shortcutEnabled, disabled, hasShortcuts])

  // Optional Hold Space push-to-talk when the composer is focused and empty.
  useEffect(() => {
    if (!shortcutEnabled || disabled || !holdSpaceEmpty || !canHoldSpace) return
    let holding = false
    let holdTimer: number | null = null

    const clearHoldTimer = () => {
      if (holdTimer !== null) {
        window.clearTimeout(holdTimer)
        holdTimer = null
      }
    }

    const finishSpaceHold = () => {
      clearHoldTimer()
      holding = false
      if (!spaceHoldActiveRef.current) return
      spaceHoldActiveRef.current = false
      if (micStateRef.current === 'recording') {
        void finishRef.current()
      } else {
        finishWhenListeningRef.current = true
      }
    }

    const onKeyDown = (e: KeyboardEvent) => {
      const isSpace = e.code === 'Space' || e.key === ' '
      if (!isSpace || e.metaKey || e.ctrlKey || e.altKey || e.shiftKey) {
        if (holding && !spaceHoldActiveRef.current) {
          holding = false
          clearHoldTimer()
        }
        return
      }
      if (holding) {
        e.preventDefault()
        return
      }
      if (e.repeat || micStateRef.current !== 'idle' || !canHoldSpace()) return
      e.preventDefault()
      holding = true
      spaceHoldActiveRef.current = false
      holdTimer = window.setTimeout(() => {
        holdTimer = null
        if (!holding || micStateRef.current !== 'idle') return
        spaceHoldActiveRef.current = true
        void beginRef.current('hold-space')
      }, SPACE_HOLD_MS)
    }

    const onKeyUp = (e: KeyboardEvent) => {
      if (e.code !== 'Space' && e.key !== ' ') return
      if (!holding && !spaceHoldActiveRef.current) return
      e.preventDefault()
      finishSpaceHold()
    }

    const onBlur = () => {
      clearHoldTimer()
      holding = false
      if (!spaceHoldActiveRef.current) return
      spaceHoldActiveRef.current = false
      triggerModeRef.current = 'tap'
      setTriggerMode('tap')
    }

    window.addEventListener('keydown', onKeyDown)
    window.addEventListener('keyup', onKeyUp)
    window.addEventListener('blur', onBlur)
    return () => {
      clearHoldTimer()
      window.removeEventListener('keydown', onKeyDown)
      window.removeEventListener('keyup', onKeyUp)
      window.removeEventListener('blur', onBlur)
    }
  }, [shortcutEnabled, disabled, holdSpaceEmpty, canHoldSpace])

  const stopOrStart = () => {
    if (Date.now() < suppressClickUntilRef.current) {
      suppressClickUntilRef.current = 0
      return
    }
    toggle('click')
  }

  const handleTouchPointerDown = (e: React.PointerEvent<HTMLButtonElement>) => {
    if (e.pointerType !== 'touch' || disabled || busy) return
    if (micStateRef.current !== 'idle') return
    // Only engage hold-to-talk when the voice model is ready or already on disk;
    // a first-time install still uses a normal tap to show the download offer.
    if (setup !== 'ready' && !engine?.installed) return
    clearTouchPress()
    suppressClickUntilRef.current = 0
    try { e.currentTarget.setPointerCapture(e.pointerId) } catch { /* synthetic/unsupported pointer capture */ }
    const press = {
      pointerId: e.pointerId,
      startX: e.clientX,
      startY: e.clientY,
      timer: null as number | null,
      holding: false,
      cancelledBySlide: false,
    }
    press.timer = window.setTimeout(() => {
      if (touchPressRef.current !== press || micStateRef.current !== 'idle') return
      press.timer = null
      press.holding = true
      suppressClickUntilRef.current = Date.now() + 600
      setTouchSlideCancel(false)
      void beginRef.current('hold-touch')
    }, TOUCH_HOLD_MS)
    touchPressRef.current = press
  }

  const handleTouchPointerMove = (e: React.PointerEvent<HTMLButtonElement>) => {
    const press = touchPressRef.current
    if (!press || press.pointerId !== e.pointerId) return
    const dx = e.clientX - press.startX
    const dy = e.clientY - press.startY
    if (!press.holding) {
      if (Math.hypot(dx, dy) > 16) clearTouchPress()
      return
    }
    if (dy <= -TOUCH_SLIDE_LOCK_PX && dx > -TOUCH_SLIDE_CANCEL_PX) {
      suppressClickUntilRef.current = Date.now() + 400
      lockHandsFree()
      return
    }
    const shouldCancel = dx <= -TOUCH_SLIDE_CANCEL_PX
    if (press.cancelledBySlide !== shouldCancel) {
      press.cancelledBySlide = shouldCancel
      setTouchSlideCancel(shouldCancel)
    }
  }

  const handleTouchPointerEnd = (e: React.PointerEvent<HTMLButtonElement>, cancelled = false) => {
    const press = touchPressRef.current
    if (!press || press.pointerId !== e.pointerId) return
    if (press.timer !== null) {
      window.clearTimeout(press.timer)
      press.timer = null
    }
    try {
      if (e.currentTarget.hasPointerCapture?.(e.pointerId)) {
        e.currentTarget.releasePointerCapture(e.pointerId)
      }
    } catch { /* ignore */ }
    const wasHolding = press.holding
    const slideCancelled = press.cancelledBySlide
    touchPressRef.current = null
    setTouchSlideCancel(false)
    if (!wasHolding) return
    suppressClickUntilRef.current = Date.now() + 400
    if (cancelled || slideCancelled) {
      cancelDictation()
      return
    }
    if (micStateRef.current === 'recording') {
      void finishRef.current()
    } else {
      finishWhenListeningRef.current = true
    }
  }

  const preparing = micState === 'preparing'
  const recording = micState === 'recording'
  const busy = micState === 'transcribing' || preparing || setup === 'downloading'
  const pct = engine && engine.total_bytes > 0 ? Math.min(100, Math.round((engine.got_bytes / engine.total_bytes) * 100)) : 0
  const sizeLabel = `${engine?.size_mb ?? 690}MB`
  const shownError = setupError ?? error
  const transcriptPreview = latestTranscriptPreview(transcript)

  const label = recording
    ? 'Stop dictation (tap ⌥, Enter, or Esc to cancel)'
    : preparing
      ? 'Getting voice ready…'
      : micState === 'transcribing'
        ? 'Transcribing…'
        : setup === 'downloading'
          ? (engine?.downloading ? `Downloading the voice model… ${pct}%` : 'Loading the voice model…')
          : setup === 'offer'
            ? `Set up voice (one-time ${sizeLabel} download)`
            : 'Speak your message (hold or tap ⌥, or ⌘⇧M)'

  const touchDevice = isCompactTouchDevice()
  const willAutoSendTouch = autoSubmitOnStop ? autoSubmitOnStop() : autoSendPhone
  const touchHolding = touchDevice && triggerMode === 'hold-touch'
  const showFirstClickTip = !touchDevice && recording && triggerMode === 'click' && !shortcutTipDismissed
  const isKeyboardHoldMode = triggerMode === 'hold-alt' || triggerMode === 'hold-space'
  const holdKeyLabel = triggerMode === 'hold-space' ? 'Space' : '⌥'
  const busyActiveDelivery: VoiceDeliveryMode = cmdFlip
    ? (voiceBusyDelivery === 'steer' ? 'queue' : 'steer')
    : voiceBusyDelivery
  const busyFlipLabel: VoiceDeliveryMode = voiceBusyDelivery === 'steer' ? 'queue' : 'steer'
  const queueAccent = Boolean(chatBusy && isKeyboardHoldMode && autoSendHold && busyActiveDelivery === 'queue')
  const showBusyHoldHint = Boolean(!touchDevice && chatBusy && isKeyboardHoldMode && autoSendHold)
  const liveModeHint = touchDevice
    ? ''
    : triggerMode === 'hold-alt'
      ? (autoSendHold
          ? (chatBusy ? `Release ⌥ to ${busyActiveDelivery} · hold ⌘ to ${busyFlipLabel} · Esc cancels` : 'Release ⌥ to send · Esc cancels')
          : 'Release ⌥ to finish · Esc cancels')
      : triggerMode === 'hold-space'
        ? (autoSendHold
            ? (chatBusy ? `Release Space to ${busyActiveDelivery} · hold ⌘ to ${busyFlipLabel} · Esc cancels` : 'Release Space to send · Esc cancels')
            : 'Release Space to finish · Esc cancels')
        : chatBusy
          ? 'Enter or ⌥ to finish · ⌘↵ to queue · Esc cancels'
          : 'Enter or ⌥ to finish · Esc cancels'

  const renderDesktopHintContent = () => {
    if (micState === 'transcribing') return <span>Finishing…</span>
    if (showBusyHoldHint) {
      const pillClass = busyActiveDelivery === 'queue'
        ? 'inline-flex items-center gap-1 rounded-full bg-primary/15 px-1.5 py-0.5 font-semibold text-primary'
        : 'inline-flex items-center gap-1 rounded-full bg-muted px-1.5 py-0.5 font-semibold text-foreground'
      return (
        <span className="inline-flex flex-wrap items-center gap-1.5">
          <span className={pillClass} data-testid="voice-busy-delivery-pill">
            {busyActiveDelivery === 'queue' && <Clock className="h-3 w-3" aria-hidden="true" />}
            {cmdFlip ? `Release to ${busyActiveDelivery}` : `Release ${holdKeyLabel} to ${busyActiveDelivery}`}
          </span>
          {!cmdFlip && <span>· hold ⌘ to {busyFlipLabel}</span>}
          <span>· Esc cancels</span>
        </span>
      )
    }
    if (chatBusy && !isKeyboardHoldMode) {
      return (
        <span className="inline-flex flex-wrap items-center gap-2">
          <span>{liveModeHint}</span>
          <button
            type="button"
            data-testid="voice-desktop-queue-button"
            onClick={() => { void finish('queue') }}
            className="inline-flex items-center gap-1 rounded-full border border-border bg-muted px-2 py-0.5 text-[11px] font-medium text-foreground hover:bg-accent"
          >
            <Clock className="h-3 w-3" aria-hidden="true" />
            Queue (⌘↵)
          </button>
        </span>
      )
    }
    return <span>{liveModeHint}</span>
  }

  // Keep / Never change for the underlined word the person clicked (#7978).
  const keepButton = 'rounded-md border border-border px-1.5 py-0.5 text-foreground hover:bg-muted'
  const markActions = pickedMark ? (
    <span data-testid="voice-vocab-mark-actions" className="flex flex-wrap items-center gap-2 border-t border-border pt-1.5 text-[11px] text-muted-foreground">
      <span className="min-w-0">Heard “{pickedMark.from}” → changed to <span className="font-medium text-foreground">{pickedMark.to}</span></span>
      <button type="button" onMouseDown={event => event.preventDefault()} onClick={() => keepPicked(false)} className={keepButton}>Keep “{pickedMark.from}”</button>
      <button type="button" onMouseDown={event => event.preventDefault()} onClick={() => keepPicked(true)} className={keepButton}>Never change this</button>
      <button type="button" aria-label="Close" onMouseDown={event => event.preventDefault()} onClick={() => setPickedMark(null)} className="ml-auto rounded p-0.5 hover:bg-muted hover:text-foreground"><X className="h-3 w-3" /></button>
    </span>
  ) : null

  const bannerClass = 'flex items-center gap-2 rounded-xl border border-border bg-card px-3 py-1.5 text-xs text-foreground shadow-sm'
  let banner: React.ReactNode = null
  if (preparing) {
    banner = (
      <span className={bannerClass} role="status">
        <LoadingIndicator className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
        <span className="min-w-0 flex-1 truncate text-muted-foreground">Starting voice…</span>
      </span>
    )
  } else if (recording || micState === 'transcribing') {
    banner = touchDevice ? (
      <span
        className={`flex flex-col gap-2 rounded-2xl border bg-card px-3 py-2.5 text-xs text-foreground shadow-sm ${
          touchHolding && touchSlideCancel ? 'border-destructive/60' : 'border-border'
        }`}
        role="status"
      >
        <span className="flex items-start gap-2">
          <span className="mt-1.5 h-2 w-2 shrink-0 animate-pulse rounded-full bg-red-500" aria-hidden="true" />
          <span className="sr-only">{recording ? 'Listening' : 'Finishing'}</span>
          <span
            className={`min-w-0 flex-1 whitespace-pre-wrap break-words text-[13px] leading-5 ${transcriptPreview ? '' : 'italic text-muted-foreground'}`}
            title={transcript || undefined}
          >
            {transcriptPreview ? <MarkedTranscript transcript={transcript} preview={transcriptPreview} marks={marks} onPick={setPickedMark} /> : 'Listening…'}
          </span>
        </span>
        {markActions}
        {touchHolding ? (
          <span className="flex items-center justify-between gap-2 border-t border-border pt-2">
            <span className={`text-[11px] ${touchSlideCancel ? 'font-semibold text-destructive' : 'text-muted-foreground'}`}>
              {touchSlideCancel ? 'Release to cancel' : '← Slide left to cancel'}
            </span>
            <span className="inline-flex items-center gap-2">
              <span className="text-[11px] tabular-nums text-muted-foreground">{formatElapsed(elapsedSec)}</span>
              <button
                type="button"
                data-testid="voice-lock-button"
                onClick={lockHandsFree}
                className="inline-flex h-7 items-center gap-1 rounded-full border border-border bg-muted px-2.5 text-[11px] font-medium text-foreground hover:bg-accent"
              >
                <Lock className="h-3 w-3" aria-hidden="true" />
                Lock
              </button>
            </span>
          </span>
        ) : (
          <span className="flex items-center justify-between gap-2 border-t border-border pt-2">
            <span className="inline-flex items-center gap-2">
              <span className="h-1.5 w-10 overflow-hidden rounded-full bg-muted" aria-hidden="true">
                <span
                  ref={levelBarRef}
                  className="block h-full rounded-full bg-red-500 transition-[width] duration-75"
                  style={{ width: '12%' }}
                />
              </span>
              <span className="text-[11px] tabular-nums text-muted-foreground">
                {micState === 'transcribing' ? 'Finishing…' : formatElapsed(elapsedSec)}
              </span>
            </span>
            <span className="inline-flex items-center gap-1.5">
              <button
                type="button"
                data-testid="voice-cancel-button"
                aria-label="Cancel recording"
                onClick={cancelDictation}
                className="inline-flex h-8 items-center gap-1 rounded-full border border-destructive/30 bg-destructive/10 px-3 text-xs font-semibold text-destructive hover:bg-destructive/15"
              >
                <X className="h-3.5 w-3.5" aria-hidden="true" />
                Cancel
              </button>
              {chatBusy && willAutoSendTouch && (
                <button
                  type="button"
                  data-testid="voice-queue-button"
                  aria-label="Queue voice message"
                  disabled={micState === 'transcribing'}
                  onClick={() => { void finish('queue') }}
                  className="inline-flex h-8 items-center gap-1 rounded-full border border-border bg-muted px-3 text-xs font-semibold text-foreground hover:bg-accent disabled:opacity-50"
                >
                  <Clock className="h-3.5 w-3.5" aria-hidden="true" />
                  Queue
                </button>
              )}
              <button
                type="button"
                data-testid="voice-finish-button"
                aria-label={willAutoSendTouch ? (chatBusy ? 'Steer voice message' : 'Send voice message') : 'Finish dictation'}
                disabled={micState === 'transcribing'}
                onClick={() => { void finish(chatBusy && willAutoSendTouch ? 'steer' : undefined) }}
                className="inline-flex h-8 items-center gap-1 rounded-full bg-primary px-3 text-xs font-semibold text-primary-foreground hover:opacity-90 disabled:opacity-50"
              >
                {willAutoSendTouch
                  ? <ArrowUp className="h-3.5 w-3.5" aria-hidden="true" />
                  : <Check className="h-3.5 w-3.5" aria-hidden="true" />}
                {willAutoSendTouch ? (chatBusy ? 'Steer' : 'Send') : 'Done'}
              </button>
            </span>
          </span>
        )}
      </span>
    ) : (
      <span
        className={`flex flex-col gap-1.5 rounded-xl border px-3 py-2 text-xs text-foreground shadow-sm transition-colors ${
          queueAccent ? 'border-primary/60 bg-primary/5' : 'border-border bg-card'
        }`}
        role="status"
      >
        <span className="flex items-start gap-2">
          <span className="mt-1.5 h-2 w-2 shrink-0 animate-pulse rounded-full bg-red-500" aria-hidden="true" />
          <span className="sr-only">{recording ? 'Listening' : 'Finishing'}</span>
          <span
            className={`min-w-0 flex-1 whitespace-pre-wrap break-words leading-5 ${transcriptPreview ? '' : 'italic text-muted-foreground'}`}
            title={transcript || undefined}
          >
            {transcriptPreview ? <MarkedTranscript transcript={transcript} preview={transcriptPreview} marks={marks} onPick={setPickedMark} /> : (recording ? 'Listening…' : 'Finishing…')}
          </span>
          {!transcriptPreview && recording && liveModeHint && (
            <span className="hidden shrink-0 pt-0.5 text-[11px] text-muted-foreground sm:inline">
              {renderDesktopHintContent()}
            </span>
          )}
        </span>
        {markActions}
        {transcriptPreview && liveModeHint && (
          <span
            data-testid="voice-live-hint-row"
            className="hidden pl-4 text-[11px] text-muted-foreground sm:block"
          >
            {renderDesktopHintContent()}
          </span>
        )}
        {showFirstClickTip && (
          <span className="flex items-center justify-between gap-2 border-t border-border pt-1.5 text-[11px] text-muted-foreground">
            <span className="flex min-w-0 flex-wrap items-center gap-1">
              <span>Tip: Next time,</span>
              <kbd className="rounded border border-border bg-muted px-1 py-0.5 font-sans text-[10px] font-medium text-foreground">Hold ⌥</kbd>
              <span>to talk ·</span>
              <kbd className="rounded border border-border bg-muted px-1 py-0.5 font-sans text-[10px] font-medium text-foreground">Tap ⌥</kbd>
              <span>for hands-free ·</span>
              <kbd className="rounded border border-border bg-muted px-1 py-0.5 font-sans text-[10px] font-medium text-foreground">Esc</kbd>
              <span>cancels</span>
            </span>
            <button
              type="button"
              onClick={dismissShortcutTip}
              className="shrink-0 rounded border border-border bg-muted px-2 py-0.5 text-[11px] font-medium text-foreground hover:bg-accent"
            >
              Got it
            </button>
          </span>
        )}
      </span>
    )
  } else if (setup === 'downloading') {
    const gotMB = Math.round((engine?.got_bytes ?? 0) / (1024 * 1024))
    const totalMB = Math.round((engine?.total_bytes ?? 0) / (1024 * 1024)) || (engine?.size_mb ?? 505)
    banner = (
      <span className={bannerClass} role="status">
        <LoadingIndicator className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
        <span className="min-w-0 flex-1 truncate tabular-nums">
          {engine?.downloading
            ? `Downloading voice model · ${gotMB} / ${totalMB} MB (${pct}%)`
            : 'Loading voice model…'}
        </span>
        <span className="relative h-1.5 w-28 shrink-0 overflow-hidden rounded-full bg-muted" aria-hidden="true">
          <span className="absolute inset-y-0 left-0 rounded-full bg-primary transition-[width] duration-300" style={{ width: `${engine?.downloading ? pct : 100}%` }} />
        </span>
      </span>
    )
  } else if (setup === 'offer') {
    banner = (
      <span className={bannerClass} role="status">
        <Download className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
        <span className="min-w-0 flex-1">Download voice model (~{sizeLabel}, one-time)</span>
        <button type="button" className="shrink-0 rounded-full bg-primary px-2.5 py-0.5 text-xs font-medium text-primary-foreground hover:opacity-90" onClick={() => { void beginSetup() }}>
          Download
        </button>
        <button type="button" className="shrink-0 text-muted-foreground hover:text-foreground" onClick={() => setSetup('needed')} aria-label="Not now">✕</button>
      </span>
    )
  }

  const bannerNode = banner && (
    bannerHost
      ? createPortal(<div className="mb-2">{banner}</div>, bannerHost)
      : <span className="absolute left-full top-1/2 z-10 ml-2 w-max max-w-[420px] -translate-y-1/2">{banner}</span>
  )

  if (hideButton) {
    return <>{bannerHost ? bannerNode : null}</>
  }

  return (
    <span className="relative inline-flex items-center">
      <button
        type="button"
        onClick={stopOrStart}
        onPointerDown={handleTouchPointerDown}
        onPointerMove={handleTouchPointerMove}
        onPointerUp={e => handleTouchPointerEnd(e, false)}
        onPointerCancel={e => handleTouchPointerEnd(e, true)}
        onContextMenu={e => { if (touchDevice) e.preventDefault() }}
        disabled={disabled || (busy && triggerMode !== 'hold-touch')}
        title={label}
        aria-label={label}
        data-testid="chat-input-mic-button"
        data-theme-action="microphone"
        data-theme-control="button"
        data-voice-state={micState}
        data-voice-setup={setup}
        className={`relative inline-flex items-center justify-center transition-colors ${
          touchDevice
            ? 'h-10 w-10 touch-none select-none rounded-full'
            : 'h-7 w-7 rounded-md max-md:h-10 max-md:w-10 max-md:touch-none max-md:select-none max-md:rounded-full'
        } ${
          recording
            ? 'bg-red-100 text-red-700 ring-1 ring-red-300 dark:bg-red-500/15 dark:text-red-400 dark:ring-red-500/40'
            : 'border border-input bg-background text-muted-foreground shadow-sm hover:bg-accent hover:text-accent-foreground focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring max-md:border-0 max-md:bg-transparent max-md:shadow-none'
        } ${disabled ? 'opacity-50 cursor-not-allowed' : ''}`}
      >
        {busy
          ? <LoadingIndicator className="h-4 w-4" />
          : recording
            ? <Square className="h-3.5 w-3.5" />
            : setup === 'offer'
              ? <Download className="h-4 w-4" />
              : <Mic className="h-4 w-4" />}
        {recording && (
          // Scales with LIVE input level, not a fixed pulse — a silent or
          // wrong input device shows a dead ring instead of silently
          // recording nothing.
          <span
            ref={levelRingRef}
            aria-hidden="true"
            className="pointer-events-none absolute -inset-[3px] rounded-full border-2 border-red-400/40 transition-transform duration-75"
            style={{ transform: 'scale(1)' }}
          />
        )}
      </button>
      {setup === 'downloading' && engine?.downloading && (
        <span className="ml-1 text-[11px] tabular-nums text-slate-500 dark:text-slate-400" aria-hidden="true">{pct}%</span>
      )}
      {bannerNode}
      {shownError && !busy && !recording && (
        <span
          role="status"
          className="absolute bottom-[calc(100%+8px)] left-0 z-20 w-max max-w-[260px] cursor-pointer rounded-xl bg-slate-900 px-2.5 py-1.5 text-xs leading-snug text-white shadow-lg dark:bg-slate-950 dark:ring-1 dark:ring-slate-700"
          onClick={() => { setSetupError(null); clearError() }}
          title="Dismiss"
        >
          {friendlyError(shownError)}
        </span>
      )}
    </span>
  )
})

function friendlyError(message: string): string {
  if (/not reachable|failed to connect/i.test(message)) return 'Voice isn’t available right now — the server didn’t answer.'
  if (/Permission|NotAllowed|denied/i.test(message)) return 'Could not use the microphone. Check permission for this app.'
  return message
}

// Live dictation can grow for several minutes. Keep the newest wording—the
// part the speaker is actively refining—rather than clipping the newest text
// at the bottom of the banner. The full transcript still lands in the composer
// when dictation stops.
function latestTranscriptPreview(transcript: string, maxChars = 420): string {
  if (transcript.length <= maxChars) return transcript
  const tail = transcript.slice(-maxChars)
  const firstWordBoundary = tail.search(/\s/)
  return `…${(firstWordBoundary >= 0 ? tail.slice(firstWordBoundary) : tail).trimStart()}`
}

// Underlines the words Voice Vocabulary changed (#7978): solid when the heard
// spelling was on a list, dotted when it only sounded like a listed word.
// `preview` may be the tail of `transcript` (see latestTranscriptPreview).
function MarkedTranscript({ transcript, preview, marks, onPick }: { transcript: string; preview: string; marks?: VoiceMark[]; onPick?: (mark: VoiceMark) => void }) {
  if (!marks || marks.length === 0) return <>{preview}</>
  const ellipsis = preview.startsWith('…') && preview !== transcript
  const body = ellipsis ? preview.slice(1) : preview
  const base = transcript.length - body.length
  const parts: ReactNode[] = []
  let at = 0
  for (const m of [...marks].sort((a, b) => a.start - b.start)) {
    const start = m.start - base
    const end = m.end - base
    if (start < at || end > body.length || body.slice(start, end) !== m.to) continue
    if (start > at) parts.push(body.slice(at, start))
    const title = m.kind === 'sounds_like' ? `Heard "${m.from}" (sounded like ${m.to})` : `Heard "${m.from}"`
    const underline = `underline decoration-primary decoration-[1.5px] underline-offset-4 ${m.kind === 'sounds_like' ? 'decoration-dotted' : ''}`
    parts.push(onPick ? (
      <button
        key={`${start}-${end}`}
        type="button"
        data-testid="voice-vocab-mark"
        title={`${title}. Click to keep what you said.`}
        onMouseDown={event => event.preventDefault()}
        onClick={() => onPick(m)}
        className={`${underline} cursor-pointer rounded-sm hover:bg-primary/10`}
      >
        {body.slice(start, end)}
      </button>
    ) : (
      <span key={`${start}-${end}`} data-testid="voice-vocab-mark" className={underline} title={title}>
        {body.slice(start, end)}
      </span>
    ))
    at = end
  }
  parts.push(body.slice(at))
  return <>{ellipsis ? '…' : ''}{parts}</>
}

function phaseFor(status: VoiceEngineStatus | undefined): SetupPhase {
  if (!status) return 'unknown'
  if (status.ready) return 'ready'
  if (status.downloading || status.loading) return 'downloading'
  if (status.error) return 'failed'
  return 'needed'
}
