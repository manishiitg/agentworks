import { Avatar, type AvatarFields } from './ui/Avatar'
import { useEffect, useState } from 'react'
import api from '../services/api'

type AgentIdentityData = AvatarFields & { label: string; address?: string; avatar_connection?: string; connection?: string }

const IDENTITY_CACHE_TTL_MS = 60_000
const IDENTITY_CACHE_MAX_ENTRIES = 500

const resolvedIdentityCache = new Map<string, { data: AgentIdentityData; expiresAt: number }>()
const inflightIdentityRequests = new Map<string, Promise<AgentIdentityData>>()
const focusSubscribers = new Map<string, Set<(data: AgentIdentityData) => void>>()
const focusKeyParams = new Map<string, { inboxID: string; messageID: string; sent: boolean; sessionID?: string }>()
let focusListenerAttached = false

function handleWindowFocus() {
  for (const [key, listeners] of focusSubscribers.entries()) {
    if (listeners.size === 0) continue
    const params = focusKeyParams.get(key)
    if (!params) continue
    void fetchAgentMessageIdentity(params.inboxID, params.messageID, params.sent, params.sessionID, true)
      .then((data) => {
        for (const notify of focusSubscribers.get(key) ?? []) notify(data)
      })
      .catch(() => { /* Never replace a missing name with a routing ID. */ })
  }
}

function subscribeFocus(key: string, params: { inboxID: string; messageID: string; sent: boolean; sessionID?: string }, notify: (data: AgentIdentityData) => void) {
  let set = focusSubscribers.get(key)
  if (!set) {
    set = new Set()
    focusSubscribers.set(key, set)
    focusKeyParams.set(key, params)
  }
  set.add(notify)
  if (!focusListenerAttached && typeof window !== 'undefined') {
    window.addEventListener('focus', handleWindowFocus)
    focusListenerAttached = true
  }
  return () => {
    const current = focusSubscribers.get(key)
    if (current) {
      current.delete(notify)
      if (current.size === 0) {
        focusSubscribers.delete(key)
        focusKeyParams.delete(key)
      }
    }
    if (focusSubscribers.size === 0 && focusListenerAttached && typeof window !== 'undefined') {
      window.removeEventListener('focus', handleWindowFocus)
      focusListenerAttached = false
    }
  }
}

export function clearAgentMessageIdentityCache() {
  resolvedIdentityCache.clear()
  inflightIdentityRequests.clear()
}

function identityCacheKey(inboxID: string, messageID: string, sent: boolean, sessionID?: string): string {
  return `${inboxID}\0${messageID}\0${sent ? 'sent' : 'incoming'}\0${sessionID || ''}`
}

function fetchAgentMessageIdentity(inboxID: string, messageID: string, sent: boolean, sessionID?: string, force = false): Promise<AgentIdentityData> {
  const key = identityCacheKey(inboxID, messageID, sent, sessionID)
  const now = Date.now()
  if (!force) {
    const cached = resolvedIdentityCache.get(key)
    if (cached && now < cached.expiresAt) {
      return Promise.resolve(cached.data)
    }
  }
  const existing = inflightIdentityRequests.get(key)
  if (existing) {
    return existing
  }
  const req = api.get<AgentIdentityData>('/api/agent-message-identity', {
    params: { inbox_id: inboxID, message_id: messageID, direction: sent ? 'sent' : 'incoming' },
    ...(sessionID ? { headers: { 'X-Session-ID': sessionID } } : {}),
  }).then(({ data: answer, config }) => {
    // A photo is read from the server that answered, like the name.
    const data = { ...answer, connection: config?.connection || answer.avatar_connection }
    if (resolvedIdentityCache.size >= IDENTITY_CACHE_MAX_ENTRIES) {
      const oldest = resolvedIdentityCache.keys().next().value
      if (oldest !== undefined) resolvedIdentityCache.delete(oldest)
    }
    resolvedIdentityCache.set(key, { data, expiresAt: Date.now() + IDENTITY_CACHE_TTL_MS })
    return data
  }).finally(() => {
    inflightIdentityRequests.delete(key)
  })
  inflightIdentityRequests.set(key, req)
  return req
}

/** One presentation on Mac and web. The inbox is an address, never a name or
 * permission: the server admits the reader and resolves the current identity. */
// fallback: the sender's name the server stamped on the message when it was delivered. It shows when this computer
// can't look the conversation up (a teammate's chat watched from another computer), instead of "Person · Agent".
// avatar=false leaves the photo to the caller's own icon. Only the agent's part of "Person · Agent" is written out:
// the photo stands for the person (their name on hover), and for your own agents the name only repeated you or showed
// an account name such as an email address (#8880). A sent message's card says "To" itself (#8971).
export function AgentMessageIdentity({ inboxID, messageID, sent = false, sessionID, fallback, avatar = true }: { inboxID?: string; messageID?: string; sent?: boolean; sessionID?: string; fallback?: string; avatar?: boolean }) {
  const key = inboxID ? identityCacheKey(inboxID, messageID || '', sent, sessionID) : ''
  const [identity, setIdentity] = useState<AgentIdentityData | undefined>(() => {
    if (!key) return undefined
    const cached = resolvedIdentityCache.get(key)
    return cached && Date.now() < cached.expiresAt ? cached.data : undefined
  })
  useEffect(() => {
    let active = true
    if (!inboxID) {
      setIdentity(undefined)
      return () => { active = false }
    }
    const normalizedMessageID = messageID || ''
    const currentKey = identityCacheKey(inboxID, normalizedMessageID, sent, sessionID)
    const cached = resolvedIdentityCache.get(currentKey)
    if (cached && Date.now() < cached.expiresAt) {
      setIdentity(cached.data)
    } else {
      setIdentity(undefined)
      void fetchAgentMessageIdentity(inboxID, normalizedMessageID, sent, sessionID)
        .then((data) => { if (active) setIdentity(data) })
        .catch(() => { /* Never replace a missing name with a routing ID. */ })
    }
    const unsubscribe = subscribeFocus(
      currentKey,
      { inboxID, messageID: normalizedMessageID, sent, sessionID },
      (data) => { if (active) setIdentity(data) },
    )
    return () => { active = false; unsubscribe() }
  }, [inboxID, messageID, sent, sessionID])
  const label = identity?.label || fallback?.trim() || 'Person · Agent'
  const split = label.indexOf(' · ')
  const person = split > 0 ? label.slice(0, split) : ''
  const shown = split > 0 ? label.slice(split + 3) : label
  return <span className="inline-flex min-w-0 max-w-full items-center gap-2 align-middle" title={identity?.address || inboxID || undefined}>
    {avatar && <span className="inline-flex shrink-0" title={person || undefined}><Avatar name={person || identity?.label || fallback || ''} {...identity} className="h-5 w-5 text-[10px]" /></span>}
    <span className="min-w-0 truncate">{shown}</span>
  </span>
}
