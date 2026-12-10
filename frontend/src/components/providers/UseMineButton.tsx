import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Loader2, X } from 'lucide-react'
import axios from 'axios'
import GuidedProviderTerminal from './GuidedProviderTerminal'
import ModalPortal from '../ui/ModalPortal'
import { getApiBaseUrl, getAuthToken } from '../../services/api'
import { providerApiErrorText, type ProviderSetupSession } from '../../services/llm-config-api'
import { serverAccounts } from '../../services/serverAccounts'

export type AiPlaceKind = 'mac' | 'online' | 'machine'
export type AiPlaceToolState = 'yours' | 'company' | 'missing' | 'expired' | 'not_installed' | 'not_allowed'
export type AiPlaceMethod = 'move' | 'copy' | 'sign_in'

export interface AiPlaceTool {
  provider: string
  label: string
  state: AiPlaceToolState
  reason?: string
  method?: AiPlaceMethod
  note?: string
  account_id?: string
  health?: string
  last_worked_at?: string
  expires_at?: string
  billing?: string
}

export interface AiPlace {
  id: string
  kind: AiPlaceKind
  name: string
  reachable: boolean
  tools: AiPlaceTool[]
}

export interface AiPlaceSignInSession {
  session: ProviderSetupSession
  place: string
  provider: string
  account_id: string
  stream_url: string
  cancel_url: string
}

export interface AiPlaceUseMineResult {
  done?: boolean
  account_id?: string
  sign_in?: AiPlaceSignInSession
}

function apiClient() {
  const token = getAuthToken()
  return axios.create({
    baseURL: getApiBaseUrl(),
    timeout: 30000,
    headers: {
      'Content-Type': 'application/json',
      ...(token ? { Authorization: `Bearer ${token}` } : {}),
    },
  })
}

export async function fetchAiPlaces(place?: string): Promise<AiPlace[]> {
  const params = place ? { place } : undefined
  const res = await apiClient().get<{ places: AiPlace[] }>('/api/ai-places', { params })
  return Array.isArray(res.data?.places) ? res.data.places : []
}

export async function postAiPlaceUseMine(place: string, provider: string): Promise<AiPlaceUseMineResult> {
  const res = await apiClient().post<AiPlaceUseMineResult>('/api/ai-places/use-mine', { place, provider })
  return res.data || {}
}

export function useAiPlace(place?: string) {
  const [places, setPlaces] = useState<AiPlace[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)

  const refresh = useCallback(async () => {
    try {
      setError(null)
      const list = await fetchAiPlaces(place)
      setPlaces(list)
    } catch (err) {
      setError(providerApiErrorText(err, 'Could not load AI accounts for this place.'))
    } finally {
      setLoading(false)
    }
  }, [place])

  useEffect(() => {
    let active = true
    setLoading(true)
    fetchAiPlaces(place)
      .then(list => {
        if (!active) return
        setPlaces(list)
        setError(null)
      })
      .catch(err => {
        if (!active) return
        setError(providerApiErrorText(err, 'Could not load AI accounts for this place.'))
      })
      .finally(() => {
        if (active) setLoading(false)
      })
    const onChanged = () => { void refresh() }
    window.addEventListener('provider-connections-changed', onChanged)
    return () => {
      active = false
      window.removeEventListener('provider-connections-changed', onChanged)
    }
  }, [place, refresh])

  const currentPlace = useMemo(() => {
    if (!place) return places[0] ?? null
    return places.find(p => p.id === place) ?? places[0] ?? null
  }, [place, places])

  const tools = useMemo(() => currentPlace?.tools ?? [], [currentPlace])

  return {
    places,
    place: currentPlace,
    tools,
    loading,
    error,
    refresh,
  }
}

export interface UseMineButtonProps {
  place: string
  provider: string
  label?: string
  variant?: 'primary' | 'outline' | 'link'
  disabled?: boolean
  className?: string
  /** Press it once on its own, right after an install the person asked for with the same button. */
  autoStart?: boolean
  onDone?: (accountId?: string) => void
}

export function UseMineButton({
  place,
  provider,
  label = 'Use mine here',
  variant = 'primary',
  disabled = false,
  className = '',
  autoStart = false,
  onDone,
}: UseMineButtonProps) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [signIn, setSignIn] = useState<AiPlaceSignInSession | null>(null)

  const handleClick = async () => {
    if (busy || disabled) return
    setBusy(true)
    setError(null)
    try {
      const result = await postAiPlaceUseMine(place, provider)
      if (result.done) {
        window.dispatchEvent(new Event('provider-connections-changed'))
        onDone?.(result.account_id)
      } else if (result.sign_in?.session) {
        setSignIn(result.sign_in)
      }
    } catch (err) {
      setError(providerApiErrorText(err, 'Could not set up this account here.'))
    } finally {
      setBusy(false)
    }
  }

  const started = useRef(false)
  useEffect(() => {
    if (!autoStart || started.current) return
    started.current = true
    void handleClick()
    // eslint-disable-next-line react-hooks/exhaustive-deps -- once, when it is first asked to start by itself
  }, [autoStart])

  const finishSignIn = () => {
    const accountId = signIn?.account_id
    setSignIn(null)
    window.dispatchEvent(new Event('provider-connections-changed'))
    onDone?.(accountId)
  }

  const remoteTarget = signIn && signIn.place !== 'mac' && signIn.place !== 'server'
    ? serverAccounts(signIn.place)
    : null

  const baseClass = variant === 'link'
    ? 'inline-flex items-center gap-1 whitespace-nowrap text-xs font-medium text-primary hover:underline disabled:opacity-50'
    : variant === 'outline'
      ? 'inline-flex items-center gap-1 whitespace-nowrap rounded-md border border-border bg-card px-2 py-1 text-[11px] font-medium text-foreground hover:bg-muted disabled:opacity-50'
      : 'inline-flex items-center gap-1.5 whitespace-nowrap rounded-lg bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50'

  return (
    <>
      <span className="inline-flex flex-col items-start gap-1">
        <button
          type="button"
          onClick={() => void handleClick()}
          disabled={disabled || busy}
          className={`${baseClass} ${className}`.trim()}
        >
          {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />}
          <span>{label}</span>
        </button>
        {error && <span className="text-[11px] text-destructive" role="alert">{error}</span>}
      </span>

      {signIn && (
        <ModalPortal>
          {/* Above first-time setup and Add a machine, which are full-screen themselves; keys and clicks here must not close them. */}
          <div className="fixed inset-0 z-[110] flex items-center justify-center bg-background/80 p-4 backdrop-blur-sm" role="dialog" aria-modal="true" aria-label="Sign in" onKeyDown={event => event.stopPropagation()} onMouseDown={event => event.stopPropagation()}>
            <div className="w-full max-w-2xl overflow-hidden rounded-xl border border-border bg-card shadow-xl">
              <div className="flex items-center justify-between border-b border-border px-4 py-2.5">
                <span className="text-sm font-medium">Sign in</span>
                <button
                  type="button"
                  onClick={finishSignIn}
                  className="rounded p-1 text-muted-foreground hover:bg-muted hover:text-foreground"
                  aria-label="Close"
                >
                  <X className="h-4 w-4" />
                </button>
              </div>
              <div className="p-3">
                <GuidedProviderTerminal
                  session={signIn.session}
                  remote={remoteTarget ? { streamUrl: remoteTarget.signInStreamUrl, cancel: remoteTarget.cancelSignIn } : undefined}
                  onFinished={finishSignIn}
                  onClose={finishSignIn}
                />
              </div>
            </div>
          </div>
        </ModalPortal>
      )}
    </>
  )
}

/** What a person can do about one tool at one place, as the server decided; nothing when it already works or can't be set up. */
export function AiPlaceToolAction({ place, tool, autoStart, onDone }: { place: string; tool?: AiPlaceTool; autoStart?: boolean; onDone?: (accountId?: string) => void }) {
  if (!tool?.method) return null
  if (tool.state === 'company') return <UseMineButton place={place} provider={tool.provider} variant="link" label="Use mine instead" onDone={onDone} />
  if (tool.state !== 'missing' && tool.state !== 'expired') return null
  return <UseMineButton place={place} provider={tool.provider} autoStart={autoStart} label={tool.state === 'expired' ? 'Sign in again' : `Use my ${tool.label} here`} onDone={onDone} />
}

export default UseMineButton
