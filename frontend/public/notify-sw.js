// Notifications for this browser (owner, 5 Nov). The server decides what is sent; this only shows it. Tapping opens
// the chat in-place via SPA handoff when an app window is already open (avoiding a full document reload, #7462),
// falling back to navigate/openWindow only when no window acks. An open background tab also plays alert chimes and
// prefetches session state on push arrival.
self.addEventListener('install', () => {
  self.skipWaiting()
})

self.addEventListener('activate', event => {
  event.waitUntil(self.clients.claim())
})

function postOpenToClient(tab, payload, timeoutMs) {
  return new Promise(resolve => {
    let settled = false
    const finish = ok => {
      if (settled) return
      settled = true
      clearTimeout(timer)
      resolve(ok)
    }
    const timer = setTimeout(() => finish(false), timeoutMs)
    try {
      const channel = new MessageChannel()
      channel.port1.onmessage = event => finish(Boolean(event.data && event.data.ok))
      tab.postMessage(payload, [channel.port2])
    } catch {
      finish(false)
    }
  })
}

self.addEventListener('push', event => {
  let msg = {}
  try { msg = event.data ? event.data.json() : {} } catch { msg = {} }
  const title = msg.title || 'AgentWorks'
  const route = typeof msg.route === 'string' && msg.route.startsWith('/') ? msg.route : '/'
  const session = typeof msg.session === 'string' ? msg.session : ''
  event.waitUntil((async () => {
    const tabs = await self.clients.matchAll({ type: 'window', includeUncontrolled: true })
    for (const tab of tabs) {
      if (msg.sound) {
        tab.postMessage({ type: 'agentworks-notify-sound', event: msg.event, session })
      }
      try {
        if (new URL(tab.url).origin === self.location.origin) {
          tab.postMessage({ type: 'agentworks-notify-prefetch', route, session, event: msg.event || '' })
        }
      } catch {
        // Ignore malformed client URLs.
      }
    }
    await self.registration.showNotification(title, {
      body: msg.body || '',
      icon: '/icon-192.png',
      badge: '/icon-192.png',
      silent: tabs.length > 0 && Boolean(msg.sound),
      tag: session || undefined,
      renotify: Boolean(session),
      data: { route, session },
    })
  })())
})

self.addEventListener('notificationclick', event => {
  event.notification.close()
  const data = event.notification.data || {}
  const route = typeof data.route === 'string' && data.route.startsWith('/') ? data.route : '/'
  const session = typeof data.session === 'string' ? data.session : ''
  const tappedAt = Date.now()
  event.waitUntil((async () => {
    const target = new URL(route, self.location.origin).href
    const tabs = await self.clients.matchAll({ type: 'window', includeUncontrolled: true })
    const sameOrigin = tabs.filter(tab => {
      try {
        return new URL(tab.url).origin === self.location.origin
      } catch {
        return false
      }
    })
    // Prefer an already-visible or focused PWA window so handoff happens immediately.
    sameOrigin.sort((a, b) => {
      const score = c => (c.focused ? 2 : 0) + (c.visibilityState === 'visible' ? 1 : 0)
      return score(b) - score(a)
    })
    for (const tab of sameOrigin) {
      if ('focus' in tab) {
        try { await tab.focus() } catch { /* ignore focus errors on some mobile browsers */ }
      }
      const handled = await postOpenToClient(
        tab,
        { type: 'agentworks-notify-open', route, session, tappedAt },
        450,
      )
      if (handled) return
      if ('navigate' in tab) {
        await tab.navigate(target)
        return
      }
    }
    await self.clients.openWindow(target)
  })())
})
