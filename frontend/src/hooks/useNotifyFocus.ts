import { useEffect, useRef } from 'react'
import { useChatStore } from '../stores'
import { reportNotifyFocus } from '../services/notifications'
import { liveFeed } from '../services/liveFeed'
import {
  initNotificationSoundUnlock,
  loadNotificationSoundPrefs,
  normalizeSoundEvent,
  playAlertSound,
  SOUND_PREFS_CHANGED_EVENT,
} from '../utils/sound'

/**
 * Reports the native notification-active state on desktop (visible on Mac), or the focused
 * visible chat on the website. Also plays distinct in-app alert chimes from livefeed,
 * Electron IPC, and Service Worker messages — silent only when that exact chat has focus.
 */
export function useNotifyFocus() {
  const session = useChatStore(state => (state.activeTabId ? state.chatTabs[state.activeTabId]?.sessionId : null) || null)
  const sessionRef = useRef<string | null>(session)
  sessionRef.current = session

  useEffect(() => {
    const nativeWindow = window.electronAPI
    const report = () => {
      const focused = nativeWindow?.isNotificationWindowActive ? nativeWindow.isNotificationWindowActive() : document.hasFocus()
      reportNotifyFocus((nativeWindow?.isNotificationWindowActive ? focused : document.visibilityState === 'visible' && focused) ? session : null)
    }
    // Only website blur clears the report; a Mac window remains visible across monitors.
    const blur = () => nativeWindow?.isNotificationWindowActive ? report() : reportNotifyFocus(null)
    const stopNativeFocus = nativeWindow?.onNotificationWindowActiveChanged?.(focused => reportNotifyFocus(focused ? session : null))
    report()
    window.addEventListener('focus', report)
    window.addEventListener('blur', blur)
    document.addEventListener('visibilitychange', report)
    const timer = window.setInterval(report, 30_000)
    return () => {
      window.removeEventListener('focus', report)
      window.removeEventListener('blur', blur)
      stopNativeFocus?.()
      document.removeEventListener('visibilitychange', report)
      window.clearInterval(timer)
    }
  }, [session])

  // Unlock AudioContext on first gesture and keep Electron's system-sound flag in sync.
  useEffect(() => {
    initNotificationSoundUnlock()
    const syncNative = () => {
      const prefs = loadNotificationSoundPrefs()
      window.electronAPI?.setNotifyUseSystemSound?.(prefs.enabled && prefs.style === 'system')
    }
    syncNative()
    window.addEventListener(SOUND_PREFS_CHANGED_EVENT, syncNative)
    return () => window.removeEventListener(SOUND_PREFS_CHANGED_EVENT, syncNative)
  }, [])

  // Play in-app chimes from livefeed (works even without OS/Web Push), Electron IPC, and Service Worker.
  useEffect(() => {
    const maybePlay = (rawEvent?: string, alertSession?: string, viaOsNotification = false) => {
      const event = normalizeSoundEvent(rawEvent)
      // Stay silent only when the user is actively focused on that exact chat.
      // Uses document.hasFocus() (not isVisible) so working in another Mac app or another AgentWorks tab still chimes.
      const viewingSameSession = Boolean(
        alertSession &&
        sessionRef.current === alertSession &&
        document.hasFocus() &&
        document.visibilityState === 'visible',
      )
      if (viewingSameSession) return
      const dedupeKey = alertSession ? `${alertSession}:${event}` : undefined
      playAlertSound(event, { dedupeKey, viaOsNotification })
    }

    const unsubLive = liveFeed.subscribe(['sound_alert'], null, notice => {
      if (!notice || notice.kind !== 'sound_alert') return
      maybePlay(notice.event, notice.session, false)
    })

    const unsubElectron = window.electronAPI?.onNotifySound?.(payload => {
      maybePlay(payload?.event, payload?.session, Boolean(payload?.viaOsNotification))
    })

    const onSwMessage = (event: MessageEvent) => {
      if (event.data?.type !== 'agentworks-notify-sound') return
      maybePlay(event.data?.event, event.data?.session, false)
    }
    const hasSw = 'serviceWorker' in navigator
    if (hasSw) navigator.serviceWorker.addEventListener('message', onSwMessage)

    return () => {
      unsubLive()
      unsubElectron?.()
      if (hasSw) navigator.serviceWorker.removeEventListener('message', onSwMessage)
    }
  }, [])
}
