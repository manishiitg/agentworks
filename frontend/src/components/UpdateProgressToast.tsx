import { useEffect, useState } from 'react'
import { AlertTriangle, Download, RotateCw, X } from 'lucide-react'
import { getAuthToken, getDesktopApiBaseUrl } from '../services/api'

// Surfaces the desktop app's background update download (driven by the Electron
// main process via electronAPI.onUpdateProgress). Shows a bottom-corner card
// with a progress bar while downloading, then a "Restart & Install" prompt when
// the dmg is ready. No-op in the web build (electronAPI absent).
//
// Update nudge (#8071, behind the update_nudge feature flag): the Mac app's
// updater says how long the update has waited and how many releases behind the
// app is (stage card / banner / snoozed); the local backend says whether the
// nudge is on and whether a connected server needs a newer app. Nothing here
// decides on its own, and an app run from source is never nudged.

interface UpdateProgress {
  status: 'downloading' | 'ready' | 'error'
  version?: string
  percent?: number
  transferred?: number
  total?: number
  message?: string
  stage?: 'card' | 'banner' | 'snoozed'
  behind?: number
  waitingDays?: number
}

interface UpdateNudgeView {
  nudge: boolean
  minimum?: string
  server?: string
  current?: string
}

const NUDGE_REFRESH_MS = 10 * 60 * 1000

function formatMB(bytes?: number): string {
  if (!bytes || bytes <= 0) return ''
  return `${(bytes / (1024 * 1024)).toFixed(0)} MB`
}

async function fetchUpdateNudge(): Promise<UpdateNudgeView | null> {
  try {
    const token = getAuthToken()
    // Always this Mac's own backend, which gathers what every connected server said.
    const res = await fetch(`${getDesktopApiBaseUrl()}/api/update-nudge`, { headers: token ? { Authorization: `Bearer ${token}` } : {} })
    return res.ok ? ((await res.json()) as UpdateNudgeView) : null
  } catch {
    return null
  }
}

export function UpdateProgressToast() {
  const [latest, setLatest] = useState<ElectronUpdateProgress | null>(null)
  const [progress, setProgress] = useState<UpdateProgress | null>(null)
  const [dismissed, setDismissed] = useState(false)
  const [nudge, setNudge] = useState<UpdateNudgeView | null>(null)

  useEffect(() => {
    const api = window.electronAPI
    if (!api?.onUpdateProgress) return
    const apply = (p: ElectronUpdateProgress | null) => {
      if (!p) return
      setLatest(p)
      // Background availability and automatic downloads stay quiet in the
      // sidebar footer; the toast surfaces downloads the person started, errors
      // for those, and always the install-ready prompt (the ask before restart).
      if (p.status === 'idle' || p.status === 'available' || (p.auto && p.status !== 'ready')) {
        setProgress(null)
        return
      }
      setProgress(p as UpdateProgress)
      setDismissed(false) // a new event (e.g. ready/error) re-surfaces the card
    }
    const unsubscribe = api.onUpdateProgress(apply)
    void api.getUpdateState?.().then(apply).catch(() => undefined)
    return () => { try { unsubscribe?.() } catch { /* noop */ } }
  }, [])

  // Whether the nudge is on and what a connected server needs; refreshed when the
  // update changes and every few minutes, since a server's word arrives when it connects.
  const packaged = latest?.packaged === true
  const status = latest?.status
  useEffect(() => {
    if (!packaged) return
    let live = true
    const load = () => { void fetchUpdateNudge().then(view => { if (live) setNudge(view) }) }
    load()
    const timer = window.setInterval(load, NUDGE_REFRESH_MS)
    return () => { live = false; window.clearInterval(timer) }
  }, [packaged, status])

  // A card closed until tomorrow comes back by itself when the day is up.
  const snoozedUntil = latest?.snoozedUntil
  useEffect(() => {
    if (!snoozedUntil) return
    const wait = Math.min(Math.max(snoozedUntil - Date.now(), 0) + 1000, 2 ** 31 - 1)
    const timer = window.setTimeout(() => {
      void window.electronAPI?.getUpdateState?.().then(p => { if (p) { setLatest(p); if (p.status === 'ready') setProgress(p as UpdateProgress) } })
    }, wait)
    return () => window.clearTimeout(timer)
  }, [snoozedUntil])

  const restart = () => { try { window.electronAPI?.restartToInstall?.() } catch { /* noop */ } }
  const snooze = () => { try { window.electronAPI?.snoozeUpdate?.() } catch { /* noop */ } }
  const nudgeOn = packaged && nudge?.nudge === true

  if (nudgeOn && nudge?.minimum) {
    const updateNow = () => {
      if (status === 'ready') restart()
      else if (status !== 'downloading') window.electronAPI?.downloadUpdate?.()
    }
    return (
      <div role="alert" className="fixed left-1/2 top-3 z-[9999] flex w-[min(720px,calc(100%-2rem))] -translate-x-1/2 flex-wrap items-center gap-x-4 gap-y-2 rounded-lg border border-amber-300 bg-amber-50 px-4 py-3 text-sm text-amber-900 shadow-xl dark:border-amber-800 dark:bg-amber-950 dark:text-amber-100">
        <AlertTriangle className="h-5 w-5 shrink-0" aria-hidden="true" />
        <div className="min-w-0 flex-1">
          <span className="font-medium">{nudge.server ? `${nudge.server} needs` : 'This server needs'} AgentWorks {nudge.minimum} or newer.</span>{' '}
          {nudge.current ? `You have ${nudge.current}. ` : ''}Some features may not work until you update.
        </div>
        <button
          onClick={updateNow}
          disabled={status === 'downloading'}
          className="rounded bg-primary px-3 py-1.5 text-sm font-medium text-primary-foreground transition-colors hover:bg-primary/90 disabled:opacity-70"
        >
          {status === 'downloading' ? 'Downloading…' : 'Update now'}
        </button>
      </div>
    )
  }

  if (nudgeOn && progress?.status === 'ready' && progress.stage === 'snoozed') return null

  if (nudgeOn && progress?.status === 'ready' && progress.stage === 'banner') {
    const behind = progress.behind ?? 0
    return (
      <div role="status" className="fixed left-1/2 top-3 z-[9999] flex w-[min(720px,calc(100%-2rem))] -translate-x-1/2 flex-wrap items-center gap-x-4 gap-y-2 rounded-lg border border-blue-200 bg-blue-50 px-4 py-3 text-sm text-blue-950 shadow-xl dark:border-blue-800 dark:bg-blue-950 dark:text-blue-100">
        <RotateCw className="h-5 w-5 shrink-0" aria-hidden="true" />
        <div className="min-w-0 flex-1">
          <span className="font-medium">
            {behind >= 3 ? `You're ${behind} updates behind.` : `This update has waited ${progress.waitingDays ?? 7} days.`}
          </span>{' '}
          v{progress.version} is ready. Installing takes a few seconds and relaunches the app.
        </div>
        <div className="flex flex-wrap gap-2">
          <button onClick={restart} className="rounded bg-primary px-3 py-1.5 text-sm font-medium text-primary-foreground transition-colors hover:bg-primary/90">
            Restart &amp; Install
          </button>
          <button onClick={snooze} className="rounded border border-blue-300 px-3 py-1.5 text-sm transition-colors hover:bg-blue-100 dark:border-blue-700 dark:hover:bg-blue-900">
            Remind me tomorrow
          </button>
        </div>
      </div>
    )
  }

  if (!progress || dismissed) return null

  const pct = Math.round(Math.min(1, Math.max(0, progress.percent ?? 0)) * 100)
  // With the nudge on, closing the ready card hides it until tomorrow; it comes back daily.
  const closeReady = nudgeOn && progress.status === 'ready' ? snooze : () => setDismissed(true)

  return (
    <div className="fixed bottom-4 right-4 z-[9999] w-80 rounded-lg border border-gray-200 bg-white shadow-xl dark:border-gray-700 dark:bg-gray-900">
      <div className="flex items-start gap-3 p-3">
        <div className="mt-0.5 shrink-0 text-blue-600 dark:text-blue-400">
          {progress.status === 'ready' ? <RotateCw className="h-5 w-5" /> : <Download className="h-5 w-5" />}
        </div>
        <div className="min-w-0 flex-1">
          {progress.status === 'downloading' && (
            <>
              <div className="text-sm font-medium text-gray-900 dark:text-gray-100">
                Downloading update{progress.version ? ` v${progress.version}` : ''}…
              </div>
              <div className="mt-2 h-1.5 w-full overflow-hidden rounded-full bg-gray-200 dark:bg-gray-700">
                <div className="h-full rounded-full bg-blue-600 transition-[width] duration-200 dark:bg-blue-500" style={{ width: `${pct}%` }} />
              </div>
              <div className="mt-1 text-xs text-gray-500 dark:text-gray-400">
                {pct}%{progress.total ? ` · ${formatMB(progress.transferred)} / ${formatMB(progress.total)}` : ''} · you can keep working
              </div>
            </>
          )}

          {progress.status === 'ready' && (
            <>
              <div className="text-sm font-medium text-gray-900 dark:text-gray-100">
                Update{progress.version ? ` v${progress.version}` : ''} ready to install
              </div>
              <div className="mt-1 text-xs text-gray-500 dark:text-gray-400">
                Installing takes a few seconds and relaunches the app.
              </div>
              <div className="mt-2 flex gap-2">
                <button
                  onClick={restart}
                  className="rounded bg-blue-600 px-2.5 py-1 text-xs font-medium text-white transition-colors hover:bg-blue-700"
                >
                  Restart &amp; Install
                </button>
                {!nudgeOn && (
                  <button
                    onClick={() => setDismissed(true)}
                    className="rounded px-2.5 py-1 text-xs text-muted-foreground transition-colors hover:bg-muted"
                  >
                    Later
                  </button>
                )}
              </div>
            </>
          )}

          {progress.status === 'error' && (
            <>
              <div className="text-sm font-medium text-gray-900 dark:text-gray-100">Update download failed</div>
              <div className="mt-1 break-words text-xs text-gray-500 dark:text-gray-400">
                {progress.message || 'Please try Check for Updates again.'}
              </div>
            </>
          )}
        </div>
        <button
          onClick={closeReady}
          className="shrink-0 text-gray-400 transition-colors hover:text-gray-600 dark:hover:text-gray-200"
          aria-label={nudgeOn && progress.status === 'ready' ? 'Close until tomorrow' : 'Dismiss'}
        >
          <X className="h-4 w-4" />
        </button>
      </div>
    </div>
  )
}
