import { LoadingIndicator } from './LoadingIndicator'
import { useContext, useEffect, useState, type ReactNode } from 'react'
import api, { apiUrlForPath, connectionApiBase, getApiBaseUrl, getAuthToken } from '../../services/api'
import { ProjectMediaConnection } from './ConversationImageRoot'
import { useChatStore } from '../../stores/useChatStore'
import { isMacRelayedSessionId } from '../../utils/mobileCompanion'
import { remoteSessionConnection } from '../../utils/remoteSessions'

const MEDIA_MIME: Record<string, string> = {
  png: 'image/png',
  jpg: 'image/jpeg',
  jpeg: 'image/jpeg',
  gif: 'image/gif',
  webp: 'image/webp',
  svg: 'image/svg+xml',
  avif: 'image/avif',
  bmp: 'image/bmp',
  mp4: 'video/mp4',
  webm: 'video/webm',
  mov: 'video/quicktime',
}

function isCrewImagePath(path: string): boolean {
  const clean = path.replace(/^\/+/, '')
  return clean.startsWith('Crew/') || clean.startsWith('uploads/') || clean.startsWith('shared/')
}

function base64ToBlob(encoded: string, path: string): Blob {
  const binary = atob(encoded)
  const bytes = new Uint8Array(binary.length)
  for (let i = 0; i < binary.length; i++) bytes[i] = binary.charCodeAt(i)
  const ext = path.split('.').pop()?.toLowerCase() ?? ''
  return new Blob([bytes], { type: MEDIA_MIME[ext] || 'application/octet-stream' })
}

// <img> cannot attach the app's Bearer header. Fetch privately, then display a
// revocable Blob URL instead of putting an account token into the image URL.
export function WorkspaceImage({ path, alt, className, renderImage, noun = 'image', sessionId }: { path: string; alt?: string; className?: string; renderImage?: (src: string) => ReactNode; noun?: 'image' | 'video'; sessionId?: string }) {
  const [src, setSrc] = useState<string>()
  const [error, setError] = useState('')
  const projectConnection = useContext(ProjectMediaConnection)
  const activeSessionId = useChatStore(state => (projectConnection === undefined && state.activeTabId ? state.chatTabs[state.activeTabId]?.sessionId : undefined))
  const effectiveSessionId = projectConnection === undefined ? sessionId ?? activeSessionId : undefined
  useEffect(() => {
    const controller = new AbortController()
    let objectURL: string | undefined
    setSrc(undefined)
    setError('')
    const fallbackError = (status?: number, serverMessage?: string) =>
      serverMessage || (status === 404 ? `${noun === 'video' ? 'Video' : 'Image'} not found` : status === 401 || status === 403 ? `You don’t have access to this ${noun}` : `${noun === 'video' ? 'Video' : 'Image'} could not be loaded`)

    if (effectiveSessionId && isMacRelayedSessionId(effectiveSessionId) && !isCrewImagePath(path) && !path.includes('/')) {
      // Optimistic attachment in a paired Mac chat carries only the local filename until the server persists Crew/.../uploads/... (#5968).
      return () => { controller.abort() }
    }

    if (effectiveSessionId && isMacRelayedSessionId(effectiveSessionId) && isCrewImagePath(path)) {
      // Teammate or own Mac-relayed chat: load chat attachments through the session relay (#5051).
      void api.get<{ content_base64?: string }>(`/api/sessions/${encodeURIComponent(effectiveSessionId)}/file`, { params: { path }, signal: controller.signal })
        .then(({ data }) => {
          if (controller.signal.aborted) return
          if (!data?.content_base64) throw new Error(`${noun === 'video' ? 'Video' : 'Image'} could not be loaded`)
          objectURL = URL.createObjectURL(base64ToBlob(data.content_base64, path))
          setSrc(objectURL)
        })
        .catch((err: { code?: string; response?: { status?: number; data?: { error?: string | { message?: string } } }; message?: string }) => {
          if (controller.signal.aborted || err?.code === 'ERR_CANCELED') return
          const raw = err?.response?.data?.error
          const msg = typeof raw === 'string' ? raw : raw?.message
          setError(fallbackError(err?.response?.status, msg))
        })
      return () => { controller.abort(); if (objectURL) URL.revokeObjectURL(objectURL) }
    }

    const bytes = new TextEncoder().encode(path)
    let raw = ''; for (const byte of bytes) raw += String.fromCharCode(byte)
    const query = new URLSearchParams({ path: btoa(raw) })
    const route = `/api/public/file?${query}`
    const token = getAuthToken()
    const baseUrl = projectConnection === undefined ? apiUrlForPath(route, path)
      : (projectConnection ? connectionApiBase(projectConnection) : getApiBaseUrl()) + route
    const sessionConn = !baseUrl.includes('/api/connections/') ? remoteSessionConnection(effectiveSessionId) : undefined
    const url = sessionConn ? `${connectionApiBase(sessionConn)}${route}` : baseUrl
    void fetch(url, { headers: token ? { Authorization: `Bearer ${token}` } : {}, signal: controller.signal })
      .then(async response => {
        if (response.ok) return response.blob()
        if (projectConnection !== undefined) console.warn('[PROJECT_AGENT] event=media_failed', {reason:'file_response', linked:!!projectConnection, status:response.status})
        // The server says why (for example: outside the folders attached to your chats).
        const message = await response.json().then((body: { error?: { message?: string } }) => body?.error?.message, () => undefined)
        throw new Error(fallbackError(response.status, message))
      })
      .then(blob => { if (controller.signal.aborted) return; objectURL = URL.createObjectURL(blob); setSrc(objectURL) })
      .catch(error => { if (!controller.signal.aborted) setError(error instanceof Error ? error.message : `${noun === 'video' ? 'Video' : 'Image'} could not be loaded`) })
    return () => { controller.abort(); if (objectURL) URL.revokeObjectURL(objectURL) }
  }, [path, effectiveSessionId, noun, projectConnection])
  return src ? (renderImage ? renderImage(src) : <img src={src} alt={alt} className={className} />) : <span role="status" aria-label={error || `Loading ${noun}`} className={`inline-flex min-h-16 min-w-20 items-center justify-center gap-1.5 rounded bg-muted px-2 text-xs text-muted-foreground ${className ?? ''}`}>
    {!error && <LoadingIndicator aria-hidden="true" className="h-3.5 w-3.5 shrink-0" />}
    {error || `Loading ${noun}…`}
  </span>
}
