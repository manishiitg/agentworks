import { useEffect, useState } from 'react'
import api from '../../services/api'

/** The word for a chat that teammates can read (#8127; owner, 14 Dec: chat visibility reads "Shared / Private" and
 * "Team" means only a company group). Where the server has company Teams on it is "Shared", elsewhere still "Team".
 * Only the word changes: the code keys stay team / only_me. The server says whether company Teams are on. */
export type ChatShareWord = 'Shared' | 'Team'

const known = new Map<string, Promise<boolean>>()

function companyTeamsOn(connection?: string): Promise<boolean> {
  const key = connection || ''
  let answer = known.get(key)
  if (!answer) {
    answer = Promise.resolve()
      .then(() => api.get<{ on?: boolean }>('/api/company-teams', { connection, skipSessionContext: true }))
      .then(r => Boolean(r?.data?.on))
      .catch(() => { known.delete(key); return false })
    known.set(key, answer)
  }
  return answer
}

export function useChatShareWord(connection?: string): ChatShareWord {
  const [on, setOn] = useState(false)
  useEffect(() => {
    let active = true
    void companyTeamsOn(connection).then(value => { if (active) setOn(value) })
    return () => { active = false }
  }, [connection])
  return on ? 'Shared' : 'Team'
}
