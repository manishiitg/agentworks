import { useEffect } from 'react'
import { useChatStore } from '../stores'
import { useMobileChatVisibilityStore } from '../stores/useMobileChatVisibilityStore'
import { reportNotifyFocus } from '../services/notifications'
import { liveFeed } from '../services/liveFeed'
import { openNotificationRoute, prefetchNotificationTarget } from '../utils/notifyOpenRoute'
import {
  initNotificationSoundUnlock,
  isAgentWorksForeground,
  loadNotificationSoundPrefs,
  normalizeSoundEvent,
  playAlertSound,
  SOUND_PREFS_CHANGED_EVENT,
} from '../utils/sound'

/**
 * Reports the native notification-active state on desktop (visible on Mac), or the focused
 * visible chat on the website. Also plays distinct alert chimes from livefeed, Electron IPC,
 * and Service Worker messages — silent whenever AgentWorks is already visible/focused in front.
 */
export function useNotifyFocus() {
  const session = useChatStore(state => (state.activeTabId ? state.chatTabs[state.activeTabId]?.sessionId : null) || null)
  const mobileChatHidden = useMobileChatVisibilityStore(state => state.mounted && state.tab !== 'chat')
  const visibleSession = mobileChatHidden ? null : session

  useEffect(() => {
    const nativeWindow = window.electronAPI
    const report = () => {
      const focused = nativeWindow?.isNotificationWindowActive ? nativeWindow.isNotificationWindowActive() : document.hasFocus()
      reportNotifyFocus((nativeWindow?.isNotificationWindowActive ? focused : document.visibilityState === 'visible' && focused) ? visibleSession : null)
    }
    // Only website blur clears the report; a Mac window remains visible across monitors.
    const blur = () => nativeWindow?.isNotificationWindowActive ? report() : reportNotifyFocus(null)
    const stopNativeFocus = nativeWindow?.onNotificationWindowActiveChanged?.(focused => reportNotifyFocus(focused ? visibleSession : null))
    const heartbeat = () => {
      if (document.visibilityState === 'hidden') return
      report()
    }
    report()
    window.addEventListener('focus', report)
    window.addEventListener('blur', blur)
    document.addEventListener('visibilitychange', report)
    const timer = window.setInterval(heartbeat, 30_000)
    return () => {
      window.removeEventListener('focus', report)
      window.removeEventListener('blur', blur)
      stopNativeFocus?.()
      document.removeEventListener('visibilitychange', report)
      window.clearInterval(timer)
    }
  }, [visibleSession])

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

  // Play chimes from livefeed (works even without OS/Web Push), Electron IPC, and Service Worker.
  useEffect(() => {
    const maybePlay = (rawEvent?: string, alertSession?: string, viaOsNotification = false) => {
      // Stay silent while AgentWorks is visible in front (including Mac window visible on screen).
      // Plays when hidden/minimized on Mac, or in another browser tab/app on the web.
      if (isAgentWorksForeground()) return
      const event = normalizeSoundEvent(rawEvent)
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
      const kind = event.data?.type
      if (kind === 'agentworks-notify-sound') {
        maybePlay(event.data?.event, event.data?.session, false)
        return
      }
      if (kind === 'agentworks-notify-open') {
        let handled = false
        try {
          handled = openNotificationRoute({
            route: event.data?.route,
            session: event.data?.session,
            tappedAt: event.data?.tappedAt,
          })
        } catch {
          handled = false
        }
        event.ports?.[0]?.postMessage({ ok: handled })
        return
      }
      if (kind === 'agentworks-notify-prefetch') {
        prefetchNotificationTarget({ session: event.data?.session })
      }
    }
    const hasSw = 'serviceWorker' in navigator
    if (hasSw) {
      navigator.serviceWorker.addEventListener('message', onSwMessage)
      void navigator.serviceWorker.getRegistration('/notify-sw.js').then(reg => reg?.update?.()).catch(() => {})
    }

    return () => {
      unsubLive()
      unsubElectron?.()
      if (hasSw) navigator.serviceWorker.removeEventListener('message', onSwMessage)
    }
  }, [])
}
