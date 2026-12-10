import { useEffect, useState } from 'react'
import { RefreshCw, X } from 'lucide-react'
import { useChatStore } from '../stores/useChatStore'
import { useAppUpdateStore } from '../stores/useAppUpdateStore'
import { reportClientEvent } from '../services/clientEvents'

// A tab kept open (pinned) keeps running the build it loaded. The server serves the current build's
// index.html, whose entry script name changes with every build, so comparing that name with the
// one this tab runs tells whether AgentWorks was updated since the tab opened.
const ENTRY = /\/assets\/index-[\w-]+\.js/
const CHECK_EVERY_MS = 5 * 60 * 1000

function loadedEntry(): string | undefined {
  for (const script of Array.from(document.scripts)) {
    const match = script.src.match(ENTRY)
    if (match) return match[0]
  }
  return undefined
}

// On a phone a reload is awkward (in-app browsers have none) and servers update often (owner, 3 Nov): reload quietly
// at a safe moment, and keep an unsent message across it.
const DRAFT_KEY = 'agentworks:reload-draft'
const AUTO_RELOAD_KEY = 'agentworks:auto-reload-entry'
const isPhone = () => window.matchMedia('(max-width: 767px)').matches
function composer(): HTMLTextAreaElement | null {
  return document.querySelector('[data-app-main] textarea')
}
function busy(): boolean {
  const active = document.activeElement
  const typing = active instanceof HTMLTextAreaElement || active instanceof HTMLInputElement
  const text = Boolean(composer()?.value.trim())
  const sending = Object.values(useChatStore.getState().chatTabs).some(tab => Boolean(tab.config?.pendingSubmission))
  return typing || text || sending
}
function hasAttemptedAutoReload(served: string): boolean {
  try {
    return sessionStorage.getItem(AUTO_RELOAD_KEY) === served
  } catch {
    return true
  }
}
function markAutoReloadAttempt(served: string): boolean {
  try {
    if (sessionStorage.getItem(AUTO_RELOAD_KEY) === served) return false
    sessionStorage.setItem(AUTO_RELOAD_KEY, served)
    return true
  } catch {
    return false
  }
}
function clearCompletedAutoReload() {
  const current = loadedEntry()
  if (!current) return
  try {
    if (sessionStorage.getItem(AUTO_RELOAD_KEY) === current) sessionStorage.removeItem(AUTO_RELOAD_KEY)
  } catch {
    // ignore storage errors in private mode
  }
}
export function reloadWebApp(how: 'auto' | 'tap') {
  const draft = composer()?.value || ''
  try { if (draft.trim()) sessionStorage.setItem(DRAFT_KEY, JSON.stringify({ path: window.location.pathname + window.location.search, draft })) } catch { /* private mode: the draft is lost */ }
  reportClientEvent('app_reloaded', { detail: how })
  window.location.reload()
}
// After the reload, put the kept draft back into the same conversation's message box.
function restoreDraft() {
  let saved: { path: string; draft: string } | null = null
  try { saved = JSON.parse(sessionStorage.getItem(DRAFT_KEY) || 'null'); sessionStorage.removeItem(DRAFT_KEY) } catch { return }
  if (!saved || saved.path !== window.location.pathname + window.location.search) return
  const started = Date.now()
  const timer = window.setInterval(() => {
    const box = composer()
    if (!box && Date.now() - started < 10_000) return
    window.clearInterval(timer)
    if (!box || box.value) return
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')?.set?.call(box, saved!.draft)
    box.dispatchEvent(new Event('input', { bubbles: true }))
  }, 300)
}

export function UpdateAvailableBar({ onReload = reloadWebApp }: { onReload?: (how: 'auto' | 'tap') => void } = {}) {
  const [servedEntry, setServedEntry] = useState<string | null>(null)
  const [manualFallback, setManualFallback] = useState(false)
  const [dismissed, setDismissed] = useState(false)
  useEffect(() => {
    restoreDraft()
    clearCompletedAutoReload()
  }, [])
  // Phone: once an update is known (for example discovered while typing or during a background poll),
  // reload silently at the next safe idle moment without popping the manual refresh modal.
  useEffect(() => {
    if (!servedEntry || manualFallback || !isPhone()) return
    let lastTouch = Date.now()
    const touched = () => { lastTouch = Date.now() }
    const tryReload = () => {
      if (document.visibilityState !== 'visible' || busy()) return
      if (!markAutoReloadAttempt(servedEntry)) {
        setManualFallback(true)
        return
      }
      onReload('auto')
    }
    const visible = () => { if (document.visibilityState === 'visible') tryReload() }
    const onFocusOut = () => { window.setTimeout(tryReload, 0) }
    const idle = window.setInterval(() => { if (Date.now() - lastTouch >= 5_000) tryReload() }, 2_000)
    window.addEventListener('touchstart', touched, { passive: true })
    document.addEventListener('visibilitychange', visible)
    window.addEventListener('focusout', onFocusOut)
    return () => {
      window.clearInterval(idle)
      window.removeEventListener('touchstart', touched)
      document.removeEventListener('visibilitychange', visible)
      window.removeEventListener('focusout', onFocusOut)
    }
  }, [servedEntry, manualFallback, onReload])

  useEffect(() => {
    const current = loadedEntry()
    // The desktop app and the dev server load the bundle differently; there is nothing to compare.
    if (!current || window.location.protocol === 'file:') return
    let stopped = false
    const check = async (reason: 'resume' | 'poll') => {
      if (stopped || document.visibilityState === 'hidden') return
      try {
        const response = await fetch('/', { cache: 'no-store', credentials: 'same-origin' })
        if (!response.ok) return
        const served = (await response.text()).match(ENTRY)?.[0]
        if (served && served !== current) {
          useAppUpdateStore.getState().setWebUpdateReady()
          if (isPhone()) {
            if (reason === 'resume' && document.visibilityState === 'visible' && !busy()) {
              if (markAutoReloadAttempt(served)) {
                onReload('auto')
                return
              }
              setManualFallback(true)
            } else if (hasAttemptedAutoReload(served)) {
              setManualFallback(true)
            }
          }
          setServedEntry(served)
        }
      } catch {
        // Offline or the server is restarting: try again at the next check.
      }
    }
    const onResume = () => { void check('resume') }
    const onPageShow = (event: PageTransitionEvent) => { if (event.persisted) void check('resume') }
    const timer = window.setInterval(() => { void check('poll') }, CHECK_EVERY_MS)
    window.addEventListener('focus', onResume)
    document.addEventListener('visibilitychange', onResume)
    window.addEventListener('pageshow', onPageShow)
    return () => {
      stopped = true
      window.clearInterval(timer)
      window.removeEventListener('focus', onResume)
      document.removeEventListener('visibilitychange', onResume)
      window.removeEventListener('pageshow', onPageShow)
    }
  }, [onReload])

  if (!servedEntry || dismissed) return null
  if (isPhone()) {
    if (!manualFallback) return null
    return (
      <div role="status" className="pointer-events-none fixed inset-0 z-[100] flex items-center justify-center px-6">
        <div className="pointer-events-auto w-full max-w-[300px] rounded-2xl border border-primary/35 bg-card/95 p-3.5 text-card-foreground shadow-2xl backdrop-blur">
          <div className="mb-2.5 flex items-center justify-between gap-2">
            <span className="text-sm font-semibold text-foreground">Update ready</span>
            <button
              type="button"
              aria-label="Dismiss"
              onClick={() => setDismissed(true)}
              className="inline-flex h-7 w-7 items-center justify-center rounded-full text-muted-foreground hover:bg-muted hover:text-foreground"
            >
              <X className="h-4 w-4" aria-hidden="true" />
            </button>
          </div>
          <button
            type="button"
            data-testid="mobile-update-refresh"
            onClick={() => onReload('tap')}
            className="flex min-h-[48px] w-full items-center justify-center gap-2 rounded-xl bg-primary px-5 py-3 text-base font-semibold text-primary-foreground shadow-sm hover:bg-primary/90 active:scale-[0.98]"
          >
            <RefreshCw className="h-4 w-4 shrink-0" aria-hidden="true" />
            <span>Tap to refresh</span>
          </button>
        </div>
      </div>
    )
  }
  return (
    <div role="status" className="fixed inset-x-0 top-0 z-[100] flex items-center justify-center gap-3 border-b border-primary/30 bg-background/95 px-4 py-1.5 text-sm text-foreground shadow-sm backdrop-blur">
      <RefreshCw className="h-3.5 w-3.5 text-primary" />
      <span>AgentWorks was updated.</span>
      <button type="button" onClick={() => onReload('tap')} className="rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground hover:bg-primary/90">
        Reload to get the latest
      </button>
      <button type="button" aria-label="Dismiss" onClick={() => setDismissed(true)} className="ml-1 rounded p-1 text-muted-foreground hover:bg-muted hover:text-foreground">
        <X className="h-3.5 w-3.5" />
      </button>
    </div>
  )
}
