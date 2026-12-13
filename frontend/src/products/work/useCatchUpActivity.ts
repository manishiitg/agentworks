import { useEffect, useState } from 'react'
import { getWorkspaceScopedStorageKey } from '../../stores/useWorkspaceConnectionStore'
import type { TeamTabView, TeamTarget } from './teamApi'

// Device-local display marker. Use only timestamps from the server's readable
// teammate rows, never presence changes or the browser clock.
export function useCatchUpActivity(view?: TeamTabView, target?: TeamTarget) {
  const viewer = view?.people.find(person => person.you)?.user_id
  const key = viewer && target && view?.team.on
    ? getWorkspaceScopedStorageKey('team-caught-up:' + JSON.stringify([target.connection, target.sshConnection, target.project, viewer]))
    : undefined
  const [ack, setAck] = useState<{ key: string; at: number }>()
  let latest = 0
  for (const row of view?.reachable ?? []) {
    if (!row.chat_readable || !row.person_id || row.person_id === viewer || !row.last_message_at) continue
    const at = Date.parse(row.last_message_at)
    if (at > latest) latest = at
  }
  let previous = ack && ack.key === key ? ack.at : 0
  try {
    if (key) previous = Math.max(previous, Number(localStorage.getItem(key)) || 0)
  } catch { /* Storage disabled; keep the in-memory marker. */ }
  const fresh = !!key && latest > previous
  useEffect(() => {
    if (key) console.info('[TEAM_CATCH_UP] event=indicator', { project: target?.project, fresh })
  }, [key, target?.project, fresh])
  const markSent = () => {
    if (!key || !fresh) return
    setAck({ key, at: latest })
    try { localStorage.setItem(key, String(latest)) } catch { /* Memory only. */ }
  }
  return { fresh, markSent }
}
