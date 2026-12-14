import { useCallback, useEffect, useMemo, useState } from 'react'
import { ArrowUp, Download, Mic, Square } from 'lucide-react'
import { useVoiceDictation } from '../../../shared/voice/useVoiceDictation'
import { isLocalDeployment } from '../../products/productSurfaceConfig'
import { getApiBaseUrl, getAuthToken } from '../../services/api'
import type { VoiceEngineStatus } from '../../services/api-types'
import { useCapabilitiesStore } from '../../stores/useCapabilitiesStore'
import { useChatDisplayStore, type VoiceTranscriptMode } from '../../stores/useChatDisplayStore'
import { buildVoiceStreamUrl } from '../../voice/voiceStreamUrl'
import { Button } from '../ui/Button'
import { VoiceVocabularySettings } from './VoiceVocabularySettings'

const LANGUAGE_LABELS: Record<string, string> = {
  en: 'English',
  fr: 'French',
  de: 'German',
  es: 'Spanish',
  it: 'Italian',
  pt: 'Portuguese',
  nl: 'Dutch',
  pl: 'Polish',
  el: 'Greek',
  zh: 'Chinese',
  ja: 'Japanese',
  ko: 'Korean',
  vi: 'Vietnamese',
  ar: 'Arabic',
}

function authHeaders(): HeadersInit | undefined {
  const token = getAuthToken()
  return token ? { Authorization: `Bearer ${token}` } : undefined
}

function syncCapabilitiesVoice(status: VoiceEngineStatus) {
  useCapabilitiesStore.setState(state =>
    state.capabilities ? { capabilities: { ...state.capabilities, voice: status } } : {},
  )
}

function modelSubtitle(status: VoiceEngineStatus | undefined): string {
  const sizeMB = status?.size_mb || 505
  if (status?.engine === 'cohere_v2_nano_coreml') {
    return `${status.model_name || 'Cohere Transcribe 2 Nano'} · ~${sizeMB} MB on disk · runs on Apple Neural Engine.`
  }
  if (status?.engine === 'nemotron_sherpa') {
    return `${status.model_name || 'Nemotron Streaming EN'} · ~${sizeMB} MB on disk · English.`
  }
  if (status?.model_name) {
    return `${status.model_name} · ~${sizeMB} MB on disk.`
  }
  return `Local on-device speech model · ~${sizeMB} MB on disk.`
}

function statusBadgeMeta(status: VoiceEngineStatus | undefined): {
  label: string
  tone: 'ready' | 'amber' | 'danger' | 'neutral'
} {
  if (!status) return { label: 'Checking…', tone: 'neutral' }
  if (!status.available) return { label: 'Unavailable', tone: 'amber' }
  if (status.error) return { label: 'Download failed', tone: 'danger' }
  if (status.downloading) return { label: 'Downloading', tone: 'neutral' }
  if (status.loading) return { label: 'Loading', tone: 'neutral' }
  if (!status.installed) return { label: 'Not downloaded', tone: 'neutral' }
  if (!status.ready) return { label: 'Installed (asleep)', tone: 'neutral' }
  return { label: 'Ready', tone: 'ready' }
}

const BADGE_CLASSES: Record<'ready' | 'amber' | 'danger' | 'neutral', { wrap: string; dot: string }> = {
  ready: {
    wrap: 'bg-emerald-500/15 text-emerald-700 dark:text-emerald-300',
    dot: 'bg-emerald-500',
  },
  amber: {
    wrap: 'bg-amber-500/15 text-amber-800 dark:text-amber-300',
    dot: 'bg-amber-500',
  },
  danger: {
    wrap: 'bg-destructive/15 text-destructive',
    dot: 'bg-destructive',
  },
  neutral: {
    wrap: 'bg-muted text-muted-foreground',
    dot: 'bg-muted-foreground',
  },
}

export default function VoiceSettings() {
  const initialVoice = useCapabilitiesStore(state => state.capabilities?.voice)
  const [status, setStatus] = useState<VoiceEngineStatus | undefined>(initialVoice)
  const [requestError, setRequestError] = useState<string | null>(null)
  const [busyAction, setBusyAction] = useState<'warm' | 'unload' | null>(null)
  const [lastTestText, setLastTestText] = useState('')
  const [lastTestMode, setLastTestMode] = useState<VoiceTranscriptMode | null>(null)

  const showMicrophone = useChatDisplayStore(state => state.showMicrophone)
  const setShowMicrophone = useChatDisplayStore(state => state.setShowMicrophone)
  const voiceLanguage = useChatDisplayStore(state => state.voiceLanguage)
  const setVoiceLanguage = useChatDisplayStore(state => state.setVoiceLanguage)
  const voiceTranscriptMode = useChatDisplayStore(state => state.voiceTranscriptMode)
  const setVoiceTranscriptMode = useChatDisplayStore(state => state.setVoiceTranscriptMode)
  const voiceHoldSpaceEmpty = useChatDisplayStore(state => state.voiceHoldSpaceEmpty)
  const setVoiceHoldSpaceEmpty = useChatDisplayStore(state => state.setVoiceHoldSpaceEmpty)
  const voiceAutoSendHold = useChatDisplayStore(state => state.voiceAutoSendHold)
  const setVoiceAutoSendHold = useChatDisplayStore(state => state.setVoiceAutoSendHold)
  const voiceAutoSendPhone = useChatDisplayStore(state => state.voiceAutoSendPhone)
  const setVoiceAutoSendPhone = useChatDisplayStore(state => state.setVoiceAutoSendPhone)
  const voiceBusyDelivery = useChatDisplayStore(state => state.voiceBusyDelivery)
  const setVoiceBusyDelivery = useChatDisplayStore(state => state.setVoiceBusyDelivery)

  const refreshStatus = useCallback(async (): Promise<VoiceEngineStatus | undefined> => {
    try {
      const res = await fetch(`${getApiBaseUrl()}/api/voice/status`, { headers: authHeaders() })
      if (!res.ok) return undefined
      const next = (await res.json()) as VoiceEngineStatus
      setStatus(next)
      syncCapabilitiesVoice(next)
      return next
    } catch {
      return undefined
    }
  }, [])

  useEffect(() => {
    void refreshStatus()
  }, [refreshStatus])

  const inFlight = Boolean(status?.downloading || status?.loading)
  useEffect(() => {
    if (!inFlight) return
    const id = window.setInterval(() => {
      void refreshStatus()
    }, 1000)
    return () => window.clearInterval(id)
  }, [inFlight, refreshStatus])

  const streamUrl = useCallback(() => buildVoiceStreamUrl(), [])
  const dictation = useVoiceDictation({ streamUrl })
  const testing = dictation.state === 'starting' || dictation.state === 'listening' || dictation.state === 'finishing'

  const handleWarm = useCallback(async () => {
    setRequestError(null)
    setBusyAction('warm')
    try {
      const res = await fetch(`${getApiBaseUrl()}/api/voice/warm`, {
        method: 'POST',
        headers: authHeaders(),
      })
      if (!res.ok) {
        setRequestError('Could not start the speech model setup.')
        return
      }
      const next = (await res.json()) as VoiceEngineStatus
      setStatus(next)
      syncCapabilitiesVoice(next)
    } catch {
      setRequestError('Could not reach the voice service.')
    } finally {
      setBusyAction(null)
    }
  }, [])

  const handleUnload = useCallback(async () => {
    setRequestError(null)
    setBusyAction('unload')
    try {
      const res = await fetch(`${getApiBaseUrl()}/api/voice/unload`, {
        method: 'POST',
        headers: authHeaders(),
      })
      if (!res.ok) {
        setRequestError('Could not unload the speech model right now.')
        return
      }
      const next = (await res.json()) as VoiceEngineStatus
      setStatus(next)
      syncCapabilitiesVoice(next)
    } catch {
      setRequestError('Could not reach the voice service.')
    } finally {
      setBusyAction(null)
    }
  }, [])

  const handleToggleTest = useCallback(async () => {
    setRequestError(null)
    dictation.clearError()
    if (testing) {
      const finalText = (await dictation.stop()).trim()
      setLastTestText(finalText)
      setLastTestMode(voiceTranscriptMode)
      void refreshStatus()
      return
    }
    setLastTestText('')
    setLastTestMode(null)
    if (status?.installed && !status.ready) {
      void fetch(`${getApiBaseUrl()}/api/voice/warm`, { method: 'POST', headers: authHeaders() }).catch(() => {})
    }
    await dictation.start()
  }, [dictation, testing, voiceTranscriptMode, status, refreshStatus])

  const available = status ? status.available : true
  const unavailableReason = status && !status.available
    ? (status.error || 'Voice dictation is unavailable on this runtime.')
    : ''
  const micVisibleInBox = available && showMicrophone
  const badge = statusBadgeMeta(status)
  const badgeStyle = BADGE_CLASSES[badge.tone]

  const supportedLanguages = useMemo(() => {
    const raw = status?.languages
    if (raw && raw.length > 0) return raw
    return ['en']
  }, [status?.languages])
  const multiLanguage = supportedLanguages.length > 1
  const effectiveLanguage = multiLanguage
    ? (voiceLanguage === 'auto' || supportedLanguages.includes(voiceLanguage) ? voiceLanguage : 'auto')
    : supportedLanguages[0]
  const supportsTranscriptMode = Boolean(status?.supports_transcript_mode)

  const pct = status && status.total_bytes > 0
    ? Math.min(100, Math.round((status.got_bytes / status.total_bytes) * 100))
    : 0
  const sizeMB = status?.size_mb || 505
  const gotMB = Math.round((status?.got_bytes ?? 0) / (1024 * 1024))
  const totalMB = Math.round((status?.total_bytes ?? 0) / (1024 * 1024)) || sizeMB

  const modelError = available ? (requestError || status?.error || '') : ''
  const local = isLocalDeployment()

  return (
    <div className="max-w-2xl space-y-5">
      <p className="text-sm text-muted-foreground">
        {local
          ? 'Speak into the message box instead of typing. Speech is turned into text on this device—no audio leaves your computer.'
          : 'Speak into the message box instead of typing. Speech runs on your AgentWorks server—no audio is sent to a third-party cloud.'}
      </p>

      {unavailableReason && (
        <div
          role="alert"
          className="rounded-lg border border-amber-500/30 bg-amber-500/10 px-3.5 py-3 text-sm text-amber-800 dark:text-amber-300"
        >
          <p className="font-medium">{unavailableReason}</p>
          <p className="mt-1 text-xs opacity-90">
            Continue typing in the message box as usual, or update your system to enable on-device voice input.
          </p>
        </div>
      )}

      {/* Card 1: Message box microphone visibility */}
      <section aria-label="Message box microphone" className="space-y-4 rounded-xl border border-border bg-card p-4">
        <div className="flex items-start justify-between gap-4">
          <div className="min-w-0">
            <h3 className="text-sm font-semibold text-foreground">Show microphone in message box</h3>
            <p className="mt-1 text-xs text-muted-foreground">
              Adds the mic button to chat and enables{' '}
              <kbd className="rounded border border-border bg-muted px-1 py-0.5 font-sans text-[11px] text-foreground">Hold ⌥</kbd>,{' '}
              <kbd className="rounded border border-border bg-muted px-1 py-0.5 font-sans text-[11px] text-foreground">Tap ⌥</kbd>, and{' '}
              <kbd className="rounded border border-border bg-muted px-1 py-0.5 font-sans text-[11px] text-foreground">⌘⇧M</kbd> dictation shortcuts.
              Stays synced with <em>Display &amp; shortcuts</em>.
            </p>
          </div>
          <button
            type="button"
            role="switch"
            aria-checked={micVisibleInBox}
            aria-label="Show microphone in message box"
            disabled={!available}
            onClick={() => setShowMicrophone(!showMicrophone)}
            className={`relative inline-flex h-5 w-9 shrink-0 items-center rounded-full border border-transparent transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-45 ${
              micVisibleInBox ? 'bg-primary' : 'bg-muted'
            }`}
          >
            <span
              aria-hidden="true"
              className={`pointer-events-none block h-4 w-4 rounded-full bg-background shadow-sm transition-transform ${
                micVisibleInBox ? 'translate-x-4' : 'translate-x-0.5'
              }`}
            />
          </button>
        </div>

        {available && !showMicrophone && (
          <div className="rounded-lg border border-border bg-muted/50 px-3 py-2 text-xs text-muted-foreground">
            <strong className="font-medium text-foreground">Microphone is hidden.</strong> Turn the switch above back on whenever you want voice dictation in chat.
          </div>
        )}

        <div aria-label="Message box preview" className="space-y-2 rounded-lg border border-border bg-muted/25 px-3 py-2.5">
          <div className="text-xs text-muted-foreground">Message your agent…</div>
          <div className="flex items-center justify-between gap-2">
            <div className="flex items-center gap-1.5 text-[11px] text-muted-foreground">
              <span className="rounded border border-border bg-card px-2 py-0.5">Model ⌄</span>
              <span className="rounded border border-border bg-card px-2 py-0.5">Auto ⌄</span>
            </div>
            <div className="flex items-center gap-1.5">
              {micVisibleInBox ? (
                <span
                  title="Microphone visible"
                  className="inline-flex h-7 w-7 items-center justify-center rounded-full border border-border bg-card text-foreground"
                >
                  <Mic className="h-3.5 w-3.5" aria-hidden="true" />
                </span>
              ) : (
                <span
                  title="Send arrow"
                  className="inline-flex h-7 w-7 items-center justify-center rounded-full border border-border bg-muted text-muted-foreground"
                >
                  <ArrowUp className="h-3.5 w-3.5" aria-hidden="true" />
                </span>
              )}
            </div>
          </div>
        </div>
      </section>

      {/* Card 2: On-device speech model */}
      <section aria-label="Speech model" className="space-y-4 rounded-xl border border-border bg-card p-4">
        <div className="flex flex-col items-start justify-between gap-2 sm:flex-row sm:items-center">
          <div className="min-w-0">
            <h3 className="text-sm font-semibold text-foreground">On-device speech model</h3>
            <p className="mt-1 text-xs text-muted-foreground">{modelSubtitle(status)}</p>
          </div>
          <span className={`inline-flex shrink-0 items-center gap-1.5 rounded-full px-2.5 py-0.5 text-xs font-medium ${badgeStyle.wrap}`}>
            <span className={`h-1.5 w-1.5 rounded-full ${badgeStyle.dot}`} aria-hidden="true" />
            {badge.label}
          </span>
        </div>

        {status && (status.downloading || status.loading) && (
          <div className="space-y-1.5" role="status">
            <div className="h-2 w-full overflow-hidden rounded-full bg-muted">
              <div
                className="h-full rounded-full bg-primary transition-[width] duration-300"
                style={{ width: `${status.downloading ? pct : 100}%` }}
              />
            </div>
            <div className="flex items-center justify-between text-xs text-muted-foreground">
              <span>{status.downloading ? `${gotMB} MB of ${totalMB} MB` : 'Loading speech model into memory…'}</span>
              {status.downloading && <span className="tabular-nums">{pct}%</span>}
            </div>
          </div>
        )}

        {modelError && (
          <div role="alert" className="rounded-lg border border-destructive/30 bg-destructive/10 px-3 py-2 text-xs text-destructive">
            <p className="font-medium">{modelError}</p>
            <p className="mt-0.5 opacity-90">Check your internet connection and try again.</p>
          </div>
        )}

        {available && status && !status.downloading && !status.loading && (
          <div className="flex flex-wrap items-center gap-2">
            {!status.installed ? (
              <Button
                type="button"
                size="sm"
                disabled={busyAction !== null}
                onClick={() => void handleWarm()}
              >
                <Download className="h-3.5 w-3.5" aria-hidden="true" />
                {status.error ? 'Try again' : `Download speech model (~${sizeMB} MB)`}
              </Button>
            ) : (
              <>
                <Button
                  type="button"
                  size="sm"
                  variant={testing ? 'destructive' : 'default'}
                  disabled={busyAction !== null || dictation.state === 'finishing'}
                  onClick={() => void handleToggleTest()}
                >
                  {testing ? <Square className="h-3 w-3" aria-hidden="true" /> : <Mic className="h-3.5 w-3.5" aria-hidden="true" />}
                  {dictation.state === 'starting'
                    ? 'Starting mic…'
                    : dictation.state === 'finishing'
                      ? 'Finishing…'
                      : testing
                        ? 'Stop test'
                        : 'Test microphone'}
                </Button>
                {status.ready ? (
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    disabled={busyAction !== null || testing || status.active_streams > 0}
                    onClick={() => void handleUnload()}
                  >
                    Unload from memory
                  </Button>
                ) : (
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    disabled={busyAction !== null || testing}
                    onClick={() => void handleWarm()}
                  >
                    Load model
                  </Button>
                )}
              </>
            )}
          </div>
        )}

        {dictation.error && (
          <div role="alert" className="rounded-lg border border-destructive/30 bg-destructive/10 px-3 py-2 text-xs text-destructive">
            {dictation.error}
          </div>
        )}

        {(testing || lastTestText) && (
          <div role="status" className="space-y-1.5 rounded-lg border border-dashed border-border bg-muted/25 px-3 py-2.5 text-xs">
            <div className="flex items-center justify-between gap-2 text-[11px] font-medium text-muted-foreground">
              <span>
                {testing
                  ? 'Live preview'
                  : lastTestMode && supportsTranscriptMode
                    ? `Test result (${lastTestMode} mode)`
                    : 'Test result'}
              </span>
              {testing && (
                <span className="inline-flex items-center gap-1.5">
                  <span className="h-1.5 w-12 overflow-hidden rounded-full bg-muted" aria-hidden="true">
                    <span
                      className="block h-full rounded-full bg-emerald-500 transition-[width] duration-75"
                      style={{ width: `${Math.min(100, Math.round(dictation.level * 140))}%` }}
                    />
                  </span>
                  <span>Listening</span>
                </span>
              )}
            </div>
            <p className="text-foreground">
              {testing ? (dictation.transcript || 'Go ahead — say a short sentence…') : lastTestText}
            </p>
          </div>
        )}
      </section>

      {/* Card 3: Dictation preferences */}
      <section aria-label="Dictation preferences" className="space-y-4 rounded-xl border border-border bg-card p-4">
        <div className="flex flex-col items-start justify-between gap-3 sm:flex-row sm:items-center">
          <div className="min-w-0">
            <h3 className="text-sm font-semibold text-foreground">Spoken language</h3>
            <p className="mt-1 text-xs text-muted-foreground">
              {multiLanguage
                ? `Auto-detect works across ${supportedLanguages.length} languages. Pick English if you speak short commands in English.`
                : 'This speech model supports English only.'}
            </p>
          </div>
          <select
            aria-label="Spoken language"
            value={effectiveLanguage}
            disabled={!available || !multiLanguage}
            onChange={event => setVoiceLanguage(event.target.value)}
            className="h-8 rounded-md border border-input bg-background px-2.5 text-xs font-medium text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-50"
          >
            {multiLanguage && (
              <option value="auto">Auto-detect ({supportedLanguages.length} languages)</option>
            )}
            {supportedLanguages.map(code => (
              <option key={code} value={code}>
                {LANGUAGE_LABELS[code] || code.toUpperCase()}
              </option>
            ))}
          </select>
        </div>

        <div className="border-t border-border" />

        <div className="flex flex-col items-start justify-between gap-3 sm:flex-row sm:items-center">
          <div className="min-w-0">
            <h3 className="text-sm font-semibold text-foreground">Transcript cleanup</h3>
            <p className="mt-1 text-xs text-muted-foreground">
              {!supportsTranscriptMode
                ? 'Clean/Verbatim cleanup is available with the Cohere model on Apple Silicon.'
                : voiceTranscriptMode === 'clean'
                  ? 'Removes filler words ("um", "uh") and stutters automatically.'
                  : 'Keeps every spoken word, including fillers and pauses.'}
            </p>
          </div>
          <div
            role="group"
            aria-label="Transcript cleanup"
            className="inline-flex shrink-0 gap-0.5 rounded-lg border border-border bg-background p-0.5"
          >
            {(['clean', 'verbatim'] as const).map(mode => {
              const active = voiceTranscriptMode === mode
              return (
                <button
                  key={mode}
                  type="button"
                  disabled={!available || !supportsTranscriptMode}
                  aria-pressed={active}
                  onClick={() => setVoiceTranscriptMode(mode)}
                  className={`rounded-md px-2.5 py-1 text-xs font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-45 ${
                    active ? 'bg-muted text-foreground' : 'text-muted-foreground hover:text-foreground'
                  }`}
                >
                  {mode === 'clean' ? 'Clean' : 'Verbatim'}
                </button>
              )
            })}
          </div>
        </div>
      </section>

      {/* Names and terms (#7978): behind the voice_vocabulary feature flag, shown only when the backend enables it. */}
      {/* Shows only when the server has the Voice Vocabulary alpha on (#7978). */}
      <VoiceVocabularySettings />

      {/* Card 4: Keyboard dictation shortcuts */}
      <section aria-label="Keyboard dictation" className="space-y-4 rounded-xl border border-border bg-card p-4">
        <div>
          <h3 className="text-sm font-semibold text-foreground">Keyboard dictation</h3>
          <p className="mt-1 text-xs text-muted-foreground">Start speaking without clicking the microphone icon. Works in regular chats and Paired chats.</p>
        </div>

        <dl className="space-y-2 text-xs">
          <div className="flex items-center justify-between gap-3">
            <dt className="text-muted-foreground">
              Push-to-talk (hold to speak, release to {voiceAutoSendHold ? 'send' : 'insert'})
            </dt>
            <dd><kbd className="rounded border border-border bg-muted px-1.5 py-0.5 font-sans text-[11px] font-medium text-foreground">Hold ⌥</kbd></dd>
          </div>
          <div className="flex items-center justify-between gap-3">
            <dt className="text-muted-foreground">
              Flip to {voiceBusyDelivery === 'steer' ? 'queue' : 'steer'} while agent is busy
            </dt>
            <dd className="flex items-center gap-1 text-muted-foreground">
              <kbd className="rounded border border-border bg-muted px-1.5 py-0.5 font-sans text-[11px] font-medium text-foreground">Hold ⌥</kbd>
              <span>+</span>
              <kbd className="rounded border border-border bg-muted px-1.5 py-0.5 font-sans text-[11px] font-medium text-foreground">⌘</kbd>
            </dd>
          </div>
          <div className="flex items-center justify-between gap-3">
            <dt className="text-muted-foreground">Hands-free toggle (tap to start / stop)</dt>
            <dd className="flex items-center gap-1 text-muted-foreground">
              <kbd className="rounded border border-border bg-muted px-1.5 py-0.5 font-sans text-[11px] font-medium text-foreground">Tap ⌥</kbd>
              <span>or</span>
              <kbd className="rounded border border-border bg-muted px-1.5 py-0.5 font-sans text-[11px] font-medium text-foreground">⌘⇧M</kbd>
            </dd>
          </div>
          <div className="flex items-center justify-between gap-3">
            <dt className="text-muted-foreground">Finish hands-free &amp; queue (while busy)</dt>
            <dd><kbd className="rounded border border-border bg-muted px-1.5 py-0.5 font-sans text-[11px] font-medium text-foreground">⌘↵</kbd></dd>
          </div>
          <div className="flex items-center justify-between gap-3">
            <dt className="text-muted-foreground">Finish and insert text</dt>
            <dd><kbd className="rounded border border-border bg-muted px-1.5 py-0.5 font-sans text-[11px] font-medium text-foreground">Enter</kbd></dd>
          </div>
          <div className="flex items-center justify-between gap-3">
            <dt className="text-muted-foreground">Cancel and discard recording</dt>
            <dd><kbd className="rounded border border-border bg-muted px-1.5 py-0.5 font-sans text-[11px] font-medium text-foreground">Esc</kbd></dd>
          </div>
        </dl>

        <div className="border-t border-border" />

        <div className="flex items-start justify-between gap-4">
          <div className="min-w-0">
            <h4 className="text-xs font-semibold text-foreground">Send automatically on hold release</h4>
            <p className="mt-1 text-xs text-muted-foreground">
              When on, releasing Hold ⌥ or Hold Space submits immediately. Tap ⌥ and clicking the mic still let you edit first.
            </p>
          </div>
          <button
            type="button"
            role="switch"
            aria-checked={available && voiceAutoSendHold}
            aria-label="Send automatically on hold release"
            disabled={!available}
            onClick={() => setVoiceAutoSendHold(!voiceAutoSendHold)}
            className={`relative inline-flex h-5 w-9 shrink-0 items-center rounded-full border border-transparent transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-45 ${
              available && voiceAutoSendHold ? 'bg-primary' : 'bg-muted'
            }`}
          >
            <span
              aria-hidden="true"
              className={`pointer-events-none block h-4 w-4 rounded-full bg-background shadow-sm transition-transform ${
                available && voiceAutoSendHold ? 'translate-x-4' : 'translate-x-0.5'
              }`}
            />
          </button>
        </div>

        <div className="border-t border-border" />

        <div className="flex flex-col items-start justify-between gap-3 sm:flex-row sm:items-center">
          <div className="min-w-0">
            <h4 className="text-xs font-semibold text-foreground">When agent is busy</h4>
            <p className="mt-1 text-xs text-muted-foreground">
              {voiceBusyDelivery === 'steer'
                ? 'Hold release steers the running turn right away. Hold ⌘ before releasing to queue instead.'
                : 'Hold release queues your message for the next turn. Hold ⌘ before releasing to steer right away.'}
            </p>
          </div>
          <div
            role="group"
            aria-label="When agent is busy"
            className="inline-flex shrink-0 gap-0.5 rounded-lg border border-border bg-background p-0.5"
          >
            {(['steer', 'queue'] as const).map(mode => {
              const active = voiceBusyDelivery === mode
              return (
                <button
                  key={mode}
                  type="button"
                  disabled={!available}
                  aria-pressed={active}
                  onClick={() => setVoiceBusyDelivery(mode)}
                  className={`rounded-md px-2.5 py-1 text-xs font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-45 ${
                    active ? 'bg-muted text-foreground' : 'text-muted-foreground hover:text-foreground'
                  }`}
                >
                  {mode === 'steer' ? 'Steer' : 'Queue'}
                </button>
              )
            })}
          </div>
        </div>

        <div className="border-t border-border" />

        <div className="flex items-start justify-between gap-4">
          <div className="min-w-0">
            <h4 className="text-xs font-semibold text-foreground">Hold Space to talk when box is empty</h4>
            <p className="mt-1 text-xs text-muted-foreground">
              Optional extra shortcut. Only triggers when the message box is empty and focused.
            </p>
          </div>
          <button
            type="button"
            role="switch"
            aria-checked={available && voiceHoldSpaceEmpty}
            aria-label="Hold Space to talk when box is empty"
            disabled={!available}
            onClick={() => setVoiceHoldSpaceEmpty(!voiceHoldSpaceEmpty)}
            className={`relative inline-flex h-5 w-9 shrink-0 items-center rounded-full border border-transparent transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-45 ${
              available && voiceHoldSpaceEmpty ? 'bg-primary' : 'bg-muted'
            }`}
          >
            <span
              aria-hidden="true"
              className={`pointer-events-none block h-4 w-4 rounded-full bg-background shadow-sm transition-transform ${
                available && voiceHoldSpaceEmpty ? 'translate-x-4' : 'translate-x-0.5'
              }`}
            />
          </button>
        </div>
      </section>

      {/* Card 5: Phone & touch dictation */}
      <section aria-label="Phone dictation" className="space-y-4 rounded-xl border border-border bg-card p-4">
        <div className="flex items-start justify-between gap-4">
          <div className="min-w-0">
            <h3 className="text-sm font-semibold text-foreground">Send automatically on phone</h3>
            <p className="mt-1 text-xs text-muted-foreground">
              When on, releasing the mic or tapping Send submits right away on phones. Turn off to review and edit in the message box first.
            </p>
          </div>
          <button
            type="button"
            role="switch"
            aria-checked={available && voiceAutoSendPhone}
            aria-label="Send automatically on phone"
            disabled={!available}
            onClick={() => setVoiceAutoSendPhone(!voiceAutoSendPhone)}
            className={`relative inline-flex h-5 w-9 shrink-0 items-center rounded-full border border-transparent transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-45 ${
              available && voiceAutoSendPhone ? 'bg-primary' : 'bg-muted'
            }`}
          >
            <span
              aria-hidden="true"
              className={`pointer-events-none block h-4 w-4 rounded-full bg-background shadow-sm transition-transform ${
                available && voiceAutoSendPhone ? 'translate-x-4' : 'translate-x-0.5'
              }`}
            />
          </button>
        </div>

        <div className="border-t border-border" />

        <dl className="space-y-2 text-xs">
          <div className="flex items-center justify-between gap-3">
            <dt className="text-muted-foreground">Hold mic (&gt;0.25 s)</dt>
            <dd className="text-right text-foreground">
              Push-to-talk · release to {voiceAutoSendPhone ? 'send' : 'insert'} · slide left to cancel
            </dd>
          </div>
          <div className="flex items-center justify-between gap-3">
            <dt className="text-muted-foreground">Tap mic</dt>
            <dd className="text-right text-foreground">
              Hands-free · Cancel &amp; {voiceAutoSendPhone ? 'Send' : 'Done'} buttons
            </dd>
          </div>
        </dl>
      </section>
    </div>
  )
}
