import { useEffect, useRef, useState } from 'react'
import { AlertCircle, CheckCircle2, Loader2, Smartphone } from 'lucide-react'
import { Button } from '../components/ui/Button'
import { useAuthStore } from '../stores/useAuthStore'

// Deduplicates React 18 StrictMode double-mount so a single-use code is
// exchanged at most once per page load even after window.location.hash is stripped.
const inFlightExchanges = new Map<string, Promise<string | null | undefined>>()

export function extractPhoneLoginCodeFromHash(hash: string): string | null {
  if (!hash) return null
  const raw = hash.startsWith('#') ? hash.slice(1) : hash
  const trimmed = raw.trim()
  if (!trimmed) return null
  // Accept raw `#<code>` (primary format) or `#code=<code>`.
  const value = trimmed.startsWith('code=') ? trimmed.slice('code='.length).trim() : trimmed
  if (value.length < 16 || value.length > 128 || !/^[A-Za-z0-9_-]+$/.test(value)) {
    return null
  }
  return value
}

export function PhoneAuthCallback() {
  const exchangePhoneLoginCode = useAuthStore(state => state.exchangePhoneLoginCode)
  const [status, setStatus] = useState<'exchanging' | 'done' | 'error'>('exchanging')
  const [errorMessage, setErrorMessage] = useState<string>('')
  const capturedCodeRef = useRef<string | null | undefined>(undefined)

  useEffect(() => {
    let active = true
    if (capturedCodeRef.current === undefined) {
      const code = extractPhoneLoginCodeFromHash(window.location.hash)
      capturedCodeRef.current = code
      // Strip the one-time secret from the address bar and browser history
      // immediately before any network request fires.
      if (window.location.hash || window.location.search) {
        window.history.replaceState(null, '', '/auth/phone')
      }
    }

    const code = capturedCodeRef.current
    if (!code) {
      setStatus('error')
      setErrorMessage('This QR link is missing its sign-in code or has already been cleared.')
      return () => { active = false }
    }

    let pending = inFlightExchanges.get(code)
    if (!pending) {
      pending = exchangePhoneLoginCode(code)
      inFlightExchanges.set(code, pending)
    }

    pending
      .then((returnTo) => {
        if (!active) return
        setStatus('done')
        window.location.replace(returnTo || '/')
      })
      .catch((err: unknown) => {
        if (!active) return
        setStatus('error')
        const message = err instanceof Error ? err.message : 'This QR code expired or was already used.'
        setErrorMessage(message)
      })

    return () => { active = false }
  }, [exchangePhoneLoginCode])

  return (
    <main className="flex min-h-screen items-center justify-center bg-background px-4 py-8 text-foreground">
      <section className="w-full max-w-sm rounded-2xl border border-border bg-card p-6 text-center shadow-sm">
        <div className="mx-auto mb-3 grid h-11 w-11 place-items-center rounded-full bg-muted text-foreground">
          {status === 'exchanging' && <Loader2 aria-hidden="true" className="h-5 w-5 animate-spin text-primary" />}
          {status === 'done' && <CheckCircle2 aria-hidden="true" className="h-5 w-5 text-emerald-500" />}
          {status === 'error' && <AlertCircle aria-hidden="true" className="h-5 w-5 text-destructive" />}
        </div>

        {status === 'exchanging' && (
          <>
            <h1 className="text-base font-semibold">Signing in on your phone…</h1>
            <p className="mt-1.5 text-xs text-muted-foreground">
              Verifying your one-time QR code and opening Remote Control.
            </p>
          </>
        )}

        {status === 'done' && (
          <>
            <h1 className="text-base font-semibold">Signed in</h1>
            <p className="mt-1.5 text-xs text-muted-foreground">Opening your project…</p>
          </>
        )}

        {status === 'error' && (
          <>
            <h1 className="text-base font-semibold">QR code couldn&apos;t sign you in</h1>
            <p role="alert" className="mt-1.5 text-xs text-muted-foreground">
              {errorMessage}
            </p>
            <p className="mt-3 flex items-center justify-center gap-1.5 rounded-lg bg-muted/60 px-3 py-2 text-[11.5px] text-muted-foreground">
              <Smartphone aria-hidden="true" className="h-3.5 w-3.5 shrink-0" />
              <span>Generate a fresh QR in Remote Control → QR for phone, or sign in normally.</span>
            </p>
            <Button
              type="button"
              className="mt-4 w-full"
              onClick={() => { window.location.replace('/') }}
            >
              Sign in normally
            </Button>
          </>
        )}
      </section>
    </main>
  )
}
