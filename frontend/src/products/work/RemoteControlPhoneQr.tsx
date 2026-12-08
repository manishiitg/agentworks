import { useCallback, useEffect, useRef, useState } from 'react'
import { Check, CheckCircle2, Copy, Link2, Loader2, RefreshCw, ShieldCheck, Smartphone, TriangleAlert } from 'lucide-react'
import { authApi, directRemoteApi, type PhoneLoginCodeResponse, type PhoneLoginStatusResponse } from '../../services/api'
import { desktopRequest } from '../../services/desktopConnections'
import { Button } from '../../components/ui/Button'

export type PhoneQrMode = 'signin' | 'link'

export function phoneReturnDestination(projectId: string): string {
  return `/projects/${encodeURIComponent(projectId)}?mobile_tab=needs`
}

export function formatPhoneQrCountdown(remainingMs: number): string {
  const totalSeconds = Math.max(0, Math.ceil(remainingMs / 1000))
  const minutes = Math.floor(totalSeconds / 60)
  const seconds = totalSeconds % 60
  return `${minutes}:${String(seconds).padStart(2, '0')}`
}

export function phoneQrHostLabel(urlValue: string): string {
  try {
    return new URL(urlValue).host
  } catch {
    return ''
  }
}

function phoneLoginErrorMessage(cause: unknown): string {
  const status = (cause as { response?: { status?: number }; status?: number } | null | undefined)?.response?.status
  const rawMsg = cause instanceof Error ? cause.message : ''
  if (status === 404 || /\(HTTP 404\)/.test(rawMsg)) {
    return 'Instant sign-in QR needs a server update. You can still use Link only.'
  }
  const data = (cause as { response?: { data?: { error?: string } | string } } | null | undefined)?.response?.data
  if (typeof data === 'object' && data && typeof data.error === 'string' && data.error.trim()) {
    return data.error.trim()
  }
  if (typeof data === 'string' && data.trim() && !data.trim().startsWith('<')) {
    return data.trim()
  }
  return rawMsg || 'Could not generate sign-in QR code.'
}

function QrImage({ value, alt }: { value: string; alt: string }) {
  const [image, setImage] = useState('')
  useEffect(() => {
    let active = true
    setImage('')
    void import('qrcode')
      .then(QRCode => QRCode.toDataURL(value, { margin: 2, width: 204, errorCorrectionLevel: 'M' }))
      .then(url => { if (active) setImage(url) })
      .catch(() => {})
    return () => { active = false }
  }, [value])

  if (!image) {
    return (
      <div className="grid h-44 w-44 place-items-center rounded-xl border border-border bg-muted/40 text-xs text-muted-foreground">
        <Loader2 aria-hidden="true" className="h-5 w-5 animate-spin" />
      </div>
    )
  }
  return <img src={image} alt={alt} className="h-44 w-44 rounded-xl border border-border" />
}

export interface RemoteControlPhoneQrProps {
  /** Plain project URL for Link-only mode (and host fallback). */
  reachLink: string
  /** Project ID on the target server (peer_project_id on Mac, projectId on web). */
  targetProjectId: string
  /** Set when running inside the Mac app for a local project bound to a paired server. */
  desktopConnectionId?: string
  /** Set when running inside the Mac app for Direct Remote Control (no server). */
  directRemote?: boolean
  /** When set, route Direct Remote Control QR APIs to this connected SSH machine. */
  directRemoteConnectionId?: string
  /** Optional callback fired when a phone redeems the one-time QR code. */
  onRedeemed?: () => void
}

export function RemoteControlPhoneQr({
  reachLink,
  targetProjectId,
  desktopConnectionId,
  directRemote = false,
  directRemoteConnectionId,
  onRedeemed,
}: RemoteControlPhoneQrProps) {
  const [mode, setMode] = useState<PhoneQrMode>('signin')
  const [loading, setLoading] = useState(false)
  const [issued, setIssued] = useState<PhoneLoginCodeResponse | null>(null)
  const [codeStatus, setCodeStatus] = useState<'pending' | 'redeemed' | 'expired'>('pending')
  const [remainingMs, setRemainingMs] = useState(0)
  const [error, setError] = useState('')
  const [copied, setCopied] = useState(false)
  const [shortCodeCopied, setShortCodeCopied] = useState(false)

  const activeCodeIdRef = useRef<string | null>(null)
  const requestSeqRef = useRef(0)

  const revokeCode = useCallback((codeId: string | null) => {
    if (!codeId) return
    if (directRemote) {
      void directRemoteApi.revokeQRCode(codeId, directRemoteConnectionId).catch(() => {})
    } else if (desktopConnectionId) {
      void desktopRequest<void>(`/${encodeURIComponent(desktopConnectionId)}/phone-login/${encodeURIComponent(codeId)}`, 'DELETE').catch(() => {})
    } else {
      void authApi.revokePhoneLoginCode(codeId).catch(() => {})
    }
  }, [desktopConnectionId, directRemote, directRemoteConnectionId])

  const issueCode = useCallback(async () => {
    const seq = ++requestSeqRef.current
    const previous = activeCodeIdRef.current
    activeCodeIdRef.current = null
    if (previous) revokeCode(previous)

    setLoading(true)
    setError('')
    setCodeStatus('pending')

    const returnTo = phoneReturnDestination(targetProjectId)
    try {
      const response = directRemote
        ? await directRemoteApi.createQRCode(returnTo, directRemoteConnectionId)
        : desktopConnectionId
          ? await desktopRequest<PhoneLoginCodeResponse>(
              `/${encodeURIComponent(desktopConnectionId)}/phone-login`,
              'POST',
              { return_to: returnTo },
            )
          : await authApi.createPhoneLoginCode(returnTo)

      if (seq !== requestSeqRef.current) {
        revokeCode(response.code_id)
        return
      }
      activeCodeIdRef.current = response.code_id
      const expiresAtMs = Date.parse(response.expires_at)
      const initialRemaining = Number.isFinite(expiresAtMs)
        ? Math.max(0, expiresAtMs - Date.now())
        : (response.ttl_seconds || 120) * 1000
      setIssued(response)
      setRemainingMs(initialRemaining)
      setCodeStatus(initialRemaining > 0 ? 'pending' : 'expired')
    } catch (cause) {
      if (seq !== requestSeqRef.current) return
      setIssued(null)
      setError(phoneLoginErrorMessage(cause))
    } finally {
      if (seq === requestSeqRef.current) setLoading(false)
    }
  }, [desktopConnectionId, directRemote, directRemoteConnectionId, revokeCode, targetProjectId])

  // Issue on mount / when switching back to Instant sign-in; revoke on unmount or switch to Link only.
  useEffect(() => {
    if (mode !== 'signin') {
      ++requestSeqRef.current
      const prev = activeCodeIdRef.current
      activeCodeIdRef.current = null
      if (prev) revokeCode(prev)
      setIssued(null)
      setError('')
      setLoading(false)
      return
    }
    void issueCode()
    return () => {
      ++requestSeqRef.current
      const prev = activeCodeIdRef.current
      activeCodeIdRef.current = null
      if (prev) revokeCode(prev)
    }
  }, [mode, issueCode, revokeCode])

  // Countdown tick while a sign-in QR is active and pending.
  useEffect(() => {
    if (mode !== 'signin' || !issued || codeStatus !== 'pending') return
    const expiresAtMs = Date.parse(issued.expires_at)
    const fallbackDeadline = Date.now() + (issued.ttl_seconds || 120) * 1000
    const deadline = Number.isFinite(expiresAtMs) ? expiresAtMs : fallbackDeadline

    const update = () => {
      const next = Math.max(0, deadline - Date.now())
      setRemainingMs(next)
      if (next <= 0) {
        activeCodeIdRef.current = null
        setCodeStatus('expired')
      }
    }
    update()
    const timer = window.setInterval(update, 1000)
    return () => window.clearInterval(timer)
  }, [mode, issued, codeStatus])

  // Poll status every 2s so the drawer confirms as soon as the phone scans and signs in.
  useEffect(() => {
    if (mode !== 'signin' || !issued || codeStatus !== 'pending') return
    const codeId = issued.code_id
    let stopped = false

    const poll = async () => {
      if (stopped) return
      try {
        const res = directRemote
          ? await directRemoteApi.getQRCodeStatus(codeId, directRemoteConnectionId)
          : desktopConnectionId
            ? await desktopRequest<PhoneLoginStatusResponse>(
                `/${encodeURIComponent(desktopConnectionId)}/phone-login/${encodeURIComponent(codeId)}`,
                'GET',
              )
            : await authApi.getPhoneLoginCodeStatus(codeId)
        if (stopped) return
        if (res.status === 'redeemed') {
          activeCodeIdRef.current = null
          setCodeStatus('redeemed')
          onRedeemed?.()
        } else if (res.status === 'expired' || res.status === 'revoked') {
          activeCodeIdRef.current = null
          setCodeStatus('expired')
        }
      } catch {
        // Ignore transient poll errors; countdown still bounds lifetime.
      }
    }

    const timer = window.setInterval(() => { void poll() }, 2000)
    return () => {
      stopped = true
      window.clearInterval(timer)
    }
  }, [mode, issued, codeStatus, desktopConnectionId, directRemote, directRemoteConnectionId, onRedeemed])

  const copyPlainLink = () => {
    void navigator.clipboard?.writeText(reachLink).then(() => {
      setCopied(true)
      window.setTimeout(() => setCopied(false), 1800)
    }).catch(() => {})
  }

  const copyShortCode = () => {
    if (!issued?.short_code) return
    void navigator.clipboard?.writeText(issued.short_code).then(() => {
      setShortCodeCopied(true)
      window.setTimeout(() => setShortCodeCopied(false), 1800)
    }).catch(() => {})
  }

  const host = phoneQrHostLabel(issued?.login_url || reachLink)
  const lowTime = remainingMs > 0 && remainingMs <= 30_000

  return (
    <div className="mt-1 mb-2.5 space-y-3 rounded-xl border border-border bg-muted/25 p-3">
      <div role="tablist" aria-label="QR mode" className="grid grid-cols-2 gap-1 rounded-lg border border-border bg-muted/40 p-0.5 text-xs">
        <button
          type="button"
          role="tab"
          aria-selected={mode === 'signin'}
          onClick={() => setMode('signin')}
          className={`flex items-center justify-center gap-1.5 rounded-md px-2.5 py-1.5 font-medium transition-colors ${
            mode === 'signin'
              ? 'bg-background text-foreground shadow-sm ring-1 ring-border'
              : 'text-muted-foreground hover:text-foreground'
          }`}
        >
          <Smartphone aria-hidden="true" className="h-3.5 w-3.5" />
          <span>Instant sign-in</span>
        </button>
        <button
          type="button"
          role="tab"
          aria-selected={mode === 'link'}
          onClick={() => setMode('link')}
          className={`flex items-center justify-center gap-1.5 rounded-md px-2.5 py-1.5 font-medium transition-colors ${
            mode === 'link'
              ? 'bg-background text-foreground shadow-sm ring-1 ring-border'
              : 'text-muted-foreground hover:text-foreground'
          }`}
        >
          <Link2 aria-hidden="true" className="h-3.5 w-3.5" />
          <span>Link only</span>
        </button>
      </div>

      {mode === 'link' ? (
        <div className="flex flex-col items-center gap-2.5 text-center">
          <QrImage value={reachLink} alt={`QR code that opens ${reachLink}`} />
          <div className="space-y-1">
            <p className="text-xs font-medium text-foreground">Safe for screen sharing</p>
            <p className="text-[11.5px] text-muted-foreground">
              Opens {host || 'this project'} without a login code. Your phone will ask you to sign in if needed.
            </p>
          </div>
          <Button type="button" size="sm" variant="outline" className="h-7 rounded-full px-3 text-xs" onClick={copyPlainLink}>
            {copied ? <Check aria-hidden="true" className="mr-1.5 h-3.5 w-3.5 text-emerald-500" /> : <Copy aria-hidden="true" className="mr-1.5 h-3.5 w-3.5" />}
            {copied ? 'Copied' : 'Copy link'}
          </Button>
        </div>
      ) : loading ? (
        <div role="status" className="flex flex-col items-center gap-2.5 py-6 text-center">
          <Loader2 aria-hidden="true" className="h-6 w-6 animate-spin text-primary" />
          <p className="text-xs text-muted-foreground">Generating one-time sign-in QR…</p>
        </div>
      ) : error ? (
        <div role="alert" className="flex flex-col items-center gap-2.5 py-3 text-center">
          <TriangleAlert aria-hidden="true" className="h-5 w-5 text-amber-500" />
          <p className="max-w-xs text-xs text-foreground">{error}</p>
          <div className="flex flex-wrap items-center justify-center gap-2">
            <Button type="button" size="sm" variant="outline" className="h-7 rounded-full px-3 text-xs" onClick={() => { void issueCode() }}>
              <RefreshCw aria-hidden="true" className="mr-1.5 h-3 w-3" />
              Try again
            </Button>
            <Button type="button" size="sm" variant="secondary" className="h-7 rounded-full px-3 text-xs" onClick={() => setMode('link')}>
              Use Link only
            </Button>
          </div>
        </div>
      ) : codeStatus === 'redeemed' ? (
        <div role="status" className="flex flex-col items-center gap-2.5 py-4 text-center">
          <span className="grid h-10 w-10 place-items-center rounded-full bg-emerald-500/15 text-emerald-600 dark:text-emerald-400">
            <CheckCircle2 aria-hidden="true" className="h-5 w-5" />
          </span>
          <div className="space-y-0.5">
            <p className="text-sm font-semibold text-foreground">Phone signed in</p>
            <p className="text-[11.5px] text-muted-foreground">
              This one-time code was used and can&apos;t be reused.
            </p>
          </div>
          <Button type="button" size="sm" variant="outline" className="h-7 rounded-full px-3 text-xs" onClick={() => { void issueCode() }}>
            <RefreshCw aria-hidden="true" className="mr-1.5 h-3 w-3" />
            New QR code
          </Button>
        </div>
      ) : codeStatus === 'expired' || !issued ? (
        <div role="status" className="flex flex-col items-center gap-2.5 py-4 text-center">
          <div className="space-y-0.5">
            <p className="text-sm font-semibold text-foreground">Sign-in QR expired</p>
            <p className="text-[11.5px] text-muted-foreground">
              Codes expire after 2 minutes to keep your account safe.
            </p>
          </div>
          <Button type="button" size="sm" className="h-7 rounded-full px-3.5 text-xs" onClick={() => { void issueCode() }}>
            <RefreshCw aria-hidden="true" className="mr-1.5 h-3 w-3" />
            Generate new QR
          </Button>
        </div>
      ) : (
        <div className="flex flex-col items-center gap-2.5 text-center">
          <QrImage
            value={issued.login_url}
            alt="One-time sign-in QR code for your phone"
          />
          {issued.short_code && (
            <div
              data-testid="phone-short-code-box"
              className="w-full max-w-[236px] rounded-lg border border-border bg-background px-3 py-2 text-center"
            >
              <p className="text-[10.5px] text-muted-foreground">
                Or enter code in Home Screen app
              </p>
              <div className="mt-1 flex items-center justify-center gap-1.5">
                <span
                  data-testid="phone-short-code-value"
                  className="select-all font-mono text-base font-semibold tracking-[0.16em] text-foreground"
                >
                  {issued.short_code}
                </span>
                <button
                  type="button"
                  onClick={copyShortCode}
                  aria-label={shortCodeCopied ? 'Code copied' : 'Copy sign-in code'}
                  className="inline-flex h-6 w-6 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-muted hover:text-foreground"
                >
                  {shortCodeCopied ? (
                    <Check aria-hidden="true" className="h-3.5 w-3.5 text-emerald-500" />
                  ) : (
                    <Copy aria-hidden="true" className="h-3.5 w-3.5" />
                  )}
                </button>
              </div>
            </div>
          )}
          <div className="flex flex-wrap items-center justify-center gap-1.5 text-[11px]">
            <span
              className={`inline-flex items-center rounded-full px-2 py-0.5 font-mono font-medium ${
                lowTime
                  ? 'bg-amber-500/15 text-amber-700 dark:text-amber-300'
                  : 'bg-muted text-foreground'
              }`}
            >
              Expires in {formatPhoneQrCountdown(remainingMs)}
            </span>
            <span className="inline-flex items-center gap-1 rounded-full bg-muted px-2 py-0.5 text-muted-foreground">
              <ShieldCheck aria-hidden="true" className="h-3 w-3 text-emerald-500" />
              Single-use
            </span>
          </div>
          <div className="space-y-0.5">
            <p className="text-xs font-medium text-foreground">
              Scan with your phone camera to open Needs you{issued.username ? ` as ${issued.username}` : ''}
            </p>
            <p className="text-[11px] text-muted-foreground">
              Signs in once{host ? ` on ${host}` : ''}. Closing hides and revokes this code.
            </p>
          </div>
          <Button type="button" size="sm" variant="outline" className="h-7 rounded-full px-3 text-xs" onClick={() => { void issueCode() }}>
            <RefreshCw aria-hidden="true" className="mr-1.5 h-3 w-3" />
            Refresh code
          </Button>
        </div>
      )}
    </div>
  )
}
