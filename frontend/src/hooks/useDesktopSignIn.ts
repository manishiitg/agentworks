import { useEffect, useRef, useState } from 'react'
import { desktopRequest } from '../services/desktopConnections'
import { useConnectedWorkStore } from '../stores/useConnectedWorkStore'

/** Every place that shows servers refreshes after one is connected or disconnected. */
export function serversChanged() {
  void useConnectedWorkStore.getState().refresh(true)
  window.dispatchEvent(new Event('provider-connections-changed'))
}

/** Shared browser handoff for Settings and direct sidebar recovery. */
export function useDesktopSignIn(onConnected?: () => void) {
  const done = useRef(onConnected)
  useEffect(() => { done.current = onConnected }, [onConnected])
  const [pending, setPending] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  useEffect(() => {
    if (!pending) return
    let disposed = false
    let timer: ReturnType<typeof setTimeout>
    const check = async () => {
      try {
        const data = await desktopRequest<{ connection_id: string; error: string }>(`/sign-in/${pending}`)
        if (disposed) return
        if (data.error) throw new Error(data.error)
        if (data.connection_id) { setPending(null); serversChanged(); done.current?.(); return }
        timer = setTimeout(() => void check(), 1500)
      } catch (checkError) { if (!disposed) { setPending(null); setError((checkError as Error).message) } }
    }
    void check()
    return () => { disposed = true; clearTimeout(timer) }
  }, [pending])
  const connect = async (address: string, reconnectId?: string) => {
    if (pending || busy) return
    setBusy(true); setError('')
    try {
      const result = await desktopRequest<{ state: string; url: string }>('', 'POST', { server: address, ...(reconnectId ? { reconnect_id: reconnectId } : {}) })
      if (window.electronAPI?.openExternal) await window.electronAPI.openExternal(result.url)
      else window.open(result.url, '_blank', 'noopener,noreferrer')
      setPending(result.state)
    } catch (connectError) { setPending(null); setError((connectError as Error).message) }
    finally { setBusy(false) }
  }
  return { busy, pending, error, connect }
}
