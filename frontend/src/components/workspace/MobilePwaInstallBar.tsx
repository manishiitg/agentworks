import { useEffect, useState } from 'react'
import { Share, Smartphone, X } from 'lucide-react'
import { Button } from '../ui/Button'
import { isStandaloneWebApp } from '../../utils/phoneShortCode'

const isDesktopAppShell = () => typeof window !== 'undefined' && Boolean(window.electronAPI?.getDesktopConnection)

const PHONE_PWA_DISMISSED_KEY = 'agentworks:pwa-install-dismissed-at'
const PHONE_PWA_SNOOZE_MS = 14 * 24 * 60 * 60 * 1000

interface BeforeInstallPromptEvent extends Event {
  prompt: () => Promise<void>
  userChoice: Promise<{ outcome: 'accepted' | 'dismissed'; platform: string }>
}

function isPhonePwaBannerDismissed(): boolean {
  try {
    const raw = window.localStorage.getItem(PHONE_PWA_DISMISSED_KEY)
    if (!raw) return false
    const ts = Number(raw)
    if (!Number.isFinite(ts)) return false
    return Date.now() - ts < PHONE_PWA_SNOOZE_MS
  } catch {
    return false
  }
}

function dismissPhonePwaBanner(): void {
  try {
    window.localStorage.setItem(PHONE_PWA_DISMISSED_KEY, String(Date.now()))
  } catch {
    // Ignore storage failures in private browsing.
  }
}

function isTemporaryQuickTunnelHost(hostname?: string): boolean {
  const host = (hostname ?? (typeof window !== 'undefined' ? window.location.hostname : '') ?? '').toLowerCase()
  return host.endsWith('.trycloudflare.com')
}

function isAppleMobileBrowser(): boolean {
  if (typeof navigator === 'undefined') return false
  const ua = navigator.userAgent || ''
  return /iPhone|iPad|iPod/.test(ua) || (/Macintosh/.test(ua) && navigator.maxTouchPoints > 1)
}

/**
 * Slim, dismissible bar shown on phones when AgentWorks is opened in a regular
 * mobile browser instead of the installed Home Screen app (PWA).
 * - Hidden inside the installed PWA (`isStandaloneWebApp()`).
 * - Hidden on temporary `*.trycloudflare.com` quick-tunnel hosts so users don't
 *   save a Home Screen icon whose URL expires on Mac restart.
 * - Uses native `beforeinstallprompt` one-tap Install on Android/Chromium, and a
 *   3-step "Add to Home Screen" bottom sheet on iPhone Safari / fallback browsers.
 */
export function MobilePwaInstallBar({ hostname }: { hostname?: string } = {}) {
  const [dismissed, setDismissed] = useState<boolean>(() => isPhonePwaBannerDismissed())
  const [installed, setInstalled] = useState<boolean>(() => isStandaloneWebApp())
  const [deferredPrompt, setDeferredPrompt] = useState<BeforeInstallPromptEvent | null>(null)
  const [installing, setInstalling] = useState(false)
  const [sheetOpen, setSheetOpen] = useState(false)

  useEffect(() => {
    if (typeof window === 'undefined') return
    const onBeforeInstallPrompt = (event: Event) => {
      event.preventDefault()
      setDeferredPrompt(event as BeforeInstallPromptEvent)
    }
    const onAppInstalled = () => {
      setInstalled(true)
      setDeferredPrompt(null)
      setSheetOpen(false)
    }
    window.addEventListener('beforeinstallprompt', onBeforeInstallPrompt)
    window.addEventListener('appinstalled', onAppInstalled)
    return () => {
      window.removeEventListener('beforeinstallprompt', onBeforeInstallPrompt)
      window.removeEventListener('appinstalled', onAppInstalled)
    }
  }, [])

  if (installed || dismissed || isDesktopAppShell() || isTemporaryQuickTunnelHost(hostname)) {
    return null
  }

  const handleDismiss = () => {
    dismissPhonePwaBanner()
    setDismissed(true)
    setSheetOpen(false)
  }

  const handleNativeInstall = async () => {
    if (!deferredPrompt || installing) return
    setInstalling(true)
    try {
      await deferredPrompt.prompt()
      const choice = await deferredPrompt.userChoice
      if (choice?.outcome === 'accepted') {
        setInstalled(true)
      }
      setDeferredPrompt(null)
    } catch {
      // Fall back to manual instructions if the browser rejects the prompt.
      setDeferredPrompt(null)
      setSheetOpen(true)
    } finally {
      setInstalling(false)
    }
  }

  const isApple = isAppleMobileBrowser()

  return (
    <>
      <div
        role="region"
        aria-label="Install Home Screen app"
        data-testid="mobile-pwa-install-bar"
        className="z-20 flex shrink-0 items-center gap-2.5 border-b border-border bg-primary/10 px-3 py-2"
      >
        <div
          aria-hidden="true"
          className="flex h-7 w-7 shrink-0 items-center justify-center rounded-lg bg-primary text-primary-foreground"
        >
          <Smartphone className="h-3.5 w-3.5" />
        </div>
        <div className="min-w-0 flex-1">
          <p className="truncate text-xs font-semibold leading-tight text-foreground">
            Add AgentWorks to Home Screen
          </p>
          <p className="truncate text-[11px] leading-tight text-muted-foreground">
            Full-screen app experience &amp; push alerts
          </p>
        </div>
        {deferredPrompt ? (
          <Button
            type="button"
            size="sm"
            disabled={installing}
            className="h-7 shrink-0 rounded-full px-3 text-xs"
            onClick={() => { void handleNativeInstall() }}
          >
            {installing ? 'Installing…' : 'Install'}
          </Button>
        ) : (
          <Button
            type="button"
            size="sm"
            className="h-7 shrink-0 rounded-full px-3 text-xs"
            onClick={() => setSheetOpen(true)}
          >
            How
          </Button>
        )}
        <button
          type="button"
          aria-label="Dismiss Home Screen app banner"
          onClick={handleDismiss}
          className="inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-full text-muted-foreground transition-colors hover:bg-muted hover:text-foreground"
        >
          <X className="h-3.5 w-3.5" />
        </button>
      </div>

      {sheetOpen && (
        <div
          data-mobile-sheet=""
          role="dialog"
          aria-modal="true"
          aria-label="Add AgentWorks to Home Screen"
          className="fixed inset-0 z-50 flex flex-col justify-end bg-overlay/60 backdrop-blur-[2px]"
          onClick={event => {
            if (event.target === event.currentTarget) setSheetOpen(false)
          }}
        >
          <div className="w-full rounded-t-2xl border-t border-border bg-card px-4 pb-[calc(env(safe-area-inset-bottom)+1rem)] pt-3 shadow-xl">
            <div aria-hidden="true" className="mx-auto mb-3 h-1 w-9 rounded-full bg-border" />
            <div className="flex items-center justify-between gap-2">
              <h2 className="text-sm font-semibold text-foreground">Add AgentWorks to Home Screen</h2>
              <button
                type="button"
                aria-label="Close"
                onClick={() => setSheetOpen(false)}
                className="inline-flex h-8 w-8 items-center justify-center rounded-full text-muted-foreground hover:bg-muted hover:text-foreground"
              >
                <X className="h-4 w-4" />
              </button>
            </div>
            <p className="mt-1 text-xs text-muted-foreground">
              Get the full-screen app layout, faster resume, and push alerts for agent approvals.
            </p>
            <ol className="mt-3 space-y-2.5 text-xs text-foreground">
              {isApple ? (
                <>
                  <li className="flex items-start gap-2.5">
                    <span className="flex h-5 w-5 shrink-0 items-center justify-center rounded-full bg-primary/15 text-[11px] font-semibold text-primary">1</span>
                    <span>
                      Tap the <strong className="font-semibold">Share</strong> icon{' '}
                      <Share aria-hidden="true" className="inline h-3.5 w-3.5 align-text-bottom text-primary" /> in Safari&apos;s bottom bar.
                    </span>
                  </li>
                  <li className="flex items-start gap-2.5">
                    <span className="flex h-5 w-5 shrink-0 items-center justify-center rounded-full bg-primary/15 text-[11px] font-semibold text-primary">2</span>
                    <span>
                      Scroll down and tap <strong className="font-semibold">Add to Home Screen</strong> (keep{' '}
                      <strong className="font-semibold">Open as Web App</strong> on).
                    </span>
                  </li>
                  <li className="flex items-start gap-2.5">
                    <span className="flex h-5 w-5 shrink-0 items-center justify-center rounded-full bg-primary/15 text-[11px] font-semibold text-primary">3</span>
                    <span>
                      Open <strong className="font-semibold">AgentWorks</strong> from your Home Screen icon and enter your 8-character code once.
                    </span>
                  </li>
                </>
              ) : (
                <>
                  <li className="flex items-start gap-2.5">
                    <span className="flex h-5 w-5 shrink-0 items-center justify-center rounded-full bg-primary/15 text-[11px] font-semibold text-primary">1</span>
                    <span>
                      Open your browser&apos;s menu (<strong className="font-semibold">⋮</strong> or <strong className="font-semibold">Share</strong>).
                    </span>
                  </li>
                  <li className="flex items-start gap-2.5">
                    <span className="flex h-5 w-5 shrink-0 items-center justify-center rounded-full bg-primary/15 text-[11px] font-semibold text-primary">2</span>
                    <span>
                      Tap <strong className="font-semibold">Install app</strong> or <strong className="font-semibold">Add to Home Screen</strong>.
                    </span>
                  </li>
                  <li className="flex items-start gap-2.5">
                    <span className="flex h-5 w-5 shrink-0 items-center justify-center rounded-full bg-primary/15 text-[11px] font-semibold text-primary">3</span>
                    <span>
                      Launch <strong className="font-semibold">AgentWorks</strong> from your Home Screen icon.
                    </span>
                  </li>
                </>
              )}
            </ol>
            <Button
              type="button"
              className="mt-4 h-9 w-full rounded-xl text-xs font-medium"
              onClick={() => setSheetOpen(false)}
            >
              Got it
            </Button>
          </div>
        </div>
      )}
    </>
  )
}
